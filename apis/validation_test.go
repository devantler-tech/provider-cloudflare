// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package apis_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/listtype"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation/field"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

const (
	group = "cloudflare.m.crossplane.io"

	// unsupported is how the API server refuses a value outside an enum.
	unsupported = "Unsupported value"

	// needsDefinition is how an AccountToken that may create or update is
	// refused without a definition Secret.
	needsDefinition = "spec.forProvider.definitionSecretRef is required unless"
)

// A crd validates objects of one kind as the API server does on create:
// defaulting, pruning of unknown fields, OpenAPI schema validation and the
// CEL rules (x-kubernetes-validations).
type crd struct {
	structural *structuralschema.Structural
	schema     validation.SchemaValidator
	cel        *cel.Validator
}

// loadCRDs reads the generated CRDs, keyed by apiVersion and kind.
func loadCRDs(t *testing.T) map[string]*crd {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "package", "crds", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs found under package/crds: %v", err)
	}
	out := map[string]*crd{}
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // Test fixture paths from the repository.
		if err != nil {
			t.Fatal(err)
		}
		def := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.UnmarshalStrict(data, def); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, v := range def.Spec.Versions {
			internal := &apiextensions.JSONSchemaProps{}
			if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, internal, nil); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			s, err := structuralschema.NewStructural(internal)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			sv, _, err := validation.NewSchemaValidator(internal)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			out[def.Spec.Group+"/"+v.Name+"/"+def.Spec.Names.Kind] = &crd{
				structural: s,
				schema:     sv,
				cel:        cel.NewValidator(s, true, celconfig.PerCallLimit),
			}
		}
	}
	return out
}

// validate returns every reason the API server would reject obj on create.
// obj must hold integers as int64, as the API server decodes them: see
// decode.
func (c *crd) validate(obj map[string]any) field.ErrorList {
	return c.validateUpdate(obj, nil)
}

// validateUpdate returns every reason the API server would reject obj, as
// an update of old when old is not nil, so that transition rules apply.
func (c *crd) validateUpdate(obj, old map[string]any) field.ErrorList {
	defaulting.Default(obj, c.structural)
	var errs field.ErrorList
	opts := structuralschema.UnknownFieldPathOptions{TrackUnknownFieldPaths: true}
	for _, p := range pruning.PruneWithOptions(obj, c.structural, true, opts) {
		errs = append(errs, field.Invalid(field.NewPath(p), nil, "unknown field"))
	}
	errs = append(errs, validation.ValidateCustomResource(nil, obj, c.schema)...)
	errs = append(errs, listtype.ValidateListSetsAndMaps(nil, c.structural, obj)...)
	var oldObj any
	if old != nil {
		defaulting.Default(old, c.structural)
		oldObj = old
	}
	celErrs, _ := c.cel.Validate(context.Background(), nil, c.structural, obj, oldObj, celconfig.RuntimeCELCostBudget)
	return append(errs, celErrs...)
}

// documents returns every YAML document of a file.
func documents(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // Test fixture paths from the repository.
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // Read-only file.
	var out []map[string]any
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		doc := decode(t, raw)
		if len(doc) > 0 {
			out = append(out, doc)
		}
	}
}

// decode decodes a JSON object as the API server does: integers become
// int64, which the CEL rules on integer fields need, not float64.
func decode(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	obj := map[string]any{}
	if string(raw) == "null" {
		return obj
	}
	if err := utiljson.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	return obj
}

func key(obj map[string]any) string {
	apiVersion, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
	return apiVersion + "/" + kind
}

