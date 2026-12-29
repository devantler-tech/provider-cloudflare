// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package dnsrecord

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/controllertest"
)

const (
	zoneName = "example.com"
	target   = "www.example.com"
	mailHost = "mail.example.com"
	// otherTarget is the content of another record of the same name and type.
	otherTarget = "other.example.net"
	typeCNAME   = "CNAME"
)

// apex is the zone's proxied apex CNAME, as Cloudflare reports it.
func apex() cloudflaretest.Record {
	return cloudflaretest.Record{
		Name: zoneName, Type: typeCNAME, Content: target, TTL: 1, Proxied: true,
		Settings: map[string]any{"flatten_cname": false},
	}
}

func newCR(p v1alpha1.DNSRecordParameters) *v1alpha1.DNSRecord {
	if p.ZoneName == "" {
		p.ZoneName = zoneName
	}
	if p.Name == "" {
		p.Name = zoneName
	}
	if p.Type == "" {
		p.Type = typeCNAME
	}
	if p.Content == "" {
		p.Content = target
	}
	return &v1alpha1.DNSRecord{
		ObjectMeta: metav1.ObjectMeta{Namespace: "cloudflare-admin", Name: "example-com-apex"},
		Spec:       v1alpha1.DNSRecordSpec{ForProvider: p},
	}
}

// requestsTo returns the requests to the zone's DNS records.
func requestsTo(srv *cloudflaretest.Server, method string, z *cloudflaretest.Zone) []cloudflaretest.Request {
	return srv.RequestsTo(method, cloudflaretest.Prefix+"/zones/"+z.ID+"/dns_records")
}

