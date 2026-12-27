# AGENTS.md — provider-cloudflare

Conventions for AI agents working in this repo. This is the **canonical** instructions file (plain
Markdown, read natively by GitHub Copilot, Cursor, Codex, … and by Claude Code via the `CLAUDE.md` →
`@AGENTS.md` shim). The monorepo's root [`AGENTS.md`](https://github.com/devantler-tech/monorepo/blob/main/AGENTS.md)
holds the **shared engineering contract** (PR/commit conventions, trust gate, guardrails, draft-PR
discipline); the rules below are what's **specific to this repo**.

## What this repo is

A native [Crossplane](https://crossplane.io) provider for [Cloudflare](https://www.cloudflare.com)
zones, zone settings, bot management, DNS records, R2 buckets and account API tokens. It manages nine
namespaced kinds in the API group `cloudflare.m.crossplane.io`, version `v1alpha1`: `Zone`,
`ZoneSetting`, `BotManagement`, `DNSRecord`, `R2Bucket`, `R2BucketLock`, `R2BucketLifecycle`,
`R2ManagedDomain` and `AccountToken`, so a GitOps repository can declare them instead of an
OpenTofu stack. It is hand-written Go on
[crossplane-runtime](https://github.com/crossplane/crossplane-runtime) v2, adapted from
`devantler-tech/provider-anthropic`: no Upjet and no Terraform. It calls the Cloudflare API through
the official SDK, `github.com/cloudflare/cloudflare-go/v7`.

## Repository layout

| Path                                         | Contents                                                                       |
|----------------------------------------------|--------------------------------------------------------------------------------|
| `apis/v1alpha1/*_types.go`                   | the kinds and the provider configs: fields, validation markers, CEL rules      |
| `apis/v1alpha1/zz_generated.*.go`            | **generated** deepcopy and managed-resource methods                            |
| `package/crds/**`                            | **generated** CRDs                                                             |
| `apis/validation_test.go`                    | checks `examples/` and the CRD rules against the generated CRDs, offline       |
| `internal/clients/cloudflare`                | the client: lookups by name, the account, each API, error sanitizing           |
| `internal/clients/cloudflare/cloudflaretest` | an in-memory fake of the Cloudflare API endpoints the provider uses, for tests |
| `internal/controller/reconciler`             | what every controller shares: provider config → client, field helpers, wiring  |
| `internal/controller/<kind>`                 | one controller per kind, in a package named after it                           |
| `internal/controller/controllertest`         | connects controller tests to the fake                                          |
| `internal/controller/config`                 | the `ProviderConfig` and `ClusterProviderConfig` usage controllers             |
| `cmd/provider`                               | the provider binary                                                            |
| `examples/**`                                | install, provider configs and one example per kind (placeholders, no IDs)      |
| `hack/first-use.sh`, `hack/fake-api`         | tries `examples/` in a kind cluster, against the fake API (CI)                 |
| `hack/validate-examples.sh`                  | applies `examples/` to a throwaway cluster with `--dry-run=server` (CI)        |
| `build/`                                     | the `crossplane/build` submodule: make targets for build, lint, test, xpkg     |

The user documentation is `README.md` (install, configure, delete, operate) and `docs/resources.md`
(how each kind behaves). Where this file says the README says something, it may be in either.

## Authentication

A Cloudflare API token, the value of one key of a Secret. A namespaced `ProviderConfig` reads it from
a Secret in its own namespace (its `secretRef` has no namespace field). A `ClusterProviderConfig`
names the Secret's namespace and lists, in the required `spec.allowedNamespaces`, the namespaces whose
managed resources may use it. The only credentials source is `Secret`. The token needs the
permissions `README.md` lists per kind. The R2 kinds, `AccountToken` and creating a `Zone` work in
the one account the token can see, which `Client.AccountID` finds with `GET /accounts`, requires to
be exactly one, and caches for the client's reconcile.

The client is built from explicit SDK options, never `cloudflare.NewClient`, because `NewClient`
reads `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_BASE_URL` and other variables from the environment. The
base URL is the hidden `--api-base-url` flag (tests only); it reads no environment variable, and no
Kubernetes object can set it. The `authorize` middleware adds the token only to requests for that
base URL's scheme and host; the HTTP client refuses redirects; SDK retries are off
(`option.WithMaxRetries(0)`), because the managed reconciler retries.

## Behaviour that must not regress

- **No zone, account or token ID, and no token value, in Git, status, events or errors.** Specs take
  names (`zoneName`, `name`, `bucketName`); the client resolves them each reconcile (`GET /zones?name=`,
  `GET /accounts`, the account's token list) and requires exactly one match. IDs live only in the
  external client of one reconcile. Errors drop the request URL (`withoutPath`) and Cloudflare's
  messages are redacted of the IDs the client knows, any other 32-hex ID and the token, because
  Cloudflare repeats the request path in messages such as "Could not route to /client/v4/zones/<id>/…".
  The token client keeps no message from an answer it cannot decode, and drops Cloudflare's message on
  a failed token create or update, which may quote the request. `TestErrorsAreSanitized`,
  `TestR2ErrorsAreSanitized`, `TestTokenWriteErrorsDropTheMessage`,
  `TestTokenResponseErrorsNeverQuoteTheValue`, `TestZoneID`, every controller test's `noZoneID` check
  and each new kind's `TestIDsNeverLeak` (`TestDomainAndIDsNeverLeak`, `TestSecretsNeverLeak`) guard it,
  each with a negative control. A `DNSRecord` is the one kind whose external name is an ID, the
  record's: it is in the annotation, which crossplane-runtime copies onto the resource's events as
  it does every kind's external name, and never in the status or an error. The client
  refuses one that is not 32 lowercase hex digits before any request (`ErrNotARecordID`), because
  the SDK puts it into the request path unescaped. `TestDNSRecordErrorsAreSanitized` and the
  `dnsrecord` package's `TestIDsNeverLeak` guard it.
- **An `AccountToken`'s definition never leaves its Secret.** Its policies, permission group IDs,
  resources and IP conditions are read from the Secret each reconcile and reach only the Cloudflare
  API: never the spec, status, `Diff`, an event, a condition, a log or an error. Definition errors are
  fixed texts naming the Secret and key, never a JSON error, which can quote the input. The value of a
  created token goes only to the connection Secret (key `token`), and `Create` refuses without
  `writeConnectionSecretToRef`. `TestSecretsNeverLeak`, `TestDefinitionErrors` and
  `TestCreateNeedsAConnectionSecret` guard it.
- **Existing objects are adopted, never created again.** Every kind but `DNSRecord` finds its object
  by the name in its spec, not by the external-name annotation, and an annotation that differs from
  the spec is an error that does not repeat it. The zone, R2 and token kinds work with `[Observe]`
  without the annotation, and a retry after a lost `Create` adopts what it made
  (`WithDeterministicExternalName`). A `ZoneSetting` or `BotManagement` is never created, so the
  annotation is what says it is managed: to only observe one, set it yourself, to the setting ID or
  the zone name. Without it, `Observe` reads the live values but reports that the object does not
  exist, as the README says, or an error when the policies allow `Update` but not `Create`: the
  managed reconciler never calls `Update` for a missing object, so nothing would be enforced
  (`CheckEnforced`, `TestObserveUnenforced`). A `DNSRecord` is found by the record ID in its annotation, and a record
  of another name or type is an error; it adopts by name and type without an annotation only when
  exactly one record of that name and type exists, or, when several do, exactly one of them has the
  spec's content and this reconcile saves its ID (`savesExternalName`); otherwise it needs the
  external-name annotation.
  Adopting records the ID as the external name, saved by the late-initialize update or, with
  `[Observe]`, by the update that adds the finalizer, and writes nothing to Cloudflare. If the
  annotation is removed later under `[Observe]`, the record is looked up by name and type on every
  reconcile. A second record of that name and type is then an error that changes nothing, because
  the finalizer is already saved, and setting the annotation again ends it. A retry after a lost
  `Create` adopts the record it made the same way. When the record the annotation names is gone,
  only the one record of the spec's name, type and content is adopted: a record with other content may be another `DNSRecord`'s in the
  same set. A `DNSRecord` being deleted never adopts this way, nor a record of a set by its
  content, so it cannot delete another's record (`TestObserveDeleted`,
  `TestObserveDeletedSeveralAsksForTheID`). `TestObserve`,
  `TestCreateLostAnswerIsAdopted` and `TestReconcileAdoptsWithoutChanging` guard it.
- **Only Cloudflare's own code means gone.** `IsNotFound` holds for a 404 with code 81044 (no such
  DNS record) or 10006 (no such R2 bucket). Any other 404, such as a proxy's page or an unknown
  route, is an error: read as "gone" it would create a second record or release a live object.
  The code for a lock, a lifecycle or a managed domain of a missing bucket is not documented, so
  after any other 404 there the bucket itself is read. `TestOnlyCloudflareSaysMissing`,
  `TestBucketDecidesWhetherItIsMissing` and `TestObserveProxyNotFound` guard it.
- **Namespaces not in `spec.allowedNamespaces` are refused before anything else.** `NewClient`
  (`internal/controller/reconciler/reconciler.go`) checks the allow-list before tracking usage,
  reading the Secret or calling Cloudflare. `TestNewClient` and `TestConnectRefusesBeforeAnyCall`
  guard it. A `ProviderConfig` is only looked up in the managed resource's own namespace, and its
  Secret in the `ProviderConfig`'s.
- **Delete changes nothing in Cloudflare for `ZoneSetting` and `BotManagement`, and their deletion
  never waits on Cloudflare.** Neither has a delete or reset API. Their `Connector` leaves `Deletes`
  false, so a resource being deleted gets a client that reports it gone without calling Cloudflare,
  and the finalizer comes off even when the zone or token is gone. `TestObserveDeleted` and
  `TestDeleteIsANoOp` guard it.
- **The other kinds delete for real, and only with the `Delete` management policy.** Their `Connector`
  sets `Deletes: true`. A `Zone`, `DNSRecord`, `R2Bucket` or `AccountToken` is deleted (a record
  that is gone already counts as deleted); an `R2BucketLock` or
  `R2BucketLifecycle` puts an empty rule set; an `R2ManagedDomain` turns public access off. While
  being deleted, each still exists until that is done (a lock or lifecycle while it has rules, a
  managed domain while enabled), and an `AccountToken` does not read its Secret.
  `TestConnectWhileDeletingWhenTheKindDeletes`, each kind's `TestObserveDeleted` and its delete test
  guard it.
- **Only spec-set fields are compared and sent.** A `ZoneSetting` object value is compared by the keys
  it sets, recursively, and sent merged onto the live object. A `BotManagement` sends the live
  configuration, minus its read-only fields, with the set fields merged onto it, so fields it does not
  manage (`ai_bots_migration_opt_out`, `bot_preference_sync_enabled`, …) keep their values. Both
  re-read the live state right before writing. An `AccountToken` compares only what its definition
  sets, lists in any order, and keeps the live name, status and unset condition and dates on update.
  Without a `definitionSecretRef`, which only policies without `Create` and `Update` allow, it compares
  nothing (`TestObserveWithoutDefinition`).
  A `DNSRecord` sends in its `PATCH` only the drifted fields its spec sets, and `flattenCname` inside
  the live `settings` object, so the record's other settings keep their values. `Update` uses the
  spec as it was before `Observe` late-initialized it (`Zone.type`, `R2Bucket.storageClass`,
  `DNSRecord.ttl` and `proxied`). `TestCreate`, `TestUpdateSendsOnlyUserSetFields`, `TestBotManagement`,
  `TestMatchesAndMerged` and `TestSameDefinitionIgnoresWhatCloudflareAdds` guard it.
- **Late initialization copies only values the CRD accepts.** A `DNSRecord` copies neither `ttl` nor
  `proxied` when the spec would then break a CEL rule, such as a proxied record with a TTL other
  than 1. `TestObserveLateInitializes` guards it.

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
- A zone, account or token ID is 32 lowercase hex digits; the client refuses anything else.
- `PATCH /zones/{zone_id}` with `type` changes a zone's type only on plans that allow it; a refusal
  surfaces as the resource's error.
- An R2 bucket's default storage class changes with `PATCH` and the `cf-r2-storage-class` header, no
  body; the jurisdiction travels in the `cf-r2-jurisdiction` header, omitted for `default`.
- Every bucket has a lock and a lifecycle configuration and a managed-domain setting; `PUT` of the
  rules replaces the whole rule set, and an empty set removes every rule. Cloudflare may return rules
  in any order. The fake returns them reversed.
- Deleting a bucket that holds objects fails with a 409, which the provider surfaces and retries.
- The account token list (`GET /accounts/{account_id}/tokens`) leaves out expired tokens, is paged,
  and returns server-side fields (`id`s of policies, permission group names, `meta`) and normalized IP
  ranges, which the comparison ignores. `PUT` of a token replaces its definition; the provider sends
  the live name and status. The fake reverses lists and adds those fields.
- `PATCH /zones/{zone_id}/dns_records/{dns_record_id}` takes a partial body: the fields it leaves out
  keep their values, and name and type are not required. A `settings` object in it may replace the
  whole settings object, so the provider sends the live settings with `flatten_cname` changed. The
  fake applies only the fields sent and replaces `settings` whole.
- A proxied record's TTL is always 1 (automatic), and only `A`, `AAAA` and `CNAME` records can be
  proxied; a proxied `CNAME` is always flattened, so `flatten_cname: true` is refused while proxied.
  A DNS-only record's TTL is 60 to 86400 seconds, 30 on Enterprise, and the CRD accepts 30. The
  fake forces TTL 1 when proxied and refuses the rest.
- `GET /zones/{zone_id}/dns_records?name.exact=…&type=…` matches the name exactly, but the client
  checks name (ignoring case) and type again; the list is paged (100 per page, at most 10 pages).
  A record's `comment` is `null` without one, `priority` only means something for `MX`, and a record
  ID is 32 lowercase hex digits.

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
publishes on release. `make local-deploy` installs it into Crossplane on a kind cluster, `make first-use`
then tries `examples/` there against the fake API, and
`hack/validate-examples.sh` dry-runs `examples/` against a disposable cluster; CI runs all three. No test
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

- **Track the SDK and the API.** When `cloudflare-go` ships a release, check the zone, account, zone
  settings, bot management, DNS records, R2 (buckets, locks, lifecycle, managed domain) and account
  token services,
  the bot management fields and their enums (the CRD enums of `crawlerProtection`,
  `aiBotsProtection` and `aiTraining` mirror the SDK's), the R2 enums (jurisdictions, location hints,
  storage classes), and whether `NewClient` still reads the environment; confirm or retire the
  assumptions above, and update `internal/clients/cloudflare` and `cloudflaretest` together. The token
  list does not ask for expired tokens (`include_expired`), so an expired token is invisible and a new
  one of the same name may be created.
- **Dependencies.** crossplane-runtime, crossplane/apis and controller-tools move together; regenerate
  after bumping them and check the CRD diff.
- **CI/CD health.** CI runs lint, `make generate` drift, unit tests, example validation, a local deploy
  and the package build; the release workflow publishes and signs the xpkg at
  `ghcr.io/devantler-tech/provider-cloudflare` and copies it unchanged to the Upbound Marketplace.
  Keep both green; root-cause failures.
- **Synced workflows.** `codeql.yaml` and `template-sync.yaml` come from `devantler-tech/application-template` each
  week; change them there. `codeql.yaml` stays off until the repository variable `CODEQL_SETUP` is
  `advanced`, which needs GitHub's default CodeQL setup turned off first.
- **Agent-file freshness.** Keep this `AGENTS.md` in sync with the layout, the validate commands, the
  assumptions and the generated-artifact list. Copilot reads `AGENTS.md` directly — don't let it drift.
