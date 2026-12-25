// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package cloudflaretest is an in-memory fake of the parts of the Cloudflare
// API that the provider uses, for tests: the account list; the zone list with
// its name filter and page pagination, and creating, changing the type of and
// deleting a zone; GET and PATCH of a zone setting; GET and PUT of a zone's
// bot management configuration; a zone's DNS records; R2 buckets with their
// lock, lifecycle and managed domain configuration; and account-owned API
// tokens. Every response uses Cloudflare's envelope ({success, errors,
// messages, result}) and every request needs the fake's API token as a bearer
// token.
//
// Where Cloudflare does not document a behaviour, the fake takes the one that
// would hurt the provider most, so that the tests prove the provider copes
// with it: a PATCH of an object setting replaces the whole object, a PUT of
// bot management replaces the whole configuration, a PUT that carries a
// read-only field is refused, and a PATCH of a DNS record's settings replaces
// the whole settings object. An unknown zone or account ID is refused with a
// message that repeats the request path, as Cloudflare's "Could not route"
// errors do. Lists come back in another order than they were written, a token
// comes back with the fields Cloudflare adds to its policies, and a DNS record
// with its zone ID.
package cloudflaretest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// Token is the API token the fake accepts.
	Token = "fake-cloudflare-api-token-0123456789abcd" //nolint:gosec // A test value, not a credential.

	// Prefix is the path prefix of the API, as in
	// https://api.cloudflare.com/client/v4.
	Prefix = "/client/v4"

	// RayID is the CF-Ray header of every response.
	RayID = "8f0a1b2c3d4e5f60-AMS"

	// AccountID is the ID of the account the fake's token sees.
	AccountID = "0000000000000000000000000000acc1"
)

// readOnlyBotManagementFields are refused in a PUT of bot management.
var readOnlyBotManagementFields = []string{"using_latest_model", "stale_zone_configuration"}

// A Request is one request the fake received.
type Request struct {
	Method string
	Path   string
	Query  string
	// Body is the raw request body.
	Body          string
	Authorization string
	Header        http.Header
}

// JSON decodes the captured request body for assertions.
func (r Request) JSON(t *testing.T) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// A Setting of a zone.
type Setting struct {
	Value      json.RawMessage
	Editable   bool
	ModifiedOn *time.Time
}

// A Zone held by the fake.
type Zone struct {
	ID          string
	Name        string
	Status      string
	Type        string
	NameServers []string
	Settings    map[string]*Setting
	// BotManagement is the zone's whole bot management configuration.
	BotManagement map[string]any
	// Records holds the zone's DNS records by ID.
	Records map[string]*Record
}

type failure struct {
	method, path string
	status       int
	code         int64
	message      string
	page         bool
}

// A Server is the fake. Lock it to read or change its state while a test
// client may be using it.
type Server struct {
	*httptest.Server
	sync.Mutex

	// PageSize is the largest page the zone list returns, so that tests
	// cross page boundaries.
	PageSize int

	Requests []Request
	// Zones holds the zones by ID.
	Zones map[string]*Zone
	// Accounts is how many accounts the token sees. The first has the ID
	// AccountID.
	Accounts int
	// Buckets holds the account's R2 buckets.
	Buckets map[BucketKey]*Bucket
	// Tokens holds the account-owned API tokens by ID.
	Tokens map[string]*AccountToken

	failures []failure
	seq      int
}

// nameServers are the name servers the fake assigns to a zone.
var nameServers = []string{"ada.ns.cloudflare.com", "bob.ns.cloudflare.com"}

// NewServer returns a fake without zones, buckets or tokens, whose token sees
// one account. It does not listen: serve its Handler.
func NewServer() *Server {
	return &Server{
		PageSize: 50, Zones: map[string]*Zone{}, Accounts: 1,
		Buckets: map[BucketKey]*Bucket{}, Tokens: map[string]*AccountToken{},
	}
}

// New starts a fake like NewServer. It stops when the test ends.
func New(t *testing.T) *Server {
	t.Helper()
	s := NewServer()
	s.Server = httptest.NewServer(s.Handler())
	t.Cleanup(s.Close)
	return s
}

