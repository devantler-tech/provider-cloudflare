// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	sdk "github.com/cloudflare/cloudflare-go/v7"
)

const (
	// tokensPerPage is the page size of the token lookup, the most the API
	// takes.
	tokensPerPage = 50
	// maxTokenPages bounds the token lookup. Missing a token would create
	// a second one of its name, so a lookup that reaches the bound fails.
	maxTokenPages = 20
)

// A TokenDefinition is what an account-owned API token grants and when. It
// is private: it must never reach a status, an event, a log or an error.
type TokenDefinition struct {
	Policies  []TokenPolicy   `json:"policies"`
	Condition *TokenCondition `json:"condition,omitempty"`
	NotBefore *time.Time      `json:"not_before,omitempty"`
	ExpiresOn *time.Time      `json:"expires_on,omitempty"`
}

// A TokenPolicy grants or denies the permission groups on the resources.
// Decoding drops what Cloudflare adds to a policy, such as its ID.
type TokenPolicy struct {
	Effect           string                 `json:"effect"`
	PermissionGroups []TokenPermissionGroup `json:"permission_groups"`
	// Resources is a JSON object, kept as given.
	Resources json.RawMessage `json:"resources"`
}

// A TokenPermissionGroup names a permission group by its ID. Decoding drops
// the name and meta that Cloudflare adds.
type TokenPermissionGroup struct {
	ID string `json:"id"`
}

// A TokenCondition limits where a token may be used from.
type TokenCondition struct {
	RequestIP *TokenRequestIP `json:"request_ip,omitempty"`
}

// A TokenRequestIP lists the IP ranges a token may and may not be used from.
type TokenRequestIP struct {
	In    []string `json:"in,omitempty"`
	NotIn []string `json:"not_in,omitempty"`
}

// A Token is what the provider reads of an account-owned API token.
type Token struct {
	// ID never leaves the provider: callers must not put it into a status,
	// an event or an error.
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	IssuedOn   *time.Time `json:"issued_on,omitempty"`
	ModifiedOn *time.Time `json:"modified_on,omitempty"`
	LastUsedOn *time.Time `json:"last_used_on,omitempty"`
	TokenDefinition
}

// An AmbiguousTokenError reports that several account tokens have a name.
type AmbiguousTokenError struct {
	Name  string
	Count int
}

// Error describes the error and how to act on it.
func (e *AmbiguousTokenError) Error() string {
	return fmt.Sprintf("%d account API tokens are named %q, so the provider cannot tell which one to manage; rename or delete the others", e.Count, e.Name)
}

// errTooManyTokens reports a token lookup that reached its bound.
var errTooManyTokens = fmt.Errorf("the account has more than %d API tokens, more than the provider looks through", tokensPerPage*maxTokenPages)

// errTokenResponse replaces an error reading a token response, such as one
// decoding it, which could quote the response and the token value in it.
var errTokenResponse = errors.New("cannot read Cloudflare's answer about the account API token")

// tokensPath returns the path of the account's tokens, or of one of them,
// and the account ID.
func (c *Client) tokensPath(ctx context.Context, id string) (string, string, error) {
	account, err := c.AccountID(ctx)
	if err != nil {
		return "", "", err
	}
	path := "accounts/" + url.PathEscape(account) + "/tokens"
	if id != "" {
		path += "/" + url.PathEscape(id)
	}
	return path, account, nil
}

// FindToken returns the one account token named name, or nil when there is
// none. Several tokens of that name are an error.
func (c *Client) FindToken(ctx context.Context, name string) (*Token, error) {
	path, account, err := c.tokensPath(ctx, "")
	if err != nil {
		return nil, err
	}
	var found []Token
	for page := 1; ; page++ {
		if page > maxTokenPages {
			return nil, errTooManyTokens
		}
		var res struct {
			Result     []Token `json:"result"`
			ResultInfo struct {
				PerPage int `json:"per_page"`
			} `json:"result_info"`
		}
		query := "?page=" + strconv.Itoa(page) + "&per_page=" + strconv.Itoa(tokensPerPage)
		if err := c.api.Get(ctx, path+query, nil, &res); err != nil {
			return nil, c.tokenError(err, account)
		}
		for _, t := range res.Result {
			if t.Name == name {
				found = append(found, t)
			}
		}
		// The last page is short. Cloudflare can cap per_page below what
		// the provider asks for, so compare with the page size it reports.
		if len(res.Result) < max(res.ResultInfo.PerPage, 1) {
			break
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return checkToken(&found[0])
	default:
		return nil, &AmbiguousTokenError{Name: name, Count: len(found)}
	}
}

// checkToken checks the ID of a token the API returned.
func checkToken(t *Token) (*Token, error) {
	// The ID goes into request paths, and redact finds it in messages by
	// this shape.
	if !cloudflareIDPattern.MatchString(t.ID) {
		return nil, errors.New("the Cloudflare API returned an account API token ID that is not 32 hex digits")
	}
	return t, nil
}

// tokenWrite is the body of a request that creates or replaces a token.
type tokenWrite struct {
	Name   string `json:"name"`
	Status string `json:"status,omitempty"`
	TokenDefinition
}

// CreateToken creates an account token and returns it with its value, which
// Cloudflare shows only this once. The value is a credential: callers must
// put it only into the connection secret.
func (c *Client) CreateToken(ctx context.Context, name string, def TokenDefinition) (*Token, string, error) {
	path, account, err := c.tokensPath(ctx, "")
	if err != nil {
		return nil, "", err
	}
	var res struct {
		Result struct {
			Token
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := c.api.Post(ctx, path, tokenWrite{Name: name, TokenDefinition: def}, &res); err != nil {
		return nil, "", c.tokenWriteError(err, account)
	}
	if res.Result.Value == "" {
		return nil, "", errors.New("the Cloudflare API created the account API token but returned no value")
	}
	t, err := checkToken(&res.Result.Token)
	if err != nil {
		return nil, "", err
	}
	return t, res.Result.Value, nil
}

// UpdateToken replaces the token's name, status and definition.
func (c *Client) UpdateToken(ctx context.Context, id, name, status string, def TokenDefinition) (*Token, error) {
	path, account, err := c.tokensPath(ctx, id)
	if err != nil {
		return nil, err
	}
	var res struct {
		Result Token `json:"result"`
	}
	if err := c.api.Put(ctx, path, tokenWrite{Name: name, Status: status, TokenDefinition: def}, &res); err != nil {
		return nil, c.tokenWriteError(err, account, id)
	}
	return &res.Result, nil
}

// DeleteToken deletes the token.
func (c *Client) DeleteToken(ctx context.Context, id string) error {
	path, account, err := c.tokensPath(ctx, id)
	if err != nil {
		return err
	}
	if err := c.api.Delete(ctx, path, nil, nil); err != nil {
		return c.tokenError(err, account, id)
	}
	return nil
}

// tokenError makes an error of a token request safe. Only Cloudflare's
// error answer, a network error and the context's end keep their message:
// any other error, such as one decoding the response, could quote the
// response.
func (c *Client) tokenError(err error, ids ...string) error {
	var sdkErr *sdk.Error
	var urlErr *url.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &sdkErr), errors.As(err, &urlErr),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return c.wrap(err, ids...)
	default:
		return errTokenResponse
	}
}

// tokenWriteError makes an error of a request that sends a definition safe.
// It drops Cloudflare's message, which can quote the definition, such as an
// IP range it refuses, and keeps the status, code and ray ID.
func (c *Client) tokenWriteError(err error, ids ...string) error {
	err = c.tokenError(err, ids...)
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		apiErr.Message = ""
	}
	return err
}
