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
	_ resource.ModernManaged = &AccountToken{}
	_ resource.ManagedList   = &AccountTokenList{}
)

// AccountTokenParameters are the configurable fields of an AccountToken.
type AccountTokenParameters struct {
	// Name of the token, and its external name. The provider finds the
	// token by name among the account's tokens; at most one may have it.
	// Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.name is immutable"
	Name string `json:"name"`

	// DefinitionSecretRef names the key of a Secret, in the managed
	// resource's namespace, whose value is the token's definition as
	// Cloudflare's API takes it: a JSON object with policies, and
	// optionally condition, not_before and expires_on. The definition is
	// private; the provider never copies it into the managed resource, an
	// event or a log. It is required unless spec.managementPolicies leaves
	// out Create, Update and *. Without it, the provider only shows the
	// token's status and dates.
	// +optional
	DefinitionSecretRef *TokenDefinitionSecretRef `json:"definitionSecretRef,omitempty"`
}

// A TokenDefinitionSecretRef names the key of a Secret in the managed
// resource's namespace.
type TokenDefinitionSecretRef struct {
	// Name of the Secret.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// Key of the Secret whose value is the definition.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[-._a-zA-Z0-9]+$`
	Key string `json:"key"`
}

// AccountTokenObservation is the observed state of an AccountToken: its
// status and dates only, never its ID, value, policies or conditions.
type AccountTokenObservation struct {
	// Status of the token: active, disabled or expired.
	Status string `json:"status,omitempty"`

	// IssuedOn is when the token was created.
	IssuedOn *metav1.Time `json:"issuedOn,omitempty"`

	// ModifiedOn is when the token was last changed.
	ModifiedOn *metav1.Time `json:"modifiedOn,omitempty"`

	// LastUsedOn is when the token was last used.
	LastUsedOn *metav1.Time `json:"lastUsedOn,omitempty"`

	// NotBefore is when the token starts to work.
	NotBefore *metav1.Time `json:"notBefore,omitempty"`

	// ExpiresOn is when the token stops working.
	ExpiresOn *metav1.Time `json:"expiresOn,omitempty"`
}

// An AccountTokenSpec defines the desired state of an AccountToken.
// +kubebuilder:validation:XValidation:rule="has(self.forProvider.definitionSecretRef) || !('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies)",message="spec.forProvider.definitionSecretRef is required unless spec.managementPolicies leaves out Create, Update and *"
type AccountTokenSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              AccountTokenParameters `json:"forProvider"`
}

// An AccountTokenStatus represents the observed state of an AccountToken.
type AccountTokenStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 AccountTokenObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="TOKEN",type="string",JSONPath=".spec.forProvider.name"
// +kubebuilder:printcolumn:name="STATUS",type="string",JSONPath=".status.atProvider.status"
// +kubebuilder:printcolumn:name="EXPIRES",type="string",JSONPath=".status.atProvider.expiresOn"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// An AccountToken is an account-owned Cloudflare API token of the API
// token's account, found by its name. An existing token is adopted, never
// created again. A token the provider creates has its value, which
// Cloudflare shows only once, published as the connection detail "token" to
// spec.writeConnectionSecretToRef, which creation therefore requires.
// Deleting one, when the management policies include Delete, deletes the
// token.
type AccountToken struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AccountTokenSpec   `json:"spec"`
	Status AccountTokenStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// AccountTokenList contains a list of AccountToken.
type AccountTokenList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AccountToken `json:"items"`
}
