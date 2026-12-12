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
	_ resource.ModernManaged = &BotManagement{}
	_ resource.ManagedList   = &BotManagementList{}
)

// BotManagementParameters are the configurable fields of a BotManagement.
// An optional field left unset is not managed: the provider fills it in from
// Cloudflare (late initialization) when the management policies include
// LateInitialize. Otherwise it keeps its live value: an update sends the whole
// live configuration with only the set fields changed.
type BotManagementParameters struct {
	// ZoneName is the name of the zone, such as example.com. The provider
	// looks the zone up by name with the API token, so no zone ID is ever
	// written down. Exactly one zone of that name must be visible to the
	// token. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)+[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.zoneName is immutable"
	ZoneName string `json:"zoneName"`

	// FightMode turns Bot Fight Mode on or off (Cloudflare's fight_mode).
	// +optional
	FightMode *bool `json:"fightMode,omitempty"`

	// EnableJS turns the JavaScript detections on or off (enable_js).
	// +optional
	EnableJS *bool `json:"enableJs,omitempty"`

	// CrawlerProtection turns the AI Labyrinth, which leads AI crawlers into
	// a link maze, on or off (crawler_protection).
	// +kubebuilder:validation:Enum=enabled;disabled
	// +optional
	CrawlerProtection *string `json:"crawlerProtection,omitempty"`

	// AIBotsProtection is the rule that blocks AI scrapers and crawlers
	// (ai_bots_protection).
	// +kubebuilder:validation:Enum=block;disabled;only_on_ad_pages
	// +optional
	AIBotsProtection *string `json:"aiBotsProtection,omitempty"`

	// AITraining is the robots.txt policy for AI model training bots
	// (ai_training).
	// +kubebuilder:validation:Enum=disabled;disallow;block;only_on_ad_pages
	// +optional
	AITraining *string `json:"aiTraining,omitempty"`
}

// BotManagementObservation is the observed state of a BotManagement. A field
// is unset when the zone's configuration does not report it.
type BotManagementObservation struct {
	// FightMode is Cloudflare's fight_mode.
	FightMode *bool `json:"fightMode,omitempty"`

	// EnableJS is Cloudflare's enable_js.
	EnableJS *bool `json:"enableJs,omitempty"`

	// CrawlerProtection is Cloudflare's crawler_protection.
	CrawlerProtection *string `json:"crawlerProtection,omitempty"`

	// AIBotsProtection is Cloudflare's ai_bots_protection.
	AIBotsProtection *string `json:"aiBotsProtection,omitempty"`

	// AITraining is Cloudflare's ai_training.
	AITraining *string `json:"aiTraining,omitempty"`
}

// A BotManagementSpec defines the desired state of a BotManagement.
type BotManagementSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              BotManagementParameters `json:"forProvider"`
}

// A BotManagementStatus represents the observed state of a BotManagement.
type BotManagementStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 BotManagementObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="ZONE",type="string",JSONPath=".spec.forProvider.zoneName"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// A BotManagement is the bot management configuration of a Cloudflare zone;
// manage each zone with at most one. Every zone always has one, so creating a
// BotManagement sets the fields its spec sets and records the zone name as the
// external name. Fields the spec leaves unset keep their live values.
// Deleting it changes nothing in Cloudflare: there is no API to delete or
// reset the configuration, so it keeps its last values.
type BotManagement struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BotManagementSpec   `json:"spec"`
	Status BotManagementStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// BotManagementList contains a list of BotManagement.
type BotManagementList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BotManagement `json:"items"`
}
