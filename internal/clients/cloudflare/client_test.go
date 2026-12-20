// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

// zone is the name of the zone the tests look up.
const zone = "example.com"

func newClient(t *testing.T) (*cloudflaretest.Server, *Client) {
	t.Helper()
	srv := cloudflaretest.New(t)
	c, err := New(Settings{BaseURL: srv.BaseURL()}, cloudflaretest.Token)
	if err != nil {
		t.Fatal(err)
	}
	return srv, c
}

func newClientWithPageSize(t *testing.T, pageSize int) (*cloudflaretest.Server, *Client) {
	t.Helper()
	srv, c := newClient(t)
	if pageSize > 0 {
		srv.PageSize = pageSize
	}
	return srv, c
}

func newClientWithZone(t *testing.T) (*cloudflaretest.Server, *Client, *cloudflaretest.Zone) {
	t.Helper()
	srv, c := newClient(t)
	return srv, c, srv.AddZone(zone)
}

func TestNew(t *testing.T) {
	cases := map[string]struct {
		base, token string
		wantErr     bool
	}{
		"Default":           {token: "t"},
		"TrimsToken":        {base: "https://api.example", token: "  t\n"},
		"LoopbackHTTP":      {base: "http://127.0.0.1:8080/client/v4", token: "t"},
		"LocalhostHTTP":     {base: "http://localhost:8080", token: "t"},
		"EmptyToken":        {token: " \n", wantErr: true},
		"RemoteHTTP":        {base: "http://api.cloudflare.com/client/v4", token: "t", wantErr: true},
		"NoHost":            {base: "https://", token: "t", wantErr: true},
		"NotURL":            {base: "::", token: "t", wantErr: true},
		"OtherScheme":       {base: "ftp://api.cloudflare.com", token: "t", wantErr: true},
		"LoopbackLookalike": {base: "http://127.0.0.1.example.com", token: "t", wantErr: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, err := New(Settings{BaseURL: tc.base}, tc.token)
			if (err != nil) != tc.wantErr {
				t.Fatalf("New(...): err = %v, want error %t", err, tc.wantErr)
			}
			if err == nil && c.token != strings.TrimSpace(tc.token) {
				t.Errorf("New(...): token not trimmed")
			}
		})
	}
}

func TestAuthorize(t *testing.T) {
	c, err := New(Settings{BaseURL: "https://api.cloudflare.com/client/v4"}, "secret-token")
	if err != nil {
		t.Fatal(err)
	}
	next := func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: req.Header, Body: http.NoBody}, nil
	}
	for _, u := range []string{"https://evil.example/client/v4/zones", "http://api.cloudflare.com/client/v4/zones", "https://api.cloudflare.com:8443/zones"} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
		called := false
		res, err := c.authorize(req, func(r *http.Request) (*http.Response, error) { called = true; return next(r) })
		if res != nil {
			_ = res.Body.Close()
		}
		if err == nil || called || req.Header.Get("Authorization") != "" {
			t.Errorf("authorize(%s): err = %v, sent = %t; want a refusal without the token", u, err, called)
		}
		if err != nil && strings.Contains(err.Error(), "secret-token") {
			t.Errorf("authorize(%s): error repeats the token", u)
		}
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.cloudflare.com/client/v4/zones", nil)
	res, err := c.authorize(req, next)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close() //nolint:errcheck // An empty body.
	if res.Header.Get("Authorization") != "Bearer secret-token" {
		t.Errorf("authorize(api.cloudflare.com): err = %v, Authorization = %q", err, res.Header.Get("Authorization"))
	}
}

func TestRequestsCarryTheTokenAndNoRetries(t *testing.T) {
	srv, c := newClient(t)
	srv.AddZone(zone)
	srv.Fail(http.MethodGet, cloudflaretest.Prefix+"/zones", http.StatusServiceUnavailable, 0, "down")
	if _, err := c.ZoneID(context.Background(), zone); err == nil {
		t.Fatal("ZoneID: want the injected error")
	}
	reqs := srv.RequestsTo(http.MethodGet, cloudflaretest.Prefix+"/zones")
	if len(reqs) != 1 {
		t.Fatalf("ZoneID sent %d requests after a 503, want 1: the SDK must not retry", len(reqs))
	}
	if reqs[0].Authorization != "Bearer "+cloudflaretest.Token {
		t.Errorf("Authorization = %q, want the bearer token", reqs[0].Authorization)
	}
}

