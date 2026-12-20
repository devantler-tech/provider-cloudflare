// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package controllertest

import (
	"context"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

// Observe requires a successful observation and returns it for assertions.
func Observe[T resource.Managed](t *testing.T, e managed.TypedExternalClient[T], cr T) managed.ExternalObservation {
	t.Helper()
	obs, err := e.Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	return obs
}

// ObserveThenCreate exercises creation after a successful observation.
func ObserveThenCreate[T resource.Managed](t *testing.T, e managed.TypedExternalClient[T], cr T) {
	t.Helper()
	Observe(t, e, cr)
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
}

// ObserveThenUpdate exercises the update using the resource state from observation.
func ObserveThenUpdate[T resource.Managed](t *testing.T, e managed.TypedExternalClient[T], cr T) {
	t.Helper()
	Observe(t, e, cr)
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
}

// CheckCreatedUpToDate requires that observation finds the created resource up to date.
func CheckCreatedUpToDate[T resource.Managed](t *testing.T, e managed.TypedExternalClient[T], cr T) {
	t.Helper()
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
		t.Fatalf("Observe() after Create = %+v, %v; want up to date", obs, err)
	}
}

// CheckObservation checks the managed resource's observed state and drift.
func CheckObservation(t *testing.T, obs managed.ExternalObservation, exists, upToDate bool, diff string) {
	t.Helper()
	if obs.ResourceExists != exists || obs.ResourceUpToDate != upToDate || obs.Diff != diff {
		t.Fatalf("Observe() = %+v, want exists %t, up to date %t, diff %q", obs, exists, upToDate, diff)
	}
}

// CheckNoWrites checks that an operation made no API writes.
func CheckNoWrites(t *testing.T, srv *cloudflaretest.Server, operation string) {
	t.Helper()
	if writes := srv.Writes(); len(writes) != 0 {
		t.Errorf("%s() sent %+v", operation, writes)
	}
}

// CheckReady verifies the resource reports Available.
func CheckReady(t *testing.T, cr resource.Managed) {
	t.Helper()
	if ready := cr.GetCondition(xpv2.TypeReady); ready.Reason != xpv2.ReasonAvailable {
		t.Errorf("Ready condition = %+v, want Available", ready)
	}
}
