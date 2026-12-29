// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package accounttoken

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
)

const (
	namespace  = "cloudflare-admin"
	tokenName  = "velero-backups"
	secretName = "velero-backups-token-definition"
	secretKey  = "definition"
	tokensPath = cloudflaretest.Prefix + "/accounts/" + cloudflaretest.AccountID + "/tokens"

	// The private parts of the definition, distinctive so that a test
	// finds them anywhere.
	groupRead  = "aaaa1111aaaa1111aaaa1111aaaa1111"
	groupWrite = "bbbb2222bbbb2222bbbb2222bbbb2222"
	bucketName = "com.cloudflare.edge.r2.bucket.private-resource-name"
	allowedIP  = "203.0.113.77"
	deniedIP   = "203.0.113.128/25"

	// definition is the private definition the ExternalSecret writes.
	definition = `{"policies":[{"effect":"allow","permission_groups":[{"id":"` + groupRead + `"},{"id":"` + groupWrite + `"}],"resources":{"` + bucketName + `":"*"}}],` +
		`"condition":{"request_ip":{"in":["` + allowedIP + `"],"not_in":["` + deniedIP + `"]}},"expires_on":"2027-01-01T00:00:00Z"}`
)

// private are the values that must never reach the AccountToken, an error
// or a diff.
var private = []string{groupRead, groupWrite, bucketName, allowedIP, deniedIP}

func newCR() *v1alpha1.AccountToken {
	cr := &v1alpha1.AccountToken{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "velero-backups"},
		Spec: v1alpha1.AccountTokenSpec{ForProvider: v1alpha1.AccountTokenParameters{
			Name:                tokenName,
			DefinitionSecretRef: &v1alpha1.TokenDefinitionSecretRef{Name: secretName, Key: secretKey},
		}},
	}
	cr.SetWriteConnectionSecretToReference(&xpv2.LocalSecretReference{Name: "velero-backups-token"})
	return cr
}

func secret(value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: secretName},
		Data:       map[string][]byte{secretKey: []byte(value)},
	}
}

func kube(objs ...client.Object) client.Client {
	return fake.NewClientBuilder().WithObjects(objs...).Build()
}

func connect(t *testing.T, objs ...client.Object) (*cloudflaretest.Server, *external) {
	t.Helper()
	srv, c := controllertest.Client(t)
	e, ok := NewExternal(c, kube(objs...)).(*external)
	if !ok {
		t.Fatal("NewExternal() is not an *external")
	}
	return srv, e
}

// with returns definition with old replaced by replacement. It panics when
// the definition does not hold old, so that no case silently tests the
// definition itself.
func with(old, replacement string) string {
	if !strings.Contains(definition, old) {
		panic("the definition does not hold " + old)
	}
	return strings.Replace(definition, old, replacement, 1)
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		exists       bool
		definition   string
		wantUpToDate bool
	}{
		"Missing":                    {definition: definition},
		"UpToDate":                   {exists: true, definition: definition, wantUpToDate: true},
		"GroupsInAnotherOrder":       {exists: true, definition: with(`{"id":"`+groupRead+`"},{"id":"`+groupWrite+`"}`, `{"id":"`+groupWrite+`"},{"id":"`+groupRead+`"}`), wantUpToDate: true},
		"SameInstantOtherZone":       {exists: true, definition: with("2027-01-01T00:00:00Z", "2027-01-01T01:00:00+01:00"), wantUpToDate: true},
		"RangeOfTheSameAddress":      {exists: true, definition: with(`"`+allowedIP+`"`, `"`+allowedIP+`/32"`), wantUpToDate: true},
		"ConditionNotManaged":        {exists: true, definition: with(`"condition":{"request_ip":{"in":["`+allowedIP+`"],"not_in":["`+deniedIP+`"]}},`, ""), wantUpToDate: true},
		"OneListNotManaged":          {exists: true, definition: with(`,"not_in":["`+deniedIP+`"]`, ""), wantUpToDate: true},
		"ExpiryNotManaged":           {exists: true, definition: with(`,"expires_on":"2027-01-01T00:00:00Z"`, ""), wantUpToDate: true},
		"GroupChanged":               {exists: true, definition: with(groupWrite, "cccc3333cccc3333cccc3333cccc3333")},
		"ResourceChanged":            {exists: true, definition: with(`"*"}`, `"read"}`)},
		"EffectChanged":              {exists: true, definition: with(`"effect":"allow"`, `"effect":"deny"`)},
		"PolicyAdded":                {exists: true, definition: with(`"*"}}],`, `"*"}},{"effect":"deny","permission_groups":[{"id":"`+groupRead+`"}],"resources":{"x":"*"}}],`)},
		"AddressChanged":             {exists: true, definition: with(allowedIP, "203.0.113.78")},
		"ExpiryChanged":              {exists: true, definition: with("2027-01-01", "2028-01-01")},
		"NotBeforeAdded":             {exists: true, definition: with(`"expires_on"`, `"not_before":"2026-06-01T00:00:00Z","expires_on"`)},
		"EmptyListWantedButSomeLive": {exists: true, definition: with(`"not_in":["`+deniedIP+`"]`, `"not_in":[]`)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, e := connect(t, secret(tc.definition))
			var id string
			if tc.exists {
				id = srv.AddToken(tokenName, definition).ID
			}
			srv.AddToken("other", definition)
			cr := newCR()
			obs, err := e.Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			wantDiff := ""
			if tc.exists && !tc.wantUpToDate {
				wantDiff = "definition"
			}
			if obs.ResourceExists != tc.exists || obs.ResourceUpToDate != tc.wantUpToDate || obs.Diff != wantDiff || obs.ResourceLateInitialized {
				t.Fatalf("Observe() = %+v, want exists %t, up to date %t", obs, tc.exists, tc.wantUpToDate)
			}
			if len(obs.ConnectionDetails) != 0 {
				t.Errorf("Observe() published %d connection details, want none", len(obs.ConnectionDetails))
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			if !tc.exists {
				return
			}
			wantObserved(t, cr)
			if leaks := controllertest.Leaks(t, cr, errors.New(obs.Diff), append(private, id, cloudflaretest.AccountID)...); len(leaks) != 0 {
				t.Errorf("the AccountToken or the diff holds %v", leaks)
			}
		})
	}
}

