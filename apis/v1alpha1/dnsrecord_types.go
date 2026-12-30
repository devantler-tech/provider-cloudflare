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
	_ resource.ModernManaged = &DNSRecord{}
	_ resource.ManagedList   = &DNSRecordList{}
)

// DNSRecordParameters are the configurable fields of a DNSRecord.
// +kubebuilder:validation:XValidation:rule="self.name == self.zoneName || self.name.endsWith('.' + self.zoneName)",message="spec.forProvider.name must be spec.forProvider.zoneName or a name under it"
// +kubebuilder:validation:XValidation:rule="!has(self.priority) || self.type == 'MX'",message="spec.forProvider.priority is only for MX records"
// +kubebuilder:validation:XValidation:rule="!has(self.flattenCname) || self.type == 'CNAME'",message="spec.forProvider.flattenCname is only for CNAME records"
// +kubebuilder:validation:XValidation:rule="!has(self.proxied) || !self.proxied || self.type in ['A', 'AAAA', 'CNAME']",message="only A, AAAA and CNAME records can be proxied"
// +kubebuilder:validation:XValidation:rule="!has(self.proxied) || !self.proxied || !has(self.ttl) || self.ttl == 1",message="the ttl of a proxied record is 1 (automatic)"
// +kubebuilder:validation:XValidation:rule="!has(self.proxied) || !self.proxied || !has(self.flattenCname) || !self.flattenCname",message="a proxied CNAME record cannot set flattenCname to true: Cloudflare always flattens it"
type DNSRecordParameters struct {
	// ZoneName is the name of the zone that holds the record, such as
	// example.com. The provider looks the zone up by name with the API
	// token, so no zone ID is ever written down. Exactly one zone of that
	// name must be visible to the token. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-z0-9]([-a-z0-9]*[a-z0-9])?\.)+[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.zoneName is immutable"
	ZoneName string `json:"zoneName"`

	// Name is the record's full name: the zone name itself, such as
	// example.com, or a name under it, such as www.example.com,
	// _dmarc.example.com or *.example.com. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^(\*\.)?([_a-z0-9]([-_a-z0-9]*[_a-z0-9])?\.)*[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.name is immutable"
	Name string `json:"name"`

	// Type is the record's type. Immutable.
	// +kubebuilder:validation:Enum=A;AAAA;CNAME;MX;NS;TXT
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.type is immutable"
	Type string `json:"type"`

	// Content is the record's content exactly as Cloudflare stores and
	// reports it: an IPv4 address for A, an IPv6 address for AAAA, a host
	// name for CNAME, MX and NS, and the text, with its quotes, for TXT.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	Content string `json:"content"`

	// TTL is the record's time to live in seconds: 1 means automatic,
	// otherwise 60 to 86400, or from 30 on Enterprise zones. A proxied
	// record's TTL is always 1. Left unset, it is not managed: a new record
	// is created with 1, and with the LateInitialize management policy the
	// live TTL is copied into the spec.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=86400
	// +kubebuilder:validation:XValidation:rule="self == 1 || self >= 30",message="spec.forProvider.ttl must be 1 (automatic) or 30 to 86400 seconds"
	// +optional
	TTL *int64 `json:"ttl,omitempty"`

	// Proxied is whether the record's traffic goes through Cloudflare; only
	// A, AAAA and CNAME records can be proxied. Left unset, it is not
	// managed: a new record gets Cloudflare's default, and with the
	// LateInitialize management policy the live value is copied into the
	// spec.
	// +optional
	Proxied *bool `json:"proxied,omitempty"`

	// Priority is an MX record's priority: lower is preferred. Only MX
	// records take it. Left unset, it is not managed.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Priority *int64 `json:"priority,omitempty"`

	// Comment is a note on the record, which has no effect on DNS. Empty
	// means no comment. Left unset, it is not managed.
	// +kubebuilder:validation:MaxLength=500
	// +optional
	Comment *string `json:"comment,omitempty"`

	// FlattenCNAME is a CNAME record's flatten_cname setting: whether
	// Cloudflare answers with the addresses the target resolves to instead
	// of the CNAME. Only CNAME records that are not proxied take it.
	// Left unset, it is not managed.
	// +optional
	FlattenCNAME *bool `json:"flattenCname,omitempty"`
}

// DNSRecordObservation is the observed state of a DNSRecord. It never holds
// the zone ID or the account ID.
type DNSRecordObservation struct {
	// Content is the record's live content.
	Content string `json:"content,omitempty"`

	// TTL is the record's live time to live in seconds; 1 means automatic.
	TTL *int64 `json:"ttl,omitempty"`

	// Proxied is whether the record is proxied.
	Proxied *bool `json:"proxied,omitempty"`

	// Priority is an MX record's priority.
	Priority *int64 `json:"priority,omitempty"`

	// Comment is the record's comment, if it has one.
	Comment *string `json:"comment,omitempty"`

	// FlattenCNAME is a CNAME record's flatten_cname setting, when
	// Cloudflare reports it.
	FlattenCNAME *bool `json:"flattenCname,omitempty"`
}

// A DNSRecordSpec defines the desired state of a DNSRecord.
type DNSRecordSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              DNSRecordParameters `json:"forProvider"`
}

// A DNSRecordStatus represents the observed state of a DNSRecord.
type DNSRecordStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 DNSRecordObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="NAME",type="string",JSONPath=".spec.forProvider.name"
// +kubebuilder:printcolumn:name="TYPE",type="string",JSONPath=".spec.forProvider.type"
// +kubebuilder:printcolumn:name="CONTENT",type="string",JSONPath=".status.atProvider.content",priority=1
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,cloudflare}

// A DNSRecord is a DNS record of a Cloudflare zone. Its external name is the
// record's Cloudflare ID. Without one, the provider adopts a single CNAME
// with the same name. For types that can share a name, it adopts only a
// unique record with the same name, type and content. When no record matches,
// Create can add a new one. It adopts by content only when it can save the
// record's ID, before deletion and, when the management policies omit
// LateInitialize, before its finalizer is saved. Set crossplane.io/external-name
// to select an existing record with different content, resolve ambiguity or
// manage a record in a set when the provider cannot save its ID.
// Deleting a DNSRecord, when the management policies include Delete,
// deletes the record from Cloudflare.
type DNSRecord struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DNSRecordSpec   `json:"spec"`
	Status DNSRecordStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// DNSRecordList contains a list of DNSRecord.
type DNSRecordList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DNSRecord `json:"items"`
}
