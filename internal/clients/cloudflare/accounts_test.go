// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

func TestAccountID(t *testing.T) {
	cases := map[string]struct {
		accounts  int
		wantCount int // of the AccountError, or 0 for none
	}{
		"One":  {accounts: 1},
		"None": {accounts: 0, wantCount: 0},
		"Two":  {accounts: 2, wantCount: 2},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := newClient(t)
			srv.Accounts = tc.accounts
			id, err := c.AccountID(context.Background())
			if tc.accounts == 1 {
				if err != nil || id != cloudflaretest.AccountID {
					t.Fatalf("AccountID() = %q, %v; want the account", id, err)
				}
				return
			}
			var accErr *AccountError
			if !errors.As(err, &accErr) || accErr.Count != tc.wantCount {
				t.Fatalf("AccountID() = %q, %v; want an AccountError of %d accounts", id, err, tc.wantCount)
			}
			if strings.Contains(err.Error(), cloudflaretest.AccountID) {
				t.Errorf("error %q repeats the account ID", err)
			}
			// Only the first page is read, so a count above one is a
			// lower bound.
			if tc.wantCount > 1 && !strings.Contains(err.Error(), fmt.Sprintf("at least %d accounts", tc.wantCount)) {
				t.Errorf("error %q does not say the count is a lower bound", err)
			}
		})
	}
}

func TestAccountIDIsCached(t *testing.T) {
	srv, c := newClient(t)
	for range 3 {
		if _, err := c.AccountID(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(srv.RequestsTo(http.MethodGet, cloudflaretest.Prefix+"/accounts")); n != 1 {
		t.Errorf("three AccountID() calls listed the accounts %d times, want once", n)
	}
}

func TestAccountIDFails(t *testing.T) {
	srv, c := newClient(t)
	srv.Fail(http.MethodGet, cloudflaretest.Prefix+"/accounts", http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	if _, err := c.AccountID(context.Background()); statusOf(err) != http.StatusForbidden {
		t.Fatalf("AccountID() error = %v, want the 403", err)
	}
	// A failure is not cached.
	if id, err := c.AccountID(context.Background()); err != nil || id != cloudflaretest.AccountID {
		t.Fatalf("AccountID() after a failure = %q, %v", id, err)
	}
}
