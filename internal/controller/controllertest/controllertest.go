// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package controllertest connects the controllers' tests to a fake
// Cloudflare API.
package controllertest

import (
	"encoding/json"
	"strings"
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

// Leaks returns the secrets, such as IDs, that obj, as JSON, or err holds.
// Empty secrets are skipped.
func Leaks(t *testing.T, obj any, err error, secrets ...string) []string {
	t.Helper()
	b, mErr := json.Marshal(obj)
	if mErr != nil {
		t.Fatal(mErr)
	}
	var found []string
	for _, s := range secrets {
		if s != "" && (strings.Contains(string(b), s) || (err != nil && strings.Contains(err.Error(), s))) {
			found = append(found, s)
		}
	}
	return found
}

// Only gives mg the management policies.
func Only(mg resource.Managed, policies ...xpv2.ManagementAction) {
	mg.SetManagementPolicies(policies)
}
