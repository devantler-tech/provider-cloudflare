// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflaretest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// An AccountToken is an account-owned API token held by the fake. Its
// definition is kept as Cloudflare reports it: each policy with an ID, each
// permission group with a name and meta, and each IP address of the
// condition as a range.
type AccountToken struct {
	ID         string
	Name       string
	Status     string
	Value      string
	IssuedOn   time.Time
	ModifiedOn time.Time
	Policies   []map[string]any
	Condition  map[string]any
	NotBefore  string
	ExpiresOn  string
}

// AddToken adds an account token named name whose definition is the JSON
// object definition, as a client would send it, and returns it.
func (s *Server) AddToken(name, definition string) *AccountToken {
	s.Lock()
	defer s.Unlock()
	var def tokenDefinition
	if err := json.Unmarshal([]byte(definition), &def); err != nil {
		panic("cloudflaretest: AddToken takes a JSON definition: " + err.Error())
	}
	return s.addToken(name, def)
}

// tokenDefinition is what a client sends of a token.
type tokenDefinition struct {
	Name      string           `json:"name"`
	Status    string           `json:"status"`
	Policies  []map[string]any `json:"policies"`
	Condition map[string]any   `json:"condition"`
	NotBefore string           `json:"not_before"`
	ExpiresOn string           `json:"expires_on"`
}

func (s *Server) addToken(name string, def tokenDefinition) *AccountToken {
	s.seq++
	issued := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	t := &AccountToken{
		ID: fmt.Sprintf("%032x", 0x70ce7000+s.seq), Name: name, Status: "active",
		// A value shaped like Cloudflare's: 40 characters.
		Value:    fmt.Sprintf("fakeTokenValue_%025d", s.seq),
		IssuedOn: issued, ModifiedOn: issued,
	}
	s.define(t, def)
	s.Tokens[t.ID] = t
	return t
}

// define sets the token's definition and adds what Cloudflare adds to it.
func (s *Server) define(t *AccountToken, def tokenDefinition) {
	t.Policies = def.Policies
	for i, p := range t.Policies {
		p["id"] = fmt.Sprintf("%032x", 0x9011c7000+s.seq*100+i)
		groups, _ := p["permission_groups"].([]any) //nolint:errcheck // A policy without groups was refused.
		for _, g := range groups {
			if g, ok := g.(map[string]any); ok {
				g["name"] = "Fake permission group"
				g["meta"] = map[string]any{"key": "key", "value": "value"}
			}
		}
	}
	t.Condition = def.Condition
	if ip, ok := t.Condition["request_ip"].(map[string]any); ok {
		for _, k := range []string{"in", "not_in"} {
			if list, ok := ip[k].([]any); ok {
				for i, v := range list {
					list[i] = asRange(v)
				}
			}
		}
	}
	t.NotBefore, t.ExpiresOn = def.NotBefore, def.ExpiresOn
}

// asRange writes an IP address as the range of that address alone.
func asRange(v any) any {
	s, _ := v.(string) //nolint:errcheck // Anything else is kept.
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()).String()
	}
	return v
}

// tokenJSON is the token as Cloudflare reports it, with its policies, their
// permission groups and the IP ranges of its condition in the reverse order.
func tokenJSON(t *AccountToken) map[string]any {
	policies := []any{}
	for _, p := range slices.Backward(t.Policies) {
		c := maps.Clone(p)
		if groups, ok := p["permission_groups"].([]any); ok {
			c["permission_groups"] = reversed(groups)
		}
		policies = append(policies, c)
	}
	out := map[string]any{
		"id": t.ID, "name": t.Name, "status": t.Status, "policies": policies,
		"issued_on": t.IssuedOn, "modified_on": t.ModifiedOn,
	}
	if t.Condition != nil {
		out["condition"] = reversedCondition(t.Condition)
	}
	if t.NotBefore != "" {
		out["not_before"] = t.NotBefore
	}
	if t.ExpiresOn != "" {
		out["expires_on"] = t.ExpiresOn
	}
	return out
}

