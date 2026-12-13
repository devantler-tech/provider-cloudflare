// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package r2bucketrules reconciles the managed resource kinds that each hold
// the whole rule set of one configuration of a Cloudflare R2 bucket, such as
// its lock or its lifecycle configuration. Every bucket has the
// configuration, so it exists as long as the bucket does, and the provider
// adopts it. Create and Update replace the bucket's rules with the spec's,
// and Delete removes every rule.
package r2bucketrules

import (
	"context"
	"slices"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

// A Kind describes a managed resource kind T that holds the rules, R as the
// API takes and reports them, of one configuration of a bucket.
type Kind[T resource.ModernManaged, R any] struct {
	// Bucket returns the bucket that a managed resource names.
	Bucket func(cr T) v1alpha1.R2BucketReference
	// Rules returns the rules of a managed resource's spec as the API takes
	// them.
	Rules func(cr T) []R
	// SetRuleIDs records the sorted IDs of the bucket's rules in a managed
	// resource's status.
	SetRuleIDs func(cr T, ids []string)
	// ID returns the ID of a rule.
	ID func(rule R) string
	// Same reports whether two rules are the same.
	Same func(a, b R) bool
	// Get reads the rules of a bucket's configuration. Get and Put take the
	// client first, so that method expressions such as
	// (*cloudflare.Client).GetBucketLock fit them.
	Get func(c *cloudflare.Client, ctx context.Context, bucket, jurisdiction string) ([]R, error)
	// Put replaces the rules of a bucket's configuration.
	Put func(c *cloudflare.Client, ctx context.Context, bucket, jurisdiction string, rules []R) error

	// ErrExternalName is the format, given the bucket name, of the error
	// that refuses an external name that is not the bucket name.
	ErrExternalName string
	// ErrGet, ErrPut and ErrDelete wrap the errors of reading the rules, of
	// writing them, and of removing them.
	ErrGet, ErrPut, ErrDelete string
}

// NewExternal returns the external client of the kind k.
func NewExternal[T resource.ModernManaged, R any](c *cloudflare.Client, k *Kind[T, R]) managed.TypedExternalClient[T] {
	return &external[T, R]{client: c, kind: k}
}

// external is connected once per reconcile.
type external[T resource.ModernManaged, R any] struct {
	client *cloudflare.Client
	kind   *Kind[T, R]
}

// Observe reads the configuration and adopts it. While the managed resource
// is being deleted the configuration exists until it has no rules left.
func (e *external[T, R]) Observe(ctx context.Context, cr T) (managed.ExternalObservation, error) {
	k, b := e.kind, e.kind.Bucket(cr)
	if err := reconciler.CheckExternalName(cr, b.BucketName, k.ErrExternalName); err != nil {
		return managed.ExternalObservation{}, err
	}
	live, err := k.Get(e.client, ctx, b.BucketName, b.Jurisdiction)
	if cloudflare.IsNotFound(err) {
		// The bucket is gone, so it has no rules. On any other error the
		// live rules are unknown and the status keeps the last ones read.
		e.setRuleIDs(cr, nil)
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, k.ErrGet)
	}
	e.setRuleIDs(cr, live)
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: len(live) > 0}, nil
	}
	cr.SetConditions(xpv2.Available())
	upToDate := reconciler.SameSet(k.Rules(cr), live, k.Same)
	diff := ""
	if !upToDate {
		diff = "rules"
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate, Diff: diff}, nil
}

// Create writes the rules and records the bucket name as the external name.
// Observe finds the configuration whenever the bucket exists, so Create runs
// only for a bucket that does not exist yet, and fails until it does.
func (e *external[T, R]) Create(ctx context.Context, cr T) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.put(ctx, cr, e.kind.Rules(cr)); err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, e.kind.ErrPut)
	}
	meta.SetExternalName(cr, e.kind.Bucket(cr).BucketName)
	return managed.ExternalCreation{}, nil
}

// Update replaces the bucket's rules with the spec's.
func (e *external[T, R]) Update(ctx context.Context, cr T) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.Wrap(e.put(ctx, cr, e.kind.Rules(cr)), e.kind.ErrPut)
}

// Delete removes every rule of the bucket's configuration.
func (e *external[T, R]) Delete(ctx context.Context, cr T) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	return managed.ExternalDelete{}, errors.Wrap(e.put(ctx, cr, nil), e.kind.ErrDelete)
}

func (e *external[T, R]) Disconnect(context.Context) error { return nil }

// put replaces the bucket's rules and records their IDs in the status.
func (e *external[T, R]) put(ctx context.Context, cr T, rules []R) error {
	b := e.kind.Bucket(cr)
	if err := e.kind.Put(e.client, ctx, b.BucketName, b.Jurisdiction, rules); err != nil {
		return err
	}
	e.setRuleIDs(cr, rules)
	return nil
}

// setRuleIDs records the IDs of the rules, sorted, in the status.
func (e *external[T, R]) setRuleIDs(cr T, rules []R) {
	ids := make([]string, 0, len(rules))
	for _, r := range rules {
		ids = append(ids, e.kind.ID(r))
	}
	slices.Sort(ids)
	e.kind.SetRuleIDs(cr, ids)
}
