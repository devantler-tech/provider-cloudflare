// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	sdk "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/dns"
)

const (
	// recordsPerPage is the page size of the record lookup.
	recordsPerPage = 100
	// maxRecordPages bounds the record lookup. Missing a record would create
	// a second one, so a lookup that reaches the bound fails.
	maxRecordPages = 10

	// flattenCNAME is the key of a CNAME record's flatten setting.
	flattenCNAME = "flatten_cname"

	// typeMX is the record type that has a priority.
	typeMX = "MX"
)

// ErrNotARecordID reports a DNS record ID that is not 32 lowercase hex
// digits. It never repeats the ID, which may come from an annotation.
var ErrNotARecordID = errors.New("not a DNS record ID: a record ID is 32 lowercase hex digits")

// errTooManyRecords reports a record lookup that reached its bound.
var errTooManyRecords = fmt.Errorf("the zone has more than %d DNS records of that name and type, more than the provider looks through", recordsPerPage*maxRecordPages)

// A DNSRecord is what the provider reads of a DNS record.
type DNSRecord struct {
	// ID is the record's ID, the external name of its DNSRecord. It never
	// goes into a status, an event or an error.
	ID      string
	Name    string
	Type    string
	Content string
	TTL     int64
	Proxied bool
	// Priority is an MX record's priority, and nil for every other type.
	Priority *int64
	// Comment is the record's comment, empty when it has none.
	Comment string
	// FlattenCNAME is the record's flatten_cname setting, nil when
	// Cloudflare does not report it.
	FlattenCNAME *bool

	// settings is the record's whole settings object, which an edit of
	// flatten_cname sends back with only that key changed.
	settings map[string]any
}

// A DNSRecordChange is what to set on a DNS record. A nil field is not
// sent.
type DNSRecordChange struct {
	Content      *string
	TTL          *int64
	Proxied      *bool
	Priority     *int64
	Comment      *string
	FlattenCNAME *bool
}

// record is a DNS record as the API reports it.
type record struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Type     string         `json:"type"`
	Content  string         `json:"content"`
	TTL      int64          `json:"ttl"`
	Proxied  bool           `json:"proxied"`
	Priority *int64         `json:"priority"`
	Comment  *string        `json:"comment"`
	Settings map[string]any `json:"settings"`
}

// An AmbiguousDNSRecordError reports that a zone has several DNS records of
// a name and type.
type AmbiguousDNSRecordError struct {
	Name  string
	Type  string
	Count int
}

// Error describes the error and how to act on it.
func (e *AmbiguousDNSRecordError) Error() string {
	return fmt.Sprintf("the zone has %d %s records named %q, so the provider cannot tell which one to manage; set the crossplane.io/external-name annotation to the ID of the one to manage", e.Count, e.Type, e.Name)
}

// GetDNSRecord returns the zone's DNS record with the ID. A record that does
// not exist is an error for which IsNotFound holds.
func (c *Client) GetDNSRecord(ctx context.Context, zoneID, id string) (*DNSRecord, error) {
	if !cloudflareIDPattern.MatchString(id) {
		return nil, ErrNotARecordID
	}
	res, err := c.records.Get(ctx, id, dns.RecordGetParams{ZoneID: sdk.F(zoneID)})
	if err != nil {
		return nil, c.wrap(err, zoneID, id)
	}
	return c.parseRecord(res.JSON.RawJSON(), zoneID, id)
}