// wantObserved checks that cr is available and shows the dates of a token made
// from the test definition.
func wantObserved(t *testing.T, cr *v1alpha1.AccountToken) {
	t.Helper()
	got := cr.Status.AtProvider
	if got.Status != "active" || got.IssuedOn == nil || got.ExpiresOn == nil || !got.ExpiresOn.Equal(ptr.To(metav1.NewTime(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)))) {
		t.Errorf("status.atProvider = %+v, want the token's status and dates", got)
	}
	if cr.GetCondition(xpv2.TypeReady).Reason != xpv2.ReasonAvailable {
		t.Errorf("Ready condition = %+v, want Available", cr.GetCondition(xpv2.TypeReady))
	}
}

// TestObserveWithoutDefinition proves that a token can be observed by its name
// alone, and that nothing is ever created or updated without a definition.
func TestObserveWithoutDefinition(t *testing.T) {
	srv, e := connect(t)
	ctx := context.Background()
	cr := newCR()
	cr.Spec.ForProvider.DefinitionSecretRef = nil

	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve})
	if obs, err := e.Observe(ctx, cr); err != nil || obs.ResourceExists {
		t.Fatalf("Observe() of a missing token under [Observe] = %+v, %v; want that it does not exist", obs, err)
	}
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve, xpv2.ManagementActionDelete})
	if _, err := e.Observe(ctx, cr); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("Observe() of a missing token under [Observe, Delete]: err = %v, want that it does not exist", err)
	}
	deleted := cr.DeepCopy()
	deleted.SetDeletionTimestamp(ptr.To(metav1.Now()))
	if obs, err := e.Observe(ctx, deleted); err != nil || obs.ResourceExists {
		t.Fatalf("Observe() of a missing token during deletion = %+v, %v; want that it does not exist", obs, err)
	}
	if _, err := e.Create(ctx, cr); err == nil || !strings.Contains(err.Error(), "definitionSecretRef") {
		t.Errorf("Create() without a definition: err = %v, want one that names definitionSecretRef", err)
	}

	id := srv.AddToken(tokenName, definition).ID
	obs, err := e.Observe(ctx, cr)
	if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate || obs.Diff != "" {
		t.Fatalf("Observe() = %+v, %v; want the token, up to date", obs, err)
	}
	wantObserved(t, cr)
	if leaks := controllertest.Leaks(t, cr, nil, append(private, id, cloudflaretest.AccountID)...); len(leaks) != 0 {
		t.Errorf("the AccountToken holds %v", leaks)
	}
	if _, err := e.Update(ctx, cr); err == nil {
		t.Error("Update() without a definition succeeded")
	}
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("sent %+v, want no writes", w)
	}
}

