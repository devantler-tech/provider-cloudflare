// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package accounttoken

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"slices"

	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

// The errors about the definition name the Secret and key, never anything
// of the value: it is private.
const (
	errNoDefinition  = "spec.forProvider.definitionSecretRef is not set, and creating or updating the account API token needs it"
	errSecretMissing = "cannot read the token definition: there is no Secret %q in namespace %q"
	errSecretGet     = "cannot read the token definition from Secret %q in namespace %q"
	errKeyMissing    = "cannot read the token definition: Secret %q in namespace %q has no key %q"
	errNotDefinition = "the value of key %q of Secret %q in namespace %q is not a token definition: %s"
)

// readDefinition reads and checks the token definition the spec names.
func readDefinition(ctx context.Context, kube client.Reader, cr *v1alpha1.AccountToken) (*cloudflare.TokenDefinition, error) {
	ref, ns := cr.Spec.ForProvider.DefinitionSecretRef, cr.GetNamespace()
	if ref == nil {
		return nil, errors.New(errNoDefinition)
	}
	s := &corev1.Secret{}
	if err := kube.Get(ctx, types.NamespacedName{Namespace: ns, Name: ref.Name}, s); err != nil {
		if kerrors.IsNotFound(err) {
			return nil, errors.Errorf(errSecretMissing, ref.Name, ns)
		}
		return nil, errors.Wrapf(err, errSecretGet, ref.Name, ns)
	}
	v, ok := s.Data[ref.Key]
	if !ok || len(v) == 0 {
		return nil, errors.Errorf(errKeyMissing, ref.Name, ns, ref.Key)
	}
	def, reason := parseDefinition(v)
	if reason != "" {
		return nil, errors.Errorf(errNotDefinition, ref.Key, ref.Name, ns, reason)
	}
	return def, nil
}

// parseDefinition decodes and checks a definition. It returns why the value
// is not one, in words that never quote it: not even the JSON decoder's
// error, which can quote a character of it.
func parseDefinition(v []byte) (*cloudflare.TokenDefinition, string) {
	var def cloudflare.TokenDefinition
	if err := json.Unmarshal(v, &def); err != nil {
		return nil, "it is not a JSON object with policies, and optionally a condition and not_before and expires_on as RFC 3339 times"
	}
	if len(def.Policies) == 0 {
		return nil, "it has no policies"
	}
	for i, p := range def.Policies {
		if reason := checkPolicy(p); reason != "" {
			return nil, fmt.Sprintf("policy %d %s", i+1, reason)
		}
	}
	if ip := requestIP(&def); ip != nil {
		for _, r := range slices.Concat(ip.In, ip.NotIn) {
			if _, ok := ipRange(r); !ok {
				return nil, "an entry of condition.request_ip is not an IP address or range"
			}
		}
	}
	return &def, ""
}

// checkPolicy returns what is wrong with a policy, or "".
func checkPolicy(p cloudflare.TokenPolicy) string {
	if p.Effect != "allow" && p.Effect != "deny" {
		return "has an effect other than allow or deny"
	}
	if len(p.PermissionGroups) == 0 {
		return "has no permission groups"
	}
	for _, g := range p.PermissionGroups {
		if g.ID == "" {
			return "has a permission group without an id"
		}
	}
	var resources map[string]any
	if err := json.Unmarshal(p.Resources, &resources); err != nil || resources == nil {
		return "has resources that are not a JSON object"
	}
	return ""
}

// sameDefinition reports whether the token has the definition want. Only
// what want sets is compared: the policies always, the IP ranges and dates
// when set. Lists are compared in any order, IP ranges as the ranges they
// stand for, resources as JSON values and dates as instants. What Cloudflare
// adds, such as policy IDs and permission group names, is not compared.
func sameDefinition(want, got *cloudflare.TokenDefinition) bool {
	if !reconciler.SameSet(want.Policies, got.Policies, samePolicy) {
		return false
	}
	if want.NotBefore != nil && !reconciler.SameTime(want.NotBefore, got.NotBefore) {
		return false
	}
	if want.ExpiresOn != nil && !reconciler.SameTime(want.ExpiresOn, got.ExpiresOn) {
		return false
	}
	return sameRequestIP(requestIP(want), requestIP(got))
}

// sameRequestIP compares the lists of IP ranges that want sets.
func sameRequestIP(want, got *cloudflare.TokenRequestIP) bool {
	if want == nil {
		return true
	}
	if got == nil {
		got = &cloudflare.TokenRequestIP{}
	}
	return (want.In == nil || sameRanges(want.In, got.In)) && (want.NotIn == nil || sameRanges(want.NotIn, got.NotIn))
}

func samePolicy(a, b cloudflare.TokenPolicy) bool {
	return a.Effect == b.Effect && sameJSON(a.Resources, b.Resources) &&
		sameStrings(groupIDs(a.PermissionGroups), groupIDs(b.PermissionGroups))
}

func groupIDs(groups []cloudflare.TokenPermissionGroup) []string {
	ids := make([]string, 0, len(groups))
	for _, g := range groups {
		ids = append(ids, g.ID)
	}
	return ids
}

// sameJSON reports whether two JSON documents hold the same value.
func sameJSON(a, b json.RawMessage) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

// sameRanges reports whether two lists of IP addresses and ranges stand for
// the same ranges: an address is the range of that address alone.
func sameRanges(a, b []string) bool {
	norm := func(list []string) []string {
		out := make([]string, 0, len(list))
		for _, s := range list {
			if r, ok := ipRange(s); ok {
				s = r
			}
			out = append(out, s)
		}
		return out
	}
	return sameStrings(norm(a), norm(b))
}

// sameStrings reports whether two lists hold the same strings, in any order
// and however often.
func sameStrings(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// ipRange returns an IP address or range as a range in canonical form.
func ipRange(s string) (string, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked().String(), true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()).String(), true
	}
	return "", false
}

func requestIP(def *cloudflare.TokenDefinition) *cloudflare.TokenRequestIP {
	if def.Condition == nil {
		return nil
	}
	return def.Condition.RequestIP
}

// desired is the definition to put: the policies of want, and the condition
// and dates of want where it sets them, else those the token has, so that
// the write changes nothing want leaves out.
func desired(want *cloudflare.TokenDefinition, live *cloudflare.Token) cloudflare.TokenDefinition {
	out := cloudflare.TokenDefinition{
		Policies: want.Policies, Condition: live.Condition, NotBefore: live.NotBefore, ExpiresOn: live.ExpiresOn,
	}
	if want.NotBefore != nil {
		out.NotBefore = want.NotBefore
	}
	if want.ExpiresOn != nil {
		out.ExpiresOn = want.ExpiresOn
	}
	if w := requestIP(want); w != nil {
		ip := cloudflare.TokenRequestIP{}
		if g := requestIP(&live.TokenDefinition); g != nil {
			ip = *g
		}
		if w.In != nil {
			ip.In = w.In
		}
		if w.NotIn != nil {
			ip.NotIn = w.NotIn
		}
		out.Condition = &cloudflare.TokenCondition{RequestIP: &ip}
	}
	return out
}
