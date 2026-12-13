// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package r2bucketlock

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
)

const (
	bucketName = "backups"
	lockPath   = cloudflaretest.Prefix + "/accounts/" + cloudflaretest.AccountID + "/r2/buckets/" + bucketName + "/lock"
)

func newCR(rules ...v1alpha1.R2BucketLockRule) *v1alpha1.R2BucketLock {
	return &v1alpha1.R2BucketLock{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "backups"},
		Spec: v1alpha1.R2BucketLockSpec{ForProvider: v1alpha1.R2BucketLockParameters{
			R2BucketReference: v1alpha1.R2BucketReference{BucketName: bucketName, Jurisdiction: "default"},
			Rules:             rules,
		}},
	}
}

var (
	date  = metav1.NewTime(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	age   = v1alpha1.R2BucketLockRule{ID: "keep-30d", Enabled: true, Prefix: "db/", Condition: v1alpha1.R2BucketLockCondition{Type: "Age", MaxAgeSeconds: ptr.To[int64](2592000)}}
	until = v1alpha1.R2BucketLockRule{ID: "until-2030", Enabled: true, Condition: v1alpha1.R2BucketLockCondition{Type: "Date", Date: &date}}
	ever  = v1alpha1.R2BucketLockRule{ID: "forever", Condition: v1alpha1.R2BucketLockCondition{Type: "Indefinite"}}
)

// live sets the bucket's lock rules in the fake as Cloudflare reports them.
func live(t *testing.T, srv *cloudflaretest.Server, b *cloudflaretest.Bucket, rules string) {
	t.Helper()
	var r []map[string]any
	if err := json.Unmarshal([]byte(rules), &r); err != nil {
		t.Fatal(err)
	}
	srv.Lock()
	b.Lock = r
	srv.Unlock()
}

const liveRules = `[
	{"id":"keep-30d","enabled":true,"prefix":"db/","condition":{"type":"Age","maxAgeSeconds":2592000}},
	{"id":"until-2030","enabled":true,"condition":{"type":"Date","date":"2030-01-01T00:00:00.000Z"}},
	{"id":"forever","enabled":false,"prefix":"","condition":{"type":"Indefinite"}}
]`

func TestObserve(t *testing.T) {
	changed := age
	changed.Condition.MaxAgeSeconds = ptr.To[int64](60)
	cases := map[string]struct {
		bucket       bool
		rules        []v1alpha1.R2BucketLockRule
		wantExists   bool
		wantUpToDate bool
	}{
		"NoBucket":      {rules: []v1alpha1.R2BucketLockRule{age}},
		"SameRules":     {bucket: true, rules: []v1alpha1.R2BucketLockRule{ever, until, age}, wantExists: true, wantUpToDate: true},
		"RuleChanged":   {bucket: true, rules: []v1alpha1.R2BucketLockRule{ever, until, changed}, wantExists: true},
		"RuleMissing":   {bucket: true, rules: []v1alpha1.R2BucketLockRule{ever, until}, wantExists: true},
		"RuleExtra":     {bucket: true, rules: []v1alpha1.R2BucketLockRule{ever, until, age, {ID: "x", Condition: v1alpha1.R2BucketLockCondition{Type: "Indefinite"}}}, wantExists: true},
		"NoRulesWanted": {bucket: true, wantExists: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			if tc.bucket {
				live(t, srv, srv.AddBucket(bucketName, "default"), liveRules)
			}
			cr := newCR(tc.rules...)
			// A status from an earlier reconcile, which must not outlive
			// the bucket.
			cr.Status.AtProvider.RuleIDs = []string{"stale"}
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			wantDiff := ""
			if tc.wantExists && !tc.wantUpToDate {
				wantDiff = "rules"
			}
			if obs.ResourceExists != tc.wantExists || obs.ResourceUpToDate != tc.wantUpToDate || obs.Diff != wantDiff {
				t.Fatalf("Observe() = %+v, want exists %t, up to date %t", obs, tc.wantExists, tc.wantUpToDate)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			if !tc.wantExists {
				if len(cr.Status.AtProvider.RuleIDs) != 0 {
					t.Errorf("status.atProvider.ruleIds = %v without a bucket, want none", cr.Status.AtProvider.RuleIDs)
				}
				return
			}
			if diff := cmp.Diff([]string{"forever", "keep-30d", "until-2030"}, cr.Status.AtProvider.RuleIDs); diff != "" {
				t.Errorf("status.atProvider.ruleIds: -want, +got:\n%s", diff)
			}
			if cr.GetCondition(xpv2.TypeReady).Reason != xpv2.ReasonAvailable {
				t.Errorf("Ready condition = %+v, want Available", cr.GetCondition(xpv2.TypeReady))
			}
		})
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	cr := newCR()
	meta.SetExternalName(cr, "other")
	if _, err := NewExternal(c).Observe(context.Background(), cr); err == nil {
		t.Error("Observe() accepted an external name that is not the bucket name")
	}
}

func TestObserveDeleted(t *testing.T) {
	cases := map[string]struct {
		rules string
		want  bool
	}{
		"WithRules":    {rules: liveRules, want: true},
		"WithoutRules": {rules: `[]`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			live(t, srv, srv.AddBucket(bucketName, "default"), tc.rules)
			cr := newCR(age)
			cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil || obs.ResourceExists != tc.want {
				t.Errorf("Observe() of a deleting R2BucketLock = %+v, %v; want exists %t", obs, err, tc.want)
			}
		})
	}
}

func TestCreateAndUpdatePutTheRules(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	cr := newCR(age, until, ever)
	e := NewExternal(c)
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if meta.GetExternalName(cr) != bucketName {
		t.Errorf("Create() set external name %q", meta.GetExternalName(cr))
	}
	cr.Spec.ForProvider.Rules = []v1alpha1.R2BucketLockRule{ever}
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	puts := srv.RequestsTo(http.MethodPut, lockPath)
	want := []string{
		`{"rules":[{"id":"keep-30d","enabled":true,"prefix":"db/","condition":{"type":"Age","maxAgeSeconds":2592000}},{"id":"until-2030","enabled":true,"condition":{"type":"Date","date":"2030-01-01T00:00:00Z"}},{"id":"forever","enabled":false,"condition":{"type":"Indefinite"}}]}` + "\n",
		`{"rules":[{"id":"forever","enabled":false,"condition":{"type":"Indefinite"}}]}` + "\n",
	}
	if len(puts) != 2 || puts[0].Body != want[0] || puts[1].Body != want[1] {
		t.Fatalf("Create() and Update() sent %+v, want %v", puts, want)
	}
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe() after Update() = %+v, %v; want up to date", obs, err)
	}
}

