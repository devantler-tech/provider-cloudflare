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
	_ resource.ModernManaged = &Zone{}
	_ resource.ManagedList   = &ZoneList{}
)

// ZoneParameters are the configurable fields of a Zone.
type ZoneParameters struct {
	// Name is the zone's domain, such as example.com, and its external
	// name. The provider looks the zone up by name with the API token, so no
	// zone ID is ever written down. At most one zone of that name may be
	// visible to the token. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)+[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.name is immutable"
	Name string `json:"name"`

	// Type is how the zone uses Cloudflare: full (Cloudflare hosts its DNS),
	// partial (a CNAME setup) or secondary. Left unset, the provider creates
	// a full zone and does not manage the type; with the LateInitialize
	// management policy it copies the live type into the spec. Cloudflare
	// lets only some plans change the type of an existing zone.
	// +kubebuilder:validation:Enum=full;partial;secondary
	// +optional
	Type *string `json:"type,omitempty"`
}

// ZoneObservation is the observed state of a Zone. It never holds the zone ID.
type ZoneObservation struct {
	// Status is the zone's status on Cloudflare, such as pending or active.
	Status string `json:"status,omitempty"`

	// Type is the zone's live type.
	Type string `json:"type,omitempty"`

	// NameServers are the name servers Cloudflare assigned to the zone.
	NameServers []string `json:"nameServers,omitempty"`
}

// A ZoneSpec defines the desired state of a Zone.
type ZoneSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              ZoneParameters `json:"forProvider"`
}

// A ZoneStatus represents the observed state of a Zone.
type ZoneStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 ZoneObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="ZONE",type="string",JSONPath=".spec.forProvider.name"
// +kubebuilder:printcolumn:name="STATUS",type="string",JSONPath=".status.atProvider.status"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// A Zone is a Cloudflare zone, found by its name. An existing zone of that
// name is adopted, never created again. Creating one adds it to the API
// token's account; deleting one, when the management policies include
// Delete, deletes the zone and everything in it from Cloudflare.
type Zone struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ZoneSpec   `json:"spec"`
	Status ZoneStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ZoneList contains a list of Zone.
type ZoneList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Zone `json:"items"`
}
