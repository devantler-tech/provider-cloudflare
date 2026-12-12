// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package botmanagement reconciles BotManagement managed resources with the
// bot management configuration of Cloudflare zones.
package botmanagement

import (
	"context"
	"slices"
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
	errExternalName = "the crossplane.io/external-name annotation is %q, but a BotManagement's external name is its spec.forProvider.zoneName %q"
	errZone         = "cannot find the zone"
	errGet          = "cannot get the bot management configuration"
	errCreate       = "cannot set the bot management configuration"
	errUpdate       = "cannot update the bot management configuration"
)

// The values the CRD accepts for the enum fields. Late initialization copies
// only these, so that a value Cloudflare adds later cannot make the spec
// invalid.
var (
	crawlerProtections = []string{"enabled", "disabled"}
	aiBotsProtections  = []string{"block", "disabled", "only_on_ad_pages"}
	aiTrainings        = []string{"disabled", "disallow", "block", "only_on_ad_pages"}
)

// SetupGated adds a controller that reconciles BotManagements once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.BotManagementGroupKind,
		GVK:       v1alpha1.BotManagementGroupVersionKind,
		Object:    &v1alpha1.BotManagement{},
		List:      &v1alpha1.BotManagementList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.BotManagement](&reconciler.Connector[*v1alpha1.BotManagement]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
			}),
		},
	})
}

// NewExternal returns the external client of BotManagements.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.BotManagement] {
	return &external{client: c}
}

// external is connected once per reconcile. It keeps the zone ID, which must
// never reach the managed resource, the configuration Observe saw, and the
// spec as it was before Observe late-initialized it.
type external struct {
	client  *cloudflare.Client
	zoneID  string
	live    *cloudflare.BotManagement
	managed *v1alpha1.BotManagementParameters
}

// Observe reads the configuration. Every zone always has one, so it is
// reported missing only until Create has recorded the zone name as the
// external name, and while the BotManagement is being deleted: Delete
// changes nothing in Cloudflare, so there is nothing to wait for.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.BotManagement) (managed.ExternalObservation, error) {
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{}, nil
	}
	p := &cr.Spec.ForProvider
	name := meta.GetExternalName(cr)
	if name != "" && name != p.ZoneName {
		return managed.ExternalObservation{}, errors.Errorf(errExternalName, name, p.ZoneName)
	}
	if err := e.observe(ctx, cr); err != nil {
		return managed.ExternalObservation{}, err
	}
	e.managed = p.DeepCopy()
	if name == "" {
		return managed.ExternalObservation{}, nil
	}
	cr.SetConditions(xpv2.Available())
	drifted := drift(*p, e.live.BotManagementFields)
	return managed.ExternalObservation{
		ResourceExists:          true,
		ResourceUpToDate:        len(drifted) == 0,
		Diff:                    strings.Join(drifted, ", "),
		ResourceLateInitialized: reconciler.LateInitializes(cr) && lateInitialize(p, e.live.BotManagementFields),
	}, nil
}

// observe resolves the zone and reads the configuration into the status.
func (e *external) observe(ctx context.Context, cr *v1alpha1.BotManagement) error {
	id, err := e.client.ZoneID(ctx, cr.Spec.ForProvider.ZoneName)
	if err != nil {
		return errors.Wrap(err, errZone)
	}
	e.zoneID = id
	live, err := e.client.GetBotManagement(ctx, id)
	if err != nil {
		return errors.Wrap(err, errGet)
	}
	e.live = live
	cr.Status.AtProvider = observation(live.BotManagementFields)
	return nil
}

// Create sets the fields the spec sets, unless they have their values
// already, and records the zone name as the external name.
func (e *external) Create(ctx context.Context, cr *v1alpha1.BotManagement) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.set(ctx, cr); err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
	}
	meta.SetExternalName(cr, cr.Spec.ForProvider.ZoneName)
	return managed.ExternalCreation{}, nil
}

// Update sets the fields the user set, never one that Observe copied from
// Cloudflare earlier in the same reconcile.
func (e *external) Update(ctx context.Context, cr *v1alpha1.BotManagement) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.Wrap(e.set(ctx, cr), errUpdate)
}

// Delete changes nothing: Cloudflare has no API to delete or reset a zone's
// bot management configuration, so it keeps the values it has.
func (e *external) Delete(context.Context, *v1alpha1.BotManagement) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (e *external) Disconnect(context.Context) error { return nil }

// set sends the set fields merged onto the live configuration when any of
// them differs from it. It reads the configuration again first, so that the
// write keeps what changed in Cloudflare since Observe.
func (e *external) set(ctx context.Context, cr *v1alpha1.BotManagement) error {
	if err := e.observe(ctx, cr); err != nil {
		return err
	}
	p := cr.Spec.ForProvider
	if e.managed != nil {
		p = *e.managed
	}
	if len(drift(p, e.live.BotManagementFields)) == 0 {
		return nil
	}
	live, err := e.client.UpdateBotManagement(ctx, e.zoneID, e.live, fields(p))
	if err != nil {
		return err
	}
	e.live = live
	cr.Status.AtProvider = observation(live.BotManagementFields)
	return nil
}

// fields returns the fields of p to send.
func fields(p v1alpha1.BotManagementParameters) cloudflare.BotManagementFields {
	return cloudflare.BotManagementFields{
		FightMode:         p.FightMode,
		EnableJS:          p.EnableJS,
		CrawlerProtection: p.CrawlerProtection,
		AIBotsProtection:  p.AIBotsProtection,
		AITraining:        p.AITraining,
	}
}

func observation(f cloudflare.BotManagementFields) v1alpha1.BotManagementObservation {
	return v1alpha1.BotManagementObservation{
		FightMode:         f.FightMode,
		EnableJS:          f.EnableJS,
		CrawlerProtection: f.CrawlerProtection,
		AIBotsProtection:  f.AIBotsProtection,
		AITraining:        f.AITraining,
	}
}

// drift returns the spec fields that differ from the configuration. A field
// the spec leaves unset is never compared.
func drift(p v1alpha1.BotManagementParameters, f cloudflare.BotManagementFields) []string {
	return reconciler.Drift(map[string]bool{
		"fightMode":         reconciler.Same(p.FightMode, f.FightMode),
		"enableJs":          reconciler.Same(p.EnableJS, f.EnableJS),
		"crawlerProtection": reconciler.Same(p.CrawlerProtection, f.CrawlerProtection),
		"aiBotsProtection":  reconciler.Same(p.AIBotsProtection, f.AIBotsProtection),
		"aiTraining":        reconciler.Same(p.AITraining, f.AITraining),
	})
}

// lateInitialize fills the optional fields the spec leaves unset from the
// configuration and reports whether it filled any.
func lateInitialize(p *v1alpha1.BotManagementParameters, f cloudflare.BotManagementFields) bool {
	filled := reconciler.Fill(&p.FightMode, f.FightMode)
	filled = reconciler.Fill(&p.EnableJS, f.EnableJS) || filled
	filled = reconciler.Fill(&p.CrawlerProtection, oneOf(f.CrawlerProtection, crawlerProtections)) || filled
	filled = reconciler.Fill(&p.AIBotsProtection, oneOf(f.AIBotsProtection, aiBotsProtections)) || filled
	return reconciler.Fill(&p.AITraining, oneOf(f.AITraining, aiTrainings)) || filled
}

// oneOf returns v when it is one of the allowed values, else nil.
func oneOf(v *string, allowed []string) *string {
	if v == nil || !slices.Contains(allowed, *v) {
		return nil
	}
	return v
}
