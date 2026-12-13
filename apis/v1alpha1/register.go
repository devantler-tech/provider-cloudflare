// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"reflect"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

// Package type metadata.
const (
	Group   = "cloudflare.m.crossplane.io"
	Version = "v1alpha1"
)

var (
	// SchemeGroupVersion is group version used to register these objects
	SchemeGroupVersion = schema.GroupVersion{Group: Group, Version: Version}

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme
	SchemeBuilder = &scheme.Builder{GroupVersion: SchemeGroupVersion}
)

// ProviderConfig type metadata.
var (
	ProviderConfigKind             = reflect.TypeOf(ProviderConfig{}).Name()
	ProviderConfigGroupKind        = schema.GroupKind{Group: Group, Kind: ProviderConfigKind}.String()
	ProviderConfigGroupVersionKind = SchemeGroupVersion.WithKind(ProviderConfigKind)
)

// ProviderConfigUsage type metadata.
var (
	ProviderConfigUsageKind             = reflect.TypeOf(ProviderConfigUsage{}).Name()
	ProviderConfigUsageGroupVersionKind = SchemeGroupVersion.WithKind(ProviderConfigUsageKind)

	ProviderConfigUsageListKind             = reflect.TypeOf(ProviderConfigUsageList{}).Name()
	ProviderConfigUsageListGroupVersionKind = SchemeGroupVersion.WithKind(ProviderConfigUsageListKind)
)

// ClusterProviderConfig type metadata.
var (
	ClusterProviderConfigKind             = reflect.TypeOf(ClusterProviderConfig{}).Name()
	ClusterProviderConfigGroupKind        = schema.GroupKind{Group: Group, Kind: ClusterProviderConfigKind}.String()
	ClusterProviderConfigGroupVersionKind = SchemeGroupVersion.WithKind(ClusterProviderConfigKind)
)

// ZoneSetting type metadata.
var (
	ZoneSettingKind             = reflect.TypeOf(ZoneSetting{}).Name()
	ZoneSettingGroupKind        = schema.GroupKind{Group: Group, Kind: ZoneSettingKind}.String()
	ZoneSettingGroupVersionKind = SchemeGroupVersion.WithKind(ZoneSettingKind)
)

// BotManagement type metadata.
var (
	BotManagementKind             = reflect.TypeOf(BotManagement{}).Name()
	BotManagementGroupKind        = schema.GroupKind{Group: Group, Kind: BotManagementKind}.String()
	BotManagementGroupVersionKind = SchemeGroupVersion.WithKind(BotManagementKind)
)

// Zone type metadata.
var (
	ZoneKind             = reflect.TypeOf(Zone{}).Name()
	ZoneGroupKind        = schema.GroupKind{Group: Group, Kind: ZoneKind}.String()
	ZoneGroupVersionKind = SchemeGroupVersion.WithKind(ZoneKind)
)

// R2Bucket type metadata.
var (
	R2BucketKind             = reflect.TypeOf(R2Bucket{}).Name()
	R2BucketGroupKind        = schema.GroupKind{Group: Group, Kind: R2BucketKind}.String()
	R2BucketGroupVersionKind = SchemeGroupVersion.WithKind(R2BucketKind)
)

// R2BucketLock type metadata.
var (
	R2BucketLockKind             = reflect.TypeOf(R2BucketLock{}).Name()
	R2BucketLockGroupKind        = schema.GroupKind{Group: Group, Kind: R2BucketLockKind}.String()
	R2BucketLockGroupVersionKind = SchemeGroupVersion.WithKind(R2BucketLockKind)
)

// R2BucketLifecycle type metadata.
var (
	R2BucketLifecycleKind             = reflect.TypeOf(R2BucketLifecycle{}).Name()
	R2BucketLifecycleGroupKind        = schema.GroupKind{Group: Group, Kind: R2BucketLifecycleKind}.String()
	R2BucketLifecycleGroupVersionKind = SchemeGroupVersion.WithKind(R2BucketLifecycleKind)
)

// R2ManagedDomain type metadata.
var (
	R2ManagedDomainKind             = reflect.TypeOf(R2ManagedDomain{}).Name()
	R2ManagedDomainGroupKind        = schema.GroupKind{Group: Group, Kind: R2ManagedDomainKind}.String()
	R2ManagedDomainGroupVersionKind = SchemeGroupVersion.WithKind(R2ManagedDomainKind)
)

// AccountToken type metadata.
var (
	AccountTokenKind             = reflect.TypeOf(AccountToken{}).Name()
	AccountTokenGroupKind        = schema.GroupKind{Group: Group, Kind: AccountTokenKind}.String()
	AccountTokenGroupVersionKind = SchemeGroupVersion.WithKind(AccountTokenKind)
)

// DNSRecord type metadata.
var (
	DNSRecordKind             = reflect.TypeOf(DNSRecord{}).Name()
	DNSRecordGroupKind        = schema.GroupKind{Group: Group, Kind: DNSRecordKind}.String()
	DNSRecordGroupVersionKind = SchemeGroupVersion.WithKind(DNSRecordKind)
)

func init() {
	SchemeBuilder.Register(&ProviderConfig{}, &ProviderConfigList{})
	SchemeBuilder.Register(&ProviderConfigUsage{}, &ProviderConfigUsageList{})
	SchemeBuilder.Register(&ClusterProviderConfig{}, &ClusterProviderConfigList{})
	SchemeBuilder.Register(&ZoneSetting{}, &ZoneSettingList{})
	SchemeBuilder.Register(&BotManagement{}, &BotManagementList{})
	SchemeBuilder.Register(&Zone{}, &ZoneList{})
	SchemeBuilder.Register(&R2Bucket{}, &R2BucketList{})
	SchemeBuilder.Register(&R2BucketLock{}, &R2BucketLockList{})
	SchemeBuilder.Register(&R2BucketLifecycle{}, &R2BucketLifecycleList{})
	SchemeBuilder.Register(&R2ManagedDomain{}, &R2ManagedDomainList{})
	SchemeBuilder.Register(&AccountToken{}, &AccountTokenList{})
	SchemeBuilder.Register(&DNSRecord{}, &DNSRecordList{})
}