func reversedCondition(condition map[string]any) map[string]any {
	ip, ok := condition["request_ip"].(map[string]any)
	if !ok {
		return condition
	}
	rev := map[string]any{}
	for k, v := range ip {
		if list, ok := v.([]any); ok {
			v = reversed(list)
		}
		rev[k] = v
	}
	return map[string]any{"request_ip": rev}
}

// reversed returns a copy of list in the reverse order.
func reversed(list []any) []any {
	list = slices.Clone(list)
	slices.Reverse(list)
	return list
}

func (s *Server) tokenRoutes(mux *http.ServeMux) {
	const tokens = "/accounts/{account}/tokens"
	mux.HandleFunc("GET "+Prefix+tokens, s.listTokens)
	mux.HandleFunc("POST "+Prefix+tokens, s.createToken)
	mux.HandleFunc("PUT "+Prefix+tokens+"/{token}", s.updateToken)
	mux.HandleFunc("DELETE "+Prefix+tokens+"/{token}", s.deleteToken)
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	if !s.account(w, r) {
		return
	}
	q := r.URL.Query()
	page := positive(q.Get("page"), 1)
	perPage := min(positive(q.Get("per_page"), 20), s.PageSize)
	all := make([]*AccountToken, 0, len(s.Tokens))
	for _, t := range s.Tokens {
		all = append(all, t)
	}
	slices.SortFunc(all, func(a, b *AccountToken) int { return strings.Compare(a.ID, b.ID) })
	from := min((page-1)*perPage, len(all))
	to := min(from+perPage, len(all))
	result := []any{}
	for _, t := range all[from:to] {
		result = append(result, tokenJSON(t))
	}
	writePage(w, result, map[string]int{"page": page, "per_page": perPage, "count": to - from, "total_count": len(all)})
}

// definition reads and checks the definition of a token request.
func definition(w http.ResponseWriter, r *http.Request) (tokenDefinition, bool) {
	var def tokenDefinition
	if err := json.NewDecoder(r.Body).Decode(&def); err != nil || def.Name == "" || len(def.Policies) == 0 {
		writeError(w, http.StatusBadRequest, 1001, "Invalid request: name and policies required")
		return def, false
	}
	for _, p := range def.Policies {
		if groups, ok := p["permission_groups"].([]any); !ok || len(groups) == 0 {
			writeError(w, http.StatusBadRequest, 1001, "Invalid request: a policy needs permission groups")
			return def, false
		}
	}
	return def, true
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	if !s.account(w, r) {
		return
	}
	def, ok := definition(w, r)
	if !ok {
		return
	}
	t := s.addToken(def.Name, def)
	out := tokenJSON(t)
	out["value"] = t.Value
	writeResult(w, out)
}

// token returns the token of the request, or answers as Cloudflare does for
// an unknown one.
func (s *Server) token(w http.ResponseWriter, r *http.Request) *AccountToken {
	if !s.account(w, r) {
		return nil
	}
	t, ok := s.Tokens[r.PathValue("token")]
	if !ok {
		writeError(w, http.StatusNotFound, 1000, "Invalid API Token "+r.PathValue("token"))
		return nil
	}
	return t
}

// updateToken replaces the token: a field the request leaves out is gone.
func (s *Server) updateToken(w http.ResponseWriter, r *http.Request) {
	t := s.token(w, r)
	if t == nil {
		return
	}
	def, ok := definition(w, r)
	if !ok {
		return
	}
	t.Name = def.Name
	if def.Status != "" {
		t.Status = def.Status
	}
	s.define(t, def)
	t.ModifiedOn = time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	writeResult(w, tokenJSON(t))
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request) {
	if t := s.token(w, r); t != nil {
		delete(s.Tokens, t.ID)
		writeResult(w, map[string]string{"id": t.ID})
	}
}
