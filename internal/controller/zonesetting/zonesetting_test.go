// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package zonesetting

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
)

const (
	zoneName         = "example.com"
	nel              = "nel"
	emailObfuscation = "email_obfuscation"
	on               = `"on"`
	off              = `"off"`
)

func newCR(setting, value string) *v1alpha1.ZoneSetting {
	return &v1alpha1.ZoneSetting{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "example"},
		Spec: v1alpha1.ZoneSettingSpec{ForProvider: v1alpha1.ZoneSettingParameters{
			ZoneName: zoneName, SettingID: setting, Value: apiextensionsv1.JSON{Raw: []byte(value)},
		}},
	}
}

// created returns a ZoneSetting whose Create already recorded the setting.
func created(setting, value string) *v1alpha1.ZoneSetting {
	cr := newCR(setting, value)
	meta.SetExternalName(cr, setting)
	return cr
}

func settingPath(z *cloudflaretest.Zone, setting string) string {
	return cloudflaretest.Prefix + "/zones/" + z.ID + "/settings/" + setting
}

// patches returns the bodies of the PATCHes of the setting.
func patches(srv *cloudflaretest.Server, z *cloudflaretest.Zone, setting string) []string {
	reqs := srv.RequestsTo(http.MethodPatch, settingPath(z, setting))
	out := make([]string, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, r.Body)
	}
	return out
}

// noZoneID fails the test if the managed resource or err mentions the zone ID.
func noZoneID(t *testing.T, z *cloudflaretest.Zone, cr *v1alpha1.ZoneSetting, err error) {
	t.Helper()
	b, err2 := json.Marshal(cr)
	if err2 != nil {
		t.Fatal(err2)
	}
	if strings.Contains(string(b), z.ID) {
		t.Errorf("the managed resource holds the zone ID: %s", b)
	}
	if err != nil && strings.Contains(err.Error(), z.ID) {
		t.Errorf("error %q holds the zone ID", err)
	}
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		setting, value string
		wantUpToDate   bool
	}{
		"StringUpToDate":    {setting: emailObfuscation, value: on, wantUpToDate: true},
		"StringDrifted":     {setting: emailObfuscation, value: off},
		"ObjectUpToDate":    {setting: nel, value: `{"enabled":true}`, wantUpToDate: true},
		"ObjectDrifted":     {setting: nel, value: `{"enabled":false}`},
		"ObjectSubsetMatch": {setting: "security_header", value: `{"strict_transport_security":{"enabled":false,"max_age":0}}`, wantUpToDate: true},
		"ObjectSubsetDrift": {setting: "security_header", value: `{"strict_transport_security":{"max_age":31536000}}`},
		"ObjectVsString":    {setting: nel, value: on},
		"StringVsObject":    {setting: emailObfuscation, value: `{"enabled":true}`},
		"TypeMatters":       {setting: emailObfuscation, value: `true`},
		"WhitespaceIgnored": {setting: nel, value: "{ \"enabled\" : true }", wantUpToDate: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			z := srv.AddZone(zoneName)
			cr := created(tc.setting, tc.value)
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			if !obs.ResourceExists || obs.ResourceUpToDate != tc.wantUpToDate {
				t.Fatalf("Observe() = %+v, want existing, up to date %t", obs, tc.wantUpToDate)
			}
			if !tc.wantUpToDate && obs.Diff != "value" {
				t.Errorf("Observe().Diff = %q, want value", obs.Diff)
			}
			if cr.GetCondition(xpv2.TypeReady).Reason != xpv2.ReasonAvailable {
				t.Errorf("Ready condition = %+v, want Available", cr.GetCondition(xpv2.TypeReady))
			}
			at := cr.Status.AtProvider
			if at.ID != tc.setting || at.Value == nil || at.Editable == nil || !*at.Editable {
				t.Errorf("status.atProvider = %+v", at)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			noZoneID(t, z, cr, nil)
		})
	}
}

func TestObserveStatus(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := created(emailObfuscation, off)
	if _, err := NewExternal(c).Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	at := cr.Status.AtProvider
	if string(at.Value.Raw) != on || at.ModifiedOn == nil || !at.ModifiedOn.Equal(&metav1.Time{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}) {
		t.Errorf("status.atProvider = %+v, value %s", at, at.Value.Raw)
	}
}

