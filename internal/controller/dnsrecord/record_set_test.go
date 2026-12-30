// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package dnsrecord

import (
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
)

func nameserverRecord(name, content string) *v1alpha1.DNSRecord {
	cr := newCR(v1alpha1.DNSRecordParameters{Type: "NS", Content: content})
	cr.Name = name
	cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: v1alpha1.ProviderConfigKind, Name: "default"})
	controllertest.Only(cr, xpv2.ManagementActionAll)
	return cr
}

func reconcileSetMember(t *testing.T, rec *managed.Reconciler, key client.ObjectKey) {
	t.Helper()
	if _, err := rec.Reconcile(t.Context(), reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
}

func TestRecordSetReconcilesEachNameserver(t *testing.T) {
	srv := cloudflaretest.New(t)
	z := srv.AddZone(zoneName)
	first := nameserverRecord("first-nameserver", "ns1.example.net")
	second := nameserverRecord("second-nameserver", "ns2.example.net")
	kube, rec := recordReconciler(t, srv, first)
	if err := kube.Create(t.Context(), second); err != nil {
		t.Fatal(err)
	}

	reconcileMember := func(cr *v1alpha1.DNSRecord) string {
		t.Helper()
		key := client.ObjectKeyFromObject(cr)
		for range 3 {
			reconcileSetMember(t, rec, key)
		}
		got := &v1alpha1.DNSRecord{}
		if err := kube.Get(t.Context(), key, got); err != nil {
			t.Fatal(err)
		}
		controllertest.CheckReady(t, got)
		if got.Status.AtProvider.Content != cr.Spec.ForProvider.Content {
			t.Errorf("%s observed %q, want %q", cr.Name, got.Status.AtProvider.Content, cr.Spec.ForProvider.Content)
		}
		return meta.GetExternalName(got)
	}

	firstID := reconcileMember(first)
	secondID := reconcileMember(second)
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("the two nameservers must save distinct record IDs; got %q and %q", firstID, secondID)
	}
	checkStable := func() {
		t.Helper()
		if got := reconcileMember(first); got != firstID {
			t.Errorf("the first nameserver changed its saved ID from %q to %q", firstID, got)
		}
		if got := reconcileMember(second); got != secondID {
			t.Errorf("the second nameserver changed its saved ID from %q to %q", secondID, got)
		}
		srv.Lock()
		defer srv.Unlock()
		if len(z.Records) != 2 {
			t.Fatalf("the zone has %d records, want two nameservers", len(z.Records))
		}
		for id, cr := range map[string]*v1alpha1.DNSRecord{firstID: first, secondID: second} {
			p := cr.Spec.ForProvider
			if record := z.Records[id]; record == nil || record.Content != p.Content || record.Name != p.Name || record.Type != p.Type {
				t.Fatalf("record %q = %+v, want the %s record for %s with content %s", id, record, p.Type, p.Name, p.Content)
			}
		}
	}
	checkStable()
	if writes := srv.Writes(); len(writes) != 2 || len(requestsTo(srv, http.MethodPost, z)) != 2 {
		t.Fatalf("initial reconciliation wrote %+v, want only two record creations", writes)
	}

	srv.Lock()
	z.Records[firstID].Content = "ns-drift.example.net"
	srv.Unlock()
	checkStable()
	patches := requestsTo(srv, http.MethodPatch, z)
	wantPath := cloudflaretest.Prefix + "/zones/" + z.ID + "/dns_records/" + firstID
	if len(patches) != 1 || patches[0].Path != wantPath || len(srv.Writes()) != 3 {
		t.Errorf("drift recovery sent %d patches and %d total writes, want one patch to the first nameserver's saved ID", len(patches), len(srv.Writes()))
	}
}

func TestRecordSetDeletionRequiresSavedID(t *testing.T) {
	for _, content := range []string{"ns1.example.net", "ns2.example.net"} {
		t.Run(content, func(t *testing.T) {
			srv := cloudflaretest.New(t)
			z := srv.AddZone(zoneName)
			live := srv.AddRecord(z, cloudflaretest.Record{Name: zoneName, Type: "NS", Content: content, TTL: 300})
			cr := nameserverRecord("deleting-nameserver", "ns1.example.net")
			meta.AddFinalizer(cr, managed.FinalizerName)
			cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
			kube, rec := recordReconciler(t, srv, cr)
			key := client.ObjectKeyFromObject(cr)
			reconcileSetMember(t, rec, key)
			controllertest.CheckNoWrites(t, srv, "reconciling deletion without an external name")
			got := &v1alpha1.DNSRecord{}
			if err := kube.Get(t.Context(), key, got); err != nil {
				t.Fatalf("deletion must wait for an explicit ID: %v", err)
			}
			if c := got.GetCondition(xpv2.TypeSynced); c.Status != corev1.ConditionFalse || !strings.Contains(c.Message, "crossplane.io/external-name") {
				t.Errorf("deletion condition = %+v, want the explicit-ID error", c)
			}
			if !meta.FinalizerExists(got, managed.FinalizerName) || meta.GetExternalName(got) != "" {
				t.Error("deletion must retain the finalizer and wait for an explicit ID")
			}
			srv.Lock()
			defer srv.Unlock()
			if survivor := z.Records[live.ID]; survivor == nil || survivor.Content != content || len(z.Records) != 1 {
				t.Errorf("deletion without a saved ID changed the set: %+v", z.Records)
			}
		})
	}
}
