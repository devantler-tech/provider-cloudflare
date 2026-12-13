// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"errors"
	"regexp"
	"strings"

	sdk "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/zones"
)

// cloudflareIDPattern is the shape of a zone, account or token ID.
var cloudflareIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

const (
	// zonesPerPage is the page size of the zone lookup.
	zonesPerPage = 50
	// maxZonePages bounds the zone lookup. A name filter returns one zone
	// per account that holds it, so the first page is the last in practice.
	maxZonePages = 20
)

// A Zone is what the provider reads of a zone.
type Zone struct {
	// ID never leaves the provider: callers must not put it into a status,
	// an event or an error.
	ID          string
	Name        string
	Status      string
	Type        string
	NameServers []string
}

// ZoneID returns the ID of the one zone named name that the API token can
// see. The ID never leaves the provider: callers must not put it into a
// status, an event or an error.
func (c *Client) ZoneID(ctx context.Context, name string) (string, error) {
	z, err := c.FindZone(ctx, name)
	if err != nil {
		return "", err
	}
	if z == nil {
		return "", &ZoneNotFoundError{Name: name}
	}
	return z.ID, nil
}

// FindZone returns the one zone named name that the API token can see, or
// nil when it sees none. Several zones of that name are an error.
func (c *Client) FindZone(ctx context.Context, name string) (*Zone, error) {
	found, err := c.zonesNamed(ctx, name)
	if err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return zoneOf(&found[0])
	default:
		return nil, &AmbiguousZoneError{Name: name, Count: len(found)}
	}
}

// zonesNamed returns the zones named name, or two of them when there are
// more.
func (c *Client) zonesNamed(ctx context.Context, name string) ([]zones.Zone, error) {
	var found []zones.Zone
	for page := 1; page <= maxZonePages; page++ {
		res, err := c.zones.List(ctx, zones.ZoneListParams{
			Name:    sdk.F(name),
			Page:    sdk.F(float64(page)),
			PerPage: sdk.F(float64(zonesPerPage)),
		})
		if err != nil {
			return nil, c.wrap(err)
		}
		for _, z := range res.Result {
			// The name filter is an exact match, but check it here too:
			// the zone that the provider changes must be the one named.
			if strings.EqualFold(z.Name, name) && z.ID != "" {
				found = append(found, z)
			}
		}
		// The last page is short. Cloudflare can cap per_page below what
		// the provider asks for, so compare with the page size it reports.
		perPage := max(int(res.ResultInfo.PerPage), 1)
		if len(found) > 1 || len(res.Result) < perPage {
			break
		}
	}
	return found, nil
}

// zoneOf keeps what the provider reads of a zone.
func zoneOf(z *zones.Zone) (*Zone, error) {
	// The ID goes into request paths, and redact finds it in messages by
	// this shape.
	if !cloudflareIDPattern.MatchString(z.ID) {
		return nil, errors.New("the Cloudflare API returned a zone ID that is not 32 hex digits")
	}
	return &Zone{
		ID: z.ID, Name: z.Name, Status: string(z.Status), Type: string(z.Type),
		NameServers: append([]string(nil), z.NameServers...),
	}, nil
}

// CreateZone adds a zone named name to the API token's account. An empty
// type leaves it to Cloudflare, which creates a full zone.
func (c *Client) CreateZone(ctx context.Context, name, typ string) (*Zone, error) {
	account, err := c.AccountID(ctx)
	if err != nil {
		return nil, err
	}
	params := zones.ZoneNewParams{
		Account: sdk.F(zones.ZoneNewParamsAccount{ID: sdk.F(account)}),
		Name:    sdk.F(name),
	}
	if typ != "" {
		params.Type = sdk.F(zones.Type(typ))
	}
	z, err := c.zones.New(ctx, params)
	if err != nil {
		return nil, c.wrap(err, account)
	}
	return zoneOf(z)
}

// EditZoneType changes the type of the zone.
func (c *Client) EditZoneType(ctx context.Context, zoneID, typ string) (*Zone, error) {
	z, err := c.zones.Edit(ctx, zones.ZoneEditParams{ZoneID: sdk.F(zoneID), Type: sdk.F(zones.ZoneEditParamsType(typ))})
	if err != nil {
		return nil, c.wrap(err, zoneID)
	}
	return zoneOf(z)
}

// DeleteZone deletes the zone and everything in it.
func (c *Client) DeleteZone(ctx context.Context, zoneID string) error {
	_, err := c.zones.Delete(ctx, zones.ZoneDeleteParams{ZoneID: sdk.F(zoneID)})
	return c.wrap(err, zoneID)
}
