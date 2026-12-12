// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"

	sdk "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/bot_management"
)

// readOnlyBotManagementFields are fields of the bot management configuration
// that Cloudflare reports but that a client does not set.
var readOnlyBotManagementFields = []string{"using_latest_model", "stale_zone_configuration"}

// BotManagementFields are the bot management fields that the provider
// manages. A nil field is not set.
type BotManagementFields struct {
	FightMode         *bool   `json:"fight_mode,omitempty"`
	EnableJS          *bool   `json:"enable_js,omitempty"`
	CrawlerProtection *string `json:"crawler_protection,omitempty"`
	AIBotsProtection  *string `json:"ai_bots_protection,omitempty"`
	AITraining        *string `json:"ai_training,omitempty"`
}

// BotManagement is a zone's bot management configuration.
type BotManagement struct {
	// BotManagementFields are the managed fields as Cloudflare reports
	// them. A field the zone's configuration leaves out is nil.
	BotManagementFields

	// raw is the whole configuration, every field the provider does not
	// manage included.
	raw map[string]json.RawMessage
}

// GetBotManagement returns the zone's bot management configuration.
func (c *Client) GetBotManagement(ctx context.Context, zoneID string) (*BotManagement, error) {
	res, err := c.bots.Get(ctx, bot_management.BotManagementGetParams{ZoneID: sdk.F(zoneID)})
	if err != nil {
		return nil, c.wrap(err, zoneID)
	}
	return c.parseBotManagement([]byte(res.JSON.RawJSON()), zoneID)
}

// UpdateBotManagement sets the fields of set that are set, and keeps every
// other field of the configuration live reports: it sends live, without its
// read-only fields, with set merged onto it. The endpoint is a PUT, and
// Cloudflare does not document whether it resets the fields a request leaves
// out, so the provider never leaves one out.
//
// The SDK types the request body as a union of the plans' configurations,
// which cannot carry fields that the SDK does not know yet, so the request
// goes through the SDK's generic PUT.
func (c *Client) UpdateBotManagement(ctx context.Context, zoneID string, live *BotManagement, set BotManagementFields) (*BotManagement, error) {
	if live == nil {
		return nil, errors.New("cannot update the bot management configuration without the live one")
	}
	body, err := merge(live.raw, set)
	if err != nil {
		return nil, err
	}
	var res struct {
		Result json.RawMessage `json:"result"`
	}
	path := "zones/" + url.PathEscape(zoneID) + "/bot_management"
	if err := c.api.Put(ctx, path, body, &res); err != nil {
		return nil, c.wrap(err, zoneID)
	}
	return c.parseBotManagement(res.Result, zoneID)
}

// merge returns live without its read-only fields, with the set fields of
// set on top.
func merge(live map[string]json.RawMessage, set BotManagementFields) (map[string]json.RawMessage, error) {
	out := maps.Clone(live)
	if out == nil {
		out = map[string]json.RawMessage{}
	}
	for _, k := range readOnlyBotManagementFields {
		delete(out, k)
	}
	b, err := json.Marshal(set)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	maps.Copy(out, fields)
	return out, nil
}

func (c *Client) parseBotManagement(raw []byte, zoneID string) (*BotManagement, error) {
	out := &BotManagement{}
	if err := json.Unmarshal(raw, &out.raw); err != nil || out.raw == nil {
		return nil, c.wrap(errors.New("cannot decode the bot management configuration Cloudflare returned"), zoneID)
	}
	// A field of an unexpected type is left out rather than failing the
	// whole configuration: the provider then reports it as unset.
	for k, v := range out.raw {
		switch k {
		case "fight_mode":
			out.FightMode = decode[bool](v)
		case "enable_js":
			out.EnableJS = decode[bool](v)
		case "crawler_protection":
			out.CrawlerProtection = decode[string](v)
		case "ai_bots_protection":
			out.AIBotsProtection = decode[string](v)
		case "ai_training":
			out.AITraining = decode[string](v)
		}
	}
	return out, nil
}

// decode returns the JSON value raw as a T, or nil when it is not one.
func decode[T any](raw json.RawMessage) *T {
	var v *T
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}
