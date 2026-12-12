// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package r2bucket reconciles R2Bucket managed resources with Cloudflare R2
// buckets.
package r2bucket

import (
	"context"
	"strings"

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
	errExternalName = "the crossplane.io/external-name annotation is not this R2Bucket's spec.forProvider.name %q"
	errGet          = "cannot get the bucket"
	errCreate       = "cannot create the bucket"
	errUpdate       = "cannot change the storage class of the bucket"
	errDelete       = "cannot delete the bucket"
	errGone         = "the bucket does not exist"
)

// storageClasses are the storage classes the CRD accepts.
var storageClasses = []string{"Standard", "InfrequentAccess"}

// SetupGated adds a controller that reconciles R2Buckets once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.R2BucketGroupKind,
		GVK:       v1alpha1.R2BucketGroupVersionKind,
		Object:    &v1alpha1.R2Bucket{},
		List:      &v1alpha1.R2BucketList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.R2Bucket](&reconciler.Connector[*v1alpha1.R2Bucket]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
				Deletes:  true,
			}),
		},
	})
}

// NewExternal returns the external client of R2Buckets.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.R2Bucket] {
	return &external{client: c}
}

// external is connected once per reconcile. It keeps the bucket Observe read
// and the spec as it was before Observe late-initialized it.
type external struct {
	client  *cloudflare.Client
	live    *cloudflare.Bucket
	managed *v1alpha1.R2BucketParameters
}

// Observe reads the bucket by its name and jurisdiction. An existing bucket
// is adopted, so the provider never creates a second one.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.R2Bucket) (managed.ExternalObservation, error) {
	p := &cr.Spec.ForProvider
	if name := meta.GetExternalName(cr); name != "" && name != p.Name {
		return managed.ExternalObservation{}, errors.Errorf(errExternalName, p.Name)
	}
	b, err := e.client.GetBucket(ctx, p.Name, p.Jurisdiction)
	if cloudflare.IsNotFound(err) {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}
	e.live = b
	cr.Status.AtProvider = observation(b)
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	e.managed = p.DeepCopy()
	cr.SetConditions(xpv2.Available())
	drifted := drift(*p, b)
	return managed.ExternalObservation{
		ResourceExists:          true,
		ResourceUpToDate:        len(drifted) == 0,
		Diff:                    strings.Join(drifted, ", "),
		ResourceLateInitialized: reconciler.LateInitializes(cr) && reconciler.Fill(&p.StorageClass, reconciler.OneOf(&b.StorageClass, storageClasses)),
	}, nil
}

// Create creates the bucket in the API token's account, where the location
// hint asks, and records its name as the external name.
func (e *external) Create(ctx context.Context, cr *v1alpha1.R2Bucket) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	p := cr.Spec.ForProvider
	b, err := e.client.CreateBucket(ctx, p.Name, p.Jurisdiction, value(p.LocationHint), value(p.StorageClass))
	if err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
	}
	cr.Status.AtProvider = observation(b)
	meta.SetExternalName(cr, p.Name)
	return managed.ExternalCreation{}, nil
}

// Update changes the bucket's storage class when the user set one that
// differs, never to one that Observe copied from Cloudflare earlier in the
// same reconcile. The location hint only places a new bucket.
func (e *external) Update(ctx context.Context, cr *v1alpha1.R2Bucket) (managed.ExternalUpdate, error) {
	if e.live == nil {
		return managed.ExternalUpdate{}, errors.New(errGone)
	}
	p := cr.Spec.ForProvider
	if e.managed != nil {
		p = *e.managed
	}
	if len(drift(p, e.live)) == 0 {
		return managed.ExternalUpdate{}, nil
	}
	b, err := e.client.SetBucketStorageClass(ctx, p.Name, p.Jurisdiction, *p.StorageClass)
	if err != nil {
		return managed.ExternalUpdate{}, errors.Wrap(err, errUpdate)
	}
	e.live = b
	cr.Status.AtProvider = observation(b)
	return managed.ExternalUpdate{}, nil
}

// Delete deletes the bucket. Cloudflare refuses while the bucket holds
// objects; its answer says so, and the provider tries again later.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.R2Bucket) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	if e.live == nil {
		return managed.ExternalDelete{}, nil
	}
	p := cr.Spec.ForProvider
	return managed.ExternalDelete{}, errors.Wrap(e.client.DeleteBucket(ctx, p.Name, p.Jurisdiction), errDelete)
}

func (e *external) Disconnect(context.Context) error { return nil }

func observation(b *cloudflare.Bucket) v1alpha1.R2BucketObservation {
	return v1alpha1.R2BucketObservation{Location: b.Location, StorageClass: b.StorageClass, CreationDate: b.CreationDate}
}

// drift returns the spec fields that differ from the bucket. A field the
// spec leaves unset is never compared, and the location hint never is.
func drift(p v1alpha1.R2BucketParameters, b *cloudflare.Bucket) []string {
	return reconciler.Drift(map[string]bool{"storageClass": reconciler.Same(p.StorageClass, &b.StorageClass)})
}

// value returns the value of an optional field, or "" when it is unset.
func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
