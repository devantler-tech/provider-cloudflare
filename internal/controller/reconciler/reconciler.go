// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package reconciler holds what every Cloudflare managed resource controller
// shares: resolving the ProviderConfig or ClusterProviderConfig to a
// Cloudflare client, the latter behind its namespace allow-list, checking the
// external name, comparing and late-initializing optional fields, and wiring
// a crossplane-runtime managed reconciler with safe-start support.
package reconciler

import (
	"context"
	"slices"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/event"
	"github.com/crossplane/crossplane-runtime/v2/pkg/feature"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/ratelimiter"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/crossplane/crossplane-runtime/v2/pkg/statemetrics"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apisv1alpha1 "github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
)

const (
	errNoProviderConfig = "no providerConfigRef is set"
	errDeleting         = "the managed resource is being deleted"
	errCopy             = "cannot copy the managed resource"
	errKind             = "providerConfigRef.kind must be ProviderConfig or ClusterProviderConfig"
	errGetPC            = "cannot get ProviderConfig"
	errGetCPC           = "cannot get ClusterProviderConfig"
	errNotAllowed       = "namespace %q is not in spec.allowedNamespaces of ClusterProviderConfig %q: managed resources here could change every zone its API token may edit"
	errTrackPCUsage     = "cannot track provider config usage"
	errNotSecret        = "the provider config's spec.credentials.source must be Secret"
	errGetSecret        = "cannot get the API token Secret of the provider config"
	errNoKey            = "the API token Secret %s/%s has no key %q"
	errNewClient        = "cannot use the API token of the provider config"
)

// A Tracker records that a managed resource uses its provider config.
type Tracker interface {
	Track(ctx context.Context, mg resource.ModernManaged) error
}

// tokenRef locates an API token: the value of a key of a Secret.
type tokenRef struct {
	namespace, name, key string
}

// NewClient returns a Cloudflare client with the API token of the provider
// config that mg references: a ProviderConfig of mg's namespace, whose Secret
// is in that namespace too, or a ClusterProviderConfig. Whoever can create
// these managed resources can change every zone the token may edit, so it
// refuses, before reading the token and before recording any usage, a
// managed resource whose namespace the ClusterProviderConfig does not allow.
func NewClient(ctx context.Context, kube client.Client, usage Tracker, s cloudflare.Settings, mg resource.ModernManaged) (*cloudflare.Client, error) {
	tr, err := tokenRefOf(ctx, kube, mg)
	if err != nil {
		return nil, err
	}
	if err := usage.Track(ctx, mg); err != nil {
		return nil, errors.Wrap(err, errTrackPCUsage)
	}
	sec := &corev1.Secret{}
	if err := kube.Get(ctx, types.NamespacedName{Namespace: tr.namespace, Name: tr.name}, sec); err != nil {
		return nil, errors.Wrap(err, errGetSecret)
	}
	token, ok := sec.Data[tr.key]
	if !ok {
		return nil, errors.Errorf(errNoKey, tr.namespace, tr.name, tr.key)
	}
	c, err := cloudflare.New(s, string(token))
	// The error never holds the token: New only says it is empty, or that
	// the settings are wrong.
	return c, errors.Wrap(err, errNewClient)
}

