// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflaretest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func do(t *testing.T, s *Server, method, path, token, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, s.BaseURL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close() //nolint:errcheck // A test read.
	b, _ := io.ReadAll(res.Body)
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s %s: %v in %s", method, path, err, b)
	}
	if res.Header.Get("Cf-Ray") != RayID {
		t.Errorf("%s %s: no CF-Ray header", method, path)
	}
	return res.StatusCode, out
}

func TestNeedsTheToken(t *testing.T) {
	s := New(t)
	for _, token := range []string{"", "other"} {
		if status, _ := do(t, s, http.MethodGet, "/zones", token, ""); status != http.StatusUnauthorized {
			t.Errorf("GET /zones with token %q = %d, want 401", token, status)
		}
	}
	if status, _ := do(t, s, http.MethodGet, "/zones", Token, ""); status != http.StatusOK {
		t.Errorf("GET /zones with the token = %d, want 200", status)
	}
}

func TestListZonesPages(t *testing.T) {
	s := New(t)
	s.PageSize = 1
	a, b := s.AddZone("example.com"), s.AddZone("example.com")
	s.AddZone("example.org")
	var ids []string
	for _, page := range []string{"1", "2", "3"} {
		status, out := do(t, s, http.MethodGet, "/zones?name=example.com&per_page=50&page="+page, Token, "")
		if status != http.StatusOK {
			t.Fatalf("page %s: %d", page, status)
		}
		if info := out["result_info"].(map[string]any); info["per_page"] != 1.0 || info["total_count"] != 2.0 {
			t.Errorf("page %s: result_info %v", page, info)
		}
		for _, z := range out["result"].([]any) {
			ids = append(ids, z.(map[string]any)["id"].(string))
		}
	}
	if len(ids) != 2 || ids[0] != a.ID || ids[1] != b.ID {
		t.Errorf("listed %v, want %s and %s", ids, a.ID, b.ID)
	}
}

func TestSettingsAndBotManagement(t *testing.T) {
	s := New(t)
	z := s.AddZone("example.com")
	if status, out := do(t, s, http.MethodPatch, "/zones/"+z.ID+"/settings/nel", Token, `{"value":{"enabled":false}}`); status != http.StatusOK ||
		out["result"].(map[string]any)["value"].(map[string]any)["enabled"] != false {
		t.Errorf("PATCH nel = %d %v", status, out)
	}
	if status, _ := do(t, s, http.MethodPatch, "/zones/"+z.ID+"/settings/http2", Token, `{"value":"off"}`); status != http.StatusBadRequest {
		t.Errorf("PATCH of a setting that is not editable = %d, want 400", status)
	}
	if status, _ := do(t, s, http.MethodGet, "/zones/"+z.ID+"/settings/nope", Token, ""); status != http.StatusNotFound {
		t.Errorf("GET of an unknown setting = %d, want 404", status)
	}
	if status, out := do(t, s, http.MethodGet, "/zones/0123/settings/nel", Token, ""); status != http.StatusBadRequest ||
		!strings.Contains(out["errors"].([]any)[0].(map[string]any)["message"].(string), "/zones/0123/") {
		t.Errorf("GET of an unknown zone = %d %v, want 400 repeating the path", status, out)
	}
	if status, _ := do(t, s, http.MethodPut, "/zones/"+z.ID+"/bot_management", Token, `{"fight_mode":false,"using_latest_model":true}`); status != http.StatusBadRequest {
		t.Errorf("PUT with a read-only field = %d, want 400", status)
	}
	if status, out := do(t, s, http.MethodPut, "/zones/"+z.ID+"/bot_management", Token, `{"fight_mode":false}`); status != http.StatusOK ||
		len(out["result"].(map[string]any)) != 2 {
		t.Errorf("PUT replaces the whole configuration: %d %v", status, out)
	}
}

func TestFailOnce(t *testing.T) {
	s := New(t)
	s.Fail(http.MethodGet, Prefix+"/zones", http.StatusTooManyRequests, 971, "slow down")
	if status, out := do(t, s, http.MethodGet, "/zones", Token, ""); status != http.StatusTooManyRequests ||
		out["errors"].([]any)[0].(map[string]any)["code"] != 971.0 {
		t.Errorf("injected failure = %d %v", status, out)
	}
	if status, _ := do(t, s, http.MethodGet, "/zones", Token, ""); status != http.StatusOK {
		t.Errorf("second request = %d, want 200", status)
	}
	if n := len(s.RequestsTo(http.MethodGet, Prefix+"/zones")); n != 2 {
		t.Errorf("recorded %d requests, want 2", n)
	}
}

