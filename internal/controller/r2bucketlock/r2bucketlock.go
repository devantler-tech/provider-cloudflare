// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package r2bucketlock reconciles R2BucketLock managed resources with the
// lock configuration of Cloudflare R2 buckets.
package r2bucketlock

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
	errExternalName = "the crossplane.io/external-name annotation is not this R2BucketLock's spec.forProvider.bucketName %q"
	errGet          = "cannot get the lock configuration of the bucket"
	errPut          = "cannot set the lock configuration of the bucket"
	errDelete       = "cannot remove the lock rules of the bucket"
)

// SetupGated adds a controller that reconciles R2BucketLocks once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.R2BucketLockGroupKind,
		GVK:       v1alpha1.R2BucketLockGroupVersionKind,
		Object:    &v1alpha1.R2BucketLock{},
		List:      &v1alpha1.R2BucketLockList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.R2BucketLock](&reconciler.Connector[*v1alpha1.R2BucketLock]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
				Deletes:  true,
			}),
		},
	})
}

// NewExternal returns the external client of R2BucketLocks.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.R2BucketLock] {
	return r2bucketrules.NewExternal(c, kind)
}

// kind is how an R2BucketLock holds the rules of its bucket's lock
// configuration. Deleting an R2BucketLock removes every lock rule of the
// bucket.
var kind = &r2bucketrules.Kind[*v1alpha1.R2BucketLock, cloudflare.LockRule]{
	Bucket: func(cr *v1alpha1.R2BucketLock) v1alpha1.R2BucketReference {
		return cr.Spec.ForProvider.R2BucketReference
	},
	Rules: func(cr *v1alpha1.R2BucketLock) []cloudflare.LockRule {
		return rules(cr.Spec.ForProvider.Rules)
	},
	SetRuleIDs: func(cr *v1alpha1.R2BucketLock, ids []string) {
		cr.Status.AtProvider = v1alpha1.R2BucketLockObservation{RuleIDs: ids}
	},
	ID:              func(r cloudflare.LockRule) string { return r.ID },
	Same:            sameRule,
	Get:             (*cloudflare.Client).GetBucketLock,
	Put:             (*cloudflare.Client).PutBucketLock,
	ErrExternalName: errExternalName,
	ErrGet:          errGet,
	ErrPut:          errPut,
	ErrDelete:       errDelete,
}

// rules returns the spec's rules as the API takes them.
func rules(spec []v1alpha1.R2BucketLockRule) []cloudflare.LockRule {
	out := make([]cloudflare.LockRule, 0, len(spec))
	for _, r := range spec {
		c := cloudflare.LockCondition{Type: r.Condition.Type, MaxAgeSeconds: r.Condition.MaxAgeSeconds}
		if r.Condition.Date != nil {
			c.Date = &r.Condition.Date.Time
		}
		out = append(out, cloudflare.LockRule{ID: r.ID, Enabled: r.Enabled, Prefix: r.Prefix, Condition: c})
	}
	return out
}

// sameRule reports whether two rules are the same: the same ID, state,
// prefix, and condition, whose date is compared as an instant.
func sameRule(a, b cloudflare.LockRule) bool {
	return a.ID == b.ID && a.Enabled == b.Enabled && a.Prefix == b.Prefix &&
		a.Condition.Type == b.Condition.Type &&
		reconciler.SameValue(a.Condition.MaxAgeSeconds, b.Condition.MaxAgeSeconds) &&
		reconciler.SameTime(a.Condition.Date, b.Condition.Date)
}