func TestObserve(t *testing.T) {
	other := cloudflaretest.Record{Name: zoneName, Type: "TXT", Content: `"v=spf1 -all"`, TTL: 1}
	cases := map[string]struct {
		records []cloudflaretest.Record
		// externalName is the index into records of the record the
		// annotation names, -1 for none, or -2 for a missing ID.
		externalName int
		// policies are the DNSRecord's management policies, nil for all.
		policies xpv2.ManagementPolicies
		// finalized marks a DNSRecord whose finalizer is already saved, so
		// that adding it saves nothing.
		finalized   bool
		wantExists  bool
		wantAdopted bool
		wantErr     string
	}{
		"NoRecord":           {records: []cloudflaretest.Record{other}, externalName: -1},
		"AdoptsTheOneRecord": {records: []cloudflaretest.Record{other, apex()}, externalName: -1, wantExists: true, wantAdopted: true},
		"ByID":               {records: []cloudflaretest.Record{other, apex()}, externalName: 1, wantExists: true},
		// The record the annotation names is gone: a record of the same name,
		// type and content is the one a lost create made, so it is adopted.
		"ByIDMissingAdoptsTheSameContent": {records: []cloudflaretest.Record{other, apex()}, externalName: -2, wantExists: true, wantAdopted: true},
		"ByIDMissingNotOtherContent": {
			records:      []cloudflaretest.Record{other, {Name: zoneName, Type: typeCNAME, Content: otherTarget, TTL: 1}},
			externalName: -2,
		},
		"ByIDMissingSeveralWithTheSameContent": {records: []cloudflaretest.Record{apex(), apex()}, externalName: -2, wantErr: "crossplane.io/external-name"},
		"ByIDOfAnotherRecord":                  {records: []cloudflaretest.Record{other, apex()}, externalName: 0, wantErr: `names the TXT record "example.com", not this DNSRecord's CNAME record "example.com"`},
		// A record set, such as the apex TXT records: several records share
		// the name and type, and the one with the spec's content is this
		// DNSRecord's.
		"SeveralAdoptsTheOneWithTheContent": {
			records:      []cloudflaretest.Record{{Name: zoneName, Type: typeCNAME, Content: otherTarget, TTL: 1}, apex()},
			externalName: -1, finalized: true, wantExists: true, wantAdopted: true,
		},
		// Without LateInitialize, the update that adds the finalizer saves
		// the adopted ID, so only a DNSRecord without one adopts by content.
		"SeveralObserveOnlyAdoptsBeforeItsFinalizer": {
			records:      []cloudflaretest.Record{{Name: zoneName, Type: typeCNAME, Content: otherTarget, TTL: 1}, apex()},
			externalName: -1, policies: xpv2.ManagementPolicies{xpv2.ManagementActionObserve}, wantExists: true,
		},
		// Nothing would save the ID, so a later content change would pick
		// another record of the set: the provider asks which one it is.
		"SeveralObserveOnlyNotAdoptedAfterItsFinalizer": {
			records:      []cloudflaretest.Record{{Name: zoneName, Type: typeCNAME, Content: otherTarget, TTL: 1}, apex()},
			externalName: -1, policies: xpv2.ManagementPolicies{xpv2.ManagementActionObserve}, finalized: true,
			wantErr: "crossplane.io/external-name",
		},
		// None has the content: the record may have drifted, and making
		// another would duplicate it, so the provider asks which one it is.
		"SeveralNoneWithTheContent": {
			records: []cloudflaretest.Record{
				{Name: zoneName, Type: typeCNAME, Content: otherTarget, TTL: 1},
				{Name: zoneName, Type: typeCNAME, Content: "another.example.net", TTL: 1},
			},
			externalName: -1, wantErr: "crossplane.io/external-name",
		},
		"SeveralWithTheContent": {records: []cloudflaretest.Record{apex(), apex()}, externalName: -1, wantErr: "crossplane.io/external-name"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			z := srv.AddZone(zoneName)
			var ids []string
			for _, r := range tc.records {
				ids = append(ids, srv.AddRecord(z, r).ID)
			}
			// The spec sets every field late initialization fills, so only
			// an adopted ID is late-initialized.
			cr := newCR(v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](1), Proxied: ptr.To(true)})
			if tc.policies != nil {
				cr.SetManagementPolicies(tc.policies)
			}
			if tc.finalized {
				meta.AddFinalizer(cr, managed.FinalizerName)
			}
			switch {
			case tc.externalName >= 0:
				meta.SetExternalName(cr, ids[tc.externalName])
			case tc.externalName == -2:
				meta.SetExternalName(cr, "0123456789abcdef0123456789abcdef")
			}
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if leaks := controllertest.Leaks(t, cr.Status, err, append(ids, z.ID, cloudflaretest.AccountID)...); len(leaks) != 0 {
				t.Errorf("Observe() leaked %v", leaks)
			}
			if w := srv.Writes(); len(w) != 0 {
				t.Errorf("Observe() sent %+v", w)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Observe() err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if obs.ResourceExists != tc.wantExists {
				t.Fatalf("Observe() = %+v, want exists %t", obs, tc.wantExists)
			}
			if !tc.wantExists {
				return
			}
			if !obs.ResourceUpToDate || obs.Diff != "" {
				t.Errorf("Observe() = %+v, want up to date", obs)
			}
			if obs.ResourceLateInitialized != tc.wantAdopted {
				t.Errorf("Observe() late-initialized %t, want %t: an adopted ID must be saved", obs.ResourceLateInitialized, tc.wantAdopted)
			}
			if got := meta.GetExternalName(cr); got != ids[1] {
				t.Errorf("external name = %q, want the record's ID %q", got, ids[1])
			}
			want := v1alpha1.DNSRecordObservation{Content: target, TTL: ptr.To[int64](1), Proxied: ptr.To(true), FlattenCNAME: ptr.To(false)}
			if diff := cmp.Diff(want, cr.Status.AtProvider); diff != "" {
				t.Errorf("status.atProvider: -want, +got:\n%s", diff)
			}
			controllertest.CheckReady(t, cr)
		})
	}
}

