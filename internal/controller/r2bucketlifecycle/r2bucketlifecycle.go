// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package r2bucketlifecycle reconciles R2BucketLifecycle managed resources
// with the lifecycle configuration of Cloudflare R2 buckets.
package r2bucketlifecycle

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/r2bucketrules"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

const (
	errExternalName = "the crossplane.io/external-name annotation is not this R2BucketLifecycle's spec.forProvider.bucketName %q"
	errGet          = "cannot get the lifecycle configuration of the bucket"
	errPut          = "cannot set the lifecycle configuration of the bucket"
	errDelete       = "cannot remove the lifecycle rules of the bucket"
)

// SetupGated adds a controller that reconciles R2BucketLifecycles once their
// CRD exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.R2BucketLifecycleGroupKind,
		GVK:       v1alpha1.R2BucketLifecycleGroupVersionKind,
		Object:    &v1alpha1.R2BucketLifecycle{},
		List:      &v1alpha1.R2BucketLifecycleList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.R2BucketLifecycle](&reconciler.Connector[*v1alpha1.R2BucketLifecycle]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
				Deletes:  true,
			}),
		},
	})
}

// NewExternal returns the external client of R2BucketLifecycles.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.R2BucketLifecycle] {
	return r2bucketrules.NewExternal(c, kind)
}

// kind is how an R2BucketLifecycle holds the rules of its bucket's lifecycle
// configuration. Deleting an R2BucketLifecycle removes every lifecycle rule
// of the bucket, the one Cloudflare adds to new buckets included.
var kind = &r2bucketrules.Kind[*v1alpha1.R2BucketLifecycle, cloudflare.LifecycleRule]{
	Bucket: func(cr *v1alpha1.R2BucketLifecycle) v1alpha1.R2BucketReference {
		return cr.Spec.ForProvider.R2BucketReference
	},
	Rules: func(cr *v1alpha1.R2BucketLifecycle) []cloudflare.LifecycleRule {
		return rules(cr.Spec.ForProvider.Rules)
	},
	SetRuleIDs: func(cr *v1alpha1.R2BucketLifecycle, ids []string) {
		cr.Status.AtProvider = v1alpha1.R2BucketLifecycleObservation{RuleIDs: ids}
	},
	ID:              func(r cloudflare.LifecycleRule) string { return r.ID },
	Same:            sameRule,
	Get:             (*cloudflare.Client).GetBucketLifecycle,
	Put:             (*cloudflare.Client).PutBucketLifecycle,
	ErrExternalName: errExternalName,
	ErrGet:          errGet,
	ErrPut:          errPut,
	ErrDelete:       errDelete,
}

// rules returns the spec's rules as the API takes them.
func rules(spec []v1alpha1.R2BucketLifecycleRule) []cloudflare.LifecycleRule {
	out := make([]cloudflare.LifecycleRule, 0, len(spec))
	for _, r := range spec {
		rule := cloudflare.LifecycleRule{
			ID: r.ID, Enabled: r.Enabled, Conditions: cloudflare.LifecycleRuleConditions{Prefix: r.Conditions.Prefix},
		}
		if t := r.AbortMultipartUploadsTransition; t != nil {
			rule.AbortMultipartUploadsTransition = &cloudflare.LifecycleTransition{Condition: condition(t.Condition)}
		}
		if t := r.DeleteObjectsTransition; t != nil {
			rule.DeleteObjectsTransition = &cloudflare.LifecycleTransition{Condition: condition(t.Condition)}
		}
		for _, t := range r.StorageClassTransitions {
			rule.StorageClassTransitions = append(rule.StorageClassTransitions, cloudflare.LifecycleStorageClassTransition{
				Condition: condition(t.Condition), StorageClass: t.StorageClass,
			})
		}
		out = append(out, rule)
	}
	return out
}

func condition(c v1alpha1.R2BucketLifecycleCondition) cloudflare.LifecycleCondition {
	out := cloudflare.LifecycleCondition{Type: c.Type, MaxAge: c.MaxAge}
	if c.Date != nil {
		out.Date = &c.Date.Time
	}
	return out
}

// sameRule reports whether two rules are the same: the same ID, state,
// prefix and transitions, the storage class transitions in any order.
func sameRule(a, b cloudflare.LifecycleRule) bool {
	return a.ID == b.ID && a.Enabled == b.Enabled && a.Conditions.Prefix == b.Conditions.Prefix &&
		sameTransition(a.AbortMultipartUploadsTransition, b.AbortMultipartUploadsTransition) &&
		sameTransition(a.DeleteObjectsTransition, b.DeleteObjectsTransition) &&
		reconciler.SameSet(a.StorageClassTransitions, b.StorageClassTransitions, func(x, y cloudflare.LifecycleStorageClassTransition) bool {
			return x.StorageClass == y.StorageClass && sameCondition(x.Condition, y.Condition)
		})
}

func sameTransition(a, b *cloudflare.LifecycleTransition) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return sameCondition(a.Condition, b.Condition)
}

// sameCondition compares a date as an instant.
func sameCondition(a, b cloudflare.LifecycleCondition) bool {
	return a.Type == b.Type && reconciler.SameValue(a.MaxAge, b.MaxAge) && reconciler.SameTime(a.Date, b.Date)
}
