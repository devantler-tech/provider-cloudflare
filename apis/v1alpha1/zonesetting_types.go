// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	resource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// interface checks to ensure our types conform to the crossplane-runtime interfaces
var (
	_ resource.ModernManaged = &ZoneSetting{}
	_ resource.ManagedList   = &ZoneSettingList{}
)

// ZoneSettingParameters are the configurable fields of a ZoneSetting.
type ZoneSettingParameters struct {
	// ZoneName is the name of the zone, such as example.com. The provider
	// looks the zone up by name with the API token, so no zone ID is ever
	// written down. Exactly one zone of that name must be visible to the
	// token. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)+[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.zoneName is immutable"
	ZoneName string `json:"zoneName"`

	// SettingID is the Cloudflare zone setting, such as email_obfuscation
	// or nel. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[a-z0-9_]+$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.settingId is immutable"
	SettingID string `json:"settingId"`

	// Value is the setting's value as Cloudflare's API takes it: a string
	// (such as "off"), a boolean, a number or an object (such as
	// {"enabled": false}). An object is compared and sent by the keys it
	// sets: keys it leaves out keep their live values.
	Value apiextensionsv1.JSON `json:"value"`
}

// ZoneSettingObservation is the observed state of a ZoneSetting.
type ZoneSettingObservation struct {
	// ID of the setting.
	ID string `json:"id,omitempty"`

	// Value is the setting's live value.
	Value *apiextensionsv1.JSON `json:"value,omitempty"`

	// Editable is false when the zone's plan does not allow changing the
	// setting.
	Editable *bool `json:"editable,omitempty"`

	// ModifiedOn is when the setting was last changed.
	ModifiedOn *metav1.Time `json:"modifiedOn,omitempty"`
}

// A ZoneSettingSpec defines the desired state of a ZoneSetting.
type ZoneSettingSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              ZoneSettingParameters `json:"forProvider"`
}

// A ZoneSettingStatus represents the observed state of a ZoneSetting.
type ZoneSettingStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 ZoneSettingObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="ZONE",type="string",JSONPath=".spec.forProvider.zoneName"
// +kubebuilder:printcolumn:name="SETTING",type="string",JSONPath=".spec.forProvider.settingId"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// A ZoneSetting is one setting of a Cloudflare zone, such as
// email_obfuscation. Every zone always has every setting, so creating a
// ZoneSetting sets the value and records the setting ID as the external
// name. Deleting it changes nothing in Cloudflare: there is no API to
// delete or reset a zone setting, so the setting keeps its last value.
type ZoneSetting struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ZoneSettingSpec   `json:"spec"`
	Status ZoneSettingStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ZoneSettingList contains a list of ZoneSetting.
type ZoneSettingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ZoneSetting `json:"items"`
}
