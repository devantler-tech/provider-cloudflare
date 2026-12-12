// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflaretest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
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