func TestObserveNotARecordID(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	srv.AddRecord(z, apex())
	cr := newCR(v1alpha1.DNSRecordParameters{})
	meta.SetExternalName(cr, "../../settings/nel")
	_, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil || strings.Contains(err.Error(), "settings/nel") {
		t.Errorf("Observe() err = %v, want a refusal that does not repeat the annotation", err)
	}
	if reqs := requestsTo(srv, http.MethodGet, z); len(reqs) != 0 {
		t.Errorf("Observe() sent %+v for an external name that is not a record ID", reqs)
	}
}

func mxPriorityDrift() (cloudflaretest.Record, v1alpha1.DNSRecordParameters) {
	return cloudflaretest.Record{Name: zoneName, Type: "MX", Content: mailHost, TTL: 1, Priority: ptr.To[int64](10)},
		v1alpha1.DNSRecordParameters{Type: "MX", Content: mailHost, Priority: ptr.To[int64](20)}
}

func TestObserveDrift(t *testing.T) {
	liveMail, desiredMail := mxPriorityDrift()
	cases := map[string]struct {
		live     cloudflaretest.Record
		spec     v1alpha1.DNSRecordParameters
		wantDiff string
	}{
		"Matches": {
			live: apex(),
			spec: v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](1), Proxied: ptr.To(true), FlattenCNAME: ptr.To(false), Comment: ptr.To("")},
		},
		"UnsetFieldsAreNotManaged": {
			live: cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 300, Comment: "dashboard", Settings: map[string]any{"flatten_cname": true}},
		},
		"FlattenUnreportedIsOff": {
			live: cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 1},
			spec: v1alpha1.DNSRecordParameters{FlattenCNAME: ptr.To(false)},
		},
		"Content": {
			live:     apex(),
			spec:     v1alpha1.DNSRecordParameters{Content: otherTarget},
			wantDiff: "content",
		},
		"EveryOptionalField": {
			live:     cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 300, Comment: "dashboard"},
			spec:     v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](1), Proxied: ptr.To(true), Comment: ptr.To(""), FlattenCNAME: ptr.To(true)},
			wantDiff: "comment, flattenCname, proxied, ttl",
		},
		"Priority": {
			live:     liveMail,
			spec:     desiredMail,
			wantDiff: "priority",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			srv.AddRecord(srv.AddZone(zoneName), tc.live)
			cr := newCR(tc.spec)
			controllertest.WithoutLateInitialize(cr)
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			if !obs.ResourceExists || obs.ResourceUpToDate != (tc.wantDiff == "") || obs.Diff != tc.wantDiff || obs.ResourceLateInitialized {
				t.Errorf("Observe() = %+v, want diff %q", obs, tc.wantDiff)
			}
		})
	}
}

