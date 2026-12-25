// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

const bucket = "backups"

// bucketsPath is the fake's path of the account's buckets.
const bucketsPath = cloudflaretest.Prefix + "/accounts/" + cloudflaretest.AccountID + "/r2/buckets"

// containsAny reports whether s holds any of subs.
func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestBuckets(t *testing.T) {
	srv, c := newClient(t)
	ctx := context.Background()

	if _, err := c.GetBucket(ctx, bucket, "eu"); !IsNotFound(err) {
		t.Fatalf("GetBucket() of a missing bucket: err = %v, want a 404", err)
	}
	b, err := c.CreateBucket(ctx, bucket, "eu", "weur", "InfrequentAccess")
	if err != nil {
		t.Fatal(err)
	}
	want := &Bucket{Name: bucket, Location: "WEUR", StorageClass: "InfrequentAccess", CreationDate: "2026-01-02T03:04:05.678Z"}
	if diff := cmp.Diff(want, b); diff != "" {
		t.Errorf("CreateBucket(): -want, +got:\n%s", diff)
	}
	post := srv.RequestsTo(http.MethodPost, bucketsPath)[0]
	if post.Header.Get("cf-r2-jurisdiction") != "eu" || post.Body != `{"name":"backups","locationHint":"weur","storageClass":"InfrequentAccess"}`+"\n" {
		t.Errorf("CreateBucket() sent jurisdiction %q and body %q", post.Header.Get("cf-r2-jurisdiction"), post.Body)
	}
	if _, err := c.GetBucket(ctx, bucket, JurisdictionDefault); !IsNotFound(err) {
		t.Errorf("GetBucket() in another jurisdiction: err = %v, want a 404", err)
	}
	if got, err := c.GetBucket(ctx, bucket, "eu"); err != nil || got.StorageClass != "InfrequentAccess" {
		t.Errorf("GetBucket() = %+v, %v", got, err)
	}
	if got, err := c.SetBucketStorageClass(ctx, bucket, "eu", "Standard"); err != nil || got.StorageClass != "Standard" {
		t.Errorf("SetBucketStorageClass() = %+v, %v", got, err)
	}
	patch := srv.RequestsTo(http.MethodPatch, bucketsPath)[0]
	if patch.Header.Get("cf-r2-storage-class") != "Standard" || patch.Body != "" {
		t.Errorf("SetBucketStorageClass() sent class %q and body %q, want the header alone", patch.Header.Get("cf-r2-storage-class"), patch.Body)
	}

	srv.Lock()
	srv.Buckets[cloudflaretest.BucketKey{Jurisdiction: "eu", Name: bucket}].Objects = 1
	srv.Unlock()
	err = c.DeleteBucket(ctx, bucket, "eu")
	if statusOf(err) != http.StatusConflict || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("DeleteBucket() of a bucket with objects: err = %v, want Cloudflare's 409", err)
	}
	srv.Lock()
	srv.Buckets[cloudflaretest.BucketKey{Jurisdiction: "eu", Name: bucket}].Objects = 0
	srv.Unlock()
	if err := c.DeleteBucket(ctx, bucket, "eu"); err != nil {
		t.Fatal(err)
	}
	if len(srv.Buckets) != 0 {
		t.Errorf("DeleteBucket() left %d buckets", len(srv.Buckets))
	}
}

func TestDefaultJurisdictionSendsNoHeader(t *testing.T) {
	srv, c := newClient(t)
	srv.AddBucket(bucket, JurisdictionDefault)
	for _, j := range []string{"", JurisdictionDefault} {
		if _, err := c.GetBucket(context.Background(), bucket, j); err != nil {
			t.Fatalf("GetBucket(%q): %v", j, err)
		}
	}
	for _, r := range srv.RequestsTo(http.MethodGet, bucketsPath) {
		if v, ok := r.Header["Cf-R2-Jurisdiction"]; ok {
			t.Errorf("a request in the default jurisdiction sent the header %q", v)
		}
	}
}

func TestBucketLock(t *testing.T) {
	srv, c := newClient(t)
	srv.AddBucket(bucket, JurisdictionDefault)
	ctx := context.Background()
	if rules, err := c.GetBucketLock(ctx, bucket, ""); err != nil || len(rules) != 0 {
		t.Fatalf("GetBucketLock() of a new bucket = %+v, %v; want no rules", rules, err)
	}
	date := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	want := []LockRule{
		{ID: "keep-30d", Enabled: true, Prefix: "db/", Condition: LockCondition{Type: "Age", MaxAgeSeconds: ptr.To[int64](2592000)}},
		{ID: "until-2030", Enabled: false, Condition: LockCondition{Type: "Date", Date: &date}},
		{ID: "forever", Enabled: true, Condition: LockCondition{Type: "Indefinite"}},
	}
	if err := c.PutBucketLock(ctx, bucket, "", want); err != nil {
		t.Fatal(err)
	}
	got, err := c.GetBucketLock(ctx, bucket, "")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got, cmp.Transformer("sort", sortedByID[LockRule])); diff != "" {
		t.Errorf("GetBucketLock(): -want, +got:\n%s", diff)
	}
	if err := c.PutBucketLock(ctx, bucket, "", nil); err != nil {
		t.Fatal(err)
	}
	puts := srv.RequestsTo(http.MethodPut, bucketsPath+"/"+bucket+"/lock")
	if body := puts[len(puts)-1].Body; body != `{"rules":[]}`+"\n" {
		t.Errorf("PutBucketLock(nil) sent %q, want an empty rule list", body)
	}
	if _, err := c.GetBucketLock(ctx, "missing", ""); !IsNotFound(err) {
		t.Errorf("GetBucketLock() of a missing bucket: err = %v, want a 404", err)
	}
}

