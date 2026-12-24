// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package botmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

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
	zoneName = "example.com"
	disabled = "disabled"
)

func newCR(p v1alpha1.BotManagementParameters) *v1alpha1.BotManagement {
	p.ZoneName = zoneName
	return &v1alpha1.BotManagement{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "example"},
		Spec:       v1alpha1.BotManagementSpec{ForProvider: p},
	}
}

// created returns a BotManagement whose Create already recorded the zone.
func created(p v1alpha1.BotManagementParameters) *v1alpha1.BotManagement {
	cr := newCR(p)
	meta.SetExternalName(cr, zoneName)
	return cr
}

// devantlerTech is the configuration the provider replaces OpenTofu with.
func devantlerTech() v1alpha1.BotManagementParameters {
	return v1alpha1.BotManagementParameters{
		FightMode: ptr.To(false), EnableJS: ptr.To(false), CrawlerProtection: ptr.To(disabled),
		AIBotsProtection: ptr.To(disabled), AITraining: ptr.To(disabled),
	}
}

func botPath(z *cloudflaretest.Zone) string {
	return cloudflaretest.Prefix + "/zones/" + z.ID + "/bot_management"
}

// puts returns the decoded bodies of the PUTs of the zone's configuration.
func puts(t *testing.T, srv *cloudflaretest.Server, z *cloudflaretest.Zone) []map[string]any {
	t.Helper()
	reqs := srv.RequestsTo(http.MethodPut, botPath(z))
	out := make([]map[string]any, 0, len(reqs))
	for _, r := range reqs {
		var body map[string]any
		if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
			t.Fatal(err)
		}
		out = append(out, body)
	}
	return out
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		p            v1alpha1.BotManagementParameters
		wantUpToDate bool
		wantDiff     string
	}{
		"NothingSet":      {wantUpToDate: true},
		"SetFieldsMatch":  {p: v1alpha1.BotManagementParameters{FightMode: ptr.To(true), AITraining: ptr.To("block")}, wantUpToDate: true},
		"OneFieldDrifted": {p: v1alpha1.BotManagementParameters{FightMode: ptr.To(false), EnableJS: ptr.To(true)}, wantDiff: "fightMode"},
		"AllDrifted":      {p: devantlerTech(), wantDiff: "aiBotsProtection, aiTraining, crawlerProtection, enableJs, fightMode"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c, z := controllertest.ZoneClient(t, zoneName)
			cr := created(tc.p)
			controllertest.WithoutLateInitialize(cr)
			obs := controllertest.Observe(t, NewExternal(c), cr)
			if !obs.ResourceExists || obs.ResourceUpToDate != tc.wantUpToDate || obs.Diff != tc.wantDiff || obs.ResourceLateInitialized {
				t.Fatalf("Observe() = %+v, want existing, up to date %t, diff %q, not late-initialized", obs, tc.wantUpToDate, tc.wantDiff)
			}
			if cr.GetCondition(xpv2.TypeReady).Reason != xpv2.ReasonAvailable {
				t.Errorf("Ready condition = %+v, want Available", cr.GetCondition(xpv2.TypeReady))
			}
			want := v1alpha1.BotManagementObservation{
				FightMode: ptr.To(true), EnableJS: ptr.To(true), CrawlerProtection: ptr.To("enabled"),
				AIBotsProtection: ptr.To("block"), AITraining: ptr.To("block"),
			}
			if diff := cmp.Diff(want, cr.Status.AtProvider); diff != "" {
				t.Errorf("status.atProvider: -want, +got:\n%s", diff)
			}
			if diff := cmp.Diff(tc.p.FightMode, cr.Spec.ForProvider.FightMode); diff != "" {
				t.Errorf("Observe() without LateInitialize changed the spec: %s", diff)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			controllertest.CheckZoneIDRedaction(t, z, cr, nil)
		})
	}
}

func TestObserveLateInitializes(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	srv.Lock()
	z.BotManagement["ai_training"] = "something_new"
	srv.Unlock()
	cr := created(v1alpha1.BotManagementParameters{FightMode: ptr.To(false)})
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if !obs.ResourceLateInitialized || obs.ResourceUpToDate || obs.Diff != "fightMode" {
		t.Fatalf("Observe() = %+v, want late-initialized, drifted on fightMode", obs)
	}
	want := v1alpha1.BotManagementParameters{
		ZoneName: zoneName, FightMode: ptr.To(false), EnableJS: ptr.To(true),
		CrawlerProtection: ptr.To("enabled"), AIBotsProtection: ptr.To("block"),
		// A value the CRD does not accept stays out of the spec.
		AITraining: nil,
	}
	if diff := cmp.Diff(want, cr.Spec.ForProvider); diff != "" {
		t.Errorf("late-initialized spec: -want, +got:\n%s", diff)
	}
}

func TestObserveBeforeCreate(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := newCR(devantlerTech())
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil || obs.ResourceExists {
		t.Fatalf("Observe() = %+v, %v; want Create to run first", obs, err)
	}
}

func TestObserveUnenforced(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	controllertest.CheckUnenforced(t, NewExternal(c), newCR(devantlerTech()), zoneName)
}