func TestObserveLateInitializes(t *testing.T) {
	cases := map[string]struct {
		live         cloudflaretest.Record
		spec         v1alpha1.DNSRecordParameters
		policies     []xpv2.ManagementAction
		wantTTL      *int64
		wantProxied  *bool
		wantLateInit bool
	}{
		"AllPolicies": {
			live: apex(), wantTTL: ptr.To[int64](1), wantProxied: ptr.To(true), wantLateInit: true,
		},
		"ObserveOnly": {
			live: apex(), policies: []xpv2.ManagementAction{xpv2.ManagementActionObserve},
		},
		"ObserveAndLateInitialize": {
			live: apex(), policies: []xpv2.ManagementAction{xpv2.ManagementActionObserve, xpv2.ManagementActionLateInitialize},
			wantTTL: ptr.To[int64](1), wantProxied: ptr.To(true), wantLateInit: true,
		},
		"TXTIsNeverProxied": {
			live:    cloudflaretest.Record{Name: zoneName, Type: "TXT", Content: `"x"`, TTL: 3600},
			spec:    v1alpha1.DNSRecordParameters{Type: "TXT", Content: `"x"`},
			wantTTL: ptr.To[int64](3600), wantLateInit: true,
		},
		"WouldProxyWithTTL300": {
			// The user turns the proxy on; copying the live TTL would
			// give a proxied record a TTL the CRD refuses.
			live:         cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 300},
			spec:         v1alpha1.DNSRecordParameters{Proxied: ptr.To(true)},
			wantProxied:  ptr.To(true),
			wantLateInit: false,
		},
		"TTLTheCRDRefuses": {
			live:         cloudflaretest.Record{Name: zoneName, Type: "A", Content: "192.0.2.1", TTL: 10},
			spec:         v1alpha1.DNSRecordParameters{Type: "A", Content: "192.0.2.1"},
			wantProxied:  ptr.To(false),
			wantLateInit: true,
		},
		"SetFieldsAreKept": {
			live:         cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 1, Proxied: true},
			spec:         v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](1), Proxied: ptr.To(true)},
			wantTTL:      ptr.To[int64](1),
			wantProxied:  ptr.To(true),
			wantLateInit: false,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			r := srv.AddRecord(srv.AddZone(zoneName), tc.live)
			cr := newCR(tc.spec)
			// The external name is set, so that only the spec can be
			// late-initialized.
			meta.SetExternalName(cr, r.ID)
			if tc.policies != nil {
				controllertest.Only(cr, tc.policies...)
			}
			obs := controllertest.Observe(t, NewExternal(c), cr)
			if obs.ResourceLateInitialized != tc.wantLateInit {
				t.Errorf("Observe() late-initialized %t, want %t", obs.ResourceLateInitialized, tc.wantLateInit)
			}
			p := cr.Spec.ForProvider
			if diff := cmp.Diff(tc.wantTTL, p.TTL); diff != "" {
				t.Errorf("spec.forProvider.ttl: -want, +got:\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantProxied, p.Proxied); diff != "" {
				t.Errorf("spec.forProvider.proxied: -want, +got:\n%s", diff)
			}
			if p.Comment != nil || p.FlattenCNAME != nil || p.Priority != nil {
				t.Errorf("Observe() late-initialized a field it must not: %+v", p)
			}
		})
	}
}

func TestValidTTL(t *testing.T) {
	for ttl, want := range map[int64]bool{0: false, 1: true, 2: false, 29: false, 30: true, 300: true, 86400: true, 86401: false} {
		if got := validTTL(ttl) != nil; got != want {
			t.Errorf("validTTL(%d) = %t, want %t", ttl, got, want)
		}
	}
}

// A deleting DNSRecord without an ID never picks a record of a set by its
// content. Its ID was never saved, so once that record was deleted the retry
// would find the set's last record alone, take it and delete it too.
func TestObserveDeletedSeveralAsksForTheID(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	srv.AddRecord(z, cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: otherTarget, TTL: 1})
	srv.AddRecord(z, apex())
	cr := newCR(v1alpha1.DNSRecordParameters{})
	meta.AddFinalizer(cr, managed.FinalizerName)
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "crossplane.io/external-name") || obs.ResourceExists {
		t.Errorf("Observe() of a deleting DNSRecord in a record set = %+v, %v; want the external-name error", obs, err)
	}
	if got := meta.GetExternalName(cr); got != "" {
		t.Errorf("external name = %q, want none", got)
	}
}

func TestObserveDeleted(t *testing.T) {
	cases := map[string]struct {
		zone, record bool
		// annotatedGone sets the annotation to a record that does not exist.
		annotatedGone bool
		wantExists    bool
	}{
		"RecordExists":   {zone: true, record: true, wantExists: true},
		"RecordGone":     {zone: true},
		"ZoneNotVisible": {},
		// The annotated record is gone and another record has the same
		// name, type and content: it may be another DNSRecord's, so a
		// deleting DNSRecord must not take it.
		"AnnotatedRecordGoneNotAnother": {zone: true, record: true, annotatedGone: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			if tc.zone {
				z := srv.AddZone(zoneName)
				if tc.record {
					srv.AddRecord(z, apex())
				}
			}
			cr := newCR(v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](300)})
			if tc.annotatedGone {
				meta.SetExternalName(cr, "0123456789abcdef0123456789abcdef")
			}
			cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
			obs, err := NewExternal(c).Observe(context.Background(), cr)
			if !tc.zone {
				controllertest.CheckMissingZone(t, srv, "Observe", err, "Zone Read")
				return
			}
			if err != nil || obs.ResourceExists != tc.wantExists {
				t.Errorf("Observe() of a deleting DNSRecord = %+v, %v; want exists %t", obs, err, tc.wantExists)
			}
		})
	}
	t.Run("ZoneGoneWhileNotDeleting", func(t *testing.T) {
		_, c := controllertest.Client(t)
		if _, err := NewExternal(c).Observe(context.Background(), newCR(v1alpha1.DNSRecordParameters{})); err == nil {
			t.Error("Observe() without the zone succeeded")
		}
	})
}

