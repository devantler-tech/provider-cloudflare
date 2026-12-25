// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	sdk "github.com/cloudflare/cloudflare-go/v7"
)

// maxErrorMessageBytes bounds the part of a Cloudflare error message that an
// error carries into conditions and events.
const maxErrorMessageBytes = 200

// redacted replaces an ID or the API token in an error message.
const redacted = "[redacted]"

// cloudflareID matches a Cloudflare object ID, such as a zone ID: 32
// lowercase hex digits.
var cloudflareID = regexp.MustCompile(`[0-9a-f]{32}`)

// An APIError is an error response of the Cloudflare API. It carries only
// what helps to act on it: never the request, its URL, its body or any
// header, and never an ID.
type APIError struct {
	StatusCode int
	// Code is the first error code Cloudflare reports, such as 1003.
	Code int64
	// Message is Cloudflare's explanation, truncated and redacted.
	Message string
	// RayID identifies the request to Cloudflare support.
	RayID string
}

// Error describes the error and how to act on it.
func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Cloudflare API answered %d", e.StatusCode)
	if e.Code != 0 {
		fmt.Fprintf(&b, " (code %d)", e.Code)
	}
	if e.Message != "" {
		b.WriteString(": " + e.Message)
	}
	if e.RayID != "" {
		b.WriteString(" (cf-ray " + e.RayID + ")")
	}
	if hint := hintFor(e.StatusCode); hint != "" && (e.StatusCode != http.StatusNotFound || e.missing()) {
		b.WriteString("; " + hint)
	}
	return b.String()
}

// The error codes with which Cloudflare says that an object does not exist.
const (
	codeNoRecord = 81044 // a DNS record
	codeNoBucket = 10006 // an R2 bucket
)

// missing reports whether Cloudflare itself says that a DNS record or an R2
// bucket does not exist. Any other 404 proves nothing: a proxy sends one
// without a code of Cloudflare's, and Cloudflare sends one for an unknown
// route too.
func (e *APIError) missing() bool {
	return e.StatusCode == http.StatusNotFound && (e.Code == codeNoRecord || e.Code == codeNoBucket)
}

// hintFor says what an error status usually means for this provider.
func hintFor(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "Cloudflare rejected the request as invalid"
	case http.StatusUnauthorized:
		return "Cloudflare rejected the API token; check the Secret the provider config names"
	case http.StatusForbidden:
		return "the API token is not allowed to do this; give it the permissions the provider's README lists for this kind"
	case http.StatusNotFound:
		return "the object does not exist"
	case http.StatusConflict:
		return "Cloudflare refused because of the object's current state"
	case http.StatusTooManyRequests:
		return "rate limited; the provider retries later"
	}
	if status >= http.StatusInternalServerError {
		return "the provider retries later"
	}
	return ""
}

// statusOf returns the HTTP status of an API error, or 0.
func statusOf(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode
	}
	return 0
}

// IsNotFound reports whether err is Cloudflare's own answer that a DNS record
// or an R2 bucket does not exist.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.missing()
}

// A ZoneNotFoundError reports that no zone of a name is visible to the API
// token.
type ZoneNotFoundError struct {
	Name string
}

// Error describes the error and how to act on it.
func (e *ZoneNotFoundError) Error() string {
	return fmt.Sprintf("no zone named %q is visible to the API token; check spec.forProvider.zoneName, and that the token has Zone Read on the zone", e.Name)
}

// IsZoneNotFound reports whether err is a ZoneNotFoundError.
func IsZoneNotFound(err error) bool {
	var e *ZoneNotFoundError
	return errors.As(err, &e)
}

// An AmbiguousZoneError reports that several zones of a name are visible to
// the API token, for example in different accounts.
type AmbiguousZoneError struct {
	Name  string
	Count int
}

// Error describes the error and how to act on it.
func (e *AmbiguousZoneError) Error() string {
	return fmt.Sprintf("%d zones named %q are visible to the API token, so the provider cannot tell which one to manage; limit the token to the account that holds the zone", e.Count, e.Name)
}

// wrap turns an error of the SDK into one that is safe to put into
// conditions, events and logs: without the request URL, which holds IDs, and
// without the given IDs, any other Cloudflare ID or the API token anywhere in
// the message.
func (c *Client) wrap(err error, ids ...string) error {
	if err == nil {
		return nil
	}
	var sdkErr *sdk.Error
	if errors.As(err, &sdkErr) {
		return c.apiError(sdkErr, ids...)
	}
	err = withoutPath(err)
	if msg := c.redact(err.Error(), ids...); msg != err.Error() {
		return errors.New(msg)
	}
	return err
}

// apiError keeps the safe parts of an SDK error. The SDK's own message
// repeats the request URL and the whole response body.
func (c *Client) apiError(e *sdk.Error, ids ...string) *APIError {
	out := &APIError{StatusCode: e.StatusCode}
	if e.Response != nil {
		out.StatusCode = e.Response.StatusCode
		out.RayID = rayID(e.Response.Header.Get("Cf-Ray"))
	}
	if len(e.Errors) > 0 {
		out.Code = e.Errors[0].Code
		out.Message = truncate(c.redact(e.Errors[0].Message, ids...))
	}
	return out
}

// redact replaces the given IDs, any other Cloudflare ID and the API token in
// s. Cloudflare's messages can repeat the request path, such as "Could not
// route to /client/v4/zones/<id>/...".
func (c *Client) redact(s string, ids ...string) string {
	if c.token != "" {
		s = strings.ReplaceAll(s, c.token, redacted)
	}
	for _, id := range ids {
		if id != "" {
			s = strings.ReplaceAll(s, id, redacted)
		}
	}
	return cloudflareID.ReplaceAllString(s, redacted)
}

// rayIDPattern is the shape of a CF-Ray header, such as 8f0a1b2c3d4e5f60-AMS.
var rayIDPattern = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)

// rayID keeps a CF-Ray header that looks like one.
func rayID(s string) string {
	if !rayIDPattern.MatchString(s) {
		return ""
	}
	return s
}

// withoutPath keeps only the scheme and host of the URL that a *url.Error
// repeats. A request URL holds the zone ID, and the error reaches the managed
// resource's conditions and events.
func withoutPath(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	safe := redacted
	if u, parseErr := url.Parse(urlErr.URL); parseErr == nil {
		safe = (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
	}
	if urlErr.URL == safe {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: safe, Err: urlErr.Err}
}

// truncate shortens s to maxErrorMessageBytes without splitting a rune.
func truncate(s string) string {
	if len(s) <= maxErrorMessageBytes {
		return s
	}
	cut := maxErrorMessageBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
