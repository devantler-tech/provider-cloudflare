// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudflare/cloudflare-go/v7/accounts"
)

// An AccountError reports that the API token does not see exactly one
// account, so the provider cannot tell in which account to manage R2 buckets
// and account tokens.
type AccountError struct {
	// Count is the number of accounts on the first page of the list, so a
	// token that sees more accounts than one page holds can see more.
	Count int
}

// Error describes the error and how to act on it.
func (e *AccountError) Error() string {
	if e.Count == 0 {
		return "the API token can see no account; it needs Account Settings Read on the account it manages"
	}
	return fmt.Sprintf("the API token can see at least %d accounts, so the provider cannot tell which one to manage; use a token of one account, such as an account-owned API token", e.Count)
}

// AccountID returns the ID of the one account the API token can see. It asks
// Cloudflare once per client and remembers the answer. The ID never leaves
// the provider: callers must not put it into a status, an event or an error.
func (c *Client) AccountID(ctx context.Context) (string, error) {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	if c.account != "" {
		return c.account, nil
	}
	// The first page is enough: more than one account on it is already too
	// many, and Cloudflare's default page holds more than one.
	res, err := c.accounts.List(ctx, accounts.AccountListParams{})
	if err != nil {
		return "", c.wrap(err)
	}
	if len(res.Result) != 1 {
		return "", &AccountError{Count: len(res.Result)}
	}
	id := res.Result[0].ID
	// The ID goes into request paths, and redact finds it in messages by
	// this shape.
	if !cloudflareIDPattern.MatchString(id) {
		return "", errors.New("the Cloudflare API returned an account ID that is not 32 hex digits")
	}
	c.account = id
	return id, nil
}