// TestObserveProxyNotFound proves that a proxy's 404 neither creates a second
// record for one whose content drifted, nor releases one being deleted.
func TestObserveProxyNotFound(t *testing.T) {
	for name, deleted := range map[string]bool{"Live": false, "Deleting": true} {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			z := srv.AddZone(zoneName)
			r := srv.AddRecord(z, apex())
			cr := newCR(v1alpha1.DNSRecordParameters{Content: "192.0.2.99"})
			meta.SetExternalName(cr, r.ID)
			if deleted {
				cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
			}
			srv.FailFromProxy(http.MethodGet, cloudflaretest.Prefix+"/zones/"+z.ID+"/dns_records/"+r.ID, http.StatusNotFound, "404 page not found")
			if obs, err := NewExternal(c).Observe(context.Background(), cr); err == nil {
				t.Errorf("Observe() = %+v, want an error", obs)
			}
			if len(srv.Writes()) != 0 {
				t.Errorf("Observe() wrote %+v", srv.Writes())
			}
		})
	}
}

func TestCreate(t *testing.T) {
	cases := []struct {
		name     string
		spec     v1alpha1.DNSRecordParameters
		wantBody string
	}{
		{
			name:     "Minimal",
			wantBody: `{"content":"www.example.com","name":"example.com","ttl":1,"type":"CNAME"}`,
		},
		{
			name:     "Apex",
			spec:     v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](1), Proxied: ptr.To(true), Comment: ptr.To("apex"), FlattenCNAME: ptr.To(false)},
			wantBody: `{"comment":"apex","content":"www.example.com","name":"example.com","proxied":true,"settings":{"flatten_cname":false},"ttl":1,"type":"CNAME"}`,
		},
		{
			name:     "MX",
			spec:     v1alpha1.DNSRecordParameters{Type: "MX", Content: mailHost, TTL: ptr.To[int64](3600), Priority: ptr.To[int64](10)},
			wantBody: `{"content":"mail.example.com","name":"example.com","priority":10,"ttl":3600,"type":"MX"}`,
		},
		{
			name:     "NS",
			spec:     v1alpha1.DNSRecordParameters{Type: "NS", Content: "ns1.example.net", TTL: ptr.To[int64](3600)},
			wantBody: `{"content":"ns1.example.net","name":"example.com","ttl":3600,"type":"NS"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, z := controllertest.ZoneClient(t, zoneName)
			cr := newCR(tc.spec)
			e := NewExternal(c)
			obs, err := e.Observe(context.Background(), cr)
			if err != nil || obs.ResourceExists {
				t.Fatalf("Observe() = %+v, %v; want no record", obs, err)
			}
			if _, err := e.Create(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			posts := requestsTo(srv, http.MethodPost, z)
			if len(posts) != 1 || !sameJSON(t, posts[0].Body, tc.wantBody) {
				t.Fatalf("Create() sent %+v, want one POST %s", posts, tc.wantBody)
			}
			if len(z.Records) != 1 {
				t.Fatalf("Create() left %d records", len(z.Records))
			}
			var id string
			for rid := range z.Records {
				id = rid
			}
			if meta.GetExternalName(cr) != id {
				t.Errorf("external name = %q, want the new record's ID %q", meta.GetExternalName(cr), id)
			}
			if cr.Status.AtProvider.Content != cr.Spec.ForProvider.Content {
				t.Errorf("status.atProvider = %+v, want the new record", cr.Status.AtProvider)
			}
			if leaks := controllertest.Leaks(t, cr.Status, nil, id, z.ID, cloudflaretest.AccountID); len(leaks) != 0 {
				t.Errorf("the status holds %v", leaks)
			}
			// The next reconcile finds the record by its ID.
			obs, err = NewExternal(c).Observe(context.Background(), cr)
			if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
				t.Errorf("Observe() after Create() = %+v, %v; want the record, up to date", obs, err)
			}
		})
	}
}

// TestCreateLostAnswerIsAdopted proves that a retry after a create whose
// answer, and so the external name, was lost adopts the record it made.
func TestCreateLostAnswerIsAdopted(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	cr := newCR(v1alpha1.DNSRecordParameters{})
	controllertest.ObserveThenCreate(t, NewExternal(c), cr)
	lost := newCR(v1alpha1.DNSRecordParameters{})
	obs, err := NewExternal(c).Observe(context.Background(), lost)
	if err != nil || !obs.ResourceExists || meta.GetExternalName(lost) != meta.GetExternalName(cr) {
		t.Errorf("Observe() after a lost create = %+v, %v; want the record adopted", obs, err)
	}
	if posts := requestsTo(srv, http.MethodPost, z); len(posts) != 1 {
		t.Errorf("%d POSTs, want 1", len(posts))
	}
}

func TestUpdateSendsOnlyUserSetFields(t *testing.T) {
	liveMail, desiredMail := mxPriorityDrift()
	cases := map[string]struct {
		live      cloudflaretest.Record
		spec      v1alpha1.DNSRecordParameters
		wantPatch string
	}{
		"Nothing": {live: apex()},
		"Content": {
			// ttl and proxied are unset: Observe copies them from
			// Cloudflare, and Update must not send them.
			live:      cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: "old.example.net", TTL: 300},
			wantPatch: `{"content":"www.example.com"}`,
		},
		"Proxied": {
			live:      cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 300},
			spec:      v1alpha1.DNSRecordParameters{Proxied: ptr.To(true)},
			wantPatch: `{"proxied":true}`,
		},
		"TTLAndComment": {
			live:      cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 300, Comment: "old"},
			spec:      v1alpha1.DNSRecordParameters{TTL: ptr.To[int64](600), Comment: ptr.To("")},
			wantPatch: `{"comment":"","ttl":600}`,
		},
		"FlattenKeepsTheOtherSettings": {
			live:      cloudflaretest.Record{Name: zoneName, Type: typeCNAME, Content: target, TTL: 1, Settings: map[string]any{"ipv4_only": true}},
			spec:      v1alpha1.DNSRecordParameters{FlattenCNAME: ptr.To(true)},
			wantPatch: `{"settings":{"flatten_cname":true,"ipv4_only":true}}`,
		},
		"Priority": {
			live:      liveMail,
			spec:      desiredMail,
			wantPatch: `{"priority":20}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			z := srv.AddZone(zoneName)
			srv.AddRecord(z, tc.live)
			cr := newCR(tc.spec)
			e := NewExternal(c)
			obs, err := e.Observe(context.Background(), cr)
			if err != nil {
				t.Fatal(err)
			}
			if !obs.ResourceLateInitialized {
				t.Errorf("Observe() = %+v, want the adopted ID late-initialized", obs)
			}
			if _, err := e.Update(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			patches := requestsTo(srv, http.MethodPatch, z)
			if tc.wantPatch == "" {
				if len(patches) != 0 {
					t.Errorf("Update() sent %+v, want nothing", patches)
				}
				return
			}
			if len(patches) != 1 || !sameJSON(t, patches[0].Body, tc.wantPatch) {
				t.Fatalf("Update() sent %+v, want one PATCH %s", patches, tc.wantPatch)
			}
			obs, err = NewExternal(c).Observe(context.Background(), cr)
			if err != nil || !obs.ResourceUpToDate {
				t.Errorf("Observe() after Update() = %+v, %v; want up to date", obs, err)
			}
		})
	}
}