func TestCreateWithoutBucket(t *testing.T) {
	_, c := controllertest.Client(t)
	if _, err := NewExternal(c).Create(context.Background(), newCR(age)); err == nil {
		t.Error("Create() without a bucket succeeded")
	}
}

func TestDeleteRemovesEveryRule(t *testing.T) {
	srv, c := controllertest.Client(t)
	b := srv.AddBucket(bucketName, "default")
	live(t, srv, b, liveRules)
	cr := newCR(age)
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	if _, err := NewExternal(c).Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if puts := srv.RequestsTo(http.MethodPut, lockPath); len(puts) != 1 || puts[0].Body != `{"rules":[]}`+"\n" {
		t.Fatalf("Delete() sent %+v, want an empty rule set", puts)
	}
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || obs.ResourceExists {
		t.Errorf("Observe() after Delete() = %+v, %v; want gone", obs, err)
	}
}

// TestIDsNeverLeak proves that the account ID never reaches the
// R2BucketLock or an error, even when Cloudflare repeats it, and that the
// check would see it.
func TestIDsNeverLeak(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	msg := "Could not route to " + lockPath
	srv.Fail(http.MethodPut, lockPath, http.StatusBadRequest, 7003, msg)
	cr := newCR(age)
	_, err := NewExternal(c).Update(context.Background(), cr)
	if err == nil {
		t.Fatal("Update() succeeded, want Cloudflare's 400")
	}
	if leaks := controllertest.Leaks(t, cr, err, cloudflaretest.AccountID); len(leaks) != 0 {
		t.Errorf("Update() leaked %v: %v", leaks, err)
	}
	// Negative control: the check finds the ID where it is.
	if leaks := controllertest.Leaks(t, cr, errors.New(msg), cloudflaretest.AccountID); len(leaks) != 1 {
		t.Errorf("Leaks() found %v in %q, want the account ID", leaks, msg)
	}
}
