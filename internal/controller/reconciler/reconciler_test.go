// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"context"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpfake "github.com/crossplane/crossplane-runtime/v2/pkg/resource/fake"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

const (
	mrNamespace = "cloudflare-admin"
	configName  = "default"
)

type managedExternal = managed.TypedExternalClient[*v1alpha1.ZoneSetting]

type tracker struct{ tracked int }

func (t *tracker) Track(context.Context, resource.ModernManaged) error {
	t.tracked++
	return nil
}

func tokenSecret(ns, key, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "cloudflare"},
		Data:       map[string][]byte{key: []byte(token)},
	}
}

func cpc(allowed ...string) *v1alpha1.ClusterProviderConfig {
	return &v1alpha1.ClusterProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Name: configName},
		Spec: v1alpha1.ClusterProviderConfigSpec{
			AllowedNamespaces: allowed,
			Credentials: v1alpha1.ClusterProviderCredentials{
				Source:    xpv2.CredentialsSourceSecret,
				SecretRef: v1alpha1.CredentialsSecretRef{Namespace: "crossplane-system", Name: "cloudflare", Key: "token"},
			},
		},
	}
}

func pc(ns string) *v1alpha1.ProviderConfig {
	return &v1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: configName},
		Spec: v1alpha1.ProviderConfigSpec{
			Credentials: v1alpha1.ProviderCredentials{
				Source:    xpv2.CredentialsSourceSecret,
				SecretRef: v1alpha1.LocalCredentialsSecretRef{Name: "cloudflare", Key: "token"},
			},
		},
	}
}

func zoneSetting(ns, kind string) *v1alpha1.ZoneSetting {
	cr := &v1alpha1.ZoneSetting{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "example"}}
	if kind != "" {
		cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: kind, Name: configName})
	}
	return cr
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func TestNewClient(t *testing.T) {
	notSecret := cpc(mrNamespace)
	notSecret.Spec.Credentials.Source = xpv2.CredentialsSourceEnvironment
	cases := map[string]struct {
		objs      []client.Object
		mg        *v1alpha1.ZoneSetting
		wantErr   string
		wantTrack int
	}{
		"ClusterProviderConfigAllowed": {
			objs:      []client.Object{tokenSecret("crossplane-system", "token", cloudflaretest.Token+"\n"), cpc("other", mrNamespace)},
			mg:        zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantTrack: 1,
		},
		"ProviderConfig": {
			objs:      []client.Object{tokenSecret(mrNamespace, "token", cloudflaretest.Token), pc(mrNamespace)},
			mg:        zoneSetting(mrNamespace, v1alpha1.ProviderConfigKind),
			wantTrack: 1,
		},
		"ProviderConfigOfAnotherNamespace": {
			objs:    []client.Object{tokenSecret("other", "token", cloudflaretest.Token), pc("other")},
			mg:      zoneSetting(mrNamespace, v1alpha1.ProviderConfigKind),
			wantErr: "cannot get ProviderConfig",
		},
		"ProviderConfigSecretOfAnotherNamespace": {
			// The Secret is looked up beside the ProviderConfig only.
			objs:      []client.Object{tokenSecret("crossplane-system", "token", cloudflaretest.Token), pc(mrNamespace)},
			mg:        zoneSetting(mrNamespace, v1alpha1.ProviderConfigKind),
			wantErr:   "cannot get the API token Secret",
			wantTrack: 1,
		},
		"NamespaceNotAllowed": {
			objs:    []client.Object{tokenSecret("crossplane-system", "token", cloudflaretest.Token), cpc("other")},
			mg:      zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: `namespace "cloudflare-admin" is not in spec.allowedNamespaces of ClusterProviderConfig "default"`,
		},
		"NoNamespaceAllowed": {
			objs:    []client.Object{tokenSecret("crossplane-system", "token", cloudflaretest.Token), cpc()},
			mg:      zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: "is not in spec.allowedNamespaces",
		},
		"NoProviderConfigRef": {
			mg:      zoneSetting(mrNamespace, ""),
			wantErr: "no providerConfigRef is set",
		},
		"OtherKind": {
			mg:      zoneSetting(mrNamespace, "SomethingElse"),
			wantErr: "providerConfigRef.kind must be ProviderConfig or ClusterProviderConfig",
		},
		"MissingClusterProviderConfig": {
			mg:      zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: "cannot get ClusterProviderConfig",
		},
		"NotSecret": {
			objs:    []client.Object{tokenSecret("crossplane-system", "token", cloudflaretest.Token), notSecret},
			mg:      zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: "spec.credentials.source must be Secret",
		},
		"MissingSecret": {
			objs:      []client.Object{cpc(mrNamespace)},
			mg:        zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr:   "cannot get the API token Secret",
			wantTrack: 1,
		},
		"MissingKey": {
			objs:      []client.Object{tokenSecret("crossplane-system", "other", cloudflaretest.Token), cpc(mrNamespace)},
			mg:        zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr:   `has no key "token"`,
			wantTrack: 1,
		},
		"EmptyToken": {
			objs:      []client.Object{tokenSecret("crossplane-system", "token", " \n"), cpc(mrNamespace)},
			mg:        zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr:   "the API token is empty",
			wantTrack: 1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := cloudflaretest.New(t)
			srv.AddZone("example.com")
			kube := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(tc.objs...).Build()
			usage := &tracker{}
			c, err := NewClient(context.Background(), kube, usage, cloudflare.Settings{BaseURL: srv.BaseURL()}, tc.mg)
			if usage.tracked != tc.wantTrack {
				t.Errorf("usage tracked %d times, want %d", usage.tracked, tc.wantTrack)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("NewClient() error = %v, want one containing %q", err, tc.wantErr)
				}
				if strings.Contains(err.Error(), cloudflaretest.Token) {
					t.Fatalf("NewClient() error %q repeats the token", err)
				}
				// A refused managed resource never reaches Cloudflare.
				if n := len(srv.RequestsTo("GET", "/")); n != 0 {
					t.Fatalf("a refused managed resource sent %d requests to Cloudflare", n)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			if _, err := c.ZoneID(context.Background(), "example.com"); err != nil {
				t.Fatalf("the client does not authenticate with the Secret's token: %v", err)
			}
		})
	}
}