// sortedByID returns rules sorted by their ID, for comparing them in any
// order.
func sortedByID[T interface{ LockRule | LifecycleRule }](rules []T) map[string]T {
	out := map[string]T{}
	for _, r := range rules {
		switch v := any(r).(type) {
		case LockRule:
			out[v.ID] = r
		case LifecycleRule:
			out[v.ID] = r
		}
	}
	return out
}

func TestBucketLifecycle(t *testing.T) {
	srv, c := newClient(t)
	srv.AddBucket(bucket, JurisdictionDefault)
	ctx := context.Background()
	got, err := c.GetBucketLifecycle(ctx, bucket, "")
	if err != nil || len(got) != 1 || got[0].AbortMultipartUploadsTransition == nil {
		t.Fatalf("GetBucketLifecycle() of a new bucket = %+v, %v; want Cloudflare's default rule", got, err)
	}
	date := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	want := []LifecycleRule{
		{
			ID: "expire", Enabled: true, Conditions: LifecycleRuleConditions{Prefix: "logs/"},
			DeleteObjectsTransition: &LifecycleTransition{Condition: LifecycleCondition{Type: "Age", MaxAge: ptr.To[int64](86400)}},
			StorageClassTransitions: []LifecycleStorageClassTransition{
				{Condition: LifecycleCondition{Type: "Date", Date: &date}, StorageClass: "InfrequentAccess"},
			},
		},
		{ID: "all", Enabled: false},
	}
	if err := c.PutBucketLifecycle(ctx, bucket, "", want); err != nil {
		t.Fatal(err)
	}
	put := srv.RequestsTo(http.MethodPut, bucketsPath+"/"+bucket+"/lifecycle")[0]
	var body struct {
		Rules []map[string]any `json:"rules"`
	}
	if err := json.Unmarshal([]byte(put.Body), &body); err != nil {
		t.Fatal(err)
	}
	if conditions, ok := body.Rules[1]["conditions"].(map[string]any); !ok || conditions["prefix"] != "" {
		t.Errorf("PutBucketLifecycle() sent conditions %v, want the required prefix even when empty", body.Rules[1]["conditions"])
	}
	got, err = c.GetBucketLifecycle(ctx, bucket, "")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got, cmp.Transformer("sort", sortedByID[LifecycleRule])); diff != "" {
		t.Errorf("GetBucketLifecycle(): -want, +got:\n%s", diff)
	}
}

func TestManagedDomain(t *testing.T) {
	srv, c := newClient(t)
	b := srv.AddBucket(bucket, JurisdictionDefault)
	ctx := context.Background()
	if on, err := c.GetManagedDomain(ctx, bucket, ""); err != nil || on {
		t.Fatalf("GetManagedDomain() = %t, %v; want off", on, err)
	}
	if on, err := c.SetManagedDomain(ctx, bucket, "", true); err != nil || !on {
		t.Fatalf("SetManagedDomain(true) = %t, %v", on, err)
	}
	if body := srv.RequestsTo(http.MethodPut, bucketsPath+"/"+bucket+"/domains/managed")[0].Body; body != `{"enabled":true}`+"\n" {
		t.Errorf("SetManagedDomain() sent %q", body)
	}
	if !b.ManagedDomain {
		t.Error("SetManagedDomain(true) left public access off")
	}
}

// TestBucketDecidesWhetherItIsMissing proves that after a 404 with an unknown
// code the bucket itself decides whether it is missing. Otherwise a lock, a
// lifecycle or a managed domain of a missing bucket could never be deleted.
func TestBucketDecidesWhetherItIsMissing(t *testing.T) {
	for sub, get := range map[string]func(*Client) error{
		"/lock":            func(c *Client) error { _, err := c.GetBucketLock(context.Background(), bucket, "eu"); return err },
		"/lifecycle":       func(c *Client) error { _, err := c.GetBucketLifecycle(context.Background(), bucket, "eu"); return err },
		"/domains/managed": func(c *Client) error { _, err := c.GetManagedDomain(context.Background(), bucket, "eu"); return err },
	} {
		for name, exists := range map[string]bool{"Exists": true, "Missing": false} {
			t.Run(name+sub, func(t *testing.T) {
				srv, c := newClient(t)
				if exists {
					srv.AddBucket(bucket, "eu")
				}
				srv.Fail(http.MethodGet, bucketsPath+"/"+bucket+sub, http.StatusNotFound, 12345, "Not found.")
				if err := get(c); err == nil || IsNotFound(err) == exists {
					t.Errorf("error = %v, want missing %t", err, !exists)
				}
			})
		}
	}
}

func TestR2ErrorsAreSanitized(t *testing.T) {
	srv, c := newClient(t)
	b := srv.AddBucket(bucket, JurisdictionDefault)
	path := bucketsPath + "/" + bucket + "/lock"
	srv.Fail(http.MethodGet, path, http.StatusForbidden, 10000, "Could not route to "+path+" for bucket "+b.ID)
	_, err := c.GetBucketLock(context.Background(), bucket, "")
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("GetBucketLock(): err = %v, want the 403", err)
	}
	if containsAny(err.Error(), cloudflaretest.AccountID, b.ID, cloudflaretest.Token) {
		t.Errorf("error %q repeats an ID or the token", err)
	}
	// Negative control: the check finds an ID that is there.
	if !containsAny("route to "+path, cloudflaretest.AccountID) {
		t.Error("containsAny misses the account ID")
	}
}
