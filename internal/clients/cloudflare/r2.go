// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
)

// JurisdictionDefault is the jurisdiction of a bucket without one.
const JurisdictionDefault = "default"

// An R2 request names the bucket's jurisdiction in this header.
const (
	headerJurisdiction = "cf-r2-jurisdiction"
	headerStorageClass = "cf-r2-storage-class"
)

// A Bucket is what the provider reads of an R2 bucket.
type Bucket struct {
	Name         string `json:"name"`
	Location     string `json:"location"`
	StorageClass string `json:"storage_class"`
	CreationDate string `json:"creation_date"`
}

// A LockRule is a rule of an R2 bucket's lock configuration, as the API
// takes and reports it.
type LockRule struct {
	ID        string        `json:"id"`
	Enabled   bool          `json:"enabled"`
	Prefix    string        `json:"prefix,omitempty"`
	Condition LockCondition `json:"condition"`
}

// A LockCondition is how long a lock rule keeps objects locked.
type LockCondition struct {
	Type          string     `json:"type"`
	MaxAgeSeconds *int64     `json:"maxAgeSeconds,omitempty"`
	Date          *time.Time `json:"date,omitempty"`
}

// A LifecycleRule is a rule of an R2 bucket's lifecycle configuration, as
// the API takes and reports it.
type LifecycleRule struct {
	ID                              string                            `json:"id"`
	Enabled                         bool                              `json:"enabled"`
	Conditions                      LifecycleRuleConditions           `json:"conditions"`
	AbortMultipartUploadsTransition *LifecycleTransition              `json:"abortMultipartUploadsTransition,omitempty"`
	DeleteObjectsTransition         *LifecycleTransition              `json:"deleteObjectsTransition,omitempty"`
	StorageClassTransitions         []LifecycleStorageClassTransition `json:"storageClassTransitions,omitempty"`
}

// LifecycleRuleConditions select the objects of a lifecycle rule. The API
// requires the prefix, so it is sent even when empty.
type LifecycleRuleConditions struct {
	Prefix string `json:"prefix"`
}

// A LifecycleTransition applies once its condition holds.
type LifecycleTransition struct {
	Condition LifecycleCondition `json:"condition"`
}

// A LifecycleStorageClassTransition moves objects to a storage class.
type LifecycleStorageClassTransition struct {
	Condition    LifecycleCondition `json:"condition"`
	StorageClass string             `json:"storageClass"`
}

// A LifecycleCondition is an age in seconds or a date.
type LifecycleCondition struct {
	Type   string     `json:"type"`
	MaxAge *int64     `json:"maxAge,omitempty"`
	Date   *time.Time `json:"date,omitempty"`
}

// bucketPath returns the path of the bucket, or of sub under it, in the API
// token's account, and the account ID.
func (c *Client) bucketPath(ctx context.Context, bucket, sub string) (string, string, error) {
	account, err := c.AccountID(ctx)
	if err != nil {
		return "", "", err
	}
	return "accounts/" + url.PathEscape(account) + "/r2/buckets/" + url.PathEscape(bucket) + sub, account, nil
}

// inJurisdiction names the jurisdiction of a request. The API takes a
// request without the header to mean the default jurisdiction.
func inJurisdiction(jurisdiction string) []option.RequestOption {
	if jurisdiction == "" || jurisdiction == JurisdictionDefault {
		return nil
	}
	return []option.RequestOption{option.WithHeader(headerJurisdiction, jurisdiction)}
}

// r2Request sends a request about the bucket and decodes the result into
// result, which may be nil.
func (c *Client) r2Request(ctx context.Context, method, bucket, sub, jurisdiction string, body, result any, opts ...option.RequestOption) error {
	path, account, err := c.bucketPath(ctx, bucket, sub)
	if err != nil {
		return err
	}
	var res struct {
		Result any `json:"result"`
	}
	res.Result = result
	opts = append(inJurisdiction(jurisdiction), opts...)
	return c.wrap(c.api.Execute(ctx, method, path, body, &res, opts...), account)
}

// getOfBucket reads sub under the bucket. Cloudflare does not document which
// code it answers there for a missing bucket, so after any other 404 the
// bucket itself decides whether it is missing.
func (c *Client) getOfBucket(ctx context.Context, bucket, sub, jurisdiction string, result any) error {
	err := c.r2Request(ctx, http.MethodGet, bucket, sub, jurisdiction, nil, result)
	if statusOf(err) == http.StatusNotFound && !IsNotFound(err) {
		if _, gone := c.GetBucket(ctx, bucket, jurisdiction); IsNotFound(gone) {
			return gone
		}
	}
	return err
}

