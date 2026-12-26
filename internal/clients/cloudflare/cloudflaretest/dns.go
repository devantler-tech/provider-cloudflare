// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflaretest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// A Record is a DNS record of a zone. The fake knows the record types A,
// AAAA, CNAME, MX and TXT.
type Record struct {
	ID       string
	Name     string
	Type     string
	Content  string
	TTL      int64
	Proxied  bool
	Priority *int64
	// Comment is empty for a record without one, which the API reports as
	// null.
	Comment string
	// Settings is the record's settings object. A PATCH that carries
	// settings replaces the whole object.
	Settings map[string]any
}

// recordTypes are the record types the fake takes, and whether each can be
// proxied.
var recordTypes = map[string]bool{"A": true, "AAAA": true, "CNAME": true, "MX": false, "NS": false, "TXT": false}

// AddRecord adds a copy of r to the zone, with a new ID unless r has one,
// and returns it. It does not check r.
func (s *Server) AddRecord(z *Zone, r Record) *Record {
	s.Lock()
	defer s.Unlock()
	s.seq++
	if r.ID == "" {
		r.ID = fmt.Sprintf("%032x", 0xd25000+s.seq)
	}
	if r.Settings == nil {
		r.Settings = map[string]any{}
	}
	z.Records[r.ID] = &r
	return &r
}

func (s *Server) dnsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/zones/{zone}/dns_records", s.listRecords)
	mux.HandleFunc("POST "+Prefix+"/zones/{zone}/dns_records", s.createRecord)
	mux.HandleFunc("GET "+Prefix+"/zones/{zone}/dns_records/{record}", s.getRecord)
	mux.HandleFunc("PATCH "+Prefix+"/zones/{zone}/dns_records/{record}", s.editRecord)
	mux.HandleFunc("DELETE "+Prefix+"/zones/{zone}/dns_records/{record}", s.deleteRecord)
}

// recordJSON is a record as Cloudflare reports it, with the fields the
// provider must not copy, such as the zone ID, and a priority only for MX
// records.
func recordJSON(z *Zone, r *Record) map[string]any {
	out := map[string]any{
		"id": r.ID, "zone_id": z.ID, "zone_name": z.Name, "name": r.Name, "type": r.Type,
		"content": r.Content, "proxiable": recordTypes[r.Type], "proxied": r.Proxied, "ttl": r.TTL,
		"settings": r.Settings, "meta": map[string]any{}, "comment": nil, "tags": []string{},
		"created_on": "2026-01-02T03:04:05Z", "modified_on": "2026-01-02T03:04:05Z",
	}
	if r.Comment != "" {
		out["comment"] = r.Comment
	}
	if r.Type == "MX" && r.Priority != nil {
		out["priority"] = *r.Priority
	}
	return out
}

// listRecords filters by name.exact (or name) and type, case-insensitively
// for the name as Cloudflare does, and returns the records in the reverse
// order of their IDs.
func (s *Server) listRecords(w http.ResponseWriter, r *http.Request) {
	z := s.zone(w, r)
	if z == nil {
		return
	}
	q := r.URL.Query()
	name := q.Get("name.exact")
	if name == "" {
		name = q.Get("name")
	}
	page := positive(q.Get("page"), 1)
	perPage := min(positive(q.Get("per_page"), 100), s.PageSize)
	var all []*Record
	for _, rec := range z.Records {
		if (name == "" || strings.EqualFold(name, rec.Name)) && (q.Get("type") == "" || q.Get("type") == rec.Type) {
			all = append(all, rec)
		}
	}
	slices.SortFunc(all, func(a, b *Record) int { return strings.Compare(b.ID, a.ID) })
	from := min((page-1)*perPage, len(all))
	to := min(from+perPage, len(all))
	result := make([]map[string]any, 0, to-from)
	for _, rec := range all[from:to] {
		result = append(result, recordJSON(z, rec))
	}
	writePage(w, result, map[string]int{
		"page": page, "per_page": perPage, "count": to - from, "total_count": len(all),
		"total_pages": (len(all) + perPage - 1) / perPage,
	})
}

// record returns the zone and the record of the request, or answers as
// Cloudflare does for an unknown one.
func (s *Server) record(w http.ResponseWriter, r *http.Request) (*Zone, *Record) {
	z := s.zone(w, r)
	if z == nil {
		return nil, nil
	}
	rec, ok := z.Records[r.PathValue("record")]
	if !ok {
		writeError(w, http.StatusNotFound, 81044, "Record does not exist.")
		return nil, nil
	}
	return z, rec
}

func (s *Server) getRecord(w http.ResponseWriter, r *http.Request) {
	if z, rec := s.record(w, r); rec != nil {
		writeResult(w, recordJSON(z, rec))
	}
}

// recordBody is the body of a POST or a PATCH of a record.
type recordBody struct {
	Name     *string         `json:"name"`
	Type     *string         `json:"type"`
	Content  *string         `json:"content"`
	TTL      *int64          `json:"ttl"`
	Proxied  *bool           `json:"proxied"`
	Priority *int64          `json:"priority"`
	Comment  *string         `json:"comment"`
	Settings *map[string]any `json:"settings"`
}

