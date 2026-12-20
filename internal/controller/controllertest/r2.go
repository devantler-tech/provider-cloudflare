// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package controllertest

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

// BucketClient starts the fake API with an optional bucket in the default jurisdiction.
func BucketClient(t *testing.T, name string, exists bool) (*cloudflaretest.Server, *cloudflare.Client, *cloudflaretest.Bucket) {
	t.Helper()
	srv, c := Client(t)
	var bucket *cloudflaretest.Bucket
	if exists {
		bucket = srv.AddBucket(name, "default")
	}
	return srv, c, bucket
}

// CheckWrongBucketExternalName verifies observation rejects a mismatched bucket name.
func CheckWrongBucketExternalName[T resource.Managed](t *testing.T, bucketName string, external func(*cloudflare.Client) managed.TypedExternalClient[T], cr T) {
	t.Helper()
	_, c, _ := BucketClient(t, bucketName, true)
	meta.SetExternalName(cr, "other")
	if _, err := external(c).Observe(context.Background(), cr); err == nil {
		t.Error("Observe() accepted an external name that is not the bucket name")
	}
}

// CheckBucketRules verifies observation compares the expected R2 rules without making writes.
func CheckBucketRules[T resource.Managed](t *testing.T, srv *cloudflaretest.Server, e managed.TypedExternalClient[T], cr T, exists, upToDate bool) {
	t.Helper()
	obs := Observe(t, e, cr)
	diff := ""
	if exists && !upToDate {
		diff = "rules"
	}
	CheckObservation(t, obs, exists, upToDate, diff)
	CheckNoWrites(t, srv, "Observe")
}

// CheckBucketRuleStatus checks the observed rule IDs and readiness.
func CheckBucketRuleStatus(t *testing.T, cr resource.Managed, ids []string, want ...string) {
	t.Helper()
	if diff := cmp.Diff(want, ids); diff != "" {
		t.Errorf("status.atProvider.ruleIds: -want, +got:\n%s", diff)
	}
	CheckReady(t, cr)
}

// CreateBucketSubresource requires successful creation and checks the external name.
func CreateBucketSubresource[T resource.Managed](t *testing.T, e managed.TypedExternalClient[T], cr T, bucketName string) {
	t.Helper()
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if name := meta.GetExternalName(cr); name != bucketName {
		t.Errorf("Create() set external name %q, want %q", name, bucketName)
	}
}

// DeleteBucketRules checks that deleting the resource clears the bucket's rules.
func DeleteBucketRules[T resource.Managed](t *testing.T, srv *cloudflaretest.Server, path string, e managed.TypedExternalClient[T], cr T) {
	t.Helper()
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	CheckPutBodies(t, srv, path, "{\"rules\":[]}\n")
	if obs, err := e.Observe(context.Background(), cr); err != nil || obs.ResourceExists {
		t.Errorf("Observe() after Delete() = %+v, %v; want gone", obs, err)
	}
}

// CheckPutBodies compares the exact request bodies in the order received.
func CheckPutBodies(t *testing.T, srv *cloudflaretest.Server, path string, want ...string) {
	t.Helper()
	requests := srv.RequestsTo(http.MethodPut, path)
	bodies := make([]string, len(requests))
	for i, req := range requests {
		bodies[i] = req.Body
	}
	if !slices.Equal(bodies, want) {
		t.Fatalf("PUT %s sent %q, want %q", path, bodies, want)
	}
}

// CheckBucketRuleWrites verifies the exact rule writes and observes the resulting rules.
func CheckBucketRuleWrites[T resource.Managed](t *testing.T, srv *cloudflaretest.Server, path string, e managed.TypedExternalClient[T], cr T, want []string) {
	t.Helper()
	CheckPutBodies(t, srv, path, want...)
	if obs, err := e.Observe(context.Background(), cr); err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe() after Update() = %+v, %v; want up to date", obs, err)
	}
}

// CheckAccountIDRedaction checks an error and object and exercises the detection control.
func CheckAccountIDRedaction(t *testing.T, cr resource.Managed, err error, unredacted string) {
	t.Helper()
	if leaks := Leaks(t, cr, err, cloudflaretest.AccountID); len(leaks) != 0 {
		t.Errorf("Operation leaked %v: %v", leaks, err)
	}
	if leaks := Leaks(t, cr, errors.New(unredacted), cloudflaretest.AccountID); len(leaks) != 1 {
		t.Errorf("Leaks() found %v in %q, want the account ID", leaks, unredacted)
	}
}
