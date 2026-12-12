// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package zone reconciles Zone managed resources with Cloudflare zones.
package zone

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
	errExternalName = "the crossplane.io/external-name annotation is not this Zone's spec.forProvider.name %q"
	errGet          = "cannot find the zone"
	errCreate       = "cannot create the zone"
	errUpdate       = "cannot change the type of the zone"
	errDelete       = "cannot delete the zone"
	errGone         = "the zone does not exist"
)

// types are the zone types the CRD accepts.
var types = []string{"full", "partial", "secondary"}

// SetupGated adds a controller that reconciles Zones once their CRD exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.ZoneGroupKind,
		GVK:       v1alpha1.ZoneGroupVersionKind,
		Object:    &v1alpha1.Zone{},
		List:      &v1alpha1.ZoneList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.Zone](&reconciler.Connector[*v1alpha1.Zone]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
				Deletes:  true,
			}),
		},
	})
}

// NewExternal returns the external client of Zones.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.Zone] {
	return &external{client: c}
}

// external is connected once per reconcile. It keeps the zone Observe found,
// whose ID must never reach the managed resource, and the spec as it was
// before Observe late-initialized it.
type external struct {
	client  *cloudflare.Client
	zone    *cloudflare.Zone
	managed *v1alpha1.ZoneParameters
}

// Observe finds the zone by its name. A zone of that name is adopted, so
// the provider never creates a second one.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.Zone) (managed.ExternalObservation, error) {
	p := &cr.Spec.ForProvider
	if name := meta.GetExternalName(cr); name != "" && name != p.Name {
		return managed.ExternalObservation{}, errors.Errorf(errExternalName, p.Name)
	}
	z, err := e.client.FindZone(ctx, p.Name)
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}
	e.zone = z
	if z == nil {
		return managed.ExternalObservation{}, nil
	}
	cr.Status.AtProvider = observation(z)
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	e.managed = p.DeepCopy()
	cr.SetConditions(xpv2.Available())
	drifted := drift(*p, z)
	return managed.ExternalObservation{
		ResourceExists:          true,
		ResourceUpToDate:        len(drifted) == 0,
		Diff:                    strings.Join(drifted, ", "),
		ResourceLateInitialized: reconciler.LateInitializes(cr) && reconciler.Fill(&p.Type, reconciler.OneOf(&z.Type, types)),
	}, nil
}

// Create adds the zone to the API token's account and records its name as
// the external name.
func (e *external) Create(ctx context.Context, cr *v1alpha1.Zone) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	p := cr.Spec.ForProvider
	typ := ""
	if p.Type != nil {
		typ = *p.Type
	}
	z, err := e.client.CreateZone(ctx, p.Name, typ)
	if err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
	}
	cr.Status.AtProvider = observation(z)
	meta.SetExternalName(cr, p.Name)
	return managed.ExternalCreation{}, nil
}

// Update changes the zone's type when the user set one that differs, never
// to a type that Observe copied from Cloudflare earlier in the same
// reconcile.
func (e *external) Update(ctx context.Context, cr *v1alpha1.Zone) (managed.ExternalUpdate, error) {
	if e.zone == nil {
		return managed.ExternalUpdate{}, errors.New(errGone)
	}
	p := cr.Spec.ForProvider
	if e.managed != nil {
		p = *e.managed
	}
	if len(drift(p, e.zone)) == 0 {
		return managed.ExternalUpdate{}, nil
	}
	z, err := e.client.EditZoneType(ctx, e.zone.ID, *p.Type)
	if err != nil {
		return managed.ExternalUpdate{}, errors.Wrap(err, errUpdate)
	}
	e.zone = z
	cr.Status.AtProvider = observation(z)
	return managed.ExternalUpdate{}, nil
}

// Delete deletes the zone, and with it everything in it, from Cloudflare.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.Zone) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	if e.zone == nil {
		return managed.ExternalDelete{}, nil
	}
	return managed.ExternalDelete{}, errors.Wrap(e.client.DeleteZone(ctx, e.zone.ID), errDelete)
}

func (e *external) Disconnect(context.Context) error { return nil }

// observation is what the status shows of the zone: never its ID.
func observation(z *cloudflare.Zone) v1alpha1.ZoneObservation {
	return v1alpha1.ZoneObservation{Status: z.Status, Type: z.Type, NameServers: z.NameServers}
}

// drift returns the spec fields that differ from the zone. A field the spec
// leaves unset is never compared.
func drift(p v1alpha1.ZoneParameters, z *cloudflare.Zone) []string {
	return reconciler.Drift(map[string]bool{"type": reconciler.Same(p.Type, &z.Type)})
}
