// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package cloudflare is the provider's client for the parts of the Cloudflare
// API it manages: zones, found by name, with their settings, bot management
// configuration and DNS records, and, in the API token's account, R2 buckets
// with their lock, lifecycle and managed domain configuration, and
// account-owned API tokens.
// It wraps the official Go SDK and authenticates with an API token.
package cloudflare

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	sdk "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/bot_management"
	"github.com/cloudflare/cloudflare-go/v7/dns"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/devantler-tech/provider-cloudflare/internal/version"
)

const (
	// DefaultBaseURL is the Cloudflare API.
	DefaultBaseURL = "https://api.cloudflare.com/client/v4"

	// DefaultTimeout bounds every HTTP request.
	DefaultTimeout = 30 * time.Second
)

// userAgent identifies the provider in Cloudflare's audit and access logs.
func userAgent() string { return "provider-cloudflare/" + version.Version }

// Settings are the provider-wide settings of every client. They come from
// the provider's command line, never from a Kubernetes object that a user
// can write, because they decide where the provider sends its API tokens.
type Settings struct {
	// BaseURL of the Cloudflare API. Must be https, or http on a loopback
	// address for tests.
	BaseURL string

	// HTTPClient sends every request. It must not follow redirects.
	HTTPClient *http.Client
}

// errRedirect refuses every redirect: following one would resend the API
// token to wherever a response points.
var errRedirect = errors.New("refusing to follow a redirect from the Cloudflare API")

// errNoToken is a Secret key without a token.
var errNoToken = errors.New("the API token is empty")

// NewHTTPClient returns an HTTP client that times out after DefaultTimeout
// and never follows redirects.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout: DefaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errRedirect
		},
	}
}

// complete fills in the defaults of unset settings and checks the base URL.
func (s Settings) complete() (Settings, *url.URL, error) {
	if s.BaseURL == "" {
		s.BaseURL = DefaultBaseURL
	}
	s.BaseURL = strings.TrimRight(s.BaseURL, "/")
	if s.HTTPClient == nil {
		s.HTTPClient = NewHTTPClient()
	}
	u, err := url.Parse(s.BaseURL)
	if err != nil || u.Host == "" {
		return s, nil, errors.New("the Cloudflare API base URL is not a valid URL")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname())) {
		return s, nil, errors.New("the Cloudflare API base URL must use https")
	}
	return s, u, nil
}

// loopback reports whether host is a loopback address or localhost.
func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// CheckSettings reports whether the settings are usable, so that the
// provider can refuse to start with a bad base URL.
func CheckSettings(s Settings) error {
	_, _, err := s.complete()
	return err
}

// A Client calls the Cloudflare API with one API token. A controller builds
// one per reconcile.
type Client struct {
	api      *sdk.Client
	zones    *zones.ZoneService
	settings *zones.SettingService
	bots     *bot_management.BotManagementService
	records  *dns.RecordService
	accounts *accounts.AccountService
	base     *url.URL
	token    string

	// account is the ID of the token's one account, once AccountID has
	// looked it up. It never leaves the provider.
	accountMu sync.Mutex
	account   string
}

// New returns a client that authenticates with token.
func New(s Settings, token string) (*Client, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errNoToken
	}
	s, base, err := s.complete()
	if err != nil {
		return nil, err
	}
	c := &Client{base: base, token: token}
	// sdk.NewClient reads CLOUDFLARE_* variables from the environment,
	// including credentials and the base URL, and has no option to skip
	// them. The provider must use nothing but the settings and the token
	// given here, so it builds the services from explicit options instead.
	opts := []option.RequestOption{
		option.WithBaseURL(s.BaseURL + "/"),
		option.WithHTTPClient(s.HTTPClient),
		option.WithHeader("User-Agent", userAgent()),
		// The managed reconciler retries with a backoff.
		option.WithMaxRetries(0),
		option.WithMiddleware(c.authorize),
	}
	c.api = &sdk.Client{Options: opts}
	c.zones = zones.NewZoneService(opts...)
	c.settings = zones.NewSettingService(opts...)
	c.bots = bot_management.NewBotManagementService(opts...)
	c.records = dns.NewRecordService(opts...)
	c.accounts = accounts.NewAccountService(opts...)
	return c, nil
}

// authorize adds the API token to a request for the Cloudflare API, and
// refuses to send any other request.
func (c *Client) authorize(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	if req.URL.Scheme != c.base.Scheme || req.URL.Host != c.base.Host {
		return nil, errors.New("refusing to send the API token outside the Cloudflare API")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	return next(req)
}