// GetBucket returns the bucket. A bucket that does not exist is an error
// for which IsNotFound holds.
func (c *Client) GetBucket(ctx context.Context, name, jurisdiction string) (*Bucket, error) {
	b := &Bucket{}
	if err := c.r2Request(ctx, http.MethodGet, name, "", jurisdiction, nil, b); err != nil {
		return nil, err
	}
	return b, nil
}

// CreateBucket creates the bucket in the API token's account. An empty
// location hint or storage class leaves it to Cloudflare.
func (c *Client) CreateBucket(ctx context.Context, name, jurisdiction, locationHint, storageClass string) (*Bucket, error) {
	account, err := c.AccountID(ctx)
	if err != nil {
		return nil, err
	}
	body := struct {
		Name         string `json:"name"`
		LocationHint string `json:"locationHint,omitempty"`
		StorageClass string `json:"storageClass,omitempty"`
	}{Name: name, LocationHint: locationHint, StorageClass: storageClass}
	var res struct {
		Result Bucket `json:"result"`
	}
	path := "accounts/" + url.PathEscape(account) + "/r2/buckets"
	if err := c.api.Post(ctx, path, body, &res, inJurisdiction(jurisdiction)...); err != nil {
		return nil, c.wrap(err, account)
	}
	return &res.Result, nil
}

// SetBucketStorageClass changes the default storage class of the bucket.
// The API takes it in a header, without a body.
func (c *Client) SetBucketStorageClass(ctx context.Context, name, jurisdiction, storageClass string) (*Bucket, error) {
	b := &Bucket{}
	if err := c.r2Request(ctx, http.MethodPatch, name, "", jurisdiction, nil, b, option.WithHeader(headerStorageClass, storageClass)); err != nil {
		return nil, err
	}
	return b, nil
}

// DeleteBucket deletes the bucket. Cloudflare refuses while it holds
// objects.
func (c *Client) DeleteBucket(ctx context.Context, name, jurisdiction string) error {
	return c.r2Request(ctx, http.MethodDelete, name, "", jurisdiction, nil, nil)
}

// GetBucketLock returns the rules of the bucket's lock configuration.
func (c *Client) GetBucketLock(ctx context.Context, bucket, jurisdiction string) ([]LockRule, error) {
	var res struct {
		Rules []LockRule `json:"rules"`
	}
	if err := c.getOfBucket(ctx, bucket, "/lock", jurisdiction, &res); err != nil {
		return nil, err
	}
	return res.Rules, nil
}

// PutBucketLock replaces the rules of the bucket's lock configuration.
func (c *Client) PutBucketLock(ctx context.Context, bucket, jurisdiction string, rules []LockRule) error {
	body := struct {
		Rules []LockRule `json:"rules"`
	}{Rules: nonNil(rules)}
	return c.r2Request(ctx, http.MethodPut, bucket, "/lock", jurisdiction, body, nil)
}

// GetBucketLifecycle returns the rules of the bucket's lifecycle
// configuration.
func (c *Client) GetBucketLifecycle(ctx context.Context, bucket, jurisdiction string) ([]LifecycleRule, error) {
	var res struct {
		Rules []LifecycleRule `json:"rules"`
	}
	if err := c.getOfBucket(ctx, bucket, "/lifecycle", jurisdiction, &res); err != nil {
		return nil, err
	}
	return res.Rules, nil
}

// PutBucketLifecycle replaces the rules of the bucket's lifecycle
// configuration.
func (c *Client) PutBucketLifecycle(ctx context.Context, bucket, jurisdiction string, rules []LifecycleRule) error {
	body := struct {
		Rules []LifecycleRule `json:"rules"`
	}{Rules: nonNil(rules)}
	return c.r2Request(ctx, http.MethodPut, bucket, "/lifecycle", jurisdiction, body, nil)
}

// managedDomain is what the provider reads of a bucket's managed domain.
// It leaves out the r2.dev domain and the bucket ID that Cloudflare reports
// with it.
type managedDomain struct {
	Enabled bool `json:"enabled"`
}

// GetManagedDomain reports whether the bucket is public at its managed
// r2.dev domain.
func (c *Client) GetManagedDomain(ctx context.Context, bucket, jurisdiction string) (bool, error) {
	var res managedDomain
	err := c.getOfBucket(ctx, bucket, "/domains/managed", jurisdiction, &res)
	return res.Enabled, err
}

// SetManagedDomain turns public access at the bucket's managed r2.dev
// domain on or off.
func (c *Client) SetManagedDomain(ctx context.Context, bucket, jurisdiction string, enabled bool) (bool, error) {
	var res managedDomain
	err := c.r2Request(ctx, http.MethodPut, bucket, "/domains/managed", jurisdiction, managedDomain{Enabled: enabled}, &res)
	return res.Enabled, err
}

// nonNil returns s, or an empty slice for nil, so that it encodes as [],
// which the API takes to mean no rules.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