// FindDNSRecord returns the zone's one DNS record of the name and type, or
// nil when it has none. With a content, only records with that content count.
// Several are an AmbiguousDNSRecordError.
func (c *Client) FindDNSRecord(ctx context.Context, zoneID, name, typ string, content *string) (*DNSRecord, error) {
	var found []*DNSRecord
	for page, last := 1, false; !last; page++ {
		if page > maxRecordPages {
			return nil, errTooManyRecords
		}
		var matches []*DNSRecord
		var err error
		matches, last, err = c.findDNSRecords(ctx, zoneID, name, typ, page)
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			if content == nil || m.Content == *content {
				found = append(found, m)
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	default:
		return nil, &AmbiguousDNSRecordError{Name: name, Type: typ, Count: len(found)}
	}
}

// findDNSRecords returns the records of the name and type on one page of the
// zone's records with that name and type, and whether it is the last page.
func (c *Client) findDNSRecords(ctx context.Context, zoneID, name, typ string, page int) ([]*DNSRecord, bool, error) {
	res, err := c.records.List(ctx, dns.RecordListParams{
		ZoneID:  sdk.F(zoneID),
		Name:    sdk.F(dns.RecordListParamsName{Exact: sdk.F(name)}),
		Type:    sdk.F(dns.RecordListParamsType(typ)),
		Page:    sdk.F(float64(page)),
		PerPage: sdk.F(float64(recordsPerPage)),
	})
	if err != nil {
		return nil, false, c.wrap(err, zoneID)
	}
	var matches []*DNSRecord
	for i := range res.Result {
		r, err := c.parseRecord(res.Result[i].JSON.RawJSON(), zoneID)
		if err != nil {
			return nil, false, err
		}
		// The filters are exact, but check them here too: the record that
		// the provider adopts must be the one named.
		if strings.EqualFold(r.Name, name) && r.Type == typ {
			matches = append(matches, r)
		}
	}
	// The last page is short. Cloudflare can cap per_page below what the
	// provider asks for, so compare with the page size it reports.
	return matches, len(res.Result) < max(int(res.ResultInfo.PerPage), 1), nil
}

// CreateDNSRecord creates a DNS record of the name and type in the zone with
// the content and the other set fields of set. An unset TTL is sent as 1,
// automatic, which Cloudflare requires.
func (c *Client) CreateDNSRecord(ctx context.Context, zoneID, name, typ string, set DNSRecordChange) (*DNSRecord, error) {
	if set.Content == nil {
		return nil, errors.New("cannot create a DNS record without content")
	}
	if set.TTL == nil {
		automatic := int64(1)
		set.TTL = &automatic
	}
	fields := editBody(nil, set)
	body := dns.RecordNewParamsBody{
		Name:     sdk.F(name),
		Type:     sdk.F(dns.RecordNewParamsBodyType(typ)),
		Content:  fields.Content,
		TTL:      fields.TTL,
		Proxied:  fields.Proxied,
		Priority: fields.Priority,
		Comment:  fields.Comment,
		Settings: fields.Settings,
	}
	res, err := c.records.New(ctx, dns.RecordNewParams{ZoneID: sdk.F(zoneID), Body: body})
	if err != nil {
		return nil, c.wrap(err, zoneID)
	}
	return c.parseRecord(res.JSON.RawJSON(), zoneID)
}

// EditDNSRecord changes the set fields of set on the live record, with
// Cloudflare's PATCH, so every field it leaves out keeps its value. A
// flatten_cname change sends the record's whole live settings object with
// that key changed, because Cloudflare does not document whether a PATCH of
// settings replaces the object.
func (c *Client) EditDNSRecord(ctx context.Context, zoneID string, live *DNSRecord, set DNSRecordChange) (*DNSRecord, error) {
	if live == nil {
		return nil, errors.New("cannot edit a DNS record without the live one")
	}
	if !cloudflareIDPattern.MatchString(live.ID) {
		return nil, ErrNotARecordID
	}
	res, err := c.records.Edit(ctx, live.ID, dns.RecordEditParams{ZoneID: sdk.F(zoneID), Body: editBody(live, set)})
	if err != nil {
		return nil, c.wrap(err, zoneID, live.ID)
	}
	return c.parseRecord(res.JSON.RawJSON(), zoneID, live.ID)
}

// editBody is the PATCH body that changes the set fields of set on the live
// record. CreateDNSRecord takes its fields too, with no live record: its
// settings then hold only flatten_cname.
func editBody(live *DNSRecord, set DNSRecordChange) dns.RecordEditParamsBody {
	body := dns.RecordEditParamsBody{}
	if set.Content != nil {
		body.Content = sdk.F(*set.Content)
	}
	if set.TTL != nil {
		body.TTL = sdk.F(dns.TTL(*set.TTL))
	}
	if set.Proxied != nil {
		body.Proxied = sdk.F(*set.Proxied)
	}
	if set.Priority != nil {
		body.Priority = sdk.F(float64(*set.Priority))
	}
	if set.Comment != nil {
		body.Comment = sdk.F(*set.Comment)
	}
	if set.FlattenCNAME != nil {
		var settings map[string]any
		if live != nil {
			settings = maps.Clone(live.settings)
		}
		if settings == nil {
			settings = map[string]any{}
		}
		settings[flattenCNAME] = *set.FlattenCNAME
		body.Settings = sdk.F[any](settings)
	}
	return body
}

// DeleteDNSRecord deletes the zone's DNS record with the ID. A record that
// does not exist is deleted already.
func (c *Client) DeleteDNSRecord(ctx context.Context, zoneID, id string) error {
	if !cloudflareIDPattern.MatchString(id) {
		return ErrNotARecordID
	}
	_, err := c.records.Delete(ctx, id, dns.RecordDeleteParams{ZoneID: sdk.F(zoneID)})
	if err = c.wrap(err, zoneID, id); IsNotFound(err) {
		return nil
	}
	return err
}

// parseRecord keeps what the provider reads of a record that Cloudflare
// returned.
func (c *Client) parseRecord(raw string, ids ...string) (*DNSRecord, error) {
	var r record
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return nil, c.wrap(errors.New("cannot decode the DNS record Cloudflare returned: "+err.Error()), ids...)
	}
	// The ID goes into request paths and the external name, and redact
	// finds it in messages by this shape.
	if !cloudflareIDPattern.MatchString(r.ID) {
		return nil, errors.New("the Cloudflare API returned a DNS record ID that is not 32 hex digits")
	}
	out := &DNSRecord{
		ID: r.ID, Name: r.Name, Type: r.Type, Content: r.Content, TTL: r.TTL, Proxied: r.Proxied,
		settings: r.Settings,
	}
	if r.Type == typeMX {
		out.Priority = r.Priority
	}
	if r.Comment != nil {
		out.Comment = *r.Comment
	}
	if v, ok := r.Settings[flattenCNAME].(bool); ok {
		out.FlattenCNAME = &v
	}
	return out, nil
}