func TestZonesLifecycle(t *testing.T) {
	s := New(t)
	cases := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/zones", `{"account":{"id":"` + AccountID + `"},"name":"example.com"}`, http.StatusOK},
		{http.MethodPost, "/zones", `{"account":{"id":"` + AccountID + `"},"name":"example.com"}`, http.StatusBadRequest},
		{http.MethodPost, "/zones", `{"account":{"id":"00000000000000000000000000000000"},"name":"example.org"}`, http.StatusForbidden},
		{http.MethodPost, "/zones", `{"account":{"id":"` + AccountID + `"},"name":"example.net","type":"internal"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		if status, out := do(t, s, tc.method, tc.path, Token, tc.body); status != tc.want {
			t.Errorf("%s %s %s = %d %v, want %d", tc.method, tc.path, tc.body, status, out, tc.want)
		}
	}
	var id string
	for zid := range s.Zones {
		id = zid
	}
	if status, _ := do(t, s, http.MethodPatch, "/zones/"+id, Token, `{"type":"partial"}`); status != http.StatusOK || s.Zones[id].Type != "partial" {
		t.Errorf("PATCH the type = %d, type %q", status, s.Zones[id].Type)
	}
	if status, _ := do(t, s, http.MethodDelete, "/zones/"+id, Token, ""); status != http.StatusOK || len(s.Zones) != 0 {
		t.Errorf("DELETE = %d, %d zones left", status, len(s.Zones))
	}
}

func TestAccounts(t *testing.T) {
	s := New(t)
	s.Accounts = 2
	_, out := do(t, s, http.MethodGet, "/accounts", Token, "")
	if result, _ := out["result"].([]any); len(result) != 2 {
		t.Errorf("GET /accounts = %v, want two accounts", out)
	}
	if status, _ := do(t, s, http.MethodGet, "/accounts/00000000000000000000000000000000/r2/buckets/b", Token, ""); status != http.StatusBadRequest {
		t.Errorf("a request about another account = %d, want 400", status)
	}
}

func TestBucketRulesAreChecked(t *testing.T) {
	s := New(t)
	s.AddBucket("b", "default")
	base := "/accounts/" + AccountID + "/r2/buckets/b"
	cases := map[string]struct {
		path, body string
		want       int
	}{
		"Lock":                   {"/lock", `{"rules":[{"id":"a","enabled":true,"condition":{"type":"Indefinite"}}]}`, http.StatusOK},
		"LockWithoutCondition":   {"/lock", `{"rules":[{"id":"a","enabled":true}]}`, http.StatusBadRequest},
		"LockDuplicateIDs":       {"/lock", `{"rules":[{"id":"a","enabled":true,"condition":{}},{"id":"a","enabled":true,"condition":{}}]}`, http.StatusBadRequest},
		"LockWithoutRules":       {"/lock", `{}`, http.StatusBadRequest},
		"Lifecycle":              {"/lifecycle", `{"rules":[{"id":"a","enabled":false,"conditions":{"prefix":""}}]}`, http.StatusOK},
		"LifecycleWithoutPrefix": {"/lifecycle", `{"rules":[{"id":"a","enabled":false}]}`, http.StatusBadRequest},
		"ManagedDomain":          {"/domains/managed", `{"enabled":true}`, http.StatusOK},
		"ManagedDomainEmpty":     {"/domains/managed", `{}`, http.StatusBadRequest},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if status, out := do(t, s, http.MethodPut, base+tc.path, Token, tc.body); status != tc.want {
				t.Errorf("PUT %s %s = %d %v, want %d", tc.path, tc.body, status, out, tc.want)
			}
		})
	}
}

func TestTokensComeBackAsCloudflareReportsThem(t *testing.T) {
	s := New(t)
	tok := s.AddToken("t", `{"policies":[{"effect":"allow","permission_groups":[{"id":"a"},{"id":"b"}],"resources":{"r":"*"}}],"condition":{"request_ip":{"in":["192.0.2.1","2001:db8::1","198.51.100.0/24"]}}}`)
	_, out := do(t, s, http.MethodGet, "/accounts/"+AccountID+"/tokens", Token, "")
	b, err := json.Marshal(out["result"])
	if err != nil {
		t.Fatal(err)
	}
	var got []struct {
		ID       string `json:"id"`
		Policies []struct {
			ID               string `json:"id"`
			PermissionGroups []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"permission_groups"`
		} `json:"policies"`
		Condition struct {
			RequestIP struct {
				In []string `json:"in"`
			} `json:"request_ip"`
		} `json:"condition"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != tok.ID || len(got[0].Policies) != 1 {
		t.Fatalf("GET tokens = %s, want the token", b)
	}
	p := got[0].Policies[0]
	if p.ID == "" || len(p.PermissionGroups) != 2 || p.PermissionGroups[0].ID != "b" || p.PermissionGroups[0].Name == "" {
		t.Errorf("GET tokens = %s, want a policy ID and the groups reversed, with names", b)
	}
	if want := []string{"198.51.100.0/24", "2001:db8::1/128", "192.0.2.1/32"}; !slices.Equal(got[0].Condition.RequestIP.In, want) {
		t.Errorf("GET tokens: request_ip.in = %v, want %v", got[0].Condition.RequestIP.In, want)
	}
	if status, _ := do(t, s, http.MethodPost, "/accounts/"+AccountID+"/tokens", Token, `{"name":"t","policies":[]}`); status != http.StatusBadRequest {
		t.Errorf("POST a token without policies = %d, want 400", status)
	}
}

func TestDNSRecordsAreChecked(t *testing.T) {
	s := New(t)
	z := s.AddZone("example.com")
	cname := s.AddRecord(z, Record{Name: "example.com", Type: "CNAME", Content: "www.example.com", TTL: 1, Settings: map[string]any{"flatten_cname": false, "ipv4_only": true}})
	base := "/zones/" + z.ID + "/dns_records"
	cases := map[string]struct {
		method, path, body string
		want               int
	}{
		"Create":                  {http.MethodPost, "", `{"name":"www.example.com","type":"A","content":"192.0.2.1","ttl":1}`, http.StatusOK},
		"CreateOutsideTheZone":    {http.MethodPost, "", `{"name":"example.org","type":"A","content":"192.0.2.1","ttl":1}`, http.StatusBadRequest},
		"CreateProxiedTXT":        {http.MethodPost, "", `{"name":"example.com","type":"TXT","content":"\"x\"","ttl":1,"proxied":true}`, http.StatusBadRequest},
		"CreateMXWithoutPriority": {http.MethodPost, "", `{"name":"example.com","type":"MX","content":"mail.example.com","ttl":1}`, http.StatusBadRequest},
		"CreateSecondCNAME":       {http.MethodPost, "", `{"name":"example.com","type":"CNAME","content":"other.example.com","ttl":1}`, http.StatusBadRequest},
		"CreateBadTTL":            {http.MethodPost, "", `{"name":"a.example.com","type":"A","content":"192.0.2.1","ttl":2}`, http.StatusBadRequest},
		"CreateUnknownField":      {http.MethodPost, "", `{"name":"a.example.com","type":"A","content":"192.0.2.1","ttl":1,"tags":[]}`, http.StatusBadRequest},
		"EditChangesTheType":      {http.MethodPatch, "/" + cname.ID, `{"type":"A"}`, http.StatusBadRequest},
		"EditProxiedFlattened":    {http.MethodPatch, "/" + cname.ID, `{"proxied":true,"settings":{"flatten_cname":true}}`, http.StatusBadRequest},
		"GetMissing":              {http.MethodGet, "/00000000000000000000000000000000", "", http.StatusNotFound},
		"DeleteMissing":           {http.MethodDelete, "/00000000000000000000000000000000", "", http.StatusNotFound},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if status, out := do(t, s, tc.method, base+tc.path, Token, tc.body); status != tc.want {
				t.Errorf("%s %s %s = %d %v, want %d", tc.method, tc.path, tc.body, status, out, tc.want)
			}
		})
	}

	if status, _ := do(t, s, http.MethodGet, "/zones/00000000000000000000000000000000/dns_records", Token, ""); status != http.StatusBadRequest {
		t.Errorf("GET the records of an unknown zone = %d, want 400", status)
	}

	// A PATCH changes only what it carries, replaces the whole settings
	// object, and makes a proxied record's TTL automatic.
	if status, out := do(t, s, http.MethodPatch, base+"/"+cname.ID, Token, `{"ttl":300}`); status != http.StatusOK {
		t.Fatalf("PATCH ttl = %d %v", status, out)
	}
	status, out := do(t, s, http.MethodPatch, base+"/"+cname.ID, Token, `{"proxied":true,"settings":{"flatten_cname":false}}`)
	if status != http.StatusOK {
		t.Fatalf("PATCH proxied = %d %v", status, out)
	}
	got, _ := out["result"].(map[string]any)
	if got["ttl"] != 1.0 || got["content"] != "www.example.com" || got["zone_id"] != z.ID || got["comment"] != nil {
		t.Errorf("PATCH proxied = %v, want ttl 1, the content kept, the zone ID and a null comment", got)
	}
	if settings, _ := got["settings"].(map[string]any); len(settings) != 1 {
		t.Errorf("PATCH settings = %v, want the settings object replaced", settings)
	}
	if _, ok := got["priority"]; ok {
		t.Errorf("a CNAME record = %v, want no priority", got)
	}
}