func TestObserveWrongExternalName(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := newCR(devantlerTech())
	// An import that sets the annotation to a zone ID must not repeat the ID
	// in the error, which ends up in an event and a condition.
	controllertest.CheckZoneAnnotationMismatch(t, NewExternal(c), cr, "is not this BotManagement's spec.forProvider.zoneName")
}

func TestObserveZoneNotFound(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone("example.org")
	cr := created(devantlerTech())
	_, err := NewExternal(c).Observe(context.Background(), cr)
	controllertest.CheckMissingZone(t, srv, "Observe", err, `no zone named "example.com"`)
}

func TestObserveGetFails(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	srv.Fail(http.MethodGet, botPath(z), http.StatusForbidden, 9109, "Unauthorized for zone "+z.ID)
	cr := created(devantlerTech())
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "cannot get the bot management configuration") {
		t.Fatalf("Observe() error = %v", err)
	}
	controllertest.CheckZoneIDRedaction(t, z, cr, err)
}

func TestObserveDeleted(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := created(devantlerTech())
	controllertest.CheckObserveNoOpDelete(t, srv, NewExternal(c), cr)
}

func TestCreate(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := newCR(devantlerTech())
	controllertest.ObserveThenCreate(t, NewExternal(c), cr)
	if got := meta.GetExternalName(cr); got != zoneName {
		t.Errorf("external name = %q, want %q", got, zoneName)
	}
	got := puts(t, srv, z)
	// The set fields on top of the live configuration, whose other fields
	// (such as the two the OpenTofu ignored) keep their values; the
	// read-only field is left out.
	want := []map[string]any{{
		"fight_mode": false, "enable_js": false, "crawler_protection": disabled,
		"ai_bots_protection": disabled, "ai_training": disabled, "is_robots_txt_managed": true,
		"ai_bots_migration_opt_out": false, "bot_preference_sync_enabled": true,
	}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Create() PUT: -want, +got:\n%s", diff)
	}
	controllertest.CheckCreatedUpToDate(t, NewExternal(c), cr)
	controllertest.CheckZoneIDRedaction(t, z, cr, nil)
}

func TestCreateAlreadySet(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := newCR(v1alpha1.BotManagementParameters{FightMode: ptr.To(true)})
	controllertest.ObserveThenCreate(t, NewExternal(c), cr)
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("Create() of a configuration that has its values sent %+v", w)
	}
	if meta.GetExternalName(cr) != zoneName {
		t.Error("Create() did not set the external name")
	}
}

// TestUpdateSendsOnlyUserSetFields checks that a field Observe
// late-initialized in the same reconcile is not sent as the user's, and that
// unset fields keep their live values.
func TestUpdateSendsOnlyUserSetFields(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := created(v1alpha1.BotManagementParameters{AITraining: ptr.To(disabled)})
	e := NewExternal(c)
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || obs.ResourceUpToDate || !obs.ResourceLateInitialized {
		t.Fatalf("Observe() = %+v, %v; want drift and late initialization", obs, err)
	}
	// Cloudflare changes enable_js between Observe and Update; the provider
	// must not send the stale late-initialized value back as a set field.
	srv.Lock()
	z.BotManagement["enable_js"] = false
	srv.Unlock()
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	got := puts(t, srv, z)
	if len(got) != 1 || got[0]["ai_training"] != disabled || got[0]["fight_mode"] != true || got[0]["enable_js"] != false {
		t.Fatalf("Update() sent %v", got)
	}
	if _, ok := got[0]["using_latest_model"]; ok {
		t.Errorf("Update() sent the read-only field: %v", got[0])
	}
	if cr.Status.AtProvider.AITraining == nil || *cr.Status.AtProvider.AITraining != disabled {
		t.Errorf("status.atProvider = %+v, want the new value", cr.Status.AtProvider)
	}
	controllertest.CheckZoneIDRedaction(t, z, cr, nil)
}

func TestUpdateFails(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := created(devantlerTech())
	e := NewExternal(c)
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	srv.Fail(http.MethodPut, botPath(z), http.StatusBadRequest, 1001, "invalid "+z.ID)
	_, err := e.Update(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "cannot update the bot management configuration") || !strings.Contains(err.Error(), "1001") {
		t.Fatalf("Update() error = %v", err)
	}
	controllertest.CheckZoneIDRedaction(t, z, cr, err)
}

func TestUpdateZoneNotFound(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := created(devantlerTech())
	_, err := NewExternal(c).Update(context.Background(), cr)
	controllertest.CheckMissingZone(t, srv, "Update", err, "")
}

func TestDeleteIsANoOp(t *testing.T) {
	srv, c, z := controllertest.ZoneClient(t, zoneName)
	cr := created(devantlerTech())
	controllertest.CheckNoOpDelete(t, srv, NewExternal(c), cr)
	srv.Lock()
	defer srv.Unlock()
	if z.BotManagement["fight_mode"] != true {
		t.Errorf("Delete() changed the configuration: %v", z.BotManagement)
	}
}
