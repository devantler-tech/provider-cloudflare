// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

const (
	typeCNAME = "CNAME"
	mailHost  = "mail.example.com"
	wwwHost   = "www.example.com"
)

// recordsPath is the path of the zone's DNS records, or of one of them.
func recordsPath(zoneID string, id ...string) string {
	return cloudflaretest.Prefix + "/zones/" + zoneID + "/dns_records" + strings.Join(append([]string{""}, id...), "/")
}

// body decodes a request body.
func body(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return out
}

var ignoreSettings = cmpopts.IgnoreUnexported(DNSRecord{})

func TestFindDNSRecord(t *testing.T) {
	cases := map[string]struct {
		records  []cloudflaretest.Record
		pageSize int
		want     int // index into records of the expected record, or -1
		wantErr  bool
	}{
		"None": {want: -1},
		"OtherNamesAndTypes": {
			records: []cloudflaretest.Record{
				{Name: wwwHost, Type: typeCNAME, Content: "example.net", TTL: 1},
				{Name: zone, Type: "TXT", Content: `"v=spf1 -all"`, TTL: 1},
			},
			want: -1,
		},
		"One": {
			records: []cloudflaretest.Record{
				{Name: zone, Type: "TXT", Content: `"v=spf1 -all"`, TTL: 1},
				{Name: zone, Type: typeCNAME, Content: wwwHost, TTL: 1, Proxied: true},
			},
			want: 1,
		},
		"TwoMatches": {
			records: []cloudflaretest.Record{
				{Name: zone, Type: typeCNAME, Content: "a.example.net", TTL: 1},
				{Name: zone, Type: typeCNAME, Content: "b.example.net", TTL: 1},
			},
			want: -1, wantErr: true,
		},
		"TwoMatchesOnTwoPages": {
			records: []cloudflaretest.Record{
				{Name: zone, Type: typeCNAME, Content: "a.example.net", TTL: 1},
				{Name: zone, Type: typeCNAME, Content: "b.example.net", TTL: 1},
			},
			pageSize: 1, want: -1, wantErr: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := newClientWithPageSize(t, tc.pageSize)
			z := srv.AddZone(zone)
			var ids []string
			for _, r := range tc.records {
				ids = append(ids, srv.AddRecord(z, r).ID)
			}
			got, err := c.FindDNSRecord(context.Background(), z.ID, zone, typeCNAME, nil)
			if tc.wantErr {
				var e *AmbiguousDNSRecordError
				if !errors.As(err, &e) || e.Count != 2 || !strings.Contains(err.Error(), "crossplane.io/external-name") {
					t.Fatalf("FindDNSRecord() err = %v, want an AmbiguousDNSRecordError of 2 records", err)
				}
				if containsAny(err.Error(), append(ids, z.ID)...) {
					t.Errorf("FindDNSRecord() error %q repeats an ID", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.want < 0 {
				if got != nil {
					t.Fatalf("FindDNSRecord() = %+v, want nil", got)
				}
			} else {
				r := tc.records[tc.want]
				want := &DNSRecord{ID: ids[tc.want], Name: r.Name, Type: r.Type, Content: r.Content, TTL: r.TTL, Proxied: r.Proxied}
				if diff := cmp.Diff(want, got, ignoreSettings); diff != "" {
					t.Errorf("FindDNSRecord(): -want, +got:\n%s", diff)
				}
			}
			q, _ := url.ParseQuery(srv.RequestsTo(http.MethodGet, recordsPath(z.ID))[0].Query)
			if q.Get("name.exact") != zone || q.Get("type") != typeCNAME {
				t.Errorf("FindDNSRecord() sent query %v, want the exact name and the type", q)
			}
		})
	}
}

func TestGetDNSRecord(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	mx := srv.AddRecord(z, cloudflaretest.Record{
		Name: zone, Type: "MX", Content: mailHost, TTL: 3600, Priority: ptr.To[int64](10), Comment: "mail",
	})
	cname := srv.AddRecord(z, cloudflaretest.Record{
		Name: "www." + zone, Type: typeCNAME, Content: "example.net", TTL: 300,
		Settings: map[string]any{"flatten_cname": true, "ipv4_only": false},
	})
	cases := map[string]struct {
		id   string
		want *DNSRecord
	}{
		"MX": {id: mx.ID, want: &DNSRecord{
			ID: mx.ID, Name: zone, Type: "MX", Content: mailHost, TTL: 3600, Priority: ptr.To[int64](10), Comment: "mail",
		}},
		typeCNAME: {id: cname.ID, want: &DNSRecord{
			ID: cname.ID, Name: "www." + zone, Type: typeCNAME, Content: "example.net", TTL: 300, FlattenCNAME: ptr.To(true),
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := c.GetDNSRecord(context.Background(), z.ID, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.want, got, ignoreSettings); diff != "" {
				t.Errorf("GetDNSRecord(): -want, +got:\n%s", diff)
			}
		})
	}
	t.Run("Missing", func(t *testing.T) {
		_, err := c.GetDNSRecord(context.Background(), z.ID, "0123456789abcdef0123456789abcdef")
		if !IsNotFound(err) || strings.Contains(err.Error(), "0123456789abcdef0123456789abcdef") {
			t.Errorf("GetDNSRecord() of a missing record: err = %v, want a 404 without the ID", err)
		}
	})
	t.Run("NotAnID", func(t *testing.T) {
		before := len(srv.RequestsTo(http.MethodGet, "/"))
		for _, id := range []string{"", "../../accounts", "0123456789ABCDEF0123456789ABCDEF", wwwHost} {
			if _, err := c.GetDNSRecord(context.Background(), z.ID, id); !errors.Is(err, ErrNotARecordID) {
				t.Errorf("GetDNSRecord(%q): err = %v, want ErrNotARecordID", id, err)
			}
		}
		if after := len(srv.RequestsTo(http.MethodGet, "/")); after != before {
			t.Errorf("GetDNSRecord() sent %d requests for IDs it refuses", after-before)
		}
	})
}

func TestCreateDNSRecord(t *testing.T) {
	cases := map[string]struct {
		typ      string
		set      DNSRecordChange
		wantBody map[string]any
		want     DNSRecord
	}{
		"DefaultTTL": {
			typ: typeCNAME, set: DNSRecordChange{Content: ptr.To(wwwHost)},
			wantBody: map[string]any{"name": zone, "type": typeCNAME, "content": wwwHost, "ttl": 1.0},
			want:     DNSRecord{Name: zone, Type: typeCNAME, Content: wwwHost, TTL: 1},
		},
		"EveryField": {
			typ: typeCNAME,
			set: DNSRecordChange{
				Content: ptr.To(wwwHost), TTL: ptr.To[int64](1), Proxied: ptr.To(true),
				Comment: ptr.To("apex"), FlattenCNAME: ptr.To(false),
			},
			wantBody: map[string]any{
				"name": zone, "type": typeCNAME, "content": wwwHost, "ttl": 1.0, "proxied": true,
				"comment": "apex", "settings": map[string]any{"flatten_cname": false},
			},
			want: DNSRecord{Name: zone, Type: typeCNAME, Content: wwwHost, TTL: 1, Proxied: true, Comment: "apex", FlattenCNAME: ptr.To(false)},
		},
		"MX": {
			typ: "MX", set: DNSRecordChange{Content: ptr.To(mailHost), TTL: ptr.To[int64](3600), Priority: ptr.To[int64](10)},
			wantBody: map[string]any{"name": zone, "type": "MX", "content": mailHost, "ttl": 3600.0, "priority": 10.0},
			want:     DNSRecord{Name: zone, Type: "MX", Content: mailHost, TTL: 3600, Priority: ptr.To[int64](10)},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c, z := newClientWithZone(t)
			got, err := c.CreateDNSRecord(context.Background(), z.ID, zone, tc.typ, tc.set)
			if err != nil {
				t.Fatal(err)
			}
			reqs := srv.RequestsTo(http.MethodPost, recordsPath(z.ID))
			if len(reqs) != 1 {
				t.Fatalf("CreateDNSRecord() sent %d POSTs, want 1", len(reqs))
			}
			if diff := cmp.Diff(tc.wantBody, body(t, reqs[0].Body)); diff != "" {
				t.Errorf("CreateDNSRecord() body: -want, +got:\n%s", diff)
			}
			want := tc.want
			want.ID = got.ID
			if diff := cmp.Diff(&want, got, ignoreSettings); diff != "" {
				t.Errorf("CreateDNSRecord(): -want, +got:\n%s", diff)
			}
			if _, ok := z.Records[got.ID]; !ok {
				t.Errorf("CreateDNSRecord() returned ID %q, which the zone does not hold", got.ID)
			}
		})
	}
	t.Run("WithoutContent", func(t *testing.T) {
		srv, c := newClient(t)
		z := srv.AddZone(zone)
		if _, err := c.CreateDNSRecord(context.Background(), z.ID, zone, typeCNAME, DNSRecordChange{}); err == nil || len(srv.Writes()) != 0 {
			t.Errorf("CreateDNSRecord() without content: err = %v, sent %d writes", err, len(srv.Writes()))
		}
	})
}

func TestEditDNSRecord(t *testing.T) {
	cases := map[string]struct {
		set      DNSRecordChange
		wantBody map[string]any
		want     func(r *DNSRecord)
	}{
		"Content": {
			set:      DNSRecordChange{Content: ptr.To("other.example.com")},
			wantBody: map[string]any{"content": "other.example.com"},
			want:     func(r *DNSRecord) { r.Content = "other.example.com" },
		},
		"TTLAndComment": {
			set:      DNSRecordChange{TTL: ptr.To[int64](300), Comment: ptr.To("")},
			wantBody: map[string]any{"ttl": 300.0, "comment": ""},
			want:     func(r *DNSRecord) { r.TTL, r.Comment = 300, "" },
		},
		"FlattenKeepsTheOtherSettings": {
			set:      DNSRecordChange{FlattenCNAME: ptr.To(true)},
			wantBody: map[string]any{"settings": map[string]any{"flatten_cname": true, "ipv4_only": true}},
			want:     func(r *DNSRecord) { r.FlattenCNAME = ptr.To(true) },
		},
		"Proxied": {
			set:      DNSRecordChange{Proxied: ptr.To(true)},
			wantBody: map[string]any{"proxied": true},
			want:     func(r *DNSRecord) { r.Proxied = true },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := newClient(t)
			z := srv.AddZone(zone)
			fake := srv.AddRecord(z, cloudflaretest.Record{
				Name: "www." + zone, Type: typeCNAME, Content: "www.example.net", TTL: 1, Comment: "web",
				Settings: map[string]any{"flatten_cname": false, "ipv4_only": true},
			})
			live, err := c.GetDNSRecord(context.Background(), z.ID, fake.ID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.EditDNSRecord(context.Background(), z.ID, live, tc.set)
			if err != nil {
				t.Fatal(err)
			}
			reqs := srv.RequestsTo(http.MethodPatch, recordsPath(z.ID, fake.ID))
			if len(reqs) != 1 {
				t.Fatalf("EditDNSRecord() sent %d PATCHes, want 1", len(reqs))
			}
			if diff := cmp.Diff(tc.wantBody, body(t, reqs[0].Body)); diff != "" {
				t.Errorf("EditDNSRecord() body: -want, +got:\n%s", diff)
			}
			want := *live
			tc.want(&want)
			if diff := cmp.Diff(&want, got, ignoreSettings); diff != "" {
				t.Errorf("EditDNSRecord(): -want, +got:\n%s", diff)
			}
			if tc.set.FlattenCNAME != nil && z.Records[fake.ID].Settings["ipv4_only"] != true {
				t.Errorf("EditDNSRecord() lost the record's other settings: %v", z.Records[fake.ID].Settings)
			}
		})
	}
	t.Run("WithoutLive", func(t *testing.T) {
		_, c := newClient(t)
		if _, err := c.EditDNSRecord(context.Background(), "z", nil, DNSRecordChange{}); err == nil {
			t.Error("EditDNSRecord() without the live record succeeded")
		}
	})
}

func TestDeleteDNSRecord(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	r := srv.AddRecord(z, cloudflaretest.Record{Name: zone, Type: "TXT", Content: `"hello"`, TTL: 1})
	if err := c.DeleteDNSRecord(context.Background(), z.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	if len(z.Records) != 0 {
		t.Errorf("DeleteDNSRecord() left %d records", len(z.Records))
	}
	if err := c.DeleteDNSRecord(context.Background(), z.ID, r.ID); err != nil {
		t.Errorf("DeleteDNSRecord() of a deleted record: %v, want success", err)
	}
	if err := c.DeleteDNSRecord(context.Background(), z.ID, "nope"); !errors.Is(err, ErrNotARecordID) {
		t.Errorf("DeleteDNSRecord() of a bad ID: err = %v, want ErrNotARecordID", err)
	}
	srv.Fail(http.MethodDelete, recordsPath(z.ID, r.ID), http.StatusForbidden, 10000, "no")
	if err := c.DeleteDNSRecord(context.Background(), z.ID, r.ID); err == nil || IsNotFound(err) {
		t.Errorf("DeleteDNSRecord() after a 403: err = %v, want the 403", err)
	}
}

// TestOnlyCloudflareSaysMissing proves that a 404 means a missing record only
// with Cloudflare's own code for it. A proxy's 404, or Cloudflare's for an
// unknown route, read as a missing record would create a second one, or
// release a deleted one that still exists.
func TestOnlyCloudflareSaysMissing(t *testing.T) {
	const noRecord, noBucket = `{"errors":[{"code":81044}]}`, `{"errors":[{"code":10006}]}`
	for name, tc := range map[string]struct {
		status  int
		body    string
		missing bool
	}{
		"Record":     {http.StatusNotFound, noRecord, true},
		"Bucket":     {http.StatusNotFound, noBucket, true},
		"Empty":      {http.StatusNotFound, "", false},
		"Page":       {http.StatusNotFound, "<html><body>404 Not Found</body></html>", false},
		"OtherJSON":  {http.StatusNotFound, `{"error":{"code":404,"status":"NOT_FOUND"}}`, false},
		"NoErrors":   {http.StatusNotFound, `{"success":false,"errors":[]}`, false},
		"Route":      {http.StatusNotFound, `{"errors":[{"code":7000,"message":"No route for that URI"}]}`, false},
		"BadGateway": {http.StatusBadGateway, noRecord, false},
	} {
		t.Run(name, func(t *testing.T) {
			srv, c, z := newClientWithZone(t)
			r := srv.AddRecord(z, cloudflaretest.Record{Name: zone, Type: "TXT", Content: `"hello"`, TTL: 1})
			srv.FailFromProxy(http.MethodGet, recordsPath(z.ID, r.ID), tc.status, tc.body)
			_, err := c.GetDNSRecord(context.Background(), z.ID, r.ID)
			if err == nil || IsNotFound(err) != tc.missing || strings.Contains(err.Error(), "does not exist") != tc.missing {
				t.Errorf("GetDNSRecord() error = %v, want missing %t", err, tc.missing)
			}
			srv.FailFromProxy(http.MethodDelete, recordsPath(z.ID, r.ID), tc.status, tc.body)
			if err := c.DeleteDNSRecord(context.Background(), z.ID, r.ID); (err == nil) != tc.missing {
				t.Errorf("DeleteDNSRecord() error = %v, want success %t", err, tc.missing)
			}
		})
	}
}

// TestDNSRecordErrorsAreSanitized proves that an error never repeats the
// zone ID, the record ID, the token or the request path, even when
// Cloudflare's message does.
func TestDNSRecordErrorsAreSanitized(t *testing.T) {
	srv, c := newClient(t)
	z := srv.AddZone(zone)
	r := srv.AddRecord(z, cloudflaretest.Record{Name: zone, Type: typeCNAME, Content: wwwHost, TTL: 1})
	live, err := c.GetDNSRecord(context.Background(), z.ID, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	msg := "token " + cloudflaretest.Token + " may not change " + recordsPath(z.ID, r.ID)
	secrets := []string{cloudflaretest.Token, z.ID, r.ID, recordsPath(z.ID, r.ID)}
	calls := map[string]struct {
		method, path string
		call         func() error
	}{
		"Get": {http.MethodGet, recordsPath(z.ID, r.ID), func() error {
			_, err := c.GetDNSRecord(context.Background(), z.ID, r.ID)
			return err
		}},
		"Find": {http.MethodGet, recordsPath(z.ID), func() error {
			_, err := c.FindDNSRecord(context.Background(), z.ID, zone, typeCNAME, nil)
			return err
		}},
		"Create": {http.MethodPost, recordsPath(z.ID), func() error {
			_, err := c.CreateDNSRecord(context.Background(), z.ID, zone, typeCNAME, DNSRecordChange{Content: ptr.To("x.example.com")})
			return err
		}},
		"Edit": {http.MethodPatch, recordsPath(z.ID, r.ID), func() error {
			_, err := c.EditDNSRecord(context.Background(), z.ID, live, DNSRecordChange{Proxied: ptr.To(true)})
			return err
		}},
		"Delete": {http.MethodDelete, recordsPath(z.ID, r.ID), func() error {
			return c.DeleteDNSRecord(context.Background(), z.ID, r.ID)
		}},
	}
	for name, tc := range calls {
		t.Run(name, func(t *testing.T) {
			srv.Fail(tc.method, tc.path, http.StatusForbidden, 9109, msg)
			err := tc.call()
			if err == nil || !strings.Contains(err.Error(), "403") {
				t.Fatalf("err = %v, want Cloudflare's 403", err)
			}
			if containsAny(err.Error(), secrets...) {
				t.Errorf("error %q repeats a secret", err)
			}
		})
	}
	// Negative control: the check finds the secrets where they are.
	if !containsAny(msg, secrets...) {
		t.Errorf("containsAny() found no secret in %q", msg)
	}
}