// TestConnectRefusesBeforeAnyCall drives the connector the managed reconciler
// uses, so the refusal is proven where it matters.
func TestConnectRefusesBeforeAnyCall(t *testing.T) {
	srv := cloudflaretest.New(t)
	kube := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(tokenSecret("crossplane-system", "token", cloudflaretest.Token), cpc("trusted")).Build()
	usage := &tracker{}
	called := false
	conn := &Connector[*v1alpha1.ZoneSetting]{Kube: kube, Usage: usage, Settings: cloudflare.Settings{BaseURL: srv.BaseURL()}, External: func(*cloudflare.Client) managedExternal {
		called = true
		return nil
	}}
	if _, err := conn.Connect(context.Background(), zoneSetting("untrusted", v1alpha1.ClusterProviderConfigKind)); err == nil {
		t.Fatal("Connect() accepted a managed resource from a namespace that is not allowed")
	}
	if called || usage.tracked != 0 || len(srv.RequestsTo("GET", "/")) != 0 {
		t.Fatalf("a refused Connect built a client (%v), tracked usage (%d) or called Cloudflare (%d)", called, usage.tracked, len(srv.RequestsTo("GET", "/")))
	}
}

func TestSame(t *testing.T) {
	cases := map[string]struct {
		want, got *bool
		same      bool
	}{
		"Unset":       {want: nil, got: ptr.To(true), same: true},
		"UnsetNoLive": {want: nil, got: nil, same: true},
		"Equal":       {want: ptr.To(false), got: ptr.To(false), same: true},
		"Different":   {want: ptr.To(false), got: ptr.To(true)},
		"NotReported": {want: ptr.To(false), got: nil},
	}
	for name, tc := range cases {
		if got := Same(tc.want, tc.got); got != tc.same {
			t.Errorf("%s: Same() = %t, want %t", name, got, tc.same)
		}
	}
}

func TestFill(t *testing.T) {
	var unset *string
	if !Fill(&unset, ptr.To("a")) || *unset != "a" {
		t.Error("Fill did not fill an unset field")
	}
	set := ptr.To("b")
	if Fill(&set, ptr.To("a")) || *set != "b" {
		t.Error("Fill changed a set field")
	}
	var stays *string
	if Fill(&stays, nil) || stays != nil {
		t.Error("Fill filled a field Cloudflare does not report")
	}
	live := ptr.To("c")
	var copied *string
	Fill(&copied, live)
	*live = "changed"
	if *copied != "c" {
		t.Error("Fill aliases the observed value")
	}
}

func TestDrift(t *testing.T) {
	got := Drift(map[string]bool{"b": false, "a": false, "c": true})
	if strings.Join(got, ",") != "a,b" {
		t.Errorf("Drift() = %v, want [a b]", got)
	}
}

