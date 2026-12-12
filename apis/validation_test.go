// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package apis_test

import (
	"context"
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
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

const (
	group = "cloudflare.m.crossplane.io"

	// unsupported is how the API server refuses a value outside an enum.
	unsupported = "Unsupported value"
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
		doc := map[string]any{}
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if len(doc) > 0 {
			out = append(out, doc)
		}
	}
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
	obj := map[string]any{}
	if err := yaml.Unmarshal([]byte(m), &obj); err != nil {
		t.Fatal(err)
	}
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
