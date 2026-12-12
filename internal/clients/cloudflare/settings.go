// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	sdk "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/zones"
)

// A Setting is one setting of a zone.
type Setting struct {
	ID string
	// Value is the setting's value as Cloudflare returns it: a string, a
	// boolean, a number or an object.
	Value json.RawMessage
	// Editable is false when the zone's plan does not allow changing it,
	// and nil when Cloudflare does not say.
	Editable *bool
	// ModifiedOn is when the setting last changed, or zero.
	ModifiedOn time.Time
}

// setting is the result of the zone settings endpoints.
type setting struct {
	ID         string          `json:"id"`
	Value      json.RawMessage `json:"value"`
	Editable   *bool           `json:"editable"`
	ModifiedOn *time.Time      `json:"modified_on"`
}

// GetSetting returns a setting of the zone.
//
// The SDK types every known setting's value separately, so the provider reads
// the raw JSON of the result and keeps the value as it is.
func (c *Client) GetSetting(ctx context.Context, zoneID, settingID string) (*Setting, error) {
	res, err := c.settings.Get(ctx, settingID, zones.SettingGetParams{ZoneID: sdk.F(zoneID)})
	if err != nil {
		return nil, c.wrap(err, zoneID)
	}
	return c.parseSetting(res.JSON.RawJSON(), zoneID)
}

// EditSetting sets a setting of the zone to value, which must be JSON, and
// returns the setting as Cloudflare then reports it.
func (c *Client) EditSetting(ctx context.Context, zoneID, settingID string, value json.RawMessage) (*Setting, error) {
	if !json.Valid(value) {
		return nil, errors.New("the setting value is not valid JSON")
	}
	res, err := c.settings.Edit(ctx, settingID, zones.SettingEditParams{
		ZoneID: sdk.F(zoneID),
		Body:   zones.SettingEditParamsBody{Value: sdk.F[any](value)},
	})
	if err != nil {
		return nil, c.wrap(err, zoneID)
	}
	return c.parseSetting(res.JSON.RawJSON(), zoneID)
}

func (c *Client) parseSetting(raw, zoneID string) (*Setting, error) {
	var s setting
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, c.wrap(errors.New("cannot decode the zone setting Cloudflare returned: "+err.Error()), zoneID)
	}
	if len(s.Value) == 0 {
		return nil, errors.New("the zone setting Cloudflare returned has no value")
	}
	out := &Setting{ID: s.ID, Value: s.Value, Editable: s.Editable}
	if s.ModifiedOn != nil {
		out.ModifiedOn = *s.ModifiedOn
	}
	return out, nil
}
