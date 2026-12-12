// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"slices"

	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

// Same reports whether an optional spec field matches the observed value. An
// unset field is not managed, so it always matches; a set field never
// matches a value Cloudflare does not report.
func Same[T comparable](want, got *T) bool {
	return want == nil || (got != nil && *want == *got)
}

// Fill sets an unset spec field to the observed value and reports whether it
// did. It does nothing when Cloudflare does not report the value.
func Fill[T any](dst **T, v *T) bool {
	if *dst != nil || v == nil {
		return false
	}
	c := *v
	*dst = &c
	return true
}

// Drift returns the names of the fields whose comparison failed.
func Drift(fields map[string]bool) []string {
	var out []string
	for name, same := range fields {
		if !same {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// LateInitializes reports whether mg's management policies let the provider
// fill unset spec fields from Cloudflare. Without policies every action is
// taken. The reconciler saves the whole object after the first Observe to
// add its finalizer, so the provider must check this itself: it cannot rely
// on the reconciler skipping the late-initialization update.
func LateInitializes(mg resource.Managed) bool {
	p := mg.GetManagementPolicies()
	return len(p) == 0 || slices.Contains(p, xpv2.ManagementActionAll) || slices.Contains(p, xpv2.ManagementActionLateInitialize)
}
