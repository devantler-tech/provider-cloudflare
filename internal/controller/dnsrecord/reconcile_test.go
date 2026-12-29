// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package dnsrecord

import (
	"context"
	"net/http"
	"strings"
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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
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
			kube, rec := recordReconciler(t, srv, cr)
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

func TestReconcileDeleteWaitsForZoneVisibility(t *testing.T) {
	srv := cloudflaretest.New(t)
	z := srv.AddZone(zoneName)
	record := srv.AddRecord(z, apex())
	cr := newCR(v1alpha1.DNSRecordParameters{})
	cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: v1alpha1.ProviderConfigKind, Name: "default"})
	controllertest.Only(cr, xpv2.ManagementActionAll)
	meta.SetExternalName(cr, record.ID)
	meta.AddFinalizer(cr, managed.FinalizerName)
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	kube, rec := recordReconciler(t, srv, cr)
	key := client.ObjectKeyFromObject(cr)
	run := func() {
		t.Helper()
		if _, err := rec.Reconcile(t.Context(), reconcile.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}

	// A temporary loss of Zone Read hides a zone that still holds the record.
	srv.Lock()
	delete(srv.Zones, z.ID)
	srv.Unlock()
	run()
	got := &v1alpha1.DNSRecord{}
	if err := kube.Get(t.Context(), key, got); err != nil || !meta.FinalizerExists(got, managed.FinalizerName) {
		t.Fatalf("deletion released the record without seeing its zone: %v", err)
	}
	if c := got.GetCondition(xpv2.TypeSynced); c.Status != corev1.ConditionFalse || !strings.Contains(c.Message, "Zone Read") {
		t.Errorf("Synced condition = %+v, want the zone visibility error", c)
	}
	controllertest.CheckNoWrites(t, srv, "Observe")

	srv.Lock()
	srv.Zones[z.ID] = z
	srv.Unlock()
	run() // The restored permission lets the provider delete the record.
	run() // Confirm the record is gone and release the finalizer.
	if !apierrors.IsNotFound(kube.Get(t.Context(), key, got)) || len(requestsTo(srv, http.MethodDelete, z)) != 1 {
		t.Error("restored access did not complete deletion with one DELETE")
	}
}

func recordReconciler(t *testing.T, srv *cloudflaretest.Server, cr *v1alpha1.DNSRecord) (client.Client, *managed.Reconciler) {
	t.Helper()
	scheme := controllertest.Scheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr, providerConfig(cr.Namespace), tokenSecret(cr.Namespace)).WithStatusSubresource(cr).Build()
	rec := managed.NewReconciler(&xpfake.Manager{Client: kube, Scheme: scheme, Logger: logr.Discard()},
		resource.ManagedKind(v1alpha1.DNSRecordGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.DNSRecord](&reconciler.Connector[*v1alpha1.DNSRecord]{
			Kube: kube, Usage: noUsage{}, Settings: cloudflare.Settings{BaseURL: srv.BaseURL()},
			External: NewExternal, Deletes: true,
		}),
		managed.WithInitializers(),
		managed.WithFinalizer(reconciler.NewFinalizer(kube)),
		managed.WithDeterministicExternalName(true),
		managed.WithManagementPolicies(),
		managed.WithLogger(logging.NewNopLogger()),
	)
	return kube, rec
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
