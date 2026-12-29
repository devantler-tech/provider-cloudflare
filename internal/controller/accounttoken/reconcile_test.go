// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package accounttoken

import (
	"context"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpfake "github.com/crossplane/crossplane-runtime/v2/pkg/resource/fake"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

type noUsage struct{}

func (noUsage) Track(context.Context, resource.ModernManaged) error { return nil }

// Disabled tokens remain synced under Observe. A token that disappears
// instead keeps its last Ready condition and loses Synced.
func TestReconcileObserveOnly(t *testing.T) {
	t.Run("WithoutDefinition", func(t *testing.T) { reconcileObserveOnly(t, false) })
	t.Run("WithDefinition", func(t *testing.T) { reconcileObserveOnly(t, true) })
}

func reconcileObserveOnly(t *testing.T, withDefinition bool) {
	t.Helper()
	ctx := context.Background()
	srv := cloudflaretest.New(t)
	id := srv.AddToken(tokenName, definition).ID

	cr := newCR()
	if !withDefinition {
		cr.Spec.ForProvider.DefinitionSecretRef = nil
	}
	cr.Spec.WriteConnectionSecretToReference = nil
	cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: v1alpha1.ProviderConfigKind, Name: "default"})
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve})
	pc := &v1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "default"},
		Spec: v1alpha1.ProviderConfigSpec{Credentials: v1alpha1.ProviderCredentials{
			Source:    xpv2.CredentialsSourceSecret,
			SecretRef: v1alpha1.LocalCredentialsSecretRef{Name: "cloudflare", Key: "token"},
		}},
	}
	credentials := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "cloudflare"},
		Data:       map[string][]byte{"token": []byte(cloudflaretest.Token)},
	}
	scheme := controllertest.Scheme(t)
	builder := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr, pc, credentials).WithStatusSubresource(cr)
	if withDefinition {
		builder.WithObjects(secret(definition))
	}
	kube := builder.Build()
	rec := managed.NewReconciler(&xpfake.Manager{Client: kube, Scheme: scheme, Logger: logr.Discard()},
		resource.ManagedKind(v1alpha1.AccountTokenGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.AccountToken](&reconciler.Connector[*v1alpha1.AccountToken]{
			Kube: kube, Usage: noUsage{}, Settings: cloudflare.Settings{BaseURL: srv.BaseURL()},
			External: func(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.AccountToken] {
				return NewExternal(c, kube)
			},
			Deletes: true,
		}),
		managed.WithInitializers(),
		managed.WithFinalizer(reconciler.NewFinalizer(kube)),
		managed.WithManagementPolicies(),
		managed.WithLogger(logging.NewNopLogger()),
	)
	const disabled = "disabled"
	observe := func(status string, wantSynced corev1.ConditionStatus) {
		t.Helper()
		if _, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(cr)}); err != nil {
			t.Fatalf("Reconcile() error = %v", err)
		}
		got := &v1alpha1.AccountToken{}
		if err := kube.Get(ctx, client.ObjectKeyFromObject(cr), got); err != nil {
			t.Fatal(err)
		}
		if c := got.GetCondition(xpv2.TypeSynced); c.Status != wantSynced {
			t.Errorf("Synced condition = %+v, want %s", c, wantSynced)
		}
		ready := got.GetCondition(xpv2.TypeReady)
		if status == disabled {
			if ready.Status != corev1.ConditionFalse || ready.Reason != xpv2.ReasonUnavailable || !strings.Contains(ready.Message, disabled) {
				t.Errorf("Ready condition = %+v, want Unavailable with a disabled message", ready)
			}
		} else if ready.Status != corev1.ConditionTrue || ready.Reason != xpv2.ReasonAvailable || ready.Message != "" {
			t.Errorf("Ready condition = %+v, want Available without a message", ready)
		}
		if s := got.Status.AtProvider; s.Status != status || s.ExpiresOn == nil {
			t.Errorf("status.atProvider = %+v, want the token's status and expiry", s)
		}
	}

	for _, status := range []string{"active", disabled, "active"} {
		srv.Lock()
		srv.Tokens[id].Status = status
		srv.Unlock()
		observe(status, corev1.ConditionTrue)
	}
	srv.Lock()
	delete(srv.Tokens, id)
	srv.Unlock()
	observe("active", corev1.ConditionFalse)
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("sent %+v, want no writes", w)
	}
}