func TestUpdateWithoutRecord(t *testing.T) {
	_, c := controllertest.Client(t)
	if _, err := NewExternal(c).Update(context.Background(), newCR(v1alpha1.DNSRecordParameters{})); err == nil {
		t.Error("Update() without a record succeeded")
	}
}

func TestDelete(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	r := srv.AddRecord(z, apex())
	srv.AddRecord(z, cloudflaretest.Record{Name: zoneName, Type: "TXT", Content: `"keep"`, TTL: 1})
	cr := newCR(v1alpha1.DNSRecordParameters{})
	meta.SetExternalName(cr, r.ID)
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	e := NewExternal(c)
	controllertest.Observe(t, e, cr)
	// Someone else deletes the record first: that is success too.
	srv.Fail(http.MethodDelete, cloudflaretest.Prefix+"/zones/"+z.ID+"/dns_records/"+r.ID, http.StatusNotFound, 81044, "Record does not exist.")
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Errorf("Delete() of a record that is gone: %v", err)
	}
	if _, err := e.Delete(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if _, ok := z.Records[r.ID]; ok || len(z.Records) != 1 {
		t.Errorf("Delete() left %d records, want only the TXT record", len(z.Records))
	}
	obs, err := NewExternal(c).Observe(context.Background(), cr)
	if err != nil || obs.ResourceExists {
		t.Errorf("Observe() after Delete() = %+v, %v; want the record gone", obs, err)
	}
	if _, err := NewExternal(c).Delete(context.Background(), cr); err != nil {
		t.Errorf("Delete() without a record: %v", err)
	}
}

