// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package r2manageddomain

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
)

const (
	bucketName = "public"
	domainPath = cloudflaretest.Prefix + "/accounts/" + cloudflaretest.AccountID + "/r2/buckets/" + bucketName + "/domains/managed"
)

func newCR(enabled bool) *v1alpha1.R2ManagedDomain {
	return &v1alpha1.R2ManagedDomain{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "public"},
		Spec: v1alpha1.R2ManagedDomainSpec{ForProvider: v1alpha1.R2ManagedDomainParameters{
			R2BucketReference: v1alpha1.R2BucketReference{BucketName: bucketName, Jurisdiction: "default"},
			Enabled:           enabled,
		}},
	}
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		bucket, live, want bool
		wantUpToDate       bool
	}{
		"NoBucket": {want: true},
		"BothOff":  {bucket: true, wantUpToDate: true},
		"BothOn":   {bucket: true, live: true, want: true, wantUpToDate: true},
		"WantOn":   {bucket: true, want: true},
		"WantOff":  {bucket: true, live: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c, b := controllertest.BucketClient(t, bucketName, tc.bucket)
			if b != nil {
				srv.Lock()
				b.ManagedDomain = tc.live
				srv.Unlock()
			}
			cr := newCR(tc.want)
			obs := controllertest.Observe(t, NewExternal(c), cr)
			wantDiff := ""
			if tc.bucket && !tc.wantUpToDate {
				wantDiff = "enabled"
			}
			controllertest.CheckObservation(t, obs, tc.bucket, tc.wantUpToDate, wantDiff)
			controllertest.CheckNoWrites(t, srv, "Observe")
			if tc.bucket && (cr.Status.AtProvider.Enabled == nil || *cr.Status.AtProvider.Enabled != tc.live) {
				t.Errorf("status.atProvider.enabled = %v, want %t", cr.Status.AtProvider.Enabled, tc.live)
			}
			if tc.bucket {
				controllertest.CheckReady(t, cr)
			}
		})
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	controllertest.CheckWrongBucketExternalName(t, bucketName, NewExternal, newCR(true))
}

func TestObserveDeleted(t *testing.T) {
	for _, on := range []bool{true, false} {
		srv, c := controllertest.Client(t)
		b := srv.AddBucket(bucketName, "default")
		srv.Lock()
		b.ManagedDomain = on
		srv.Unlock()
		cr := newCR(true)
		cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
		if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || obs.ResourceExists != on {
			t.Errorf("Observe() of a deleting R2ManagedDomain, public %t = %+v, %v", on, obs, err)
		}
	}
}

func TestCreateUpdateAndDelete(t *testing.T) {
	srv, c := controllertest.Client(t)
	b := srv.AddBucket(bucketName, "default")
	cr := newCR(true)
	e := NewExternal(c)
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if !b.ManagedDomain || meta.GetExternalName(cr) != bucketName || !*cr.Status.AtProvider.Enabled {
		t.Fatalf("Create() left public access %t, external name %q", b.ManagedDomain, meta.GetExternalName(cr))
	}
	cr.Spec.ForProvider.Enabled = false
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	cr.Spec.ForProvider.Enabled = true
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	controllertest.CheckPutBodies(t, srv, domainPath, `{"enabled":true}`+"\n", `{"enabled":false}`+"\n", `{"enabled":false}`+"\n")
	if b.ManagedDomain {
		t.Error("Delete() left public access on")
	}
}

// TestDomainAndIDsNeverLeak proves that the r2.dev domain, the bucket ID and
// the account ID, which Cloudflare reports or repeats, never reach the
// R2ManagedDomain or an error, and that the check would see them.
func TestDomainAndIDsNeverLeak(t *testing.T) {
	srv, c := controllertest.Client(t)
	b := srv.AddBucket(bucketName, "default")
	domain := "pub-" + b.ID + ".r2.dev"
	cr := newCR(true)
	e := NewExternal(c)
	controllertest.ObserveThenUpdate(t, e, cr)
	if leaks := controllertest.Leaks(t, cr, nil, domain, b.ID, cloudflaretest.AccountID); len(leaks) != 0 {
		t.Errorf("the R2ManagedDomain holds %v", leaks)
	}
	msg := "Could not route to " + domainPath + " for " + domain
	srv.Fail(http.MethodPut, domainPath, http.StatusBadRequest, 7003, msg)
	_, err := e.Update(context.Background(), cr)
	if err == nil {
		t.Fatal("Update() succeeded, want Cloudflare's 400")
	}
	if leaks := controllertest.Leaks(t, cr, err, b.ID, cloudflaretest.AccountID); len(leaks) != 0 {
		t.Errorf("Update() leaked %v: %v", leaks, err)
	}
	// Negative control: the check finds the domain and IDs where they are.
	if leaks := controllertest.Leaks(t, cr, errors.New(msg), domain, cloudflaretest.AccountID); len(leaks) != 2 {
		t.Errorf("Leaks() found %v in %q, want the domain and the account ID", leaks, msg)
	}
}
