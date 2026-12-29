// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package accounttoken reconciles AccountToken managed resources with
// account-owned Cloudflare API tokens.
package accounttoken

import (
	"context"
	"slices"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

const (
	errExternalName       = "the crossplane.io/external-name annotation is not this AccountToken's spec.forProvider.name %q"
	errGet                = "cannot find the account API token"
	errCreate             = "cannot create the account API token"
	errUpdate             = "cannot update the account API token"
	errDelete             = "cannot delete the account API token"
	errGone               = "the account API token does not exist"
	errNoConnectionSecret = "cannot create the account API token without spec.writeConnectionSecretToRef: Cloudflare shows its value only once, when it is created"

	// ConnectionKeyToken is the connection detail that holds the value of
	// a token the provider created.
	ConnectionKeyToken = "token"
)

// SetupGated adds a controller that reconciles AccountTokens once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	kube := mgr.GetClient()
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.AccountTokenGroupKind,
		GVK:       v1alpha1.AccountTokenGroupVersionKind,
		Object:    &v1alpha1.AccountToken{},
		List:      &v1alpha1.AccountTokenList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.AccountToken](&reconciler.Connector[*v1alpha1.AccountToken]{
				Kube:     kube,
				Usage:    reconciler.NewUsageTracker(kube),
				Settings: s,
				External: func(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.AccountToken] {
					return NewExternal(c, kube)
				},
				Deletes: true,
			}),
		},
	})
}

// NewExternal returns the external client of AccountTokens, which reads
// their definition Secrets with kube.
func NewExternal(c *cloudflare.Client, kube client.Reader) managed.TypedExternalClient[*v1alpha1.AccountToken] {
	return &external{client: c, kube: kube}
}

// external is connected once per reconcile. It keeps the token Observe
// found, whose ID must never reach the managed resource, and the definition
// Observe read.
type external struct {
	client *cloudflare.Client
	kube   client.Reader
	token  *cloudflare.Token
	def    *cloudflare.TokenDefinition
}

// Observe finds the token by its name and compares its definition with the
// one in the Secret. A token of that name is adopted, so the provider never
// creates a second one. While the AccountToken is being deleted the Secret
// is not read: deletion must not wait on it. Without a definition there is
// nothing to compare, so the token is up to date. Nor can one be created, so a
// missing token is an error, except under only Observe: the managed reconciler
// reports that itself, and polls less often than after an error.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.AccountToken) (managed.ExternalObservation, error) {
	p := cr.Spec.ForProvider
	if err := reconciler.CheckExternalName(cr, p.Name, errExternalName); err != nil {
		return managed.ExternalObservation{}, err
	}
	t, err := e.client.FindToken(ctx, p.Name)
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}
	e.token = t
	if t == nil {
		if reportsMissing(cr) {
			return managed.ExternalObservation{}, errors.New(errGone)
		}
		return managed.ExternalObservation{}, nil
	}
	cr.Status.AtProvider = observation(t)
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	if p.DefinitionSecretRef == nil {
		cr.SetConditions(readiness(t.Status))
		return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}, nil
	}
	def, err := readDefinition(ctx, e.kube, cr)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	e.def = def
	cr.SetConditions(readiness(t.Status))
	upToDate := sameDefinition(def, &t.TokenDefinition)
	diff := ""
	if !upToDate {
		// Never more: the definition is private.
		diff = "definition"
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: upToDate, Diff: diff}, nil
}

// The provider preserves the token's status on update. Disabling it affects
// readiness independently of whether its definition is up to date.
func readiness(status string) xpv2.Condition {
	if status == "disabled" {
		return xpv2.Unavailable().WithMessage("The account API token is disabled in Cloudflare.")
	}
	return xpv2.Available()
}

// reportsMissing returns whether Observe itself must report a missing token:
// without a definition, outside deletion, and when the management policies allow
// more than Observe.
func reportsMissing(cr *v1alpha1.AccountToken) bool {
	return cr.Spec.ForProvider.DefinitionSecretRef == nil && !meta.WasDeleted(cr) &&
		slices.ContainsFunc(cr.GetManagementPolicies(), func(a xpv2.ManagementAction) bool {
			return a != xpv2.ManagementActionObserve
		})
}

// Create creates the token and publishes its value, which Cloudflare shows
// only this once, as the connection detail "token". It refuses without a
// connection secret, which would lose the value.
func (e *external) Create(ctx context.Context, cr *v1alpha1.AccountToken) (managed.ExternalCreation, error) {
	if cr.GetWriteConnectionSecretToReference() == nil {
		return managed.ExternalCreation{}, errors.New(errNoConnectionSecret)
	}
	def := e.def
	if def == nil {
		var err error
		if def, err = readDefinition(ctx, e.kube, cr); err != nil {
			return managed.ExternalCreation{}, err
		}
	}
	cr.SetConditions(xpv2.Creating())
	t, value, err := e.client.CreateToken(ctx, cr.Spec.ForProvider.Name, *def)
	if err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
	}
	cr.Status.AtProvider = observation(t)
	meta.SetExternalName(cr, cr.Spec.ForProvider.Name)
	return managed.ExternalCreation{ConnectionDetails: managed.ConnectionDetails{ConnectionKeyToken: []byte(value)}}, nil
}

// Update puts the definition, keeping the token's name and status, and
// whatever of the condition and dates the definition leaves out.
func (e *external) Update(ctx context.Context, cr *v1alpha1.AccountToken) (managed.ExternalUpdate, error) {
	if e.token == nil || e.def == nil {
		return managed.ExternalUpdate{}, errors.New(errGone)
	}
	t, err := e.client.UpdateToken(ctx, e.token.ID, e.token.Name, e.token.Status, desired(e.def, e.token))
	if err != nil {
		return managed.ExternalUpdate{}, errors.Wrap(err, errUpdate)
	}
	cr.Status.AtProvider = observation(t)
	return managed.ExternalUpdate{}, nil
}

// Delete deletes the token, which stops working at once.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.AccountToken) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	if e.token == nil {
		return managed.ExternalDelete{}, nil
	}
	return managed.ExternalDelete{}, errors.Wrap(e.client.DeleteToken(ctx, e.token.ID), errDelete)
}

func (e *external) Disconnect(context.Context) error { return nil }

// observation is what the status shows of the token: its status and dates,
// never its ID, value, policies or condition.
func observation(t *cloudflare.Token) v1alpha1.AccountTokenObservation {
	return v1alpha1.AccountTokenObservation{
		Status: t.Status, IssuedOn: kubeTime(t.IssuedOn), ModifiedOn: kubeTime(t.ModifiedOn),
		LastUsedOn: kubeTime(t.LastUsedOn), NotBefore: kubeTime(t.NotBefore), ExpiresOn: kubeTime(t.ExpiresOn),
	}
}

func kubeTime(t *time.Time) *metav1.Time {
	if t == nil {
		return nil
	}
	return &metav1.Time{Time: *t}
}