func TestObserveBeforeCreate(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := newCR(emailObfuscation, on)
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if obs.ResourceExists {
		t.Fatalf("Observe() = %+v, want Create to run first", obs)
	}
	if cr.Status.AtProvider.ID != emailObfuscation {
		t.Errorf("status.atProvider = %+v, want the live setting", cr.Status.AtProvider)
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := newCR(emailObfuscation, on)
	// An import that sets the annotation to a zone ID must not repeat the ID
	// in the error, which ends up in an event and a condition.
	const zoneID = "023e105f4ecef8ad9ca31a8372d0c353"
	meta.SetExternalName(cr, zoneID)
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "is not this ZoneSetting's spec.forProvider.settingId") {
		t.Fatalf("Observe() error = %v, want the external name mismatch", err)
	}
	if strings.Contains(err.Error(), zoneID) {
		t.Errorf("Observe() error = %v, repeats the annotation", err)
	}
	if n := len(srv.RequestsTo(http.MethodGet, "/")); n != 0 {
		t.Errorf("Observe() sent %d requests", n)
	}
}

func TestObserveZoneNotFound(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone("example.org")
	cr := created(emailObfuscation, off)
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if !cloudflare.IsZoneNotFound(err) || !strings.Contains(err.Error(), `no zone named "example.com"`) {
		t.Fatalf("Observe() error = %v, want the zone not found", err)
	}
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("Observe() sent %+v", w)
	}
}

func TestObserveAmbiguousZone(t *testing.T) {
	srv, c := controllertest.Client(t)
	a, b := srv.AddZone(zoneName), srv.AddZone(zoneName)
	cr := created(emailObfuscation, off)
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), `2 zones named "example.com"`) {
		t.Fatalf("Observe() error = %v, want the ambiguity", err)
	}
	noZoneID(t, a, cr, err)
	noZoneID(t, b, cr, err)
}

func TestObserveGetFails(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	srv.Fail(http.MethodGet, settingPath(z, nel), http.StatusForbidden, 9109, "Unauthorized to access requested resource "+z.ID)
	cr := created(nel, `{"enabled":false}`)
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "cannot get zone setting nel") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("Observe() error = %v, want the 403", err)
	}
	noZoneID(t, z, cr, err)
}

func TestObserveDeleted(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := created(emailObfuscation, off)
	cr.SetDeletionTimestamp(&metav1.Time{Time: time.Now()})
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil || obs.ResourceExists {
		t.Fatalf("Observe() = %+v, %v; want nothing left to delete", obs, err)
	}
	if n := len(srv.RequestsTo(http.MethodGet, "/")); n != 0 {
		t.Errorf("Observe() of a deleted ZoneSetting sent %d requests", n)
	}
}

func TestCreate(t *testing.T) {
	cases := map[string]struct {
		setting, value string
		wantPatch      []string
		wantValue      string
	}{
		"String": {
			setting: emailObfuscation, value: off,
			wantPatch: []string{`{"value":"off"}`}, wantValue: off,
		},
		"Object": {
			setting: nel, value: `{"enabled":false}`,
			wantPatch: []string{`{"value":{"enabled":false}}`}, wantValue: `{"enabled":false}`,
		},
		"ObjectKeepsKeysItLeavesOut": {
			setting: "security_header", value: `{"strict_transport_security":{"enabled":true,"max_age":31536000}}`,
			wantPatch: []string{`{"value":{"strict_transport_security":{"enabled":true,"include_subdomains":false,"max_age":31536000,"nosniff":false,"preload":false}}}`},
			wantValue: `{"strict_transport_security":{"enabled":true,"include_subdomains":false,"max_age":31536000,"nosniff":false,"preload":false}}`,
		},
		"AlreadySet": {
			setting: emailObfuscation, value: on, wantValue: on,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			z := srv.AddZone(zoneName)
			cr := newCR(tc.setting, tc.value)
			e := NewExternal(c)
			if obs, err := e.Observe(context.Background(), cr); err != nil || obs.ResourceExists {
				t.Fatalf("Observe() = %+v, %v; want Create next", obs, err)
			}
			if _, err := e.Create(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			if got := meta.GetExternalName(cr); got != tc.setting {
				t.Errorf("external name = %q, want %q", got, tc.setting)
			}
			if got := patches(srv, z, tc.setting); strings.Join(got, "\n") != strings.Join(tc.wantPatch, "\n") {
				t.Errorf("Create() sent %v, want %v", got, tc.wantPatch)
			}
			srv.Lock()
			live := string(z.Settings[tc.setting].Value)
			srv.Unlock()
			if live != tc.wantValue {
				t.Errorf("setting = %s, want %s", live, tc.wantValue)
			}
			// The next reconcile finds the setting up to date.
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
				t.Fatalf("Observe() after Create = %+v, %v; want up to date", obs, err)
			}
			noZoneID(t, z, cr, nil)
		})
	}
}

