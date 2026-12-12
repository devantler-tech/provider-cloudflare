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
	_ resource.ModernManaged = &R2BucketLifecycle{}
	_ resource.ManagedList   = &R2BucketLifecycleList{}
)

// R2BucketLifecycleParameters are the configurable fields of an
// R2BucketLifecycle.
type R2BucketLifecycleParameters struct {
	R2BucketReference `json:",inline"`

	// Rules are the bucket's whole lifecycle configuration: a rule
	// Cloudflare has that is not listed here, such as the multipart abort
	// rule Cloudflare adds to new buckets, is removed. An empty list removes
	// every rule. The order does not matter.
	// +listType=map
	// +listMapKey=id
	// +kubebuilder:validation:MaxItems=1000
	Rules []R2BucketLifecycleRule `json:"rules"`
}

// An R2BucketLifecycleRule changes or removes the objects it covers once
// they reach an age or a date.
type R2BucketLifecycleRule struct {
	// ID identifies the rule.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	ID string `json:"id"`

	// Enabled is whether the rule is in effect.
	Enabled bool `json:"enabled"`

	// Conditions apply to every transition of the rule.
	// +optional
	Conditions R2BucketLifecycleRuleConditions `json:"conditions,omitempty"`

	// AbortMultipartUploadsTransition aborts multipart uploads that are
	// still incomplete after an age.
	// +optional
	AbortMultipartUploadsTransition *R2BucketLifecycleAbortTransition `json:"abortMultipartUploadsTransition,omitempty"`

	// DeleteObjectsTransition deletes objects after an age or on a date.
	// +optional
	DeleteObjectsTransition *R2BucketLifecycleTransition `json:"deleteObjectsTransition,omitempty"`

	// StorageClassTransitions move objects to another storage class after
	// an age or on a date. The order does not matter.
	// +kubebuilder:validation:MaxItems=10
	// +optional
	StorageClassTransitions []R2BucketLifecycleStorageClassTransition `json:"storageClassTransitions,omitempty"`
}

// R2BucketLifecycleRuleConditions select the objects a lifecycle rule covers.
type R2BucketLifecycleRuleConditions struct {
	// Prefix limits the rule to objects whose key starts with it. Left unset
	// or empty, the rule covers every object.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Prefix string `json:"prefix,omitempty"`
}

// An R2BucketLifecycleAbortTransition aborts incomplete multipart uploads.
// +kubebuilder:validation:XValidation:rule="self.condition.type == 'Age'",message="an abortMultipartUploadsTransition condition must be of type Age"
type R2BucketLifecycleAbortTransition struct {
	// Condition is the age of the upload.
	Condition R2BucketLifecycleCondition `json:"condition"`
}

// An R2BucketLifecycleTransition applies once its condition holds.
type R2BucketLifecycleTransition struct {
	// Condition is the age or date after which the transition applies.
	Condition R2BucketLifecycleCondition `json:"condition"`
}

// An R2BucketLifecycleStorageClassTransition moves objects to a storage
// class.
type R2BucketLifecycleStorageClassTransition struct {
	// Condition is the age or date after which objects move.
	Condition R2BucketLifecycleCondition `json:"condition"`

	// StorageClass the objects move to.
	// +kubebuilder:validation:Enum=InfrequentAccess
	StorageClass string `json:"storageClass"`
}

// An R2BucketLifecycleCondition is an age or a date.
// +kubebuilder:validation:XValidation:rule="self.type == 'Age' ? has(self.maxAge) && !has(self.date) : has(self.date) && !has(self.maxAge)",message="type Age takes maxAge only, and type Date takes date only"
type R2BucketLifecycleCondition struct {
	// Type is Age or Date.
	// +kubebuilder:validation:Enum=Age;Date
	Type string `json:"type"`

	// MaxAge is the age in seconds after which the condition holds, for
	// type Age.
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxAge *int64 `json:"maxAge,omitempty"`

	// Date on which the condition holds, for type Date.
	// +optional
	Date *metav1.Time `json:"date,omitempty"`
}

// R2BucketLifecycleObservation is the observed state of an
// R2BucketLifecycle.
type R2BucketLifecycleObservation struct {
	// RuleIDs are the IDs of the bucket's live lifecycle rules.
	RuleIDs []string `json:"ruleIds,omitempty"`
}

// An R2BucketLifecycleSpec defines the desired state of an
// R2BucketLifecycle.
type R2BucketLifecycleSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              R2BucketLifecycleParameters `json:"forProvider"`
}

// An R2BucketLifecycleStatus represents the observed state of an
// R2BucketLifecycle.
type R2BucketLifecycleStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 R2BucketLifecycleObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="BUCKET",type="string",JSONPath=".spec.forProvider.bucketName"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// An R2BucketLifecycle is the lifecycle configuration of an R2 bucket;
// manage each bucket with at most one. Every bucket has one, possibly
// without rules, so it exists as long as the bucket does. Deleting it, when
// the management policies include Delete, removes every lifecycle rule.
type R2BucketLifecycle struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   R2BucketLifecycleSpec   `json:"spec"`
	Status R2BucketLifecycleStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// R2BucketLifecycleList contains a list of R2BucketLifecycle.
type R2BucketLifecycleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []R2BucketLifecycle `json:"items"`
}
