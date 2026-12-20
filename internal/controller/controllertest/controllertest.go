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
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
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

// Scheme registers the Kubernetes and provider APIs used by the fake reconciler clients.
func Scheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}
