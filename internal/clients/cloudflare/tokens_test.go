// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

const (
	tokenName = "backups"
	// definition is a token definition as a client sends it.
	definition = `{"policies":[{"effect":"allow","permission_groups":[{"id":"bf7481a1826f439697cb59a20b22293e"},{"id":"b4992e1108244f5d8bfbd5744320c2e1"}],"resources":{"com.cloudflare.edge.r2.bucket.0000000000000000000000000000acc1_default_backups":"*"}}],"condition":{"request_ip":{"in":["192.0.2.1","198.51.100.0/24"]}}}`
)

// tokensPath is the fake's path of the account's tokens.
const tokensPath = cloudflaretest.Prefix + "/accounts/" + cloudflaretest.AccountID + "/tokens"

func TestFindToken(t *testing.T) {
	cases := map[string]struct {
		names    []string
		pageSize int
		wantErr  func(error) bool
		wantNil  bool
	}{
		"None":            {names: []string{"other"}, wantNil: true},
		"One":             {names: []string{"other", tokenName}},
		"OneOnSecondPage": {names: []string{"a", "b", tokenName}, pageSize: 2},
		"Two": {names: []string{tokenName, tokenName}, wantErr: func(err error) bool {
			var e *AmbiguousTokenError
			return errors.As(err, &e) && e.Count == 2
		}},
		// With pages of 2, one more token than maxTokenPages pages hold.
		"TooMany": {names: make([]string, 2*maxTokenPages+1), pageSize: 2, wantErr: func(err error) bool {
			return errors.Is(err, errTooManyTokens)
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := newClient(t)
			if tc.pageSize > 0 {
				srv.PageSize = tc.pageSize
			}
			var ids []string
			for _, n := range tc.names {
				ids = append(ids, srv.AddToken(n, definition).ID)
			}
			got, err := c.FindToken(context.Background(), tokenName)
			if tc.wantErr != nil {
				if err == nil || !tc.wantErr(err) {
					t.Fatalf("FindToken() = %+v, %v; want the expected error", got, err)
				}
				if containsAny(err.Error(), append(ids, cloudflaretest.AccountID)...) {
					t.Errorf("error %q repeats an ID", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantNil != (got == nil) {
				t.Fatalf("FindToken() = %+v, want nil %t", got, tc.wantNil)
			}
			if got != nil && got.Name != tokenName {
				t.Errorf("FindToken() = %+v, want the token named %q", got, tokenName)
			}
		})
	}
}

func TestFindTokenDropsServerFields(t *testing.T) {
	srv, c := newClient(t)
	srv.AddToken(tokenName, definition)
	got, err := c.FindToken(context.Background(), tokenName)
	if err != nil {
		t.Fatal(err)
	}
	issued := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	want := &Token{
		ID: got.ID, Name: tokenName, Status: "active", IssuedOn: &issued, ModifiedOn: &issued,
		TokenDefinition: TokenDefinition{
			Policies: []TokenPolicy{{
				Effect: "allow",
				// The fake reports the groups in the reverse order.
				PermissionGroups: []TokenPermissionGroup{{ID: "b4992e1108244f5d8bfbd5744320c2e1"}, {ID: "bf7481a1826f439697cb59a20b22293e"}},
				Resources:        json.RawMessage(`{"com.cloudflare.edge.r2.bucket.0000000000000000000000000000acc1_default_backups":"*"}`),
			}},
			Condition: &TokenCondition{RequestIP: &TokenRequestIP{In: []string{"198.51.100.0/24", "192.0.2.1/32"}}},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("FindToken(): -want, +got:\n%s", diff)
	}
}

func TestCreateUpdateDeleteToken(t *testing.T) {
	srv, c := newClient(t)
	ctx := context.Background()
	var def TokenDefinition
	if err := json.Unmarshal([]byte(definition), &def); err != nil {
		t.Fatal(err)
	}
	expires := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	def.ExpiresOn = &expires
	tok, value, err := c.CreateToken(ctx, tokenName, def)
	if err != nil {
		t.Fatal(err)
	}
	fake := srv.Tokens[tok.ID]
	if fake == nil || value != fake.Value || tok.Name != tokenName || tok.Status != "active" {
		t.Fatalf("CreateToken() = %+v, %q", tok, value)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(srv.RequestsTo(http.MethodPost, tokensPath)[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	if body["name"] != tokenName || body["expires_on"] != "2027-01-01T00:00:00Z" || body["status"] != nil || body["policies"] == nil || body["condition"] == nil {
		t.Errorf("CreateToken() sent %v", body)
	}

	def.Condition = nil
	if _, err := c.UpdateToken(ctx, tok.ID, tokenName, "disabled", def); err != nil {
		t.Fatal(err)
	}
	if fake.Status != "disabled" || fake.Condition != nil {
		t.Errorf("UpdateToken() left status %q and condition %v", fake.Status, fake.Condition)
	}
	if err := c.DeleteToken(ctx, tok.ID); err != nil {
		t.Fatal(err)
	}
	if len(srv.Tokens) != 0 {
		t.Errorf("DeleteToken() left %d tokens", len(srv.Tokens))
	}
	err = c.DeleteToken(ctx, tok.ID)
	if statusOf(err) != http.StatusNotFound || containsAny(err.Error(), tok.ID, cloudflaretest.AccountID) {
		t.Errorf("DeleteToken() of a deleted token: err = %v, want a 404 without IDs", err)
	}
}

// TestTokenWriteErrorsDropTheMessage proves that Cloudflare's message about
// a token write, which can quote the private definition, never reaches the
// error, and that the error keeps what helps: the status, code and ray ID.
func TestTokenWriteErrorsDropTheMessage(t *testing.T) {
	srv, c := newClient(t)
	ctx := context.Background()
	const quoted = "198.51.100.7/33"
	var def TokenDefinition
	if err := json.Unmarshal([]byte(definition), &def); err != nil {
		t.Fatal(err)
	}
	srv.Fail(http.MethodPost, tokensPath, http.StatusBadRequest, 1001, "invalid request_ip "+quoted)
	_, _, err := c.CreateToken(ctx, tokenName, def)
	if err == nil || containsAny(err.Error(), quoted) {
		t.Fatalf("CreateToken(): err = %v, want an error without Cloudflare's message", err)
	}
	for _, want := range []string{"400", "1001", cloudflaretest.RayID} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	tok := srv.AddToken(tokenName, definition)
	srv.Fail(http.MethodPut, tokensPath+"/"+tok.ID, http.StatusBadRequest, 1001, "invalid request_ip "+quoted)
	if _, err := c.UpdateToken(ctx, tok.ID, tokenName, "active", def); err == nil || containsAny(err.Error(), quoted, tok.ID) {
		t.Errorf("UpdateToken(): err = %v, want an error without Cloudflare's message", err)
	}
	// Negative control: the same message on a read is kept, so the check
	// would see it.
	srv.Fail(http.MethodGet, tokensPath, http.StatusBadRequest, 1001, "invalid request_ip "+quoted)
	if _, err := c.FindToken(ctx, tokenName); err == nil || !containsAny(err.Error(), quoted) {
		t.Errorf("FindToken(): err = %v, want Cloudflare's message", err)
	}
}

// TestTokenResponseErrorsNeverQuoteTheValue proves that a response the
// provider cannot decode never reaches the error: it holds the token value.
func TestTokenResponseErrorsNeverQuoteTheValue(t *testing.T) {
	const value = "SECRET-token-value-0123456789abcdefghijk"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/accounts") {
			fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":[{"id":%q}]}`, cloudflaretest.AccountID)
			return
		}
		fmt.Fprintf(w, `{"success":true,"errors":[],"messages":[],"result":{"id":"0123456789abcdef0123456789abcdef","value":%q,"issued_on":%q}}`, value, value)
	}))
	t.Cleanup(srv.Close)
	c, err := New(Settings{BaseURL: srv.URL + cloudflaretest.Prefix}, cloudflaretest.Token)
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := c.CreateToken(context.Background(), tokenName, TokenDefinition{})
	if !errors.Is(err, errTokenResponse) || got != "" {
		t.Fatalf("CreateToken() = %q, %v; want errTokenResponse", got, err)
	}
	if containsAny(err.Error(), value) {
		t.Errorf("error %q quotes the token value", err)
	}
	// Negative control: the decoder's own error would have quoted it.
	var raw struct {
		IssuedOn time.Time `json:"issued_on"`
	}
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"issued_on":%q}`, value)), &raw); err == nil || !containsAny(err.Error(), value) {
		t.Errorf("the decoder's error %v does not quote the value, so this test proves nothing", err)
	}
}
