// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"slices"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CheckExternalName returns an error, the format msg of want, when mg has an
// external name that is not want. Every kind's external name is the name its
// spec holds, which Create records, so an annotation that names something
// else must not be acted on.
func CheckExternalName(mg metav1.Object, want, msg string) error {
	if name := meta.GetExternalName(mg); name != "" && name != want {
		return errors.Errorf(msg, want)
	}
	return nil
}

// errUnnamed is what CheckEnforced reports.
const errUnnamed = "nothing is written: spec.managementPolicies allows Update but not Create, so set the crossplane.io/external-name annotation to %q"

// CheckEnforced returns an error when mg, which always exists in Cloudflare,
// has no external name, and its management policies allow Update but not
// Create. Observe then reports it missing, and the managed reconciler would
// mark it Synced without ever calling Update.
func CheckEnforced(mg resource.Managed, want string) error {
	if meta.GetExternalName(mg) == "" && allows(mg, xpv2.ManagementActionUpdate) && !allows(mg, xpv2.ManagementActionCreate) {
		return errors.Errorf(errUnnamed, want)
	}
	return nil
}

// allows reports whether mg's management policies allow action. Without
// policies every action is taken.
func allows(mg resource.Managed, action xpv2.ManagementAction) bool {
	p := mg.GetManagementPolicies()
	return len(p) == 0 || slices.Contains(p, xpv2.ManagementActionAll) || slices.Contains(p, action)
}

// UserSet returns the parameters the user set: kept, the copy of the spec
// that Observe took before it late-initialized the spec, or the spec when
// Observe kept none. Update compares and sends these, so that it never sends
// a value that Observe copied from Cloudflare earlier in the same reconcile.
func UserSet[P any](spec P, kept *P) P {
	if kept != nil {
		return *kept
	}
	return spec
}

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
	return allows(mg, xpv2.ManagementActionLateInitialize)
}

// OneOf returns v when it is one of the values the CRD accepts, else nil.
// Late initialization copies only those, so that a value Cloudflare adds
// later cannot make the spec invalid.
func OneOf(v *string, allowed []string) *string {
	if v == nil || !slices.Contains(allowed, *v) {
		return nil
	}
	return v
}

// SameSet reports whether want and got hold the same elements in any order:
// each element of want is the same as one element of got that no other
// element of want is matched with, and got holds no more.
func SameSet[T any](want, got []T, same func(a, b T) bool) bool {
	if len(want) != len(got) {
		return false
	}
	used := make([]bool, len(got))
	for _, w := range want {
		found := false
		for i, g := range got {
			if !used[i] && same(w, g) {
				used[i], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// SameTime reports whether two optional times are both unset or the same
// instant, whatever their time zones.
func SameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// SameValue reports whether two optional values are both unset or equal.
func SameValue[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