func TestRedirectsAreRefused(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the client followed a redirect to %s with Authorization %q", r.URL, r.Header.Get("Authorization"))
	}))
	t.Cleanup(target.Close)
	redirector := httptest.NewServer(http.RedirectHandler(target.URL+"/elsewhere", http.StatusFound))
	t.Cleanup(redirector.Close)
	c, err := New(Settings{BaseURL: redirector.URL}, "secret-token")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.ZoneID(context.Background(), zone)
	if err == nil || !strings.Contains(err.Error(), "redirect") || strings.Contains(err.Error(), "secret-token") {
		t.Errorf("ZoneID: err = %v, want a refused redirect without the token", err)
	}
}

func TestZoneID(t *testing.T) {
	cases := map[string]struct {
		zones    []string
		pageSize int
		lookup   string
		wantID   int // index into zones of the expected zone, or -1
		wantErr  func(error) bool
	}{
		"NoMatch": {
			zones: []string{"example.org"}, lookup: zone, wantID: -1,
			wantErr: IsZoneNotFound,
		},
		"OneMatch": {
			zones: []string{"example.org", zone, "sub.example.com"}, lookup: zone, wantID: 1,
		},
		"TwoMatches": {
			zones: []string{zone, zone}, lookup: zone, wantID: -1,
			wantErr: func(err error) bool {
				var e *AmbiguousZoneError
				return errors.As(err, &e) && e.Count == 2
			},
		},
		"TwoMatchesOnTwoPages": {
			zones: []string{zone, zone}, pageSize: 1, lookup: zone, wantID: -1,
			wantErr: func(err error) bool {
				var e *AmbiguousZoneError
				return errors.As(err, &e) && e.Count == 2
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := newClientWithPageSize(t, tc.pageSize)
			var ids []string
			for _, z := range tc.zones {
				ids = append(ids, srv.AddZone(z).ID)
			}
			got, err := c.ZoneID(context.Background(), tc.lookup)
			if tc.wantErr != nil {
				if err == nil || !tc.wantErr(err) {
					t.Fatalf("ZoneID(%q): err = %v, want the expected error", tc.lookup, err)
				}
				for _, id := range ids {
					if strings.Contains(err.Error(), id) {
						t.Errorf("ZoneID(%q): error %q repeats a zone ID", tc.lookup, err)
					}
				}
				return
			}
			if err != nil || got != ids[tc.wantID] {
				t.Fatalf("ZoneID(%q) = %q, %v; want %q", tc.lookup, got, err, ids[tc.wantID])
			}
			q := srv.RequestsTo(http.MethodGet, cloudflaretest.Prefix+"/zones")[0].Query
			if v, _ := url.ParseQuery(q); v.Get("name") != tc.lookup {
				t.Errorf("ZoneID(%q) sent query %q, want the name filter", tc.lookup, q)
			}
		})
	}
}

