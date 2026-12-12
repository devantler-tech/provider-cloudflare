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

// zoneIDPattern is the shape of a zone ID.
var zoneIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

const (
	// zonesPerPage is the page size of the zone lookup.
	zonesPerPage = 50
	// maxZonePages bounds the zone lookup. A name filter returns one zone
	// per account that holds it, so the first page is the last in practice.
	maxZonePages = 20
)

// ZoneID returns the ID of the one zone named name that the API token can
// see. The ID never leaves the provider: callers must not put it into a
// status, an event or an error.
func (c *Client) ZoneID(ctx context.Context, name string) (string, error) {
	ids, err := c.zoneIDs(ctx, name)
	if err != nil {
		return "", err
	}
	switch len(ids) {
	case 0:
		return "", &ZoneNotFoundError{Name: name}
	case 1:
		// The ID goes into request paths, and redact finds it in messages
		// by this shape.
		if !zoneIDPattern.MatchString(ids[0]) {
			return "", errors.New("the Cloudflare API returned a zone ID that is not 32 hex digits")
		}
		return ids[0], nil
	default:
		return "", &AmbiguousZoneError{Name: name, Count: len(ids)}
	}
}

// zoneIDs returns the IDs of the zones named name, or two of them when there
// are more.
func (c *Client) zoneIDs(ctx context.Context, name string) ([]string, error) {
	var ids []string
	for page := 1; page <= maxZonePages; page++ {
		res, err := c.zones.List(ctx, zones.ZoneListParams{
			Name:    sdk.F(name),
			Page:    sdk.F(float64(page)),
			PerPage: sdk.F(float64(zonesPerPage)),
		})
		if err != nil {
			return nil, c.wrap(err, "")
		}
		for _, z := range res.Result {
			// The name filter is an exact match, but check it here too:
			// the zone that the provider changes must be the one named.
			if strings.EqualFold(z.Name, name) && z.ID != "" {
				ids = append(ids, z.ID)
			}
		}
		// The last page is short. Cloudflare can cap per_page below what
		// the provider asks for, so compare with the page size it reports.
		perPage := max(int(res.ResultInfo.PerPage), 1)
		if len(ids) > 1 || len(res.Result) < perPage {
			break
		}
	}
	return ids, nil
}
