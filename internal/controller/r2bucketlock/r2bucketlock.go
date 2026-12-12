// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package r2bucketlock reconciles R2BucketLock managed resources with the
// lock configuration of Cloudflare R2 buckets.
package r2bucketlock

import (
	"context"
	"slices"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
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
	return &external{client: c}
}

// external is connected once per reconcile.
type external struct {
	client *cloudflare.Client
}

// Observe reads the lock configuration. Every bucket has one, so it exists
// as long as the bucket does, and the provider adopts it. While the
// R2BucketLock is being deleted it exists until it has no rules left.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.R2BucketLock) (managed.ExternalObservation, error) {
	p := cr.Spec.ForProvider
	if name := meta.GetExternalName(cr); name != "" && name != p.BucketName {
		return managed.ExternalObservation{}, errors.Errorf(errExternalName, p.BucketName)
	}
	live, err := e.client.GetBucketLock(ctx, p.BucketName, p.Jurisdiction)
	if cloudflare.IsNotFound(err) {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}
	cr.Status.AtProvider = v1alpha1.R2BucketLockObservation{RuleIDs: ruleIDs(live)}
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: len(live) > 0}, nil
	}
	cr.SetConditions(xpv2.Available())
	upToDate := reconciler.SameSet(rules(p.Rules), live, sameRule)
	diff := ""
	if !upToDate {
		diff = "rules"
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate, Diff: diff}, nil
}

// Create writes the rules and records the bucket name as the external name.
// Observe finds the configuration whenever the bucket exists, so Create runs
// only for a bucket that does not exist yet, and fails until it does.
func (e *external) Create(ctx context.Context, cr *v1alpha1.R2BucketLock) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.put(ctx, cr, rules(cr.Spec.ForProvider.Rules)); err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errPut)
	}
	meta.SetExternalName(cr, cr.Spec.ForProvider.BucketName)
	return managed.ExternalCreation{}, nil
}

// Update replaces the bucket's lock rules with the spec's.
func (e *external) Update(ctx context.Context, cr *v1alpha1.R2BucketLock) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.Wrap(e.put(ctx, cr, rules(cr.Spec.ForProvider.Rules)), errPut)
}

// Delete removes every lock rule of the bucket.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.R2BucketLock) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	return managed.ExternalDelete{}, errors.Wrap(e.put(ctx, cr, nil), errDelete)
}

func (e *external) Disconnect(context.Context) error { return nil }

func (e *external) put(ctx context.Context, cr *v1alpha1.R2BucketLock, r []cloudflare.LockRule) error {
	p := cr.Spec.ForProvider
	if err := e.client.PutBucketLock(ctx, p.BucketName, p.Jurisdiction, r); err != nil {
		return err
	}
	cr.Status.AtProvider = v1alpha1.R2BucketLockObservation{RuleIDs: ruleIDs(r)}
	return nil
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

// ruleIDs returns the IDs of the rules, sorted.
func ruleIDs(r []cloudflare.LockRule) []string {
	ids := make([]string, 0, len(r))
	for _, rule := range r {
		ids = append(ids, rule.ID)
	}
	slices.Sort(ids)
	return ids
}
