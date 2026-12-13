// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package dnsrecord

import (
	"context"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpfake "github.com/crossplane/crossplane-runtime/v2/pkg/resource/fake"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/go-logr/logr"
	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

type noUsage struct{}

func (noUsage) Track(context.Context, resource.ModernManaged) error { return nil }

// TestReconcileAdoptsWithoutChanging runs the managed reconciler, with the
// options the provider sets, on a DNSRecord without an external name whose
// record exists, as the apex CNAME that external-dns cannot manage does. The
// record must be adopted, its ID saved as the external name, and nothing
// written to Cloudflare. With the default policies the late-initialize update
// saves the ID; with Observe only, the update that adds the finalizer does.
func TestReconcileAdoptsWithoutChanging(t *testing.T) {
	cases := map[string]struct {
		policies xpv2.ManagementPolicies
	}{
		"DefaultPolicies": {policies: xpv2.ManagementPolicies{xpv2.ManagementActionAll}},
		"ObserveOnly":     {policies: xpv2.ManagementPolicies{xpv2.ManagementActionObserve}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := cloudflaretest.New(t)
			z := srv.AddZone(zoneName)
			r := srv.AddRecord(z, apex())
			srv.AddRecord(z, cloudflaretest.Record{Name: zoneName, Type: "MX", Content: mailHost, TTL: 1, Priority: ptr.To[int64](10)})

			cr := newCR(v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](1), Proxied: ptr.To(true), FlattenCNAME: ptr.To(false)})
			cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: v1alpha1.ProviderConfigKind, Name: "default"})
			// The CRD defaults the policies to *, which the fake client does
			// not; without any the reconciler pauses.
			cr.SetManagementPolicies(tc.policies)
			kube := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(cr, providerConfig(cr.Namespace), tokenSecret(cr.Namespace)).WithStatusSubresource(cr).Build()
			rec := managed.NewReconciler(&xpfake.Manager{Client: kube, Scheme: newScheme(t), Logger: logr.Discard()},
				resource.ManagedKind(v1alpha1.DNSRecordGroupVersionKind),
				managed.WithTypedExternalConnector[*v1alpha1.DNSRecord](&reconciler.Connector[*v1alpha1.DNSRecord]{
					Kube: kube, Usage: noUsage{}, Settings: cloudflare.Settings{BaseURL: srv.BaseURL()},
					External: NewExternal, Deletes: true,
				}),
				managed.WithInitializers(),
				managed.WithDeterministicExternalName(true),
				managed.WithManagementPolicies(),
				managed.WithLogger(logging.NewNopLogger()),
			)
			for range 3 {
				if _, err := rec.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(cr)}); err != nil {
					t.Fatalf("Reconcile() error = %v", err)
				}
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("adopting the record sent %+v", w)
			}
			got := &v1alpha1.DNSRecord{}
			if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), got); err != nil {
				t.Fatal(err)
			}
			if ext := meta.GetExternalName(got); ext != r.ID {
				t.Errorf("external name = %q, want the adopted record's ID", ext)
			}
			if c := got.GetCondition(xpv2.TypeReady); c.Reason != xpv2.ReasonAvailable {
				t.Errorf("Ready condition = %+v, want Available", c)
			}
			if c := got.GetCondition(xpv2.TypeSynced); c.Status != corev1.ConditionTrue {
				t.Errorf("Synced condition = %+v, want True", c)
			}
			want := v1alpha1.DNSRecordObservation{Content: target, TTL: ptr.To[int64](1), Proxied: ptr.To(true), FlattenCNAME: ptr.To(false)}
			if diff := cmp.Diff(want, got.Status.AtProvider); diff != "" {
				t.Errorf("status.atProvider: -want, +got:\n%s", diff)
			}
		})
	}
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func providerConfig(ns string) *v1alpha1.ProviderConfig {
	return &v1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "default"},
		Spec: v1alpha1.ProviderConfigSpec{
			Credentials: v1alpha1.ProviderCredentials{
				Source:    xpv2.CredentialsSourceSecret,
				SecretRef: v1alpha1.LocalCredentialsSecretRef{Name: "cloudflare", Key: "token"},
			},
		},
	}
}

func tokenSecret(ns string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "cloudflare"},
		Data:       map[string][]byte{"token": []byte(cloudflaretest.Token)},
	}
}
