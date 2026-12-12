// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflaretest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// A BucketKey names a bucket: its jurisdiction and its name.
type BucketKey struct {
	Jurisdiction string
	Name         string
}

// A Bucket is an R2 bucket held by the fake.
type Bucket struct {
	ID           string
	Name         string
	Jurisdiction string
	Location     string
	StorageClass string
	CreationDate string
	// Objects is how many objects the bucket holds. Deleting a bucket
	// that holds any fails.
	Objects int
	// Lock and Lifecycle are the rules of the bucket's configurations as
	// the API reports them.
	Lock      []map[string]any
	Lifecycle []map[string]any
	// ManagedDomain is whether the bucket is public at its r2.dev domain.
	ManagedDomain bool
}

// defaultLifecycleRule is the rule Cloudflare adds to a new bucket.
func defaultLifecycleRule() map[string]any {
	return map[string]any{
		"id": "Default Multipart Abort Rule", "enabled": true, "conditions": map[string]any{"prefix": ""},
		"abortMultipartUploadsTransition": map[string]any{"condition": map[string]any{"type": "Age", "maxAge": 604800}},
	}
}

// AddBucket adds a bucket in the jurisdiction, with Cloudflare's defaults,
// and returns it.
func (s *Server) AddBucket(name, jurisdiction string) *Bucket {
	s.Lock()
	defer s.Unlock()
	return s.addBucket(name, jurisdiction, "", "")
}

func (s *Server) addBucket(name, jurisdiction, locationHint, storageClass string) *Bucket {
	s.seq++
	if storageClass == "" {
		storageClass = "Standard"
	}
	location := "ENAM"
	if locationHint != "" {
		location = strings.ToUpper(locationHint)
	}
	b := &Bucket{
		ID: fmt.Sprintf("%032x", 0xb0c4e7000+s.seq), Name: name, Jurisdiction: jurisdiction,
		Location: location, StorageClass: storageClass, CreationDate: "2026-01-02T03:04:05.678Z",
		Lock: []map[string]any{}, Lifecycle: []map[string]any{defaultLifecycleRule()},
	}
	s.Buckets[BucketKey{Jurisdiction: jurisdiction, Name: name}] = b
	return b
}

func (s *Server) r2Routes(mux *http.ServeMux) {
	const buckets = "/accounts/{account}/r2/buckets"
	mux.HandleFunc("POST "+Prefix+buckets, s.createBucket)
	mux.HandleFunc("GET "+Prefix+buckets+"/{bucket}", s.getBucket)
	mux.HandleFunc("PATCH "+Prefix+buckets+"/{bucket}", s.editBucket)
	mux.HandleFunc("DELETE "+Prefix+buckets+"/{bucket}", s.deleteBucket)
	mux.HandleFunc("GET "+Prefix+buckets+"/{bucket}/lock", s.getRules(func(b *Bucket) *[]map[string]any { return &b.Lock }))
	mux.HandleFunc("PUT "+Prefix+buckets+"/{bucket}/lock", s.putRules(func(b *Bucket) *[]map[string]any { return &b.Lock }, "condition"))
	mux.HandleFunc("GET "+Prefix+buckets+"/{bucket}/lifecycle", s.getRules(func(b *Bucket) *[]map[string]any { return &b.Lifecycle }))
	mux.HandleFunc("PUT "+Prefix+buckets+"/{bucket}/lifecycle", s.putRules(func(b *Bucket) *[]map[string]any { return &b.Lifecycle }, "conditions"))
	mux.HandleFunc("GET "+Prefix+buckets+"/{bucket}/domains/managed", s.getManagedDomain)
	mux.HandleFunc("PUT "+Prefix+buckets+"/{bucket}/domains/managed", s.putManagedDomain)
}

// jurisdiction is the jurisdiction a request names.
func jurisdiction(r *http.Request) string {
	if j := r.Header.Get("cf-r2-jurisdiction"); j != "" {
		return j
	}
	return "default"
}

func bucketJSON(b *Bucket) map[string]any {
	return map[string]any{
		"name": b.Name, "creation_date": b.CreationDate, "location": b.Location,
		"storage_class": b.StorageClass, "jurisdiction": b.Jurisdiction,
	}
}

