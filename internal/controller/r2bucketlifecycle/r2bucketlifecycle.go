// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package r2bucketlifecycle reconciles R2BucketLifecycle managed resources
// with the lifecycle configuration of Cloudflare R2 buckets.
package r2bucketlifecycle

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
	return &external{client: c}
}

// external is connected once per reconcile.
type external struct {
	client *cloudflare.Client
}

// Observe reads the lifecycle configuration. Every bucket has one, so it
// exists as long as the bucket does, and the provider adopts it. While the
// R2BucketLifecycle is being deleted it exists until it has no rules left.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.R2BucketLifecycle) (managed.ExternalObservation, error) {
	p := cr.Spec.ForProvider
	if name := meta.GetExternalName(cr); name != "" && name != p.BucketName {
		return managed.ExternalObservation{}, errors.Errorf(errExternalName, p.BucketName)
	}
	live, err := e.client.GetBucketLifecycle(ctx, p.BucketName, p.Jurisdiction)
	if cloudflare.IsNotFound(err) {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}
	cr.Status.AtProvider = v1alpha1.R2BucketLifecycleObservation{RuleIDs: ruleIDs(live)}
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
func (e *external) Create(ctx context.Context, cr *v1alpha1.R2BucketLifecycle) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.put(ctx, cr, rules(cr.Spec.ForProvider.Rules)); err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errPut)
	}
	meta.SetExternalName(cr, cr.Spec.ForProvider.BucketName)
	return managed.ExternalCreation{}, nil
}

// Update replaces the bucket's lifecycle rules with the spec's.
func (e *external) Update(ctx context.Context, cr *v1alpha1.R2BucketLifecycle) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.Wrap(e.put(ctx, cr, rules(cr.Spec.ForProvider.Rules)), errPut)
}

// Delete removes every lifecycle rule of the bucket, the one Cloudflare
// adds to new buckets included.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.R2BucketLifecycle) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	return managed.ExternalDelete{}, errors.Wrap(e.put(ctx, cr, nil), errDelete)
}

func (e *external) Disconnect(context.Context) error { return nil }

func (e *external) put(ctx context.Context, cr *v1alpha1.R2BucketLifecycle, r []cloudflare.LifecycleRule) error {
	p := cr.Spec.ForProvider
	if err := e.client.PutBucketLifecycle(ctx, p.BucketName, p.Jurisdiction, r); err != nil {
		return err
	}
	cr.Status.AtProvider = v1alpha1.R2BucketLifecycleObservation{RuleIDs: ruleIDs(r)}
	return nil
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

// ruleIDs returns the IDs of the rules, sorted.
func ruleIDs(r []cloudflare.LifecycleRule) []string {
	ids := make([]string, 0, len(r))
	for _, rule := range r {
		ids = append(ids, rule.ID)
	}
	slices.Sort(ids)
	return ids
}
