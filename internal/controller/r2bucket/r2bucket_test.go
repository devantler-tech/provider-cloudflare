// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package r2bucket

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
)

const (
	bucketName  = "backups"
	eu          = "eu"
	bucketsPath = cloudflaretest.Prefix + "/accounts/" + cloudflaretest.AccountID + "/r2/buckets"
)

func newCR(p v1alpha1.R2BucketParameters) *v1alpha1.R2Bucket {
	p.Name = bucketName
	if p.Jurisdiction == "" {
		p.Jurisdiction = eu
	}
	return &v1alpha1.R2Bucket{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "backups"},
		Spec:       v1alpha1.R2BucketSpec{ForProvider: p},
	}
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		exists       bool
		p            v1alpha1.R2BucketParameters
		wantUpToDate bool
		wantDiff     string
	}{
		"Missing":             {},
		"Adopted":             {exists: true, wantUpToDate: true},
		"LocationHintIgnored": {exists: true, p: v1alpha1.R2BucketParameters{LocationHint: ptr.To("apac")}, wantUpToDate: true},
		"StorageClassMatches": {exists: true, p: v1alpha1.R2BucketParameters{StorageClass: ptr.To("Standard")}, wantUpToDate: true},
		"StorageClassDrifted": {exists: true, p: v1alpha1.R2BucketParameters{StorageClass: ptr.To("InfrequentAccess")}, wantDiff: "storageClass"},
		"OtherJurisdiction":   {exists: true, p: v1alpha1.R2BucketParameters{Jurisdiction: "default"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			if tc.exists {
				srv.AddBucket(bucketName, eu)
			}
			cr := newCR(tc.p)
			controllertest.WithoutLateInitialize(cr)
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			wantExists := tc.exists && cr.Spec.ForProvider.Jurisdiction == eu
			if obs.ResourceExists != wantExists || obs.ResourceUpToDate != tc.wantUpToDate || obs.Diff != tc.wantDiff || obs.ResourceLateInitialized {
				t.Fatalf("Observe() = %+v, want exists %t, up to date %t, diff %q", obs, wantExists, tc.wantUpToDate, tc.wantDiff)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			if !wantExists {
				return
			}
			want := v1alpha1.R2BucketObservation{Location: "ENAM", StorageClass: "Standard", CreationDate: "2026-01-02T03:04:05.678Z"}
			if diff := cmp.Diff(want, cr.Status.AtProvider); diff != "" {
				t.Errorf("status.atProvider: -want, +got:\n%s", diff)
			}
			if cr.GetCondition(xpv2.TypeReady).Reason != xpv2.ReasonAvailable {
				t.Errorf("Ready condition = %+v, want Available", cr.GetCondition(xpv2.TypeReady))
			}
		})
	}
}

func TestObserveLateInitializes(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, eu)
	cr := newCR(v1alpha1.R2BucketParameters{})
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if !obs.ResourceLateInitialized || !obs.ResourceUpToDate || cr.Spec.ForProvider.StorageClass == nil || *cr.Spec.ForProvider.StorageClass != "Standard" {
		t.Errorf("Observe() = %+v with storage class %v, want it late-initialized to Standard", obs, cr.Spec.ForProvider.StorageClass)
	}
	cr = newCR(v1alpha1.R2BucketParameters{})
	controllertest.Only(cr, xpv2.ManagementActionObserve)
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || obs.ResourceLateInitialized || cr.Spec.ForProvider.StorageClass != nil {
		t.Errorf("Observe() with only Observe = %+v, %v; want the spec left alone", obs, err)
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, eu)
	cr := newCR(v1alpha1.R2BucketParameters{})
	meta.SetExternalName(cr, "other")
	if _, err := NewExternal(c).Observe(context.Background(), cr); err == nil || strings.Contains(err.Error(), `"other"`) {
		t.Errorf("Observe() = %v, want an error that does not repeat the annotation", err)
	}
}

func TestObserveDeleted(t *testing.T) {
	for _, exists := range []bool{true, false} {
		srv, c := controllertest.Client(t)
		if exists {
			srv.AddBucket(bucketName, eu)
		}
		cr := newCR(v1alpha1.R2BucketParameters{StorageClass: ptr.To("InfrequentAccess")})
		cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
		obs, err := NewExternal(c).Observe(context.Background(), cr)
		if err != nil || obs.ResourceExists != exists {
			t.Errorf("Observe() of a deleting R2Bucket with a bucket %t = %+v, %v", exists, obs, err)
		}
	}
}

