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
	_ resource.ModernManaged = &R2Bucket{}
	_ resource.ManagedList   = &R2BucketList{}
)

// R2BucketParameters are the configurable fields of an R2Bucket.
type R2BucketParameters struct {
	// Name of the bucket, and its external name. Immutable.
	// +kubebuilder:validation:MinLength=3
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9][a-z0-9-]*[a-z0-9]$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.name is immutable"
	Name string `json:"name"`

	// Jurisdiction where the bucket's objects are stored: default, eu or
	// fedramp. Immutable.
	// +kubebuilder:validation:Enum=default;eu;fedramp
	// +kubebuilder:default=default
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.jurisdiction is immutable"
	// +optional
	Jurisdiction string `json:"jurisdiction,omitempty"`

	// LocationHint is where Cloudflare should place a bucket the provider
	// creates. It is used only on creation: changing it later, or setting
	// it for an existing bucket, changes nothing.
	// +kubebuilder:validation:Enum=apac;eeur;enam;weur;wnam;oc
	// +optional
	LocationHint *string `json:"locationHint,omitempty"`

	// StorageClass is the default storage class of newly uploaded objects.
	// Left unset, it is not managed; with the LateInitialize management
	// policy the provider copies the live value into the spec.
	// +kubebuilder:validation:Enum=Standard;InfrequentAccess
	// +optional
	StorageClass *string `json:"storageClass,omitempty"`
}

// R2BucketObservation is the observed state of an R2Bucket.
type R2BucketObservation struct {
	// Location of the bucket.
	Location string `json:"location,omitempty"`

	// StorageClass is the live default storage class.
	StorageClass string `json:"storageClass,omitempty"`

	// CreationDate is when the bucket was created, as Cloudflare reports it.
	CreationDate string `json:"creationDate,omitempty"`
}

// An R2BucketSpec defines the desired state of an R2Bucket.
type R2BucketSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              R2BucketParameters `json:"forProvider"`
}

// An R2BucketStatus represents the observed state of an R2Bucket.
type R2BucketStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 R2BucketObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="BUCKET",type="string",JSONPath=".spec.forProvider.name"
// +kubebuilder:printcolumn:name="JURISDICTION",type="string",JSONPath=".spec.forProvider.jurisdiction"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// An R2Bucket is a Cloudflare R2 bucket of the API token's account, found by
// its name and jurisdiction. An existing bucket is adopted, never created
// again. Deleting one, when the management policies include Delete, deletes
// the bucket; Cloudflare refuses while it holds objects.
type R2Bucket struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   R2BucketSpec   `json:"spec"`
	Status R2BucketStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// R2BucketList contains a list of R2Bucket.
type R2BucketList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []R2Bucket `json:"items"`
}

// An R2BucketReference names the bucket whose configuration a managed
// resource manages.
type R2BucketReference struct {
	// BucketName is the name of the bucket, and the external name. Immutable.
	// +kubebuilder:validation:MinLength=3
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9][a-z0-9-]*[a-z0-9]$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.bucketName is immutable"
	BucketName string `json:"bucketName"`

	// Jurisdiction of the bucket: default, eu or fedramp. Immutable.
	// +kubebuilder:validation:Enum=default;eu;fedramp
	// +kubebuilder:default=default
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.jurisdiction is immutable"
	// +optional
	Jurisdiction string `json:"jurisdiction,omitempty"`
}
