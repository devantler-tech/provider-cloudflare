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
	_ resource.ModernManaged = &R2ManagedDomain{}
	_ resource.ManagedList   = &R2ManagedDomainList{}
)

// R2ManagedDomainParameters are the configurable fields of an
// R2ManagedDomain.
type R2ManagedDomainParameters struct {
	R2BucketReference `json:",inline"`

	// Enabled is whether the bucket is publicly readable at its managed
	// r2.dev domain.
	Enabled bool `json:"enabled"`
}

// R2ManagedDomainObservation is the observed state of an R2ManagedDomain. It
// never holds the r2.dev domain, which would make the bucket's public address
// known to whoever can read the managed resource.
type R2ManagedDomainObservation struct {
	// Enabled is whether public access at the r2.dev domain is on.
	Enabled *bool `json:"enabled,omitempty"`
}

// An R2ManagedDomainSpec defines the desired state of an R2ManagedDomain.
type R2ManagedDomainSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              R2ManagedDomainParameters `json:"forProvider"`
}

// An R2ManagedDomainStatus represents the observed state of an
// R2ManagedDomain.
type R2ManagedDomainStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 R2ManagedDomainObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="BUCKET",type="string",JSONPath=".spec.forProvider.bucketName"
// +kubebuilder:printcolumn:name="ENABLED",type="boolean",JSONPath=".status.atProvider.enabled"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// An R2ManagedDomain is whether an R2 bucket is publicly readable at its
// managed r2.dev domain; manage each bucket with at most one. Every bucket
// has the setting, so it exists as long as the bucket does. Deleting it,
// when the management policies include Delete, turns public access off.
type R2ManagedDomain struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   R2ManagedDomainSpec   `json:"spec"`
	Status R2ManagedDomainStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// R2ManagedDomainList contains a list of R2ManagedDomain.
type R2ManagedDomainList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []R2ManagedDomain `json:"items"`
}
