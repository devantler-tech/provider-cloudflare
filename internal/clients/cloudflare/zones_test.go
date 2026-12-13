// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

func TestFindZone(t *testing.T) {
	srv, c := newClient(t)
	if z, err := c.FindZone(context.Background(), zone); err != nil || z != nil {
		t.Fatalf("FindZone() without the zone = %+v, %v; want nil, nil", z, err)
	}
	fake := srv.AddZone(zone)
	z, err := c.FindZone(context.Background(), zone)
	if err != nil {
		t.Fatal(err)
	}
	want := &Zone{ID: fake.ID, Name: zone, Status: "active", Type: "full", NameServers: fake.NameServers}
	if diff := cmp.Diff(want, z); diff != "" {
		t.Errorf("FindZone(): -want, +got:\n%s", diff)
	}
}

func TestCreateZone(t *testing.T) {
	cases := map[string]struct {
		typ, wantType string
	}{
		"DefaultType": {wantType: "full"},
		"Partial":     {typ: "partial", wantType: "partial"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := newClient(t)
			z, err := c.CreateZone(context.Background(), zone, tc.typ)
			if err != nil {
				t.Fatal(err)
			}
			if z.Name != zone || z.Type != tc.wantType || z.Status != "pending" || len(z.NameServers) == 0 {
				t.Errorf("CreateZone() = %+v", z)
			}
			reqs := srv.RequestsTo(http.MethodPost, cloudflaretest.Prefix+"/zones")
			if len(reqs) != 1 {
				t.Fatalf("CreateZone() sent %d POSTs, want 1", len(reqs))
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(reqs[0].Body), &body); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"account": map[string]any{"id": cloudflaretest.AccountID}, "name": zone}
			if tc.typ != "" {
				want["type"] = tc.typ
			}
			if diff := cmp.Diff(want, body); diff != "" {
				t.Errorf("CreateZone() body: -want, +got:\n%s", diff)
			}
		})
	}
}

func TestEditZoneTypeAndDeleteZone(t *testing.T) {
	srv, c := newClient(t)
	fake := srv.AddZone(zone)
	z, err := c.EditZoneType(context.Background(), fake.ID, "partial")
	if err != nil || z.Type != "partial" {
		t.Fatalf("EditZoneType() = %+v, %v", z, err)
	}
	if body := srv.RequestsTo(http.MethodPatch, cloudflaretest.Prefix+"/zones/"+fake.ID)[0].Body; body != `{"type":"partial"}` {
		t.Errorf("EditZoneType() sent %s, want the type alone", body)
	}
	if err := c.DeleteZone(context.Background(), fake.ID); err != nil {
		t.Fatal(err)
	}
	if len(srv.Zones) != 0 {
		t.Errorf("DeleteZone() left %d zones", len(srv.Zones))
	}
	err = c.DeleteZone(context.Background(), fake.ID)
	if err == nil || containsAny(err.Error(), fake.ID) {
		t.Errorf("DeleteZone() of a deleted zone: err = %v, want an error without the zone ID", err)
	}
}
