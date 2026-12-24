// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package controllertest

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

// ZoneClient starts the fake API with a zone and returns a connected client.
func ZoneClient(t *testing.T, name string) (*cloudflaretest.Server, *cloudflare.Client, *cloudflaretest.Zone) {
	t.Helper()
	srv, c := Client(t)
	return srv, c, srv.AddZone(name)
}

// CheckZoneIDRedaction checks that neither the resource nor the error contains the zone ID.
func CheckZoneIDRedaction(t *testing.T, zone *cloudflaretest.Zone, cr resource.Managed, err error) {
	t.Helper()
	if leaks := Leaks(t, cr, err, zone.ID); len(leaks) != 0 {
		t.Errorf("the managed resource or error holds the zone ID: %v", leaks)
	}
}

// CheckZoneAnnotationMismatch checks rejection without disclosing the supplied annotation.
func CheckZoneAnnotationMismatch[T resource.Managed](t *testing.T, e managed.TypedExternalClient[T], cr T, wantError string) {
	t.Helper()
	const zoneID = "023e105f4ecef8ad9ca31a8372d0c353"
	meta.SetExternalName(cr, zoneID)
	_, err := e.Observe(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), wantError) {
		t.Fatalf("Observe() error = %v, want the external name mismatch", err)
	}
	if strings.Contains(err.Error(), zoneID) {
		t.Errorf("Observe() error = %v, repeats the annotation", err)
	}
}

// CheckMissingZone checks that the operation failed because the zone was missing and made no writes.
func CheckMissingZone(t *testing.T, srv *cloudflaretest.Server, operation string, err error, wantMessage string) {
	t.Helper()
	if !cloudflare.IsZoneNotFound(err) || !strings.Contains(err.Error(), wantMessage) {
		t.Fatalf("%s() error = %v, want the zone not found", operation, err)
	}
	CheckNoWrites(t, srv, operation)
}

// CheckObserveNoOpDelete verifies that a resource that needs no API delete has nothing left to reconcile.
func CheckObserveNoOpDelete[T resource.Managed](t *testing.T, srv *cloudflaretest.Server, e managed.TypedExternalClient[T], cr T) {
	t.Helper()
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || obs.ResourceExists {
		t.Fatalf("Observe() = %+v, %v; want nothing left to delete", obs, err)
	}
	if n := len(srv.RequestsTo(http.MethodGet, "/")); n != 0 {
		t.Errorf("Observe() of a deleting resource sent %d requests", n)
	}
}

// CheckNoOpDelete verifies successful deletion without making API requests.
func CheckNoOpDelete[T resource.Managed](t *testing.T, srv *cloudflaretest.Server, e managed.TypedExternalClient[T], cr T) {
	t.Helper()
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if n := len(srv.RequestsTo(http.MethodGet, "/")) + len(srv.Writes()); n != 0 {
		t.Errorf("Delete() sent %d requests", n)
	}
}

// CheckUnenforced checks which management policies make Observe refuse cr,
// which has no external name: those that allow Update but not Create, because
// the managed reconciler would never call Update.
func CheckUnenforced[T resource.Managed](t *testing.T, e managed.TypedExternalClient[T], cr T, wantName string) {
	t.Helper()
	o, c, u := xpv2.ManagementActionObserve, xpv2.ManagementActionCreate, xpv2.ManagementActionUpdate
	for _, tc := range []struct {
		policies xpv2.ManagementPolicies
		refused  bool
	}{
		{policies: nil},
		{policies: xpv2.ManagementPolicies{xpv2.ManagementActionAll}},
		{policies: xpv2.ManagementPolicies{o}},
		{policies: xpv2.ManagementPolicies{o, c}},
		{policies: xpv2.ManagementPolicies{o, c, u}},
		{policies: xpv2.ManagementPolicies{o, u}, refused: true},
		{policies: xpv2.ManagementPolicies{o, u, xpv2.ManagementActionLateInitialize}, refused: true},
	} {
		cr.SetManagementPolicies(tc.policies)
		obs, err := e.Observe(context.Background(), cr)
		if obs.ResourceExists || (err != nil) != tc.refused {
			t.Errorf("policies %v: Observe() = %+v, %v; want an error: %t", tc.policies, obs, err, tc.refused)
		}
		if tc.refused && err != nil && !strings.Contains(err.Error(), wantName) {
			t.Errorf("policies %v: error %q does not name the annotation value %q", tc.policies, err, wantName)
		}
	}
}
