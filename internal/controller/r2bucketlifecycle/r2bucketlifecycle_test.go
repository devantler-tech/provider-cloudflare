// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package r2bucketlifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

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
	bucketName    = "backups"
	lifecyclePath = cloudflaretest.Prefix + "/accounts/" + cloudflaretest.AccountID + "/r2/buckets/" + bucketName + "/lifecycle"
)

func newCR(rules ...v1alpha1.R2BucketLifecycleRule) *v1alpha1.R2BucketLifecycle {
	return &v1alpha1.R2BucketLifecycle{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "backups"},
		Spec: v1alpha1.R2BucketLifecycleSpec{ForProvider: v1alpha1.R2BucketLifecycleParameters{
			R2BucketReference: v1alpha1.R2BucketReference{BucketName: bucketName, Jurisdiction: "default"},
			Rules:             rules,
		}},
	}
}

func ageCondition(seconds int64) v1alpha1.R2BucketLifecycleCondition {
	return v1alpha1.R2BucketLifecycleCondition{Type: "Age", MaxAge: ptr.To(seconds)}
}

var (
	date = metav1.NewTime(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	// abort is the rule Cloudflare adds to new buckets.
	abort = v1alpha1.R2BucketLifecycleRule{
		ID: "Default Multipart Abort Rule", Enabled: true,
		AbortMultipartUploadsTransition: &v1alpha1.R2BucketLifecycleAbortTransition{Condition: ageCondition(604800)},
	}
	expire = v1alpha1.R2BucketLifecycleRule{
		ID: "expire-logs", Enabled: true, Conditions: v1alpha1.R2BucketLifecycleRuleConditions{Prefix: "logs/"},
		DeleteObjectsTransition: &v1alpha1.R2BucketLifecycleTransition{Condition: ageCondition(2592000)},
		StorageClassTransitions: []v1alpha1.R2BucketLifecycleStorageClassTransition{
			{Condition: ageCondition(86400), StorageClass: "InfrequentAccess"},
			{Condition: v1alpha1.R2BucketLifecycleCondition{Type: "Date", Date: &date}, StorageClass: "InfrequentAccess"},
		},
	}
)

// liveExpire is expire as Cloudflare reports it: its transitions in another
// order and its date in another format.
const liveExpire = `{"id":"expire-logs","enabled":true,"conditions":{"prefix":"logs/"},
	"deleteObjectsTransition":{"condition":{"type":"Age","maxAge":2592000}},
	"storageClassTransitions":[
		{"condition":{"type":"Date","date":"2030-01-01T00:00:00.000Z"},"storageClass":"InfrequentAccess"},
		{"condition":{"type":"Age","maxAge":86400},"storageClass":"InfrequentAccess"}]}`

func addExpire(t *testing.T, srv *cloudflaretest.Server, b *cloudflaretest.Bucket) {
	t.Helper()
	var r map[string]any
	if err := json.Unmarshal([]byte(liveExpire), &r); err != nil {
		t.Fatal(err)
	}
	srv.Lock()
	b.Lifecycle = append(b.Lifecycle, r)
	srv.Unlock()
}

func TestObserve(t *testing.T) {
	changed := expire
	changed.StorageClassTransitions = changed.StorageClassTransitions[:1]
	moved := expire
	moved.Conditions.Prefix = "old-logs/"
	cases := map[string]struct {
		bucket       bool
		rules        []v1alpha1.R2BucketLifecycleRule
		wantExists   bool
		wantUpToDate bool
	}{
		"NoBucket":             {rules: []v1alpha1.R2BucketLifecycleRule{expire}},
		"SameRules":            {bucket: true, rules: []v1alpha1.R2BucketLifecycleRule{expire, abort}, wantExists: true, wantUpToDate: true},
		"DefaultRuleUnlisted":  {bucket: true, rules: []v1alpha1.R2BucketLifecycleRule{expire}, wantExists: true},
		"TransitionMissing":    {bucket: true, rules: []v1alpha1.R2BucketLifecycleRule{abort, changed}, wantExists: true},
		"PrefixChanged":        {bucket: true, rules: []v1alpha1.R2BucketLifecycleRule{abort, moved}, wantExists: true},
		"NoRulesWantedButSome": {bucket: true, wantExists: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			if tc.bucket {
				addExpire(t, srv, srv.AddBucket(bucketName, "default"))
			}
			cr := newCR(tc.rules...)
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			wantDiff := ""
			if tc.wantExists && !tc.wantUpToDate {
				wantDiff = "rules"
			}
			if obs.ResourceExists != tc.wantExists || obs.ResourceUpToDate != tc.wantUpToDate || obs.Diff != wantDiff {
				t.Fatalf("Observe() = %+v, want exists %t, up to date %t", obs, tc.wantExists, tc.wantUpToDate)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			if !tc.wantExists {
				return
			}
			if diff := cmp.Diff([]string{"Default Multipart Abort Rule", "expire-logs"}, cr.Status.AtProvider.RuleIDs); diff != "" {
				t.Errorf("status.atProvider.ruleIds: -want, +got:\n%s", diff)
			}
			if cr.GetCondition(xpv2.TypeReady).Reason != xpv2.ReasonAvailable {
				t.Errorf("Ready condition = %+v, want Available", cr.GetCondition(xpv2.TypeReady))
			}
		})
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	cr := newCR()
	meta.SetExternalName(cr, "other")
	if _, err := NewExternal(c).Observe(context.Background(), cr); err == nil {
		t.Error("Observe() accepted an external name that is not the bucket name")
	}
}

func TestObserveDeleted(t *testing.T) {
	srv, c := controllertest.Client(t)
	b := srv.AddBucket(bucketName, "default")
	cr := newCR(expire)
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || !obs.ResourceExists {
		t.Errorf("Observe() of a deleting R2BucketLifecycle with Cloudflare's default rule = %+v, %v; want it to exist", obs, err)
	}
	srv.Lock()
	b.Lifecycle = []map[string]any{}
	srv.Unlock()
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || obs.ResourceExists {
		t.Errorf("Observe() of a deleting R2BucketLifecycle without rules = %+v, %v; want it gone", obs, err)
	}
}

func TestCreateAndUpdatePutTheRules(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	cr := newCR(expire)
	e := NewExternal(c)
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if meta.GetExternalName(cr) != bucketName {
		t.Errorf("Create() set external name %q", meta.GetExternalName(cr))
	}
	cr.Spec.ForProvider.Rules = []v1alpha1.R2BucketLifecycleRule{abort}
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	puts := srv.RequestsTo(http.MethodPut, lifecyclePath)
	want := []string{
		`{"rules":[{"id":"expire-logs","enabled":true,"conditions":{"prefix":"logs/"},"deleteObjectsTransition":{"condition":{"type":"Age","maxAge":2592000}},"storageClassTransitions":[{"condition":{"type":"Age","maxAge":86400},"storageClass":"InfrequentAccess"},{"condition":{"type":"Date","date":"2030-01-01T00:00:00Z"},"storageClass":"InfrequentAccess"}]}]}` + "\n",
		`{"rules":[{"id":"Default Multipart Abort Rule","enabled":true,"conditions":{"prefix":""},"abortMultipartUploadsTransition":{"condition":{"type":"Age","maxAge":604800}}}]}` + "\n",
	}
	if len(puts) != 2 || puts[0].Body != want[0] || puts[1].Body != want[1] {
		t.Fatalf("Create() and Update() sent %+v, want %v", puts, want)
	}
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe() after Update() = %+v, %v; want up to date", obs, err)
	}
}

func TestDeleteRemovesEveryRule(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	cr := newCR(expire)
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	if _, err := NewExternal(c).Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if puts := srv.RequestsTo(http.MethodPut, lifecyclePath); len(puts) != 1 || puts[0].Body != `{"rules":[]}`+"\n" {
		t.Fatalf("Delete() sent %+v, want an empty rule set", puts)
	}
	if obs, err := NewExternal(c).Observe(context.Background(), cr); err != nil || obs.ResourceExists {
		t.Errorf("Observe() after Delete() = %+v, %v; want gone", obs, err)
	}
}

// TestIDsNeverLeak proves that the account ID never reaches the
// R2BucketLifecycle or an error, even when Cloudflare repeats it, and that
// the check would see it.
func TestIDsNeverLeak(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	msg := "Could not route to " + lifecyclePath
	srv.Fail(http.MethodGet, lifecyclePath, http.StatusBadRequest, 7003, msg)
	cr := newCR(expire)
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil {
		t.Fatal("Observe() succeeded, want Cloudflare's 400")
	}
	if leaks := controllertest.Leaks(t, cr, err, cloudflaretest.AccountID); len(leaks) != 0 {
		t.Errorf("Observe() leaked %v: %v", leaks, err)
	}
	// Negative control: the check finds the ID where it is.
	if leaks := controllertest.Leaks(t, cr, errors.New(msg), cloudflaretest.AccountID); len(leaks) != 1 {
		t.Errorf("Leaks() found %v in %q, want the account ID", leaks, msg)
	}
}
