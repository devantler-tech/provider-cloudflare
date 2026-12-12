# AGENTS.md — provider-cloudflare

Conventions for AI agents working in this repo. This is the **canonical** instructions file (plain
Markdown, read natively by GitHub Copilot, Cursor, Codex, … and by Claude Code via the `CLAUDE.md` →
`@AGENTS.md` shim). The monorepo's root [`AGENTS.md`](https://github.com/devantler-tech/monorepo/blob/main/AGENTS.md)
holds the **shared engineering contract** (PR/commit conventions, trust gate, guardrails, draft-PR
discipline); the rules below are what's **specific to this repo**.

## What this repo is

A native [Crossplane](https://crossplane.io) provider for [Cloudflare](https://www.cloudflare.com)
zone settings and a zone's bot management configuration. It manages two namespaced kinds in the API
group `cloudflare.m.crossplane.io`, version `v1alpha1`: `ZoneSetting` and `BotManagement`, so a
GitOps repository can declare them instead of an OpenTofu stack. It is hand-written Go on
[crossplane-runtime](https://github.com/crossplane/crossplane-runtime) v2, adapted from
`devantler-tech/provider-anthropic`: no Upjet and no Terraform. It calls the Cloudflare API through
the official SDK, `github.com/cloudflare/cloudflare-go/v7`.

## Repository layout

| Path                                             | Contents                                                                      |
|--------------------------------------------------|-------------------------------------------------------------------------------|
| `apis/v1alpha1/*_types.go`                       | the two kinds and the provider configs: fields, validation markers, CEL rules |
| `apis/v1alpha1/zz_generated.*.go`                | **generated** deepcopy and managed-resource methods                           |
| `package/crds/**`                                | **generated** CRDs                                                            |
| `apis/validation_test.go`                        | checks `examples/` and the CRD rules against the generated CRDs, offline      |
| `internal/clients/cloudflare`                    | the client: zone lookup by name, settings, bot management, error sanitizing   |
| `internal/clients/cloudflare/cloudflaretest`     | an in-memory fake of the Cloudflare API endpoints the provider uses, for tests |
| `internal/controller/reconciler`                 | what every controller shares: provider config → client, field helpers, wiring |
| `internal/controller/{zonesetting,botmanagement}` | one controller per kind                                                      |
| `internal/controller/controllertest`             | connects controller tests to the fake                                         |
| `internal/controller/config`                     | the `ProviderConfig` and `ClusterProviderConfig` usage controllers            |
| `cmd/provider`                                   | the provider binary                                                           |
| `examples/**`                                    | install, provider configs and one example per kind (placeholders, no IDs)     |
| `hack/validate-examples.sh`                      | applies `examples/` to a throwaway cluster with `--dry-run=server` (CI)       |
| `build/`                                         | the `crossplane/build` submodule: make targets for build, lint, test, xpkg    |

## Authentication

A Cloudflare API token, the value of one key of a Secret. A namespaced `ProviderConfig` reads it from
a Secret in its own namespace (its `secretRef` has no namespace field). A `ClusterProviderConfig`
names the Secret's namespace and lists, in the required `spec.allowedNamespaces`, the namespaces whose
managed resources may use it. The only credentials source is `Secret`. The token needs Zone Read, Zone
Settings Edit and Bot Management Edit on the zones it manages.

The client is built from explicit SDK options, never `cloudflare.NewClient`, because `NewClient`
reads `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_BASE_URL` and other variables from the environment. The
base URL is the hidden `--api-base-url` flag (tests only); it reads no environment variable, and no
Kubernetes object can set it. The `authorize` middleware adds the token only to requests for that
base URL's scheme and host; the HTTP client refuses redirects; SDK retries are off
(`option.WithMaxRetries(0)`), because the managed reconciler retries.

## Behaviour that must not regress

- **No zone ID in Git, status, events or errors.** The spec takes `zoneName`; the client resolves it
  with `GET /zones?name=` each reconcile and requires exactly one match. The ID lives only in the
  external client of one reconcile. Errors drop the request URL (`withoutPath`) and Cloudflare's
  messages are redacted of the zone ID, any other 32-hex ID and the token, because Cloudflare repeats
  the request path in messages such as "Could not route to /client/v4/zones/<id>/…".
  `TestErrorsAreSanitized`, `TestZoneID` and every controller test's `noZoneID` check guard it.
- **Nothing secret reaches a log, condition or event.** Errors carry the status, Cloudflare's first
  error code, a truncated, redacted message and the CF-Ray, never the token, a URL or a body.
  `TestAuthorize` (the token goes only to the API's own host), `TestRedirectsAreRefused`,
  `TestNewClient` and `TestErrorsAreSanitized` guard it.
- **Namespaces not in `spec.allowedNamespaces` are refused before anything else.** `NewClient`
  (`internal/controller/reconciler/reconciler.go`) checks the allow-list before tracking usage,
  reading the Secret or calling Cloudflare. `TestNewClient` and `TestConnectRefusesBeforeAnyCall`
  guard it. A `ProviderConfig` is only looked up in the managed resource's own namespace, and its
  Secret in the `ProviderConfig`'s.
- **Delete changes nothing in Cloudflare, and deletion never waits on Cloudflare.** Neither kind has
  a delete or reset API. `Observe` reports a resource that is being deleted as gone without calling
  Cloudflare, so the finalizer comes off even when the zone or token is gone; `Delete` is a no-op.
  `TestObserveDeleted` and `TestDeleteIsANoOp` guard it.
- **Only spec-set fields are compared and sent.** A `ZoneSetting` object value is compared by the keys
  it sets, recursively, and sent merged onto the live object. A `BotManagement` sends the live
  configuration, minus its read-only fields, with the set fields merged onto it, so fields it does not
  manage (`ai_bots_migration_opt_out`, `bot_preference_sync_enabled`, …) keep their values. Both
  re-read the live state right before writing. `Update` uses the spec as it was before `Observe`
  late-initialized it. `TestCreate`, `TestUpdateSendsOnlyUserSetFields`, `TestBotManagement` and
  `TestMatchesAndMerged` guard it.
- **Late initialization copies only values the CRD accepts.** `TestObserveLateInitializes` guards it.

## Cloudflare API behaviour the code assumes

Not confirmed by the documentation; each is handled defensively and mirrored by `cloudflaretest`:

- `PUT /zones/{zone_id}/bot_management` may replace the whole configuration, so the provider never
  sends a partial one (read-modify-write). The fake replaces the whole configuration.
- `using_latest_model` and `stale_zone_configuration` are read-only and are never sent. The fake
  refuses a PUT that carries them.
- `PATCH /zones/{zone_id}/settings/{setting_id}` with an object value may replace the whole object;
  the provider merges onto the live object first. The fake replaces it.
- Every zone always has every setting and a bot management configuration, and neither can be
  deleted, so `Create` only sets values and records the external name: the setting ID for a
  `ZoneSetting`, the zone name for a `BotManagement`.
- A zone ID is 32 lowercase hex digits; `ZoneID` refuses anything else.

## Validate before every PR

```sh
make generate            # go generate ./apis/... + go mod tidy; never hand-edit generated output
git diff --exit-code     # generated tree must be clean (no codegen drift)
go build ./...           # compiles
go vet ./...
go test ./...            # includes the example and CRD-rule validation
make lint                # golangci-lint, 0 issues
```

`make build` additionally assembles the Crossplane package image (xpkg) — it needs Docker and is what CI
publishes on release. `make local-deploy` installs it into Crossplane on a kind cluster, and
`hack/validate-examples.sh` dry-runs `examples/` against a disposable cluster; CI runs both. No test
ever contacts the real Cloudflare API.

## Generated artifacts — never hand-edit

`apis/v1alpha1/zz_generated.*.go` and `package/crds/**` are produced by `make generate` (controller-gen
and angryjet, pinned as `tool` dependencies in `go.mod`). Change the API in `apis/v1alpha1/*_types.go`
(field markers, `+kubebuilder:validation:XValidation` rules), then **re-run the generator**.

## Maintenance

The **roadmap of record** is this repo's GitHub Issues (native `Epic` issue types, sub-issue links and
milestones). Triage incoming issues into that structure; use native issue types rather than duplicate
classification labels. Implementing PRs use `Fixes #N`. Shared cross-repo rules and the draft-PR
discipline live in the monorepo root `AGENTS.md`.

Repo-specific watch-list for the daily engineer:

- **Track the SDK and the API.** When `cloudflare-go` ships a release, check the zone list, zone
  settings and bot management services, the bot management fields and their enums (the CRD enums of
  `crawlerProtection`, `aiBotsProtection` and `aiTraining` mirror the SDK's), and whether
  `NewClient` still reads the environment; confirm or retire the assumptions above, and update
  `internal/clients/cloudflare` and `cloudflaretest` together.
- **Dependencies.** crossplane-runtime, crossplane/apis and controller-tools move together; regenerate
  after bumping them and check the CRD diff.
- **CI/CD health.** CI runs lint, `make generate` drift, unit tests, example validation, a local deploy
  and the package build; the release workflow publishes and signs the xpkg at
  `ghcr.io/devantler-tech/provider-cloudflare`. Keep both green; root-cause failures.
- **Agent-file freshness.** Keep this `AGENTS.md` in sync with the layout, the validate commands, the
  assumptions and the generated-artifact list. Copilot reads `AGENTS.md` directly — don't let it drift.