func TestSettings(t *testing.T) {
	cases := map[string]struct {
		setting   string
		value     string
		wantGet   string
		wantPatch string
	}{
		"String": {
			setting: "email_obfuscation", value: `"off"`,
			wantGet: `"on"`, wantPatch: `{"value":"off"}`,
		},
		"Object": {
			setting: "nel", value: `{"enabled":false}`,
			wantGet: `{"enabled":true}`, wantPatch: `{"value":{"enabled":false}}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c, z := newClientWithZone(t)
			got, err := c.GetSetting(context.Background(), z.ID, tc.setting)
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != tc.setting || string(got.Value) != tc.wantGet || got.Editable == nil || !*got.Editable {
				t.Errorf("GetSetting = %+v, want id %s, value %s, editable", got, tc.setting, tc.wantGet)
			}
			edited, err := c.EditSetting(context.Background(), z.ID, tc.setting, json.RawMessage(tc.value))
			if err != nil {
				t.Fatal(err)
			}
			if string(edited.Value) != tc.value || edited.ModifiedOn.IsZero() {
				t.Errorf("EditSetting = %+v, want value %s and a modification time", edited, tc.value)
			}
			patches := srv.RequestsTo(http.MethodPatch, cloudflaretest.Prefix+"/zones/"+z.ID+"/settings/"+tc.setting)
			if len(patches) != 1 || patches[0].Body != tc.wantPatch {
				t.Errorf("EditSetting sent %+v, want one PATCH with body %s", patches, tc.wantPatch)
			}
		})
	}
}

func TestEditSettingRefusesInvalidJSON(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	if _, err := c.EditSetting(context.Background(), z.ID, "nel", json.RawMessage(`{`)); err == nil {
		t.Error("EditSetting({): want an error")
	}
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("EditSetting({) sent %+v", w)
	}
}

func TestBotManagement(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	live, err := c.GetBotManagement(context.Background(), z.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := BotManagementFields{
		FightMode: ptr.To(true), EnableJS: ptr.To(true), CrawlerProtection: ptr.To("enabled"),
		AIBotsProtection: ptr.To("block"), AITraining: ptr.To("block"),
	}
	if diff := cmp.Diff(want, live.BotManagementFields); diff != "" {
		t.Errorf("GetBotManagement: -want, +got:\n%s", diff)
	}

	got, err := c.UpdateBotManagement(context.Background(), z.ID, live, BotManagementFields{
		FightMode: ptr.To(false), AITraining: ptr.To("disabled"),
	})
	if err != nil {
		t.Fatal(err)
	}
	puts := srv.RequestsTo(http.MethodPut, cloudflaretest.Prefix+"/zones/"+z.ID+"/bot_management")
	if len(puts) != 1 {
		t.Fatalf("UpdateBotManagement sent %d PUTs, want 1", len(puts))
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(puts[0].Body), &sent); err != nil {
		t.Fatal(err)
	}
	// Every live field but the read-only one, with the two set fields
	// changed: fields the provider does not manage keep their live values.
	wantSent := map[string]any{
		"fight_mode": false, "enable_js": true, "crawler_protection": "enabled",
		"ai_bots_protection": "block", "ai_training": "disabled", "is_robots_txt_managed": true,
		"ai_bots_migration_opt_out": false, "bot_preference_sync_enabled": true,
	}
	if diff := cmp.Diff(wantSent, sent); diff != "" {
		t.Errorf("UpdateBotManagement body: -want, +got:\n%s", diff)
	}
	want.FightMode, want.AITraining = ptr.To(false), ptr.To("disabled")
	if diff := cmp.Diff(want, got.BotManagementFields); diff != "" {
		t.Errorf("UpdateBotManagement result: -want, +got:\n%s", diff)
	}
}

func TestBotManagementWithUnexpectedFieldTypes(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	srv.Lock()
	z.BotManagement = map[string]any{"fight_mode": "yes", "enable_js": nil, "ai_training": 3, "future_field": map[string]any{"a": 1}}
	srv.Unlock()
	live, err := c.GetBotManagement(context.Background(), z.ID)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(BotManagementFields{}, live.BotManagementFields); diff != "" {
		t.Errorf("GetBotManagement: fields of unexpected types must read as unset: -want, +got:\n%s", diff)
	}
	if _, err := c.UpdateBotManagement(context.Background(), z.ID, live, BotManagementFields{EnableJS: ptr.To(false)}); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(srv.RequestsTo(http.MethodPut, cloudflaretest.Prefix+"/zones/")[0].Body), &sent)
	if sent["future_field"] == nil || sent["fight_mode"] != "yes" || sent["enable_js"] != false {
		t.Errorf("UpdateBotManagement sent %v, want the unknown and unmanaged fields kept", sent)
	}
}

func TestUpdateBotManagementNeedsLive(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	if _, err := c.UpdateBotManagement(context.Background(), z.ID, nil, BotManagementFields{}); err == nil {
		t.Error("UpdateBotManagement(nil live): want an error")
	}
	if w := srv.Writes(); len(w) != 0 {
		t.Errorf("UpdateBotManagement(nil live) sent %+v", w)
	}
}

// TestErrorsAreSanitized checks that no error carries the API token or a zone
// ID: errors reach conditions, events and logs.
func TestErrorsAreSanitized(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	path := cloudflaretest.Prefix + "/zones/" + z.ID + "/settings/nel"

	check := func(t *testing.T, err error, want ...string) {
		t.Helper()
		if err == nil {
			t.Fatal("want an error")
		}
		msg := err.Error()
		for _, secret := range []string{cloudflaretest.Token, z.ID, path} {
			if strings.Contains(msg, secret) {
				t.Errorf("error %q repeats %q", msg, secret)
			}
		}
		for _, w := range want {
			if !strings.Contains(msg, w) {
				t.Errorf("error %q does not say %q", msg, w)
			}
		}
	}

	t.Run("MessageRepeatsZoneIDAndToken", func(t *testing.T) {
		srv.Fail(http.MethodGet, path, http.StatusForbidden, 9109, "token "+cloudflaretest.Token+" may not read zone "+z.ID)
		_, err := c.GetSetting(context.Background(), z.ID, "nel")
		check(t, err, "403", "9109", cloudflaretest.RayID, "permissions the provider's README lists")
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Errorf("error %v is not an APIError with status 403", err)
		}
	})
	t.Run("UnknownZoneID", func(t *testing.T) {
		_, err := c.GetSetting(context.Background(), "0123456789abcdef0123456789abcdef", "nel")
		check(t, err, "7003", "Could not route")
		if strings.Contains(err.Error(), "0123456789abcdef0123456789abcdef") {
			t.Errorf("error %q repeats the zone ID", err)
		}
	})
	t.Run("UnknownSetting", func(t *testing.T) {
		_, err := c.GetSetting(context.Background(), z.ID, "nope")
		check(t, err, "404")
		if !IsNotFound(err) {
			t.Errorf("IsNotFound(%v) = false", err)
		}
	})
	t.Run("PutRefused", func(t *testing.T) {
		live, err := c.GetBotManagement(context.Background(), z.ID)
		if err != nil {
			t.Fatal(err)
		}
		srv.Fail(http.MethodPut, cloudflaretest.Prefix+"/zones/"+z.ID+"/bot_management", http.StatusBadRequest, 1001, "bad "+z.ID)
		_, err = c.UpdateBotManagement(context.Background(), z.ID, live, BotManagementFields{FightMode: ptr.To(false)})
		check(t, err, "400", "1001")
	})
	t.Run("WrongToken", func(t *testing.T) {
		other, err := New(Settings{BaseURL: srv.BaseURL()}, "wrong-token-value")
		if err != nil {
			t.Fatal(err)
		}
		_, err = other.GetBotManagement(context.Background(), z.ID)
		check(t, err, "401")
		if strings.Contains(err.Error(), "wrong-token-value") {
			t.Errorf("error %q repeats the token", err)
		}
	})
	t.Run("TransportError", func(t *testing.T) {
		closed := httptest.NewServer(http.NotFoundHandler())
		closed.Close()
		other, err := New(Settings{BaseURL: closed.URL + cloudflaretest.Prefix}, cloudflaretest.Token)
		if err != nil {
			t.Fatal(err)
		}
		_, err = other.GetSetting(context.Background(), z.ID, "nel")
		check(t, err)
	})
}

func TestAPIErrorHints(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 409, 429, 500, 503} {
		if hintFor(status) == "" {
			t.Errorf("hintFor(%d) is empty", status)
		}
	}
	if hintFor(418) != "" {
		t.Errorf("hintFor(418) = %q, want none", hintFor(418))
	}
}

func TestRayID(t *testing.T) {
	for in, want := range map[string]string{
		"8f0a1b2c3d4e5f60-AMS":   "8f0a1b2c3d4e5f60-AMS",
		"":                       "",
		"bad ray\nInjected: yes": "",
		strings.Repeat("a", 65):  "",
	} {
		if got := rayID(in); got != want {
			t.Errorf("rayID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWithoutPath(t *testing.T) {
	err := withoutPath(&url.Error{Op: "Get", URL: "https://api.cloudflare.com/client/v4/zones/abc?x=1", Err: errors.New("boom")})
	if got, want := err.Error(), `Get "https://api.cloudflare.com": boom`; got != want {
		t.Errorf("withoutPath: %q, want %q", got, want)
	}
	plain := errors.New("plain")
	if !errors.Is(withoutPath(plain), plain) {
		t.Error("withoutPath changed an error without a URL")
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("short"); got != "short" {
		t.Errorf("truncate(short) = %q", got)
	}
	long := strings.Repeat("é", maxErrorMessageBytes)
	got := truncate(long)
	if len(got) > maxErrorMessageBytes+3 || !strings.HasSuffix(got, "...") || !strings.HasPrefix(long, strings.TrimSuffix(got, "...")) {
		t.Errorf("truncate(long) = %q", got)
	}
}
