// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Command fake-api serves the tests' fake Cloudflare on port 8000, so that
// hack/first-use.sh can try the examples in a cluster without an account.
package main

import (
	"log"
	"net/http"
	"time"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare/cloudflaretest"
)

func main() {
	fake := cloudflaretest.NewServer()
	// What the examples expect to exist: the zone they adopt and the token that
	// accounttoken-observe.yaml only watches.
	fake.AddZone("example.com")
	fake.AddToken("ci-deploy", `{"policies": []}`)

	server := &http.Server{
		Addr:              "127.0.0.1:8000",
		Handler:           fake.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Fatal(server.ListenAndServe())
}