func TestCreate(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := newCR(v1alpha1.R2BucketParameters{LocationHint: ptr.To("weur"), StorageClass: ptr.To("InfrequentAccess")})
	if _, err := NewExternal(c).Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	b := srv.Buckets[cloudflaretest.BucketKey{Jurisdiction: eu, Name: bucketName}]
	if b == nil || b.Location != "WEUR" || b.StorageClass != "InfrequentAccess" {
		t.Fatalf("Create() made %+v", b)
	}
	if meta.GetExternalName(cr) != bucketName || cr.Status.AtProvider.Location != "WEUR" {
		t.Errorf("Create() set external name %q and status %+v", meta.GetExternalName(cr), cr.Status.AtProvider)
	}
	// Creating it again fails, so the provider never makes a second bucket.
	if _, err := NewExternal(c).Create(context.Background(), cr); err == nil {
		t.Error("a second Create() succeeded")
	}
}

func TestUpdate(t *testing.T) {
	cases := map[string]struct {
		class     *string
		wantClass string
	}{
		"ChangesTheStorageClass": {class: ptr.To("InfrequentAccess"), wantClass: "InfrequentAccess"},
		"LateInitializedNothing": {},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			srv.AddBucket(bucketName, eu)
			cr := newCR(v1alpha1.R2BucketParameters{StorageClass: tc.class})
			e := NewExternal(c)
			if _, err := e.Observe(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			if _, err := e.Update(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			patches := srv.RequestsTo(http.MethodPatch, bucketsPath)
			if tc.wantClass == "" {
				if len(patches) != 0 {
					t.Errorf("Update() sent %+v", patches)
				}
				return
			}
			if len(patches) != 1 || patches[0].Header.Get("cf-r2-storage-class") != tc.wantClass || patches[0].Header.Get("cf-r2-jurisdiction") != eu {
				t.Fatalf("Update() sent %+v", patches)
			}
			if cr.Status.AtProvider.StorageClass != tc.wantClass {
				t.Errorf("status.atProvider.storageClass = %q", cr.Status.AtProvider.StorageClass)
			}
		})
	}
}

func TestDelete(t *testing.T) {
	srv, c := controllertest.Client(t)
	b := srv.AddBucket(bucketName, eu)
	srv.Lock()
	b.Objects = 3
	srv.Unlock()
	cr := newCR(v1alpha1.R2BucketParameters{})
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	e := NewExternal(c)
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	_, err := e.Delete(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "not empty") || !strings.Contains(err.Error(), "409") {
		t.Fatalf("Delete() of a bucket with objects: err = %v, want Cloudflare's answer", err)
	}
	srv.Lock()
	b.Objects = 0
	srv.Unlock()
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if len(srv.Buckets) != 0 {
		t.Errorf("Delete() left %d buckets", len(srv.Buckets))
	}
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || obs.ResourceExists {
		t.Errorf("Observe() after Delete() = %+v, %v", obs, err)
	}
}

// TestIDsNeverLeak proves that neither the account ID nor the bucket ID
// reaches the R2Bucket or an error, even when Cloudflare repeats them, and
// that the check would see them.
func TestIDsNeverLeak(t *testing.T) {
	srv, c := controllertest.Client(t)
	b := srv.AddBucket(bucketName, eu)
	msg := "Could not route to " + bucketsPath + "/" + bucketName + " (bucket " + b.ID + ")"
	srv.Fail(http.MethodGet, bucketsPath+"/"+bucketName, http.StatusBadRequest, 7003, msg)
	cr := newCR(v1alpha1.R2BucketParameters{})
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil {
		t.Fatal("Observe() succeeded, want Cloudflare's 400")
	}
	if leaks := controllertest.Leaks(t, cr, err, cloudflaretest.AccountID, b.ID); len(leaks) != 0 {
		t.Errorf("Observe() leaked %v: %v", leaks, err)
	}
	if _, err := NewExternal(c).Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if leaks := controllertest.Leaks(t, cr, nil, cloudflaretest.AccountID, b.ID); len(leaks) != 0 {
		t.Errorf("the R2Bucket holds %v", leaks)
	}
	// Negative control: the check finds the IDs where they are.
	if leaks := controllertest.Leaks(t, cr, errors.New(msg), cloudflaretest.AccountID, b.ID); len(leaks) != 2 {
		t.Errorf("Leaks() found %v in %q, want both IDs", leaks, msg)
	}
}