func TestObserveAmbiguous(t *testing.T) {
	srv, e := connect(t, secret(definition))
	a, b := srv.AddToken(tokenName, definition), srv.AddToken(tokenName, definition)
	_, err := e.Observe(context.Background(), newCR())
	if err == nil || !strings.Contains(err.Error(), tokenName) {
		t.Fatalf("Observe() with two tokens of the name: err = %v, want one that names it", err)
	}
	if leaks := controllertest.Leaks(t, nil, err, a.ID, b.ID); len(leaks) != 0 {
		t.Errorf("error %q holds token IDs", err)
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	srv, e := connect(t, secret(definition))
	tok := srv.AddToken(tokenName, definition)
	cr := newCR()
	meta.SetExternalName(cr, tok.ID)
	_, err := e.Observe(context.Background(), cr)
	if err == nil {
		t.Fatal("Observe() accepted an external name that is not the token name")
	}
	if leaks := controllertest.Leaks(t, nil, err, tok.ID); len(leaks) != 0 {
		t.Errorf("Observe() repeated the annotation: %v", err)
	}
}

// TestDefinitionErrors proves that a wrong or missing Secret or key yields
// an error that names the Secret and key, and never the value.
func TestDefinitionErrors(t *testing.T) {
	cases := map[string]struct {
		objs  []client.Object
		value string
		want  string
	}{
		"NoSecret":         {want: "there is no Secret"},
		"NoKey":            {objs: []client.Object{&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: secretName}, Data: map[string][]byte{"other": []byte(definition)}}}, want: "has no key"},
		"OtherNamespace":   {objs: []client.Object{&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: secretName}, Data: map[string][]byte{secretKey: []byte(definition)}}}, want: "there is no Secret"},
		"EmptyValue":       {value: " ", want: "not a token definition"},
		"NotJSON":          {value: "policies: " + allowedIP, want: "not a JSON object"},
		"TruncatedJSON":    {value: definition[:len(definition)/2], want: "not a JSON object"},
		"WrongType":        {value: `{"policies":"` + groupRead + `"}`, want: "not a JSON object"},
		"BadDate":          {value: with("2027-01-01T00:00:00Z", allowedIP), want: "RFC 3339"},
		"NoPolicies":       {value: `{"policies":[],"condition":{"request_ip":{"in":["` + allowedIP + `"]}}}`, want: "no policies"},
		"BadEffect":        {value: with(`"effect":"allow"`, `"effect":"`+groupRead+`"`), want: "policy 1 has an effect other than allow or deny"},
		"NoGroups":         {value: `{"policies":[{"effect":"allow","permission_groups":[],"resources":{"` + bucketName + `":"*"}}]}`, want: "policy 1 has no permission groups"},
		"GroupWithoutID":   {value: with(`{"id":"`+groupRead+`"}`, `{"name":"`+groupRead+`"}`), want: "permission group without an id"},
		"ResourcesNotJSON": {value: `{"policies":[{"effect":"allow","permission_groups":[{"id":"` + groupRead + `"}],"resources":["` + bucketName + `"]}]}`, want: "resources that are not a JSON object"},
		"BadAddress":       {value: with(allowedIP, allowedIP+"/33"), want: "not an IP address or range"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			objs := tc.objs
			if tc.value != "" {
				objs = append(objs, secret(tc.value))
			}
			srv, e := connect(t, objs...)
			srv.AddToken(tokenName, definition)
			cr := newCR()
			_, err := e.Observe(context.Background(), cr)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Observe() error = %v, want one that says %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), `"`+secretName+`"`) {
				t.Errorf("error %q does not name the Secret", err)
			}
			if tc.want != "there is no Secret" && !strings.Contains(err.Error(), `"`+secretKey+`"`) {
				t.Errorf("error %q does not name the key", err)
			}
			if leaks := controllertest.Leaks(t, cr, err, private...); len(leaks) != 0 {
				t.Errorf("Observe() leaked %v: %v", leaks, err)
			}
			if leaks := controllertest.Leaks(t, nil, err, "2027-01-01"); len(leaks) != 0 {
				t.Errorf("Observe() error quotes the definition: %v", err)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
		})
	}
}

