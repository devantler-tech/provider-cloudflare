// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package cloudflaretest

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// zoneTypes are the zone types the fake takes.
var zoneTypes = map[string]bool{"full": true, "partial": true, "secondary": true}

func (s *Server) listAccounts(w http.ResponseWriter, _ *http.Request) {
	accounts := make([]map[string]any, 0, s.Accounts)
	for i := range s.Accounts {
		id := AccountID
		if i > 0 {
			id = fmt.Sprintf("%032x", 0xacc1+i)
		}
		accounts = append(accounts, map[string]any{"id": id, "name": fmt.Sprintf("Account %d", i+1), "type": "standard"})
	}
	writePage(w, accounts, map[string]int{"page": 1, "per_page": 20, "count": len(accounts), "total_count": len(accounts)})
}

// account reports whether the request is about the fake's account, or
// answers as Cloudflare does for another account ID.
func (s *Server) account(w http.ResponseWriter, r *http.Request) bool {
	if r.PathValue("account") != AccountID || s.Accounts < 1 {
		writeError(w, http.StatusBadRequest, 7003, "Could not route to "+r.URL.Path+", perhaps your object identifier is invalid?")
		return false
	}
	return true
}

func (s *Server) createZone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
		writeError(w, http.StatusBadRequest, 1001, "Invalid request: name required")
		return
	}
	if body.Account.ID != AccountID || s.Accounts < 1 {
		writeError(w, http.StatusForbidden, 1068, "Permission denied for account "+body.Account.ID)
		return
	}
	if body.Type == "" {
		body.Type = "full"
	}
	if !zoneTypes[body.Type] {
		writeError(w, http.StatusBadRequest, 1001, "Invalid zone type")
		return
	}
	for _, z := range s.Zones {
		if z.Name == body.Name {
			writeError(w, http.StatusBadRequest, 1061, body.Name+" already exists")
			return
		}
	}
	s.seq++
	z := &Zone{
		ID: fmt.Sprintf("%032x", 0xc0ffee000+s.seq), Name: body.Name, Status: "pending", Type: body.Type,
		NameServers: nameServers, Settings: map[string]*Setting{}, BotManagement: map[string]any{},
		Records: map[string]*Record{},
	}
	s.Zones[z.ID] = z
	writeResult(w, zoneJSONOf(z))
}

func (s *Server) editZone(w http.ResponseWriter, r *http.Request) {
	z := s.zone(w, r)
	if z == nil {
		return
	}
	var body struct {
		Type string `json:"type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !zoneTypes[body.Type] {
		writeError(w, http.StatusBadRequest, 1001, "Invalid zone type")
		return
	}
	z.Type = body.Type
	writeResult(w, zoneJSONOf(z))
}

func (s *Server) deleteZone(w http.ResponseWriter, r *http.Request) {
	z := s.zone(w, r)
	if z == nil {
		return
	}
	delete(s.Zones, z.ID)
	writeResult(w, map[string]string{"id": z.ID})
}