// tokenRefOf returns where the API token of the provider config that mg
// references is, once it has checked that mg may use that config.
func tokenRefOf(ctx context.Context, kube client.Client, mg resource.ModernManaged) (tokenRef, error) {
	ref := mg.GetProviderConfigReference()
	if ref == nil {
		return tokenRef{}, errors.New(errNoProviderConfig)
	}
	switch ref.Kind {
	case apisv1alpha1.ProviderConfigKind:
		pc := &apisv1alpha1.ProviderConfig{}
		if err := kube.Get(ctx, types.NamespacedName{Namespace: mg.GetNamespace(), Name: ref.Name}, pc); err != nil {
			return tokenRef{}, errors.Wrap(err, errGetPC)
		}
		cd := pc.Spec.Credentials
		if cd.Source != xpv2.CredentialsSourceSecret {
			return tokenRef{}, errors.New(errNotSecret)
		}
		// The Secret is always the ProviderConfig's neighbour: a
		// ProviderConfig cannot read a token from another namespace.
		return tokenRef{namespace: pc.GetNamespace(), name: cd.SecretRef.Name, key: cd.SecretRef.Key}, nil
	case apisv1alpha1.ClusterProviderConfigKind:
		cpc := &apisv1alpha1.ClusterProviderConfig{}
		if err := kube.Get(ctx, types.NamespacedName{Name: ref.Name}, cpc); err != nil {
			return tokenRef{}, errors.Wrap(err, errGetCPC)
		}
		if !slices.Contains(cpc.Spec.AllowedNamespaces, mg.GetNamespace()) {
			return tokenRef{}, errors.Errorf(errNotAllowed, mg.GetNamespace(), cpc.GetName())
		}
		cd := cpc.Spec.Credentials
		if cd.Source != xpv2.CredentialsSourceSecret {
			return tokenRef{}, errors.New(errNotSecret)
		}
		return tokenRef{namespace: cd.SecretRef.Namespace, name: cd.SecretRef.Name, key: cd.SecretRef.Key}, nil
	default:
		return tokenRef{}, errors.New(errKind)
	}
}

// A Connector produces the external client of one managed resource kind.
type Connector[T resource.ModernManaged] struct {
	Kube     client.Client
	Usage    Tracker
	Settings cloudflare.Settings
	// External builds the kind's external client from a Cloudflare client.
	External func(c *cloudflare.Client) managed.TypedExternalClient[T]
	// Deletes is whether deleting a managed resource of the kind deletes
	// something in Cloudflare. The managed reconciler connects to a
	// managed resource that is being deleted only when its management
	// policies include Delete.
	Deletes bool
}

// Connect resolves the managed resource's provider config to a Cloudflare
// client. A managed resource of a kind whose deletion changes nothing in
// Cloudflare gets, while it is being deleted, a client that reads no
// credentials and never calls Cloudflare, so that its deletion finishes even
// when its provider config, the Secret or the token is already gone.
func (c *Connector[T]) Connect(ctx context.Context, mg T) (managed.TypedExternalClient[T], error) {
	if meta.WasDeleted(mg) && !c.Deletes {
		return deleting[T]{}, nil
	}
	cc, err := NewClient(ctx, c.Kube, c.Usage, c.Settings, mg)
	if err != nil {
		return nil, err
	}
	return c.External(cc), nil
}

// A Kind describes one managed resource kind to reconcile.
type Kind struct {
	GroupKind string
	GVK       schema.GroupVersionKind
	Object    client.Object
	List      resource.ManagedList
	// Options are added to the managed reconciler's defaults; they must
	// include the kind's external connector.
	Options []managed.ReconcilerOption
}

// SetupGated adds a controller for the kind once its CRD is established.
func SetupGated(mgr ctrl.Manager, o controller.Options, k Kind) error {
	o.Gate.Register(func() {
		if err := Setup(mgr, o, k); err != nil {
			panic(errors.Wrapf(err, "cannot setup %s controller", k.GroupKind))
		}
	}, k.GVK)
	return nil
}

