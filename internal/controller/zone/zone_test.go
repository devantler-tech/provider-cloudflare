// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package zone

import (
	"context"
	"errors"
	"net/http"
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

const zoneName = "example.com"

func newCR(typ *string) *v1alpha1.Zone {
	return &v1alpha1.Zone{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "example"},
		Spec:       v1alpha1.ZoneSpec{ForProvider: v1alpha1.ZoneParameters{Name: zoneName, Type: typ}},
	}
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		exists       bool
		typ          *string
		wantUpToDate bool
		wantDiff     string
	}{
		"Missing":     {},
		"Adopted":     {exists: true, wantUpToDate: true},
		"TypeMatches": {exists: true, typ: ptr.To("full"), wantUpToDate: true},
		"TypeDrifted": {exists: true, typ: ptr.To("partial"), wantDiff: "type"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			var id string
			if tc.exists {
				id = srv.AddZone(zoneName).ID
			}
			cr := newCR(tc.typ)
			controllertest.WithoutLateInitialize(cr)
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			if obs.ResourceExists != tc.exists || obs.ResourceUpToDate != tc.wantUpToDate || obs.Diff != tc.wantDiff || obs.ResourceLateInitialized {
				t.Fatalf("Observe() = %+v, want exists %t, up to date %t, diff %q", obs, tc.exists, tc.wantUpToDate, tc.wantDiff)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			if !tc.exists {
				return
			}
			want := v1alpha1.ZoneObservation{Status: "active", Type: "full", NameServers: []string{"ada.ns.cloudflare.com", "bob.ns.cloudflare.com"}}
			if diff := cmp.Diff(want, cr.Status.AtProvider); diff != "" {
				t.Errorf("status.atProvider: -want, +got:\n%s", diff)
			}
			if cr.GetCondition(xpv2.TypeReady).Reason != xpv2.ReasonAvailable {
				t.Errorf("Ready condition = %+v, want Available", cr.GetCondition(xpv2.TypeReady))
			}
			if cr.Spec.ForProvider.Type != tc.typ || meta.GetExternalName(cr) != "" {
				t.Errorf("Observe() without LateInitialize changed the spec or the external name")
			}
			if leaks := controllertest.Leaks(t, cr, nil, id, cloudflaretest.AccountID); len(leaks) != 0 {
				t.Errorf("the Zone holds %v", leaks)
			}
		})
	}
}

func TestObserveLateInitializes(t *testing.T) {
	cases := map[string]struct {
		liveType string
		policies []xpv2.ManagementAction
		want     *string
	}{
		"AllPolicies":          {liveType: "partial", want: ptr.To("partial")},
		"ObserveOnly":          {liveType: "partial", policies: []xpv2.ManagementAction{xpv2.ManagementActionObserve}},
		"TypeTheCRDRefuses":    {liveType: "internal"},
		"ObserveUpdateAndLate": {liveType: "secondary", policies: []xpv2.ManagementAction{xpv2.ManagementActionObserve, xpv2.ManagementActionUpdate, xpv2.ManagementActionLateInitialize}, want: ptr.To("secondary")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			z := srv.AddZone(zoneName)
			srv.Lock()
			z.Type = tc.liveType
			srv.Unlock()
			cr := newCR(nil)
			if tc.policies != nil {
				controllertest.Only(cr, tc.policies...)
			}
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			if obs.ResourceLateInitialized != (tc.want != nil) || !obs.ResourceUpToDate {
				t.Errorf("Observe() = %+v, want late-initialized %t and up to date", obs, tc.want != nil)
			}
			if diff := cmp.Diff(tc.want, cr.Spec.ForProvider.Type); diff != "" {
				t.Errorf("spec.forProvider.type: -want, +got:\n%s", diff)
			}
		})
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := newCR(nil)
	meta.SetExternalName(cr, z.ID)
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil {
		t.Fatal("Observe() accepted an external name that is not the zone name")
	}
	if leaks := controllertest.Leaks(t, cr.Status, err, z.ID); len(leaks) != 0 {
		t.Errorf("Observe() repeated the annotation: %v", err)
	}
}

func TestObserveDeleted(t *testing.T) {
	for _, exists := range []bool{true, false} {
		srv, c := controllertest.Client(t)
		if exists {
			srv.AddZone(zoneName)
		}
		cr := newCR(ptr.To("partial"))
		cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
		obs, err := NewExternal(c).Observe(context.Background(), cr)
		if err != nil || obs.ResourceExists != exists {
			t.Errorf("Observe() of a deleting Zone with a zone %t = %+v, %v; want exists %t", exists, obs, err, exists)
		}
	}
}

