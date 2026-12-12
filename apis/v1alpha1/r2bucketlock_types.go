// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	resource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// interface checks to ensure our types conform to the crossplane-runtime interfaces
var (
	_ resource.ModernManaged = &R2BucketLock{}
	_ resource.ManagedList   = &R2BucketLockList{}
)

// R2BucketLockParameters are the configurable fields of an R2BucketLock.
type R2BucketLockParameters struct {
	R2BucketReference `json:",inline"`

	// Rules are the bucket's whole lock configuration: a rule Cloudflare has
	// that is not listed here is removed. An empty list removes every lock.
	// The order does not matter.
	// +listType=map
	// +listMapKey=id
	// +kubebuilder:validation:MaxItems=1000
	Rules []R2BucketLockRule `json:"rules"`
}

// An R2BucketLockRule keeps the objects it covers from being overwritten or
// deleted.
type R2BucketLockRule struct {
	// ID identifies the rule.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	ID string `json:"id"`

	// Enabled is whether the rule is in effect.
	Enabled bool `json:"enabled"`

	// Prefix limits the rule to objects whose key starts with it. Left unset
	// or empty, the rule covers every object.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Prefix string `json:"prefix,omitempty"`

	// Condition is how long the objects stay locked.
	Condition R2BucketLockCondition `json:"condition"`
}

// An R2BucketLockCondition is how long a lock rule keeps an object locked:
// for an age, until a date, or indefinitely.
// +kubebuilder:validation:XValidation:rule="self.type == 'Age' ? has(self.maxAgeSeconds) : !has(self.maxAgeSeconds)",message="maxAgeSeconds is set when, and only when, type is Age"
// +kubebuilder:validation:XValidation:rule="self.type == 'Date' ? has(self.date) : !has(self.date)",message="date is set when, and only when, type is Date"
type R2BucketLockCondition struct {
	// Type is Age, Date or Indefinite.
	// +kubebuilder:validation:Enum=Age;Date;Indefinite
	Type string `json:"type"`

	// MaxAgeSeconds is how long after upload an object stays locked, for
	// type Age.
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxAgeSeconds *int64 `json:"maxAgeSeconds,omitempty"`

	// Date until which objects stay locked, for type Date.
	// +optional
	Date *metav1.Time `json:"date,omitempty"`
}

// R2BucketLockObservation is the observed state of an R2BucketLock.
type R2BucketLockObservation struct {
	// RuleIDs are the IDs of the bucket's live lock rules.
	RuleIDs []string `json:"ruleIds,omitempty"`
}

// An R2BucketLockSpec defines the desired state of an R2BucketLock.
type R2BucketLockSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              R2BucketLockParameters `json:"forProvider"`
}

// An R2BucketLockStatus represents the observed state of an R2BucketLock.
type R2BucketLockStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 R2BucketLockObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="BUCKET",type="string",JSONPath=".spec.forProvider.bucketName"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// An R2BucketLock is the lock configuration of an R2 bucket; manage each
// bucket with at most one. Every bucket has one, possibly without rules, so
// it exists as long as the bucket does. Deleting it, when the management
// policies include Delete, removes every lock rule.
type R2BucketLock struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   R2BucketLockSpec   `json:"spec"`
	Status R2BucketLockStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// R2BucketLockList contains a list of R2BucketLock.
type R2BucketLockList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []R2BucketLock `json:"items"`
}