// Handler serves the fake API.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Lock()
		defer s.Unlock()
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body) //nolint:errcheck // A short read shows up as a bad body.
		}
		s.Requests = append(s.Requests, Request{
			Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(body),
			Authorization: r.Header.Get("Authorization"), Header: r.Header.Clone(),
		})
		r.Body = io.NopCloser(bytes.NewReader(body))
		w.Header().Set("Cf-Ray", RayID)
		for i, f := range s.failures {
			if f.method == r.Method && f.path == r.URL.Path {
				s.failures = slices.Delete(s.failures, i, i+1)
				if f.page {
					w.WriteHeader(f.status)
					_, _ = io.WriteString(w, f.message) //nolint:errcheck // The client sees a short body.
					return
				}
				writeError(w, f.status, f.code, f.message)
				return
			}
		}
		if r.Header.Get("Authorization") != "Bearer "+Token {
			writeError(w, http.StatusUnauthorized, 10000, "Authentication error")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// BaseURL is the base URL of the fake API.
func (s *Server) BaseURL() string { return s.URL + Prefix }

// Fail makes the next request with the method and path answer status with
// the Cloudflare error code and message.
func (s *Server) Fail(method, path string, status int, code int64, message string) {
	s.Lock()
	defer s.Unlock()
	s.failures = append(s.failures, failure{method: method, path: path, status: status, code: code, message: message})
}

// FailFromProxy makes the next request with the method and path answer status
// with a body that Cloudflare did not write, as a proxy would.
func (s *Server) FailFromProxy(method, path string, status int, body string) {
	s.Lock()
	defer s.Unlock()
	s.failures = append(s.failures, failure{method: method, path: path, status: status, message: body, page: true})
}

// RequestsTo returns the requests with the method whose path starts with
// prefix.
func (s *Server) RequestsTo(method, prefix string) []Request {
	s.Lock()
	defer s.Unlock()
	var out []Request
	for _, r := range s.Requests {
		if r.Method == method && strings.HasPrefix(r.Path, prefix) {
			out = append(out, r)
		}
	}
	return out
}

// Writes returns the requests that could change something: every one but
// the GETs.
func (s *Server) Writes() []Request {
	s.Lock()
	defer s.Unlock()
	var out []Request
	for _, r := range s.Requests {
		if r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

// AddZone adds a zone with Cloudflare's defaults for the settings and the
// bot management configuration of a free plan, and returns it. Adding a name
// twice adds a second zone of that name, as in a second account.
func (s *Server) AddZone(name string) *Zone {
	s.Lock()
	defer s.Unlock()
	s.seq++
	modified := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	z := &Zone{
		ID:          fmt.Sprintf("%032x", 0xc0ffee000+s.seq),
		Name:        name,
		Status:      "active",
		Type:        "full",
		NameServers: nameServers,
		Records:     map[string]*Record{},
		Settings: map[string]*Setting{
			"email_obfuscation": {Value: json.RawMessage(`"on"`), Editable: true, ModifiedOn: &modified},
			"nel":               {Value: json.RawMessage(`{"enabled":true}`), Editable: true},
			"security_header":   {Value: json.RawMessage(`{"strict_transport_security":{"enabled":false,"max_age":0,"include_subdomains":false,"preload":false,"nosniff":false}}`), Editable: true},
			"min_tls_version":   {Value: json.RawMessage(`"1.0"`), Editable: true},
			"http2":             {Value: json.RawMessage(`"on"`), Editable: false},
		},
		BotManagement: map[string]any{
			"fight_mode":                  true,
			"enable_js":                   true,
			"using_latest_model":          true,
			"crawler_protection":          "enabled",
			"ai_bots_protection":          "block",
			"ai_training":                 "block",
			"is_robots_txt_managed":       true,
			"ai_bots_migration_opt_out":   false,
			"bot_preference_sync_enabled": true,
		},
	}
	s.Zones[z.ID] = z
	return z
}

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/accounts", s.listAccounts)
	mux.HandleFunc("GET "+Prefix+"/zones", s.listZones)
	mux.HandleFunc("POST "+Prefix+"/zones", s.createZone)
	mux.HandleFunc("PATCH "+Prefix+"/zones/{zone}", s.editZone)
	mux.HandleFunc("DELETE "+Prefix+"/zones/{zone}", s.deleteZone)
	mux.HandleFunc("GET "+Prefix+"/zones/{zone}/settings/{setting}", s.getSetting)
	mux.HandleFunc("PATCH "+Prefix+"/zones/{zone}/settings/{setting}", s.editSetting)
	mux.HandleFunc("GET "+Prefix+"/zones/{zone}/bot_management", s.getBotManagement)
	mux.HandleFunc("PUT "+Prefix+"/zones/{zone}/bot_management", s.updateBotManagement)
	s.dnsRoutes(mux)
	s.r2Routes(mux)
	s.tokenRoutes(mux)
}

type zoneJSON struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Status      string   `json:"status"`
	Type        string   `json:"type"`
	NameServers []string `json:"name_servers"`
}

func zoneJSONOf(z *Zone) zoneJSON {
	return zoneJSON{ID: z.ID, Name: z.Name, Status: z.Status, Type: z.Type, NameServers: z.NameServers}
}

func (s *Server) listZones(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := positive(q.Get("page"), 1)
	perPage := min(positive(q.Get("per_page"), 20), s.PageSize)
	var all []zoneJSON
	for _, z := range s.Zones {
		if name := q.Get("name"); name == "" || name == z.Name {
			all = append(all, zoneJSONOf(z))
		}
	}
	slices.SortFunc(all, func(a, b zoneJSON) int { return strings.Compare(a.ID, b.ID) })
	from := min((page-1)*perPage, len(all))
	to := min(from+perPage, len(all))
	writePage(w, append([]zoneJSON{}, all[from:to]...), map[string]int{
		"page": page, "per_page": perPage, "count": to - from, "total_count": len(all),
		"total_pages": (len(all) + perPage - 1) / perPage,
	})
}

// positive parses a positive integer query parameter.
func positive(s string, fallback int) int {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n < 1 {
		return fallback
	}
	return int(n)
}

// zone returns the zone of the request, or answers as Cloudflare does for
// an unknown zone ID.
func (s *Server) zone(w http.ResponseWriter, r *http.Request) *Zone {
	z, ok := s.Zones[r.PathValue("zone")]
	if !ok {
		writeError(w, http.StatusBadRequest, 7003, "Could not route to "+r.URL.Path+", perhaps your object identifier is invalid?")
		return nil
	}
	return z
}

func settingJSON(id string, st *Setting) map[string]any {
	return map[string]any{"id": id, "value": st.Value, "editable": st.Editable, "modified_on": st.ModifiedOn}
}

func (s *Server) setting(w http.ResponseWriter, r *http.Request) (string, *Setting) {
	z := s.zone(w, r)
	if z == nil {
		return "", nil
	}
	id := r.PathValue("setting")
	st, ok := z.Settings[id]
	if !ok {
		writeError(w, http.StatusNotFound, 1003, "Unrecognized zone setting name")
		return "", nil
	}
	return id, st
}

func (s *Server) getSetting(w http.ResponseWriter, r *http.Request) {
	if id, st := s.setting(w, r); st != nil {
		writeResult(w, settingJSON(id, st))
	}
}

func (s *Server) editSetting(w http.ResponseWriter, r *http.Request) {
	id, st := s.setting(w, r)
	if st == nil {
		return
	}
	var body struct {
		Value json.RawMessage `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Value) == 0 {
		writeError(w, http.StatusBadRequest, 1001, "Invalid request: value required")
		return
	}
	if !st.Editable {
		writeError(w, http.StatusBadRequest, 1007, "Setting is not editable on this plan")
		return
	}
	modified := time.Now().UTC().Truncate(time.Second)
	st.Value, st.ModifiedOn = body.Value, &modified
	writeResult(w, settingJSON(id, st))
}

func (s *Server) getBotManagement(w http.ResponseWriter, r *http.Request) {
	if z := s.zone(w, r); z != nil {
		writeResult(w, z.BotManagement)
	}
}

func (s *Server) updateBotManagement(w http.ResponseWriter, r *http.Request) {
	z := s.zone(w, r)
	if z == nil {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body == nil {
		writeError(w, http.StatusBadRequest, 1001, "Invalid request body")
		return
	}
	for _, k := range readOnlyBotManagementFields {
		if _, ok := body[k]; ok {
			writeError(w, http.StatusBadRequest, 1001, k+" is read-only")
			return
		}
	}
	body["using_latest_model"] = true
	z.BotManagement = body
	writeResult(w, z.BotManagement)
}

// writePage answers a page of a list.
func writePage(w http.ResponseWriter, result any, info map[string]int) {
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true, "errors": []any{}, "messages": []any{}, "result": result, "result_info": info,
	})
}

func writeResult(w http.ResponseWriter, result any) {
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result})
}

func writeError(w http.ResponseWriter, status int, code int64, message string) {
	writeJSON(w, status, map[string]any{
		"success": false, "messages": []any{}, "result": nil,
		"errors": []map[string]any{{"code": code, "message": message}},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b) //nolint:errcheck // The client sees a short body.
}