func TestCreate(t *testing.T) {
	srv, e := connect(t, secret(definition))
	cr := newCR()
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	creation, err := e.Create(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.Tokens) != 1 {
		t.Fatalf("Create() made %d tokens, want 1", len(srv.Tokens))
	}
	var tok *cloudflaretest.AccountToken
	for _, v := range srv.Tokens {
		tok = v
	}
	if got := string(creation.ConnectionDetails[ConnectionKeyToken]); got != tok.Value || len(creation.ConnectionDetails) != 1 {
		t.Errorf("Create() published %d connection details, want the token value alone", len(creation.ConnectionDetails))
	}
	if meta.GetExternalName(cr) != tokenName || cr.Status.AtProvider.Status != "active" || cr.Status.AtProvider.ExpiresOn == nil {
		t.Errorf("Create() set external name %q and status %+v", meta.GetExternalName(cr), cr.Status.AtProvider)
	}
	body := srv.RequestsTo(http.MethodPost, tokensPath)[0].JSON(t)
	if body["name"] != tokenName || body["condition"] == nil || body["expires_on"] != "2027-01-01T00:00:00Z" {
		t.Errorf("Create() sent %v", body)
	}
	// The next reconcile adopts the token instead of creating another.
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
		t.Errorf("Observe() after Create() = %+v, %v; want the token, up to date", obs, err)
	}
}

func TestCreateNeedsAConnectionSecret(t *testing.T) {
	srv, e := connect(t, secret(definition))
	cr := newCR()
	cr.SetWriteConnectionSecretToReference(nil)
	if _, err := e.Create(context.Background(), cr); err == nil || !strings.Contains(err.Error(), "writeConnectionSecretToRef") {
		t.Fatalf("Create() without a connection secret: err = %v", err)
	}
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("Create() sent %+v", w)
	}
}