// bucket returns the bucket of the request, or answers as Cloudflare does
// for an unknown one.
func (s *Server) bucket(w http.ResponseWriter, r *http.Request) *Bucket {
	if !s.account(w, r) {
		return nil
	}
	b, ok := s.Buckets[BucketKey{Jurisdiction: jurisdiction(r), Name: r.PathValue("bucket")}]
	if !ok {
		writeError(w, http.StatusNotFound, 10006, "The specified bucket does not exist.")
		return nil
	}
	return b
}

func (s *Server) createBucket(w http.ResponseWriter, r *http.Request) {
	if !s.account(w, r) {
		return
	}
	var body struct {
		Name         string `json:"name"`
		LocationHint string `json:"locationHint"`
		StorageClass string `json:"storageClass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
		writeError(w, http.StatusBadRequest, 10005, "The bucket name is not valid.")
		return
	}
	if _, ok := s.Buckets[BucketKey{Jurisdiction: jurisdiction(r), Name: body.Name}]; ok {
		writeError(w, http.StatusConflict, 10004, "The bucket you tried to create already exists, and you own it.")
		return
	}
	writeResult(w, bucketJSON(s.addBucket(body.Name, jurisdiction(r), body.LocationHint, body.StorageClass)))
}

func (s *Server) getBucket(w http.ResponseWriter, r *http.Request) {
	if b := s.bucket(w, r); b != nil {
		writeResult(w, bucketJSON(b))
	}
}

func (s *Server) editBucket(w http.ResponseWriter, r *http.Request) {
	b := s.bucket(w, r)
	if b == nil {
		return
	}
	class := r.Header.Get("cf-r2-storage-class")
	if class != "Standard" && class != "InfrequentAccess" {
		writeError(w, http.StatusBadRequest, 10040, "The storage class is not valid.")
		return
	}
	b.StorageClass = class
	writeResult(w, bucketJSON(b))
}

func (s *Server) deleteBucket(w http.ResponseWriter, r *http.Request) {
	b := s.bucket(w, r)
	if b == nil {
		return
	}
	if b.Objects > 0 {
		writeError(w, http.StatusConflict, 10008, "The bucket you tried to delete is not empty.")
		return
	}
	delete(s.Buckets, BucketKey{Jurisdiction: b.Jurisdiction, Name: b.Name})
	writeResult(w, map[string]any{})
}

// getRules answers the rules of a bucket configuration, in the reverse order
// of the PUT that wrote them.
func (s *Server) getRules(rules func(*Bucket) *[]map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if b := s.bucket(w, r); b != nil {
			out := slices.Clone(*rules(b))
			slices.Reverse(out)
			writeResult(w, map[string]any{"rules": out})
		}
	}
}

// putRules replaces the rules of a bucket configuration. Each rule needs an
// ID unique in the configuration, enabled, and the field required.
func (s *Server) putRules(rules func(*Bucket) *[]map[string]any, required string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b := s.bucket(w, r)
		if b == nil {
			return
		}
		var body struct {
			Rules []map[string]any `json:"rules"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Rules == nil {
			writeError(w, http.StatusBadRequest, 10040, "The rules are not valid.")
			return
		}
		seen := map[any]bool{}
		for _, rule := range body.Rules {
			id, _ := rule["id"].(string)             //nolint:errcheck // A missing ID is refused below.
			_, enabled := rule["enabled"].(bool)     //nolint:errcheck // Only its presence matters.
			_, ok := rule[required].(map[string]any) //nolint:errcheck // Only its presence matters.
			if id == "" || seen[id] || !enabled || !ok {
				writeError(w, http.StatusBadRequest, 10040, "The rules are not valid.")
				return
			}
			seen[id] = true
		}
		*rules(b) = body.Rules
		writeResult(w, map[string]any{})
	}
}

func (s *Server) managedDomainJSON(b *Bucket) map[string]any {
	return map[string]any{"bucketId": b.ID, "domain": "pub-" + b.ID + ".r2.dev", "enabled": b.ManagedDomain}
}

func (s *Server) getManagedDomain(w http.ResponseWriter, r *http.Request) {
	if b := s.bucket(w, r); b != nil {
		writeResult(w, s.managedDomainJSON(b))
	}
}

func (s *Server) putManagedDomain(w http.ResponseWriter, r *http.Request) {
	b := s.bucket(w, r)
	if b == nil {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Enabled == nil {
		writeError(w, http.StatusBadRequest, 10040, "enabled is required.")
		return
	}
	b.ManagedDomain = *body.Enabled
	writeResult(w, s.managedDomainJSON(b))
}