func TestCreateFails(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := newCR("http2", off)
	e := NewExternal(c)
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	_, err := e.Create(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "cannot set zone setting http2") || !strings.Contains(err.Error(), "not editable") {
		t.Fatalf("Create() error = %v, want the refusal", err)
	}
	if meta.GetExternalName(cr) != "" {
		t.Error("a failed Create() set the external name")
	}
	noZoneID(t, z, cr, err)
}

func TestUpdate(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := created(nel, `{"enabled":false}`)
	e := NewExternal(c)
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || obs.ResourceUpToDate {
		t.Fatalf("Observe() = %+v, %v; want drift", obs, err)
	}
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if got := patches(srv, z, nel); len(got) != 1 || got[0] != `{"value":{"enabled":false}}` {
		t.Errorf("Update() sent %v", got)
	}
	if string(cr.Status.AtProvider.Value.Raw) != `{"enabled":false}` {
		t.Errorf("status.atProvider.value = %s, want the new value", cr.Status.AtProvider.Value.Raw)
	}
	noZoneID(t, z, cr, nil)
}

func TestUpdateWithoutObserve(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := created(emailObfuscation, off)
	if _, err := NewExternal(c).Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if got := patches(srv, z, emailObfuscation); len(got) != 1 || got[0] != `{"value":"off"}` {
		t.Errorf("Update() sent %v", got)
	}
}

func TestUpdateZoneNotFound(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := created(emailObfuscation, off)
	_, err := NewExternal(c).Update(context.Background(), cr)
	if !cloudflare.IsZoneNotFound(err) {
		t.Fatalf("Update() error = %v, want the zone not found", err)
	}
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("Update() sent %+v", w)
	}
}

func TestDeleteIsANoOp(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := created(emailObfuscation, off)
	if _, err := NewExternal(c).Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if n := len(srv.RequestsTo(http.MethodGet, "/")) + len(srv.Writes()); n != 0 {
		t.Errorf("Delete() sent %d requests", n)
	}
	srv.Lock()
	defer srv.Unlock()
	if v := string(z.Settings[emailObfuscation].Value); v != on {
		t.Errorf("Delete() changed the setting to %s", v)
	}
}

func TestMatchesAndMerged(t *testing.T) {
	cases := map[string]struct {
		want, live string
		matches    bool
		merged     string
	}{
		"EqualStrings":    {want: off, live: off, matches: true, merged: off},
		"Numbers":         {want: `300`, live: `300.0`, matches: true, merged: `300`},
		"Arrays":          {want: `[1,2]`, live: `[2,1]`, merged: `[1,2]`},
		"NestedSubset":    {want: `{"a":{"b":1}}`, live: `{"a":{"b":1,"c":2},"d":3}`, matches: true, merged: `{"a":{"b":1,"c":2},"d":3}`},
		"NestedDrift":     {want: `{"a":{"b":2}}`, live: `{"a":{"b":1,"c":2},"d":3}`, merged: `{"a":{"b":2,"c":2},"d":3}`},
		"MissingKey":      {want: `{"x":true}`, live: `{"a":1}`, merged: `{"a":1,"x":true}`},
		"ObjectOverValue": {want: `{"a":1}`, live: on, merged: `{"a":1}`},
		"NullValue":       {want: `null`, live: `null`, matches: true, merged: `null`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			want := apiextensionsv1.JSON{Raw: []byte(tc.want)}
			got, err := matches(want, json.RawMessage(tc.live))
			if err != nil || got != tc.matches {
				t.Errorf("matches() = %t, %v; want %t", got, err, tc.matches)
			}
			m, err := merged(want, json.RawMessage(tc.live))
			if err != nil || string(m) != tc.merged {
				t.Errorf("merged() = %s, %v; want %s", m, err, tc.merged)
			}
		})
	}
	if _, err := matches(apiextensionsv1.JSON{}, json.RawMessage(on)); err == nil {
		t.Error("matches() of an empty value: want an error")
	}
}