func TestCheckExternalName(t *testing.T) {
	const msg = "the external name is not %q"
	cases := map[string]struct {
		name    string
		wantErr string
	}{
		"Unset": {},
		"Same":  {name: "always_use_https"},
		"Other": {name: "ssl", wantErr: `the external name is not "always_use_https"`},
	}
	for name, tc := range cases {
		mg := zoneSetting(mrNamespace, "")
		if tc.name != "" {
			meta.SetExternalName(mg, tc.name)
		}
		err := CheckExternalName(mg, "always_use_https", msg)
		if (err == nil) != (tc.wantErr == "") || (err != nil && err.Error() != tc.wantErr) {
			t.Errorf("%s: CheckExternalName() = %v, want %q", name, err, tc.wantErr)
		}
	}
}

func TestUserSet(t *testing.T) {
	spec := v1alpha1.ZoneParameters{Name: "example.com", Type: ptr.To("full")}
	if got := UserSet(spec, nil); got.Type == nil || *got.Type != "full" {
		t.Errorf("UserSet() without a kept copy = %+v, want the spec", got)
	}
	kept := &v1alpha1.ZoneParameters{Name: "example.com"}
	if got := UserSet(spec, kept); got.Type != nil {
		t.Errorf("UserSet() = %+v, want the kept copy, which leaves the type unset", got)
	}
}

func TestLateInitializes(t *testing.T) {
	mg := zoneSetting(mrNamespace, "")
	if !LateInitializes(mg) {
		t.Error("LateInitializes() = false without policies")
	}
	mg.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve, xpv2.ManagementActionUpdate})
	if LateInitializes(mg) {
		t.Error("LateInitializes() = true without the LateInitialize policy")
	}
	mg.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionAll})
	if !LateInitializes(mg) {
		t.Error("LateInitializes() = false with the * policy")
	}
}

// TestDeleteWithoutCredentials runs the managed reconciler on a ZoneSetting
// that is being deleted after its ClusterProviderConfig and token Secret are
// gone: the finalizer must still come off, and Cloudflare must not be called.
func TestDeleteWithoutCredentials(t *testing.T) {
	srv := cloudflaretest.New(t)
	cr := zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind)
	cr.SetFinalizers([]string{managed.FinalizerName})
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	scheme := newScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr).WithStatusSubresource(cr).Build()
	usage := &tracker{}
	r := managed.NewReconciler(&xpfake.Manager{Client: kube, Scheme: scheme, Logger: logr.Discard()},
		resource.ManagedKind(v1alpha1.ZoneSettingGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.ZoneSetting](&Connector[*v1alpha1.ZoneSetting]{
			Kube: kube, Usage: usage, Settings: cloudflare.Settings{BaseURL: srv.BaseURL()},
			External: func(*cloudflare.Client) managedExternal {
				t.Fatal("Connect built a Cloudflare client for a ZoneSetting that is being deleted")
				return nil
			},
		}),
		managed.WithLogger(logging.NewNopLogger()),
	)
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(cr)}); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), &v1alpha1.ZoneSetting{})
	if !kerrors.IsNotFound(err) {
		t.Fatalf("the ZoneSetting kept its finalizer: Get() error = %v, want NotFound", err)
	}
	if usage.tracked != 0 || len(srv.RequestsTo("GET", "/")) != 0 {
		t.Fatalf("deleting tracked usage (%d) or called Cloudflare (%d)", usage.tracked, len(srv.RequestsTo("GET", "/")))
	}
}

// TestConnectWhileDeletingWhenTheKindDeletes proves that a kind whose
// deletion changes Cloudflare gets a real client while it is being deleted,
// and that the namespace check still comes first.
func TestConnectWhileDeletingWhenTheKindDeletes(t *testing.T) {
	cases := map[string]struct {
		allowed    string
		wantClient bool
	}{
		"Allowed":    {allowed: mrNamespace, wantClient: true},
		"NotAllowed": {allowed: "other"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := cloudflaretest.New(t)
			kube := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(tokenSecret("crossplane-system", "token", cloudflaretest.Token), cpc(tc.allowed)).Build()
			cr := zoneSetting(mrNamespace, v1alpha1.ClusterProviderConfigKind)
			cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
			called := false
			conn := &Connector[*v1alpha1.ZoneSetting]{
				Kube: kube, Usage: &tracker{}, Settings: cloudflare.Settings{BaseURL: srv.BaseURL()}, Deletes: true,
				External: func(*cloudflare.Client) managedExternal {
					called = true
					return nil
				},
			}
			_, err := conn.Connect(context.Background(), cr)
			if (err == nil) != tc.wantClient || called != tc.wantClient {
				t.Fatalf("Connect() of a deleting managed resource: err = %v, built a client %t; want a client %t", err, called, tc.wantClient)
			}
		})
	}
}