// Setup adds a controller that reconciles the kind's managed resources.
func Setup(mgr ctrl.Manager, o controller.Options, k Kind) error {
	name := managed.ControllerName(k.GroupKind)

	opts := []managed.ReconcilerOption{
		managed.WithLogger(o.Logger.WithValues("controller", name)),
		managed.WithPollInterval(o.PollInterval),
		// The external name is a name the spec holds, such as the zone,
		// setting, bucket or token name, which Create sets from the spec,
		// or a DNS record's ID, which Create or adoption records; never
		// the resource name, so the default name-as-external-name
		// initializer is replaced with none.
		managed.WithInitializers(),
		managed.WithFinalizer(NewFinalizer(mgr.GetClient())),
		// A create whose answer was lost is safe to retry: Observe finds
		// the object by the name in the spec, and a DNS record without an
		// ID by its name and type, refusing to guess between several, so a
		// retry adopts what the lost create made instead of making a
		// second one.
		managed.WithDeterministicExternalName(true),
		managed.WithRecorder(event.NewAPIRecorder(mgr.GetEventRecorderFor(name))), //nolint:staticcheck // Crossplane still uses the old events API, see https://github.com/crossplane/crossplane/issues/7152
	}
	opts = append(opts, k.Options...)

	if o.Features.Enabled(feature.EnableBetaManagementPolicies) {
		opts = append(opts, managed.WithManagementPolicies())
	}
	if o.Features.Enabled(feature.EnableAlphaChangeLogs) {
		opts = append(opts, managed.WithChangeLogger(o.ChangeLogOptions.ChangeLogger))
	}
	if o.MetricOptions != nil {
		opts = append(opts, managed.WithMetricRecorder(o.MetricOptions.MRMetrics))
	}
	if o.MetricOptions != nil && o.MetricOptions.MRStateMetrics != nil {
		stateMetricsRecorder := statemetrics.NewMRStateRecorder(
			mgr.GetClient(), o.Logger, o.MetricOptions.MRStateMetrics, k.List, o.MetricOptions.PollStateMetricInterval,
		)
		if err := mgr.Add(stateMetricsRecorder); err != nil {
			return errors.Wrapf(err, "cannot register MR state metrics recorder for %s", k.GroupKind)
		}
	}

	r := managed.NewReconciler(mgr, resource.ManagedKind(k.GVK), opts...)

	return ctrl.NewControllerManagedBy(mgr).
		Named(name).
		WithOptions(o.ForControllerRuntime()).
		WithEventFilter(resource.DesiredStateChanged()).
		For(k.Object).
		Complete(ratelimiter.NewReconciler(name, r, o.GlobalRateLimiter))
}

// NewFinalizer returns the finalizer of managed resources. Unlike the default
// one, it keeps the status that Observe set.
func NewFinalizer(kube client.Client) resource.Finalizer {
	return finalizer{resource.NewAPIFinalizer(kube, managed.FinalizerName)}
}

// finalizer adds the finalizer to a copy of the managed resource. The API
// server's answer to an update holds the stored status, which would replace the
// one that Observe just set and that is not stored yet. An existing resource could
// then show no Ready condition until the next poll.
type finalizer struct{ resource.Finalizer }

func (f finalizer) AddFinalizer(ctx context.Context, obj resource.Object) error {
	updated, ok := obj.DeepCopyObject().(resource.Object)
	if !ok {
		return errors.New(errCopy)
	}
	if err := f.Finalizer.AddFinalizer(ctx, updated); err != nil {
		return err
	}
	obj.SetFinalizers(updated.GetFinalizers())
	obj.SetResourceVersion(updated.GetResourceVersion())
	return nil
}

// NewUsageTracker returns the ProviderConfigUsage tracker of this provider.
func NewUsageTracker(kube client.Client) *resource.ProviderConfigUsageTracker {
	return resource.NewProviderConfigUsageTracker(kube, &apisv1alpha1.ProviderConfigUsage{})
}

// deleting is the external client of a managed resource that is being
// deleted. It reports the external resource gone, so the managed reconciler
// removes the finalizer at once, and it never calls Cloudflare.
type deleting[T resource.ModernManaged] struct{}

func (deleting[T]) Observe(context.Context, T) (managed.ExternalObservation, error) {
	return managed.ExternalObservation{}, nil
}

func (deleting[T]) Create(context.Context, T) (managed.ExternalCreation, error) {
	return managed.ExternalCreation{}, errors.New(errDeleting)
}

func (deleting[T]) Update(context.Context, T) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.New(errDeleting)
}

func (deleting[T]) Delete(context.Context, T) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (deleting[T]) Disconnect(context.Context) error { return nil }
