// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package controllertest connects the controllers' tests to a fake
// Cloudflare API.
package controllertest

import (
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

// Client starts a fake Cloudflare API and returns it with a client that
// uses its API token.
func Client(t *testing.T) (*cloudflaretest.Server, *cloudflare.Client) {
	t.Helper()
	srv := cloudflaretest.New(t)
	c, err := cloudflare.New(cloudflare.Settings{BaseURL: srv.BaseURL()}, cloudflaretest.Token)
	if err != nil {
		t.Fatal(err)
	}
	return srv, c
}

// WithoutLateInitialize gives mg every management policy but LateInitialize.
func WithoutLateInitialize(mg resource.Managed) {
	mg.SetManagementPolicies(xpv2.ManagementPolicies{
		xpv2.ManagementActionObserve, xpv2.ManagementActionCreate,
		xpv2.ManagementActionUpdate, xpv2.ManagementActionDelete,
	})
}