// decodeRecordBody decodes a record body and refuses fields the fake does
// not know, so that tests see everything the provider sends.
func decodeRecordBody(w http.ResponseWriter, r *http.Request) (*recordBody, bool) {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var body recordBody
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, 9000, "Invalid request body")
		return nil, false
	}
	return &body, true
}

// apply sets the fields of body on rec.
func (body *recordBody) apply(rec *Record) {
	if body.Content != nil {
		rec.Content = *body.Content
	}
	if body.TTL != nil {
		rec.TTL = *body.TTL
	}
	if body.Proxied != nil {
		rec.Proxied = *body.Proxied
	}
	if body.Priority != nil {
		rec.Priority = body.Priority
	}
	if body.Comment != nil {
		rec.Comment = *body.Comment
	}
	if body.Settings != nil {
		rec.Settings = maps.Clone(*body.Settings)
		if rec.Settings == nil {
			rec.Settings = map[string]any{}
		}
	}
}

// recordRules are the rules Cloudflare refuses a record for breaking, each
// with its message.
var recordRules = []struct {
	broken func(z *Zone, rec *Record) bool
	msg    string
}{
	{func(_ *Zone, rec *Record) bool {
		_, known := recordTypes[rec.Type]
		return !known
	}, "Invalid record type"},
	{func(z *Zone, rec *Record) bool {
		return rec.Name != z.Name && !strings.HasSuffix(rec.Name, "."+z.Name)
	}, "Record name is not in the zone"},
	{func(_ *Zone, rec *Record) bool { return rec.Content == "" }, "Content is required"},
	{func(_ *Zone, rec *Record) bool {
		return rec.TTL != 1 && (rec.TTL < 30 || rec.TTL > 86400)
	}, "TTL must be between 30 and 86400 seconds, or 1 for Automatic"},
	{func(_ *Zone, rec *Record) bool { return rec.Proxied && !recordTypes[rec.Type] }, "This record type cannot be proxied"},
	{func(_ *Zone, rec *Record) bool { return rec.Type == "MX" && rec.Priority == nil }, "MX records require a priority"},
	{func(_ *Zone, rec *Record) bool {
		return rec.Proxied && rec.Settings[flattenCNAME] == true
	}, "flatten_cname is not available for proxied records"},
	{func(z *Zone, rec *Record) bool {
		if rec.Type != "CNAME" {
			return false
		}
		for _, other := range z.Records {
			if other.ID != rec.ID && other.Type == "CNAME" && strings.EqualFold(other.Name, rec.Name) {
				return true
			}
		}
		return false
	}, "A CNAME record with that host already exists"},
}

// check returns why Cloudflare would refuse the record in the zone, or "".
// A proxied record's TTL becomes 1, automatic, as Cloudflare's does.
func check(z *Zone, rec *Record) string {
	for _, rule := range recordRules {
		if rule.broken(z, rec) {
			return rule.msg
		}
	}
	if rec.Proxied {
		rec.TTL = 1
	}
	return ""
}

// flattenCNAME is the key of a CNAME record's flatten setting.
const flattenCNAME = "flatten_cname"

func (s *Server) createRecord(w http.ResponseWriter, r *http.Request) {
	z := s.zone(w, r)
	if z == nil {
		return
	}
	body, ok := decodeRecordBody(w, r)
	if !ok {
		return
	}
	if body.Name == nil || body.Type == nil {
		writeError(w, http.StatusBadRequest, 9000, "name and type are required")
		return
	}
	s.seq++
	rec := &Record{ID: fmt.Sprintf("%032x", 0xd25000+s.seq), Name: *body.Name, Type: *body.Type, TTL: 1, Settings: map[string]any{}}
	body.apply(rec)
	if msg := check(z, rec); msg != "" {
		writeError(w, http.StatusBadRequest, 9000, msg)
		return
	}
	z.Records[rec.ID] = rec
	writeResult(w, recordJSON(z, rec))
}

// editRecord changes the fields the body carries and keeps the others, as
// Cloudflare's PATCH does. It refuses to change a record's name or type.
func (s *Server) editRecord(w http.ResponseWriter, r *http.Request) {
	z, rec := s.record(w, r)
	if rec == nil {
		return
	}
	body, ok := decodeRecordBody(w, r)
	if !ok {
		return
	}
	if (body.Name != nil && *body.Name != rec.Name) || (body.Type != nil && *body.Type != rec.Type) {
		writeError(w, http.StatusBadRequest, 9000, "the fake does not change a record's name or type")
		return
	}
	next := *rec
	body.apply(&next)
	if msg := check(z, &next); msg != "" {
		writeError(w, http.StatusBadRequest, 9000, msg)
		return
	}
	*rec = next
	writeResult(w, recordJSON(z, rec))
}

func (s *Server) deleteRecord(w http.ResponseWriter, r *http.Request) {
	z, rec := s.record(w, r)
	if rec == nil {
		return
	}
	delete(z.Records, rec.ID)
	writeResult(w, map[string]string{"id": rec.ID})
}