func TestUpdate(t *testing.T) {
	srv, e := connect(t, secret(with(`,"not_in":["`+deniedIP+`"]`, "")))
	tok := srv.AddToken(tokenName, with(groupWrite, "cccc3333cccc3333cccc3333cccc3333"))
	srv.Lock()
	tok.Status = "disabled"
	srv.Unlock()
	cr := newCR()
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || obs.ResourceUpToDate {
		t.Fatalf("Observe() = %+v, %v; want a drifted token", obs, err)
	}
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	puts := srv.RequestsTo(http.MethodPut, tokensPath+"/"+tok.ID)
	if len(puts) != 1 {
		t.Fatalf("Update() sent %d PUTs, want 1", len(puts))
	}
	var body struct {
		Name      string `json:"name"`
		Status    string `json:"status"`
		Condition struct {
			RequestIP struct {
				In    []string `json:"in"`
				NotIn []string `json:"not_in"`
			} `json:"request_ip"`
		} `json:"condition"`
		ExpiresOn string `json:"expires_on"`
	}
	if err := json.Unmarshal([]byte(puts[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	// The definition leaves not_in out, so the token keeps the ranges it has.
	if body.Name != tokenName || body.Status != "disabled" || body.ExpiresOn != "2027-01-01T00:00:00Z" ||
		len(body.Condition.RequestIP.In) != 1 || len(body.Condition.RequestIP.NotIn) != 1 || body.Condition.RequestIP.NotIn[0] != deniedIP {
		t.Errorf("Update() sent %s", puts[0].Body)
	}
	if obs, err := e.Observe(context.Background(), cr); err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe() after Update() = %+v, %v; want up to date", obs, err)
	}
}

func TestUpdateWithoutToken(t *testing.T) {
	_, e := connect(t, secret(definition))
	if _, err := e.Update(context.Background(), newCR()); err == nil {
		t.Error("Update() without a token succeeded")
	}
}

func TestObserveDeletedWithoutVisibleAccount(t *testing.T) {
	srv, e := connect(t)
	srv.AddToken(tokenName, definition)
	srv.Accounts = 0
	cr := newCR()
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	_, err := e.Observe(context.Background(), cr)
	var account *cloudflare.AccountError
	if !errors.As(err, &account) || account.Count != 0 {
		t.Errorf("Observe() error = %v, want the missing account error", err)
	}
	controllertest.CheckNoWrites(t, srv, "Observe")
}

// TestDeleteNeverReadsTheSecret proves that deletion neither needs nor
// reads the definition Secret, and deletes the token.
func TestDeleteNeverReadsTheSecret(t *testing.T) {
	srv, e := connect(t)
	srv.AddToken(tokenName, definition)
	cr := newCR()
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists {
		t.Fatalf("Observe() of a deleting AccountToken without its Secret = %+v, %v", obs, err)
	}
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if len(srv.Tokens) != 0 {
		t.Errorf("Delete() left %d tokens", len(srv.Tokens))
	}
	if obs, err := e.Observe(context.Background(), cr); err != nil || obs.ResourceExists {
		t.Errorf("Observe() after Delete() = %+v, %v; want gone", obs, err)
	}
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Errorf("Delete() without a token: %v", err)
	}
}

// TestSecretsNeverLeak proves that neither the definition, the created
// token's value, its ID nor the account ID reaches the AccountToken, an
// error or a diff, even when Cloudflare quotes them, and that the check
// would see each of them.
func TestSecretsNeverLeak(t *testing.T) {
	srv, e := connect(t, secret(definition))
	ctx := context.Background()
	cr := newCR()
	if _, err := e.Observe(ctx, cr); err != nil {
		t.Fatal(err)
	}
	quote := "refused " + allowedIP + " and " + groupRead + " in " + bucketName
	srv.Fail(http.MethodPost, tokensPath, http.StatusBadRequest, 1001, quote)
	_, err := e.Create(ctx, cr)
	if err == nil {
		t.Fatal("Create() succeeded, want Cloudflare's 400")
	}
	if leaks := controllertest.Leaks(t, cr, err, append(private, cloudflaretest.AccountID)...); len(leaks) != 0 {
		t.Errorf("a failed Create() leaked %v: %v", leaks, err)
	}

	creation, err := e.Create(ctx, cr)
	if err != nil {
		t.Fatal(err)
	}
	value := string(creation.ConnectionDetails[ConnectionKeyToken])
	var id string
	for tid := range srv.Tokens {
		id = tid
	}
	secrets := append(slices.Clone(private), value, id, cloudflaretest.AccountID)
	if leaks := controllertest.Leaks(t, cr, nil, secrets...); len(leaks) != 0 {
		t.Errorf("the AccountToken holds %v after Create()", leaks)
	}

	if err := e.kube.(client.Client).Update(ctx, secret(with(groupWrite, "cccc3333cccc3333cccc3333cccc3333"))); err != nil {
		t.Fatal(err)
	}
	obs, err := e.Observe(ctx, cr)
	if err != nil || obs.ResourceUpToDate {
		t.Fatalf("Observe() = %+v, %v; want a drifted token", obs, err)
	}
	srv.Fail(http.MethodPut, tokensPath+"/"+id, http.StatusBadRequest, 1001, quote+" for token "+id)
	_, err = e.Update(ctx, cr)
	if err == nil {
		t.Fatal("Update() succeeded, want Cloudflare's 400")
	}
	if leaks := controllertest.Leaks(t, cr, errors.Join(err, errors.New(obs.Diff)), append(secrets, "cccc3333cccc3333cccc3333cccc3333")...); len(leaks) != 0 {
		t.Errorf("a failed Update() leaked %v: %v", leaks, err)
	}

	// Negative control: the check finds each secret where it is.
	for _, s := range append(secrets, quote) {
		if leaks := controllertest.Leaks(t, cr, errors.New("x"+s+"x"), s); len(leaks) != 1 {
			t.Errorf("Leaks() misses %q in an error", s)
		}
	}
	leaky := cr.DeepCopy()
	leaky.Status.AtProvider.Status = value
	if leaks := controllertest.Leaks(t, leaky, nil, value); len(leaks) != 1 {
		t.Error("Leaks() misses the token value in the status")
	}
}

func TestSameDefinitionIgnoresWhatCloudflareAdds(t *testing.T) {
	want, reason := parseDefinition([]byte(definition))
	if reason != "" {
		t.Fatal(reason)
	}
	// What Cloudflare reports: policy IDs, group names and meta, ranges
	// for addresses, lists in another order and another date format.
	var got cloudflare.TokenDefinition
	reported := `{"policies":[{"id":"f267e341f3dd4697bd3b9f71dd96247f","effect":"allow","permission_groups":[
		{"id":"` + groupWrite + `","name":"Workers R2 Storage Write","meta":{"key":"k","value":"v"}},
		{"id":"` + groupRead + `","name":"Workers R2 Storage Read"}],"resources":{"` + bucketName + `":"*"}}],
		"condition":{"request_ip":{"in":["` + allowedIP + `/32"],"not_in":["203.0.113.200/25"]}},"expires_on":"2027-01-01T00:00:00.000Z"}`
	if err := json.Unmarshal([]byte(reported), &got); err != nil {
		t.Fatal(err)
	}
	if !sameDefinition(want, &got) {
		t.Error("sameDefinition() = false for what Cloudflare reports of the same definition")
	}
	got.Policies[0].Effect = "deny"
	if sameDefinition(want, &got) {
		t.Error("sameDefinition() = true for another effect")
	}
}