// TestExamples validates every manifest of this provider's API group under
// examples/ against the generated CRDs, and requires an example of each kind.
func TestExamples(t *testing.T) {
	crds := loadCRDs(t)
	seen := map[string]bool{}
	err := filepath.WalkDir(filepath.Join("..", "examples"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return err
		}
		for _, doc := range documents(t, path) {
			if !strings.HasPrefix(key(doc), group+"/") {
				continue
			}
			c, ok := crds[key(doc)]
			if !ok {
				t.Errorf("%s: no CRD for %s", path, key(doc))
				continue
			}
			for _, e := range c.validate(doc) {
				t.Errorf("%s: %s", path, e)
			}
			seen[key(doc)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range crds {
		if !strings.HasSuffix(k, "/ProviderConfigUsage") && !seen[k] {
			t.Errorf("no example of %s under examples/", k)
		}
	}
}

// manifest decodes a manifest of this provider's API group and gives it
// metadata.
func manifest(t *testing.T, m string) map[string]any {
	t.Helper()
	raw, err := yaml.YAMLToJSON([]byte(m))
	if err != nil {
		t.Fatal(err)
	}
	obj := decode(t, raw)
	obj["apiVersion"] = group + "/v1alpha1"
	if _, ok := obj["metadata"]; !ok {
		obj["metadata"] = map[string]any{"name": "example", "namespace": "cloudflare-admin"}
	}
	return obj
}

func wantErrors(t *testing.T, errs field.ErrorList, wantErr string) {
	t.Helper()
	if wantErr == "" {
		if len(errs) > 0 {
			t.Fatalf("validation errors = %v, want none", errs)
		}
		return
	}
	if len(errs) == 0 || !strings.Contains(errs.ToAggregate().Error(), wantErr) {
		t.Fatalf("validation errors = %v, want one containing %q", errs, wantErr)
	}
}

// TestValidation proves the CRDs' field rules and CEL rules on create.
func TestValidation(t *testing.T) {
	crds := loadCRDs(t)
	const (
		cpc = `{kind: ClusterProviderConfig, metadata: {name: default}, spec: {`
		pc  = `{kind: ProviderConfig, spec: {credentials: {source: Secret, secretRef: `
		dns = `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, `
	)
	cases := map[string]struct {
		manifest string
		wantErr  string
	}{
		"ZoneSettingString": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: email_obfuscation, value: "off"}}}`,
		},
		"ZoneSettingObject": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: nel, value: {enabled: false}}}}`,
		},
		"ZoneSettingBoolean": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: some_flag, value: true}}}`,
		},
		"ZoneSettingNumber": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: browser_cache_ttl, value: 14400}}}`,
		},
		"ZoneSettingWithoutValue": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: nel}}}`,
			wantErr:  "spec.forProvider.value: Required value",
		},
		"ZoneSettingWithoutZone": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {settingId: nel, value: "on"}}}`,
			wantErr:  "spec.forProvider.zoneName: Required value",
		},
		"ZoneSettingZoneID": {
			// A zone ID is not a zone name: it has no dot.
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: 023e105f4ecef8ad9ca31a8372d0c353, settingId: nel, value: "on"}}}`,
			wantErr:  "spec.forProvider.zoneName in body should match",
		},
		"ZoneSettingUppercaseZone": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: Example.com, settingId: nel, value: "on"}}}`,
			wantErr:  "spec.forProvider.zoneName in body should match",
		},
		"ZoneSettingBadSettingID": {
			manifest: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: "../dns_records", value: "on"}}}`,
			wantErr:  "spec.forProvider.settingId in body should match",
		},

		"BotManagementMinimal": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com}}}`,
		},
		"BotManagementFull": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, fightMode: false, enableJs: false, crawlerProtection: disabled, aiBotsProtection: disabled, aiTraining: disabled}}}`,
		},
		"BotManagementAITrainingDisallow": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, aiTraining: disallow}}}`,
		},
		"BotManagementBadCrawlerProtection": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, crawlerProtection: block}}}`,
			wantErr:  unsupported,
		},
		"BotManagementBadAIBotsProtection": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, aiBotsProtection: disallow}}}`,
			wantErr:  unsupported,
		},
		"BotManagementBadAITraining": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, aiTraining: off}}}`,
			wantErr:  unsupported,
		},
		"BotManagementFightModeString": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, fightMode: "false"}}}`,
			wantErr:  "spec.forProvider.fightMode: Invalid value",
		},
		"BotManagementUnknownField": {
			manifest: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, aiBotsMigrationOptOut: true}}}`,
			wantErr:  "unknown field",
		},

		"Zone": {
			manifest: `{kind: Zone, spec: {forProvider: {name: example.com}}}`,
		},
		"ZoneWithType": {
			manifest: `{kind: Zone, spec: {forProvider: {name: example.com, type: partial}}}`,
		},
		"ZoneInternalType": {
			manifest: `{kind: Zone, spec: {forProvider: {name: example.com, type: internal}}}`,
			wantErr:  unsupported,
		},
		"ZoneID": {
			manifest: `{kind: Zone, spec: {forProvider: {name: 023e105f4ecef8ad9ca31a8372d0c353}}}`,
			wantErr:  "spec.forProvider.name in body should match",
		},

		"R2Bucket": {
			manifest: `{kind: R2Bucket, spec: {forProvider: {name: backups}}}`,
		},
		"R2BucketFull": {
			manifest: `{kind: R2Bucket, spec: {forProvider: {name: backups, jurisdiction: eu, locationHint: weur, storageClass: InfrequentAccess}}}`,
		},
		"R2BucketUppercase": {
			manifest: `{kind: R2Bucket, spec: {forProvider: {name: Backups}}}`,
			wantErr:  "spec.forProvider.name in body should match",
		},
		"R2BucketShortName": {
			manifest: `{kind: R2Bucket, spec: {forProvider: {name: ab}}}`,
			wantErr:  "spec.forProvider.name: Invalid value",
		},
		"R2BucketBadJurisdiction": {
			manifest: `{kind: R2Bucket, spec: {forProvider: {name: backups, jurisdiction: us}}}`,
			wantErr:  unsupported,
		},
		"R2BucketBadStorageClass": {
			manifest: `{kind: R2Bucket, spec: {forProvider: {name: backups, storageClass: Glacier}}}`,
			wantErr:  unsupported,
		},

		"R2BucketLock": {
			manifest: `{kind: R2BucketLock, spec: {forProvider: {bucketName: backups, rules: [` +
				`{id: a, enabled: true, condition: {type: Age, maxAgeSeconds: 86400}}, ` +
				`{id: b, enabled: true, prefix: db/, condition: {type: Date, date: "2030-01-01T00:00:00Z"}}, ` +
				`{id: c, enabled: false, condition: {type: Indefinite}}]}}}`,
		},
		"R2BucketLockNoRules": {
			manifest: `{kind: R2BucketLock, spec: {forProvider: {bucketName: backups, rules: []}}}`,
		},
		"R2BucketLockRulesUnset": {
			manifest: `{kind: R2BucketLock, spec: {forProvider: {bucketName: backups}}}`,
			wantErr:  "spec.forProvider.rules: Required value",
		},
		"R2BucketLockAgeWithoutMaxAge": {
			manifest: `{kind: R2BucketLock, spec: {forProvider: {bucketName: backups, rules: [{id: a, enabled: true, condition: {type: Age}}]}}}`,
			wantErr:  "maxAgeSeconds is set when, and only when, type is Age",
		},
		"R2BucketLockIndefiniteWithDate": {
			manifest: `{kind: R2BucketLock, spec: {forProvider: {bucketName: backups, rules: [{id: a, enabled: true, condition: {type: Indefinite, date: "2030-01-01T00:00:00Z"}}]}}}`,
			wantErr:  "date is set when, and only when, type is Date",
		},
		"R2BucketLockDuplicateIDs": {
			manifest: `{kind: R2BucketLock, spec: {forProvider: {bucketName: backups, rules: [{id: a, enabled: true, condition: {type: Indefinite}}, {id: a, enabled: false, condition: {type: Indefinite}}]}}}`,
			wantErr:  "Duplicate value",
		},

		"R2BucketLifecycle": {
			manifest: `{kind: R2BucketLifecycle, spec: {forProvider: {bucketName: backups, rules: [{id: a, enabled: true, conditions: {prefix: logs/}, ` +
				`abortMultipartUploadsTransition: {condition: {type: Age, maxAge: 604800}}, ` +
				`deleteObjectsTransition: {condition: {type: Date, date: "2030-01-01T00:00:00Z"}}, ` +
				`storageClassTransitions: [{condition: {type: Age, maxAge: 86400}, storageClass: InfrequentAccess}]}]}}}`,
		},
		"R2BucketLifecycleAbortOnDate": {
			manifest: `{kind: R2BucketLifecycle, spec: {forProvider: {bucketName: backups, rules: [{id: a, enabled: true, abortMultipartUploadsTransition: {condition: {type: Date, date: "2030-01-01T00:00:00Z"}}}]}}}`,
			wantErr:  "an abortMultipartUploadsTransition condition must be of type Age",
		},
		"R2BucketLifecycleAgeWithDate": {
			manifest: `{kind: R2BucketLifecycle, spec: {forProvider: {bucketName: backups, rules: [{id: a, enabled: true, deleteObjectsTransition: {condition: {type: Age, maxAge: 1, date: "2030-01-01T00:00:00Z"}}}]}}}`,
			wantErr:  "type Age takes maxAge only, and type Date takes date only",
		},
		"R2BucketLifecycleStandardTransition": {
			manifest: `{kind: R2BucketLifecycle, spec: {forProvider: {bucketName: backups, rules: [{id: a, enabled: true, storageClassTransitions: [{condition: {type: Age, maxAge: 1}, storageClass: Standard}]}]}}}`,
			wantErr:  unsupported,
		},

		"R2ManagedDomain": {
			manifest: `{kind: R2ManagedDomain, spec: {forProvider: {bucketName: backups, jurisdiction: eu, enabled: false}}}`,
		},
		"R2ManagedDomainWithoutEnabled": {
			manifest: `{kind: R2ManagedDomain, spec: {forProvider: {bucketName: backups}}}`,
			wantErr:  "spec.forProvider.enabled: Required value",
		},

		"AccountToken": {
			manifest: `{kind: AccountToken, spec: {forProvider: {name: velero, definitionSecretRef: {name: velero-token-definition, key: definition}}, writeConnectionSecretToRef: {name: velero-token}}}`,
		},
		"AccountTokenWithoutDefinition": {
			manifest: `{kind: AccountToken, spec: {forProvider: {name: velero}}}`,
			wantErr:  needsDefinition,
		},
		"AccountTokenOnlyObserved": {
			manifest: `{kind: AccountToken, spec: {managementPolicies: [Observe], forProvider: {name: velero}}}`,
		},
		"AccountTokenObservedAndDeleted": {
			manifest: `{kind: AccountToken, spec: {managementPolicies: [Observe, Delete], forProvider: {name: velero}}}`,
		},
		"AccountTokenPaused": {
			manifest: `{kind: AccountToken, spec: {managementPolicies: [], forProvider: {name: velero}}}`,
		},
		"AccountTokenAllWithoutDefinition": {
			manifest: `{kind: AccountToken, spec: {managementPolicies: ["*"], forProvider: {name: velero}}}`,
			wantErr:  needsDefinition,
		},
		"AccountTokenCreateWithoutDefinition": {
			manifest: `{kind: AccountToken, spec: {managementPolicies: [Observe, Create], forProvider: {name: velero}}}`,
			wantErr:  needsDefinition,
		},
		"AccountTokenUpdateWithoutDefinition": {
			manifest: `{kind: AccountToken, spec: {managementPolicies: [Observe, Update], forProvider: {name: velero}}}`,
			wantErr:  needsDefinition,
		},
		"AccountTokenDefinitionInline": {
			manifest: `{kind: AccountToken, spec: {forProvider: {name: velero, definitionSecretRef: {name: d, key: k}, policies: []}}}`,
			wantErr:  "unknown field",
		},
		"AccountTokenSecretInOtherNamespace": {
			manifest: `{kind: AccountToken, spec: {forProvider: {name: velero, definitionSecretRef: {name: d, namespace: other, key: k}}}}`,
			wantErr:  "unknown field",
		},
		"DNSRecordApexCNAME": {
			manifest: dns + `name: example.com, type: CNAME, content: www.example.com, proxied: true, ttl: 1, flattenCname: false}}}`,
		},
		"DNSRecordTXT": {
			manifest: dns + `name: _dmarc.example.com, type: TXT, content: '"v=DMARC1; p=reject"', ttl: 3600, comment: ""}}}`,
		},
		"DNSRecordMX": {
			manifest: dns + `name: example.com, type: MX, content: mail.example.com, priority: 10}}}`,
		},
		"DNSRecordNS": {
			manifest: dns + `name: sub.example.com, type: NS, content: ns1.example.net}}}`,
		},
		"DNSRecordProxiedNS": {
			manifest: dns + `name: sub.example.com, type: NS, content: ns1.example.net, proxied: true}}}`,
			wantErr:  "only A, AAAA and CNAME records can be proxied",
		},
		"DNSRecordWildcardAAAA": {
			manifest: dns + `name: "*.example.com", type: AAAA, content: "2001:db8::1", ttl: 30}}}`,
		},
		"DNSRecordNameOutsideTheZone": {
			manifest: dns + `name: example.org, type: A, content: 192.0.2.1}}}`,
			wantErr:  "spec.forProvider.name must be spec.forProvider.zoneName or a name under it",
		},
		"DNSRecordNameEndsLikeTheZone": {
			manifest: dns + `name: www-example.com, type: A, content: 192.0.2.1}}}`,
			wantErr:  "spec.forProvider.name must be spec.forProvider.zoneName or a name under it",
		},
		"DNSRecordUppercaseName": {
			manifest: dns + `name: WWW.example.com, type: A, content: 192.0.2.1}}}`,
			wantErr:  "spec.forProvider.name in body should match",
		},
		"DNSRecordWildcardInsideALabel": {
			manifest: dns + `name: "a*.example.com", type: A, content: 192.0.2.1}}}`,
			wantErr:  "spec.forProvider.name in body should match",
		},
		"DNSRecordOtherType": {
			manifest: dns + `name: example.com, type: SRV, content: 10 5060 sip.example.com}}}`,
			wantErr:  unsupported,
		},
		"DNSRecordWithoutContent": {
			manifest: dns + `name: example.com, type: A}}}`,
			wantErr:  "spec.forProvider.content: Required value",
		},
		"DNSRecordEmptyContent": {
			manifest: dns + `name: example.com, type: A, content: ""}}}`,
			wantErr:  "spec.forProvider.content: Invalid value",
		},
		"DNSRecordTTLBetweenAutomaticAndThirty": {
			manifest: dns + `name: example.com, type: A, content: 192.0.2.1, ttl: 10}}}`,
			wantErr:  "spec.forProvider.ttl must be 1 (automatic) or 30 to 86400 seconds",
		},
		"DNSRecordTTLZero": {
			manifest: dns + `name: example.com, type: A, content: 192.0.2.1, ttl: 0}}}`,
			wantErr:  "spec.forProvider.ttl in body should be greater than or equal to 1",
		},
		"DNSRecordTTLOverADay": {
			manifest: dns + `name: example.com, type: A, content: 192.0.2.1, ttl: 86401}}}`,
			wantErr:  "spec.forProvider.ttl in body should be less than or equal to 86400",
		},
		"DNSRecordPriorityOnA": {
			manifest: dns + `name: example.com, type: A, content: 192.0.2.1, priority: 10}}}`,
			wantErr:  "spec.forProvider.priority is only for MX records",
		},
		"DNSRecordFlattenOnA": {
			manifest: dns + `name: example.com, type: A, content: 192.0.2.1, flattenCname: false}}}`,
			wantErr:  "spec.forProvider.flattenCname is only for CNAME records",
		},
		"DNSRecordProxiedTXT": {
			manifest: dns + `name: example.com, type: TXT, content: '"x"', proxied: true}}}`,
			wantErr:  "only A, AAAA and CNAME records can be proxied",
		},
		"DNSRecordUnproxiedTXT": {
			manifest: dns + `name: example.com, type: TXT, content: '"x"', proxied: false}}}`,
		},
		"DNSRecordProxiedWithTTL300": {
			manifest: dns + `name: example.com, type: A, content: 192.0.2.1, proxied: true, ttl: 300}}}`,
			wantErr:  "the ttl of a proxied record is 1 (automatic)",
		},
		"DNSRecordProxiedFlattened": {
			manifest: dns + `name: example.com, type: CNAME, content: www.example.com, proxied: true, flattenCname: true}}}`,
			wantErr:  "a proxied CNAME record cannot set flattenCname to true",
		},
		"DNSRecordUnproxiedFlattened": {
			manifest: dns + `name: www.example.com, type: CNAME, content: example.net, proxied: false, flattenCname: true}}}`,
		},

		"ProviderConfig": {
			manifest: pc + `{name: cloudflare, key: token}}}}`,
		},
		"ProviderConfigSecretInOtherNamespace": {
			manifest: pc + `{name: cloudflare, namespace: other, key: token}}}}`,
			wantErr:  "spec.credentials.secretRef.namespace: Invalid value: null: unknown field",
		},
		"ProviderConfigWithoutKey": {
			manifest: pc + `{name: cloudflare}}}}`,
			wantErr:  "spec.credentials.secretRef.key: Required value",
		},
		"ProviderConfigOtherSource": {
			manifest: `{kind: ProviderConfig, spec: {credentials: {source: Environment, secretRef: {name: cloudflare, key: token}}}}`,
			wantErr:  unsupported,
		},
		"ClusterProviderConfig": {
			manifest: cpc + `allowedNamespaces: [cloudflare-admin], credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: cloudflare, key: token}}}}`,
		},
		"ClusterProviderConfigNoNamespaces": {
			manifest: cpc + `allowedNamespaces: [], credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: cloudflare, key: token}}}}`,
			wantErr:  "spec.allowedNamespaces: Invalid value: 0: spec.allowedNamespaces in body should have at least 1 items",
		},
		"ClusterProviderConfigWithoutNamespaces": {
			manifest: cpc + `credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: cloudflare, key: token}}}}`,
			wantErr:  "spec.allowedNamespaces: Required value",
		},
		"ClusterProviderConfigWildcardNamespace": {
			manifest: cpc + `allowedNamespaces: ["*"], credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: cloudflare, key: token}}}}`,
			wantErr:  "spec.allowedNamespaces[0] in body should match",
		},
		"ClusterProviderConfigWithoutSecretNamespace": {
			manifest: cpc + `allowedNamespaces: [a], credentials: {source: Secret, secretRef: {name: cloudflare, key: token}}}}`,
			wantErr:  "spec.credentials.secretRef.namespace: Required value",
		},
		"ClusterProviderConfigOtherSource": {
			manifest: cpc + `allowedNamespaces: [a], credentials: {source: InjectedIdentity, secretRef: {namespace: crossplane-system, name: cloudflare, key: token}}}}`,
			wantErr:  unsupported,
		},
		"ClusterProviderConfigBaseURL": {
			manifest: cpc + `allowedNamespaces: [a], baseUrl: "https://evil.example", credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: cloudflare, key: token}}}}`,
			wantErr:  "spec.baseUrl: Invalid value: null: unknown field",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			obj := manifest(t, tc.manifest)
			c, ok := crds[key(obj)]
			if !ok {
				t.Fatalf("no CRD for %s", key(obj))
			}
			wantErrors(t, c.validate(obj), tc.wantErr)
		})
	}
}

// TestTransitionRules proves the rules that guard the fields that name the
// object a managed resource manages.
func TestTransitionRules(t *testing.T) {
	crds := loadCRDs(t)
	cases := map[string]struct {
		old, new string
		wantErr  string
	}{
		"ZoneSettingValueChanged": {
			old: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: nel, value: {enabled: true}}}}`,
			new: `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: nel, value: {enabled: false}}}}`,
		},
		"ZoneSettingZoneChanged": {
			old:     `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: nel, value: "on"}}}`,
			new:     `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.org, settingId: nel, value: "on"}}}`,
			wantErr: "spec.forProvider.zoneName is immutable",
		},
		"ZoneSettingSettingChanged": {
			old:     `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: nel, value: "on"}}}`,
			new:     `{kind: ZoneSetting, spec: {forProvider: {zoneName: example.com, settingId: email_obfuscation, value: "on"}}}`,
			wantErr: "spec.forProvider.settingId is immutable",
		},
		"BotManagementFieldChanged": {
			old: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, fightMode: true}}}`,
			new: `{kind: BotManagement, spec: {forProvider: {zoneName: example.com, fightMode: false}}}`,
		},
		"BotManagementZoneChanged": {
			old:     `{kind: BotManagement, spec: {forProvider: {zoneName: example.com}}}`,
			new:     `{kind: BotManagement, spec: {forProvider: {zoneName: example.org}}}`,
			wantErr: "spec.forProvider.zoneName is immutable",
		},
		"DNSRecordContentChanged": {
			old: `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, name: example.com, type: CNAME, content: a.example.com}}}`,
			new: `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, name: example.com, type: CNAME, content: b.example.com, ttl: 300, comment: c}}}`,
		},
		"DNSRecordZoneChanged": {
			old:     `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, name: www.example.com, type: A, content: 192.0.2.1}}}`,
			new:     `{kind: DNSRecord, spec: {forProvider: {zoneName: www.example.com, name: www.example.com, type: A, content: 192.0.2.1}}}`,
			wantErr: "spec.forProvider.zoneName is immutable",
		},
		"DNSRecordNameChanged": {
			old:     `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, name: www.example.com, type: A, content: 192.0.2.1}}}`,
			new:     `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, name: api.example.com, type: A, content: 192.0.2.1}}}`,
			wantErr: "spec.forProvider.name is immutable",
		},
		"DNSRecordTypeChanged": {
			old:     `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, name: www.example.com, type: A, content: 192.0.2.1}}}`,
			new:     `{kind: DNSRecord, spec: {forProvider: {zoneName: example.com, name: www.example.com, type: AAAA, content: 192.0.2.1}}}`,
			wantErr: "spec.forProvider.type is immutable",
		},
		"ZoneTypeChanged": {
			old: `{kind: Zone, spec: {forProvider: {name: example.com, type: full}}}`,
			new: `{kind: Zone, spec: {forProvider: {name: example.com, type: partial}}}`,
		},
		"ZoneNameChanged": {
			old:     `{kind: Zone, spec: {forProvider: {name: example.com}}}`,
			new:     `{kind: Zone, spec: {forProvider: {name: example.org}}}`,
			wantErr: "spec.forProvider.name is immutable",
		},
		"R2BucketStorageClassChanged": {
			old: `{kind: R2Bucket, spec: {forProvider: {name: backups, jurisdiction: eu, storageClass: Standard}}}`,
			new: `{kind: R2Bucket, spec: {forProvider: {name: backups, jurisdiction: eu, storageClass: InfrequentAccess}}}`,
		},
		"R2BucketNameChanged": {
			old:     `{kind: R2Bucket, spec: {forProvider: {name: backups}}}`,
			new:     `{kind: R2Bucket, spec: {forProvider: {name: archive}}}`,
			wantErr: "spec.forProvider.name is immutable",
		},
		"R2BucketJurisdictionChanged": {
			old:     `{kind: R2Bucket, spec: {forProvider: {name: backups, jurisdiction: default}}}`,
			new:     `{kind: R2Bucket, spec: {forProvider: {name: backups, jurisdiction: eu}}}`,
			wantErr: "spec.forProvider.jurisdiction is immutable",
		},
		"R2BucketLockBucketChanged": {
			old:     `{kind: R2BucketLock, spec: {forProvider: {bucketName: backups, rules: []}}}`,
			new:     `{kind: R2BucketLock, spec: {forProvider: {bucketName: archive, rules: []}}}`,
			wantErr: "spec.forProvider.bucketName is immutable",
		},
		"R2BucketLifecycleJurisdictionChanged": {
			old:     `{kind: R2BucketLifecycle, spec: {forProvider: {bucketName: backups, jurisdiction: eu, rules: []}}}`,
			new:     `{kind: R2BucketLifecycle, spec: {forProvider: {bucketName: backups, jurisdiction: fedramp, rules: []}}}`,
			wantErr: "spec.forProvider.jurisdiction is immutable",
		},
		"R2ManagedDomainEnabledChanged": {
			old: `{kind: R2ManagedDomain, spec: {forProvider: {bucketName: backups, enabled: true}}}`,
			new: `{kind: R2ManagedDomain, spec: {forProvider: {bucketName: backups, enabled: false}}}`,
		},
		"AccountTokenDefinitionChanged": {
			old: `{kind: AccountToken, spec: {forProvider: {name: velero, definitionSecretRef: {name: a, key: k}}}}`,
			new: `{kind: AccountToken, spec: {forProvider: {name: velero, definitionSecretRef: {name: b, key: k}}}}`,
		},
		"AccountTokenDefinitionRemoved": {
			old:     `{kind: AccountToken, spec: {forProvider: {name: velero, definitionSecretRef: {name: a, key: k}}}}`,
			new:     `{kind: AccountToken, spec: {forProvider: {name: velero}}}`,
			wantErr: needsDefinition,
		},
		"AccountTokenNameChanged": {
			old:     `{kind: AccountToken, spec: {forProvider: {name: velero, definitionSecretRef: {name: a, key: k}}}}`,
			new:     `{kind: AccountToken, spec: {forProvider: {name: loki, definitionSecretRef: {name: a, key: k}}}}`,
			wantErr: "spec.forProvider.name is immutable",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			old, obj := manifest(t, tc.old), manifest(t, tc.new)
			c, ok := crds[key(obj)]
			if !ok {
				t.Fatalf("no CRD for %s", key(obj))
			}
			wantErrors(t, c.validateUpdate(obj, old), tc.wantErr)
		})
	}
}