func TestCreate(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := newCR(ptr.To("partial"))
	e := NewExternal(c)
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if len(srv.Zones) != 1 || meta.GetExternalName(cr) != zoneName {
		t.Fatalf("Create() made %d zones and external name %q", len(srv.Zones), meta.GetExternalName(cr))
	}
	var id string
	for zid, z := range srv.Zones {
		id = zid
		if z.Type != "partial" {
			t.Errorf("Create() made a %s zone, want partial", z.Type)
		}
	}
	if cr.Status.AtProvider.Status != "pending" || len(cr.Status.AtProvider.NameServers) == 0 {
		t.Errorf("status.atProvider = %+v, want the new zone's status and name servers", cr.Status.AtProvider)
	}
	if leaks := controllertest.Leaks(t, cr, nil, id, cloudflaretest.AccountID); len(leaks) != 0 {
		t.Errorf("the Zone holds %v", leaks)
	}
	// A second reconcile adopts the zone instead of creating another.
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists {
		t.Errorf("Observe() after Create() = %+v, %v; want the zone", obs, err)
	}
}

func TestUpdate(t *testing.T) {
	cases := map[string]struct {
		typ       *string
		wantPatch string
	}{
		"ChangesTheType":         {typ: ptr.To("partial"), wantPatch: `{"type":"partial"}`},
		"LateInitializedNothing": {},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			srv.AddZone(zoneName)
			cr := newCR(tc.typ)
			e := NewExternal(c)
			if _, err := e.Observe(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Update(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			patches := srv.RequestsTo(http.MethodPatch, cloudflaretest.Prefix+"/zones/")
			if tc.wantPatch == "" {
				if len(patches) != 0 {
					t.Errorf("Update() sent %+v, want nothing", patches)
				}
				return
			}
			if len(patches) != 1 || patches[0].Body != tc.wantPatch {
				t.Fatalf("Update() sent %+v, want one PATCH %s", patches, tc.wantPatch)
			}
			if cr.Status.AtProvider.Type != *tc.typ {
				t.Errorf("status.atProvider.type = %q", cr.Status.AtProvider.Type)
			}
		})
	}
}

func TestUpdateWithoutZone(t *testing.T) {
	_, c := controllertest.Client(t)
	if _, err := NewExternal(c).Update(context.Background(), newCR(ptr.To("full"))); err == nil {
		t.Error("Update() without a zone succeeded")
	}
}

func TestDelete(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddZone(zoneName)
	cr := newCR(nil)
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	e := NewExternal(c)
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if len(srv.Zones) != 0 {
		t.Errorf("Delete() left %d zones", len(srv.Zones))
	}
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil || obs.ResourceExists {
		t.Errorf("Observe() after Delete() = %+v, %v; want the zone gone", obs, err)
	}
	if _, err := NewExternal(c).Delete(context.Background(), cr); err != nil {
		t.Errorf("Delete() without a zone: %v", err)
	}
}

// TestIDsNeverLeak proves that neither the zone ID nor the account ID
// reaches the Zone or an error, even when Cloudflare repeats them, and that
// the check would see them.
func TestIDsNeverLeak(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	msg := "zone " + z.ID + " of account " + cloudflaretest.AccountID
	cr := newCR(ptr.To("partial"))
	e := NewExternal(c)
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	srv.Fail(http.MethodPatch, cloudflaretest.Prefix+"/zones/"+z.ID, http.StatusForbidden, 1068, msg)
	_, err := e.Update(context.Background(), cr)
	if err == nil {
		t.Fatal("Update() succeeded, want Cloudflare's 403")
	}
	if leaks := controllertest.Leaks(t, cr, err, z.ID, cloudflaretest.AccountID); len(leaks) != 0 {
		t.Errorf("Update() leaked %v: %v", leaks, err)
	}
	srv.Fail(http.MethodGet, cloudflaretest.Prefix+"/zones", http.StatusForbidden, 1068, msg)
	_, err = NewExternal(c).Observe(context.Background(), cr)
	if leaks := controllertest.Leaks(t, cr, err, z.ID, cloudflaretest.AccountID); err == nil || len(leaks) != 0 {
		t.Errorf("Observe() = %v, leaked %v", err, leaks)
	}
	// Negative control: the check finds the IDs where they are.
	if leaks := controllertest.Leaks(t, cr, errors.New(msg), z.ID, cloudflaretest.AccountID); len(leaks) != 2 {
		t.Errorf("Leaks() found %v in %q, want both IDs", leaks, msg)
	}
}
