// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package r2manageddomain reconciles R2ManagedDomain managed resources with
// public access at the managed r2.dev domain of Cloudflare R2 buckets.
package r2manageddomain

import (
	"context"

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
	errExternalName = "the crossplane.io/external-name annotation is not this R2ManagedDomain's spec.forProvider.bucketName %q"
	errGet          = "cannot get the managed domain of the bucket"
	errSet          = "cannot set public access at the managed domain of the bucket"
	errDelete       = "cannot turn off public access at the managed domain of the bucket"
)

// SetupGated adds a controller that reconciles R2ManagedDomains once their
// CRD exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.R2ManagedDomainGroupKind,
		GVK:       v1alpha1.R2ManagedDomainGroupVersionKind,
		Object:    &v1alpha1.R2ManagedDomain{},
		List:      &v1alpha1.R2ManagedDomainList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.R2ManagedDomain](&reconciler.Connector[*v1alpha1.R2ManagedDomain]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
				Deletes:  true,
			}),
		},
	})
}

// NewExternal returns the external client of R2ManagedDomains.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.R2ManagedDomain] {
	return &external{client: c}
}

// external is connected once per reconcile.
type external struct {
	client *cloudflare.Client
}

// Observe reads whether the bucket is public at its r2.dev domain. Every
// bucket has the setting, so it exists as long as the bucket does, and the
// provider adopts it. While the R2ManagedDomain is being deleted it exists
// until public access is off.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.R2ManagedDomain) (managed.ExternalObservation, error) {
	p := cr.Spec.ForProvider
	if name := meta.GetExternalName(cr); name != "" && name != p.BucketName {
		return managed.ExternalObservation{}, errors.Errorf(errExternalName, p.BucketName)
	}
	enabled, err := e.client.GetManagedDomain(ctx, p.BucketName, p.Jurisdiction)
	if cloudflare.IsNotFound(err) {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}
	cr.Status.AtProvider.Enabled = &enabled
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: enabled}, nil
	}
	cr.SetConditions(xpv2.Available())
	diff := ""
	if enabled != p.Enabled {
		diff = "enabled"
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: diff == "", Diff: diff}, nil
}

// Create sets public access and records the bucket name as the external
// name. Observe finds the setting whenever the bucket exists, so Create runs
// only for a bucket that does not exist yet, and fails until it does.
func (e *external) Create(ctx context.Context, cr *v1alpha1.R2ManagedDomain) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.set(ctx, cr, cr.Spec.ForProvider.Enabled); err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errSet)
	}
	meta.SetExternalName(cr, cr.Spec.ForProvider.BucketName)
	return managed.ExternalCreation{}, nil
}

// Update turns public access on or off, as the spec says.
func (e *external) Update(ctx context.Context, cr *v1alpha1.R2ManagedDomain) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.Wrap(e.set(ctx, cr, cr.Spec.ForProvider.Enabled), errSet)
}

// Delete turns public access at the r2.dev domain off.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.R2ManagedDomain) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	return managed.ExternalDelete{}, errors.Wrap(e.set(ctx, cr, false), errDelete)
}

func (e *external) Disconnect(context.Context) error { return nil }

func (e *external) set(ctx context.Context, cr *v1alpha1.R2ManagedDomain, enabled bool) error {
	p := cr.Spec.ForProvider
	got, err := e.client.SetManagedDomain(ctx, p.BucketName, p.Jurisdiction, enabled)
	if err != nil {
		return err
	}
	cr.Status.AtProvider.Enabled = &got
	return nil
}