// TestIDsNeverLeak proves that neither the zone ID, the account ID nor the
// record ID reaches the status or an error, even when Cloudflare repeats
// them, and that the check would see them. The record ID is the external
// name, so only the annotation holds it.
func TestIDsNeverLeak(t *testing.T) {
	srv, c := controllertest.Client(t)
	z := srv.AddZone(zoneName)
	r := srv.AddRecord(z, apex())
	msg := "record " + r.ID + " of zone " + z.ID + " of account " + cloudflaretest.AccountID
	secrets := []string{r.ID, z.ID, cloudflaretest.AccountID}
	cr := newCR(v1alpha1.DNSRecordParameters{Proxied: ptr.To(false)})
	e := NewExternal(c)
	controllertest.Observe(t, e, cr)
	srv.Fail(http.MethodPatch, cloudflaretest.Prefix+"/zones/"+z.ID+"/dns_records/"+r.ID, http.StatusForbidden, 10000, msg)
	_, err := e.Update(context.Background(), cr)
	if err == nil {
		t.Fatal("Update() succeeded, want Cloudflare's 403")
	}
	if leaks := controllertest.Leaks(t, cr.Status, err, secrets...); len(leaks) != 0 {
		t.Errorf("Update() leaked %v: %v", leaks, err)
	}
	srv.Fail(http.MethodGet, cloudflaretest.Prefix+"/zones/"+z.ID+"/dns_records/"+r.ID, http.StatusForbidden, 10000, msg)
	_, err = NewExternal(c).Observe(context.Background(), cr)
	if leaks := controllertest.Leaks(t, cr.Status, err, secrets...); err == nil || len(leaks) != 0 {
		t.Errorf("Observe() = %v, leaked %v", err, leaks)
	}
	// Negative control: the check finds the IDs where they are.
	if leaks := controllertest.Leaks(t, cr.Status, errors.New(msg), secrets...); len(leaks) != 3 {
		t.Errorf("Leaks() found %v in %q, want every ID", leaks, msg)
	}
}

func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	return cmp.Equal(g, w)
}
