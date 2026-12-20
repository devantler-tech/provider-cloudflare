// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package r2bucketlifecycle

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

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
			srv, c, bucket := controllertest.BucketClient(t, bucketName, tc.bucket)
			if bucket != nil {
				addExpire(t, srv, bucket)
			}
			cr := newCR(tc.rules...)
			controllertest.CheckBucketRules(t, srv, NewExternal(c), cr, tc.wantExists, tc.wantUpToDate)
			if !tc.wantExists {
				return
			}
			controllertest.CheckBucketRuleStatus(t, cr, cr.Status.AtProvider.RuleIDs, "Default Multipart Abort Rule", "expire-logs")
		})
	}
}

func TestObserveWrongExternalName(t *testing.T) {
	controllertest.CheckWrongBucketExternalName(t, bucketName, NewExternal, newCR())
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
	controllertest.CreateBucketSubresource(t, e, cr, bucketName)
	cr.Spec.ForProvider.Rules = []v1alpha1.R2BucketLifecycleRule{abort}
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`{"rules":[{"id":"expire-logs","enabled":true,"conditions":{"prefix":"logs/"},"deleteObjectsTransition":{"condition":{"type":"Age","maxAge":2592000}},"storageClassTransitions":[{"condition":{"type":"Age","maxAge":86400},"storageClass":"InfrequentAccess"},{"condition":{"type":"Date","date":"2030-01-01T00:00:00Z"},"storageClass":"InfrequentAccess"}]}]}` + "\n",
		`{"rules":[{"id":"Default Multipart Abort Rule","enabled":true,"conditions":{"prefix":""},"abortMultipartUploadsTransition":{"condition":{"type":"Age","maxAge":604800}}}]}` + "\n",
	}
	controllertest.CheckBucketRuleWrites(t, srv, lifecyclePath, e, cr, want)
}

func TestDeleteRemovesEveryRule(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.AddBucket(bucketName, "default")
	controllertest.DeleteBucketRules(t, srv, lifecyclePath, NewExternal(c), newCR(expire))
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
	controllertest.CheckAccountIDRedaction(t, cr, err, msg)
}
