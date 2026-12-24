# provider-cloudflare

`provider-cloudflare` lets you manage your [Cloudflare](https://www.cloudflare.com) zones, their
settings, bot management configuration and DNS records, your R2 buckets, and account-owned API
tokens as Kubernetes resources. It is for people who already run
[Crossplane](https://crossplane.io/), a Kubernetes add-on that keeps external systems in line with
resources you declare, and who want that configuration in Git instead of set by hand in the
Cloudflare dashboard or with OpenTofu.

It is a native Crossplane *provider*, the plug-in that teaches Crossplane one external system. It
talks to the Cloudflare API through the official Go SDK
([`cloudflare-go`](https://github.com/cloudflare/cloudflare-go)) with an API token from a Secret.
You name everything by its name: zones by their domain, such as `example.com`, buckets and tokens by
their names, DNS records by their name and type. The provider looks up the IDs itself, so no zone,
account or token ID is ever written down, and it never puts one in a status, an event or an error.
The one exception is a DNS record's ID, which is its external name. Objects that already exist are
adopted, never created a second time.

| Kind                | Manages                                                                                |
|---------------------|----------------------------------------------------------------------------------------|
| `Zone`              | a zone: its existence and its type                                                     |
| `ZoneSetting`       | one setting of a zone, such as `email_obfuscation` or `nel`                            |
| `BotManagement`     | a zone's bot management: Bot Fight Mode, JavaScript detections and the AI bot controls |
| `DNSRecord`         | one DNS record of a zone: an `A`, `AAAA`, `CNAME`, `MX` or `TXT` record                |
| `R2Bucket`          | an R2 bucket: its existence, jurisdiction and default storage class                    |
| `R2BucketLock`      | the lock rules of an R2 bucket                                                         |
| `R2BucketLifecycle` | the lifecycle rules of an R2 bucket                                                    |
| `R2ManagedDomain`   | whether an R2 bucket is public at its managed `r2.dev` domain                          |
| `AccountToken`      | an account-owned API token, whose private definition comes from a Secret               |

All are namespaced, in the API group `cloudflare.m.crossplane.io/v1alpha1`.

## Install

You need a Kubernetes cluster with Crossplane v2 installed. Apply
[`examples/install.yaml`](examples/install.yaml), which names a recent
[release](https://github.com/devantler-tech/provider-cloudflare/releases):

```sh
kubectl apply -f https://raw.githubusercontent.com/devantler-tech/provider-cloudflare/main/examples/install.yaml
kubectl get providers.pkg.crossplane.io provider-cloudflare
```

The provider is ready when the second command shows `INSTALLED` and `HEALTHY` as `True`. Installing
the provider only adds resource types to the cluster; nothing reaches Cloudflare until you configure
it and create a resource.

Crossplane turns on a provider's resource types only when a `ManagedResourceActivationPolicy`
activates them. The default policy that Crossplane installs activates every type. If your Crossplane
installation disables or replaces that default, apply a policy that activates them:

```yaml
apiVersion: apiextensions.crossplane.io/v1alpha1
kind: ManagedResourceActivationPolicy
metadata:
  name: provider-cloudflare
spec:
  activate:
    - "*.cloudflare.m.crossplane.io"
```

## Configure

### 1. An API token

Create an API token in the Cloudflare dashboard, custom, with the permissions of the kinds you use.
It may be an account API token (Manage Account > API Tokens) or a user token (My Profile > API
Tokens):

| Permission                          | Needed for                                                                    |
|-------------------------------------|-------------------------------------------------------------------------------|
| Zone > Zone > Read                  | finding a zone by name: `Zone`, `ZoneSetting`, `BotManagement`, `DNSRecord`   |
| Zone > Zone > Edit                  | creating or deleting a zone, or changing its type: `Zone`                     |
| Zone > Zone Settings > Edit         | `ZoneSetting`                                                                 |
| Zone > Bot Management > Edit        | `BotManagement`                                                               |
| Zone > DNS > Read                   | observing a `DNSRecord`                                                       |
| Zone > DNS > Edit                   | creating, changing or deleting a DNS record: `DNSRecord`                      |
| Account > Account Settings > Read   | finding the token's account: creating a `Zone`, every R2 kind, `AccountToken` |
| Account > Workers R2 Storage > Edit | `R2Bucket`, `R2BucketLock`, `R2BucketLifecycle`, `R2ManagedDomain`            |
| Account > Account API Tokens > Edit | `AccountToken`                                                                |

Resources that only observe (`spec.managementPolicies: [Observe]`) need only the Read permission of
the same item, such as Workers R2 Storage > Read. To create a zone, the token needs Zone > Zone >
Edit on all zones of the account, because a zone that does not exist yet cannot be selected. Buckets,
new zones and account tokens belong to the one account the token can see; a token that can see
several accounts is refused for them.

The provider reads the token from a Secret; the value of the key is the token itself. Keep the real
token out of Git, for example with SOPS or an external secret store. It never appears in the
provider's logs, conditions or events.

### 2. A ClusterProviderConfig or a ProviderConfig

Managed resources use the `ClusterProviderConfig` named `default` unless they set
`spec.providerConfigRef`. Whoever can create a managed resource of this provider can change everything
the token may change, and can mint new tokens with an `AccountToken`, so a `ClusterProviderConfig`
lists the namespaces whose resources may use it in `spec.allowedNamespaces`, and the provider refuses
every other namespace before it reads the token.
List only namespaces that platform admins alone can write to. See
[`examples/providerconfig/clusterproviderconfig.yaml`](examples/providerconfig/clusterproviderconfig.yaml)
and [`secret.yaml`](examples/providerconfig/secret.yaml).

A namespaced `ProviderConfig` instead serves only the resources of its own namespace, from a Secret
in that namespace; resources choose it with `providerConfigRef: {kind: ProviderConfig, name: …}`. See
[`examples/providerconfig/providerconfig.yaml`](examples/providerconfig/providerconfig.yaml).

## Use

The examples live in the namespace `cloudflare-admin`, the one the example `ClusterProviderConfig`
allows. Create it first:

```sh
kubectl create namespace cloudflare-admin
```

Then start from the examples:

- [`zone.yaml`](examples/zone.yaml) — adopt, or create, the zone `example.com`.
- [`zonesetting-email-obfuscation.yaml`](examples/zonesetting-email-obfuscation.yaml) — turn off
  Email Address Obfuscation (a string value).
- [`zonesetting-nel.yaml`](examples/zonesetting-nel.yaml) — turn off Network Error Logging (an object
  value).
- [`botmanagement.yaml`](examples/botmanagement.yaml) — turn off Bot Fight Mode, the JavaScript
  detections, the AI Labyrinth, AI bot blocking and the AI training policy.
- [`dnsrecord.yaml`](examples/dnsrecord.yaml) — adopt, or create, the proxied apex record
  `example.com CNAME www.example.com`.
- [`r2bucket.yaml`](examples/r2bucket.yaml) — an R2 bucket in the EU jurisdiction.
- [`r2bucketlock.yaml`](examples/r2bucketlock.yaml) — keep database backups for 30 days.
- [`r2bucketlifecycle.yaml`](examples/r2bucketlifecycle.yaml) — abort stale uploads, then move and
  expire old logs.
- [`r2manageddomain.yaml`](examples/r2manageddomain.yaml) — keep a bucket off its `r2.dev` domain.
- [`accounttoken.yaml`](examples/accounttoken.yaml) — an account API token whose definition comes
  from a Secret.

Every kind finds its object in Cloudflare by name, and the name cannot change once set: a zone's
`name` or `zoneName`, a bucket's `name` or `bucketName` with its `jurisdiction`, a token's `name`.
The name must match exactly one object the token can see; several is an error that names the object,
until you fix the name or the token. A zone, R2 bucket, bucket lock, lifecycle, managed domain or
account token that already exists is adopted, never created again, so its resource can start with
`spec.managementPolicies: [Observe]` and take over the object later. A `DNSRecord` is the exception,
because a zone may hold several records of one name and type: see [DNSRecord](#dnsrecord).

A zone always has every setting and a bot management configuration, so for a `ZoneSetting` and a
`BotManagement` nothing is created: `Create` sets the values and records the external name. To only
observe one, with `spec.managementPolicies: [Observe]`, set its `crossplane.io/external-name`
annotation yourself, to the setting ID for a `ZoneSetting` or the zone name for a `BotManagement`.
Without it, the provider reads the live values but reports that the object does not exist.

### Zone

`name` is the zone's domain. `type` is `full`, `partial` or `secondary`. Left unset, it is not
managed: a new zone is created as `full`, and with the default management policies (`*`) the live
type is copied into the spec once (late initialization). Cloudflare lets only some plans change the
type of an existing zone; a refusal shows in the resource's conditions. `Create` adds the zone to the
token's account. `status.atProvider` shows the zone's `status`, `type` and `nameServers`.

### ZoneSetting

`settingId` is the setting's ID in the
[zone settings API](https://developers.cloudflare.com/api/resources/zones/subresources/settings/),
and `value` is its value exactly as that API takes it: a string such as `"off"`, a boolean, a
number, or an object such as `{enabled: false}`. A string, boolean or number must equal the live
value. An object is compared by the keys it sets, at every level; keys it leaves out are not managed
and keep their live values, because the provider merges the object onto the live one before it sends
it. `status.atProvider` shows the live `value`, whether the setting is `editable` on the zone's plan,
and `modifiedOn`.

### BotManagement

Manage each zone with at most one `BotManagement`. Each field is optional, and only the fields you
set are compared and sent:

| Field               | Cloudflare field     | Values                                              |
|---------------------|----------------------|-----------------------------------------------------|
| `fightMode`         | `fight_mode`         | `true`, `false`                                     |
| `enableJs`          | `enable_js`          | `true`, `false`                                     |
| `crawlerProtection` | `crawler_protection` | `enabled`, `disabled`                               |
| `aiBotsProtection`  | `ai_bots_protection` | `block`, `disabled`, `only_on_ad_pages`             |
| `aiTraining`        | `ai_training`        | `disabled`, `disallow`, `block`, `only_on_ad_pages` |

The provider sends the whole live configuration back with your fields changed, so every field it does
not manage, such as `ai_bots_migration_opt_out` or `bot_preference_sync_enabled`, keeps its value.

With the default management policies (`*`) the provider copies the live value of each field you leave
unset into the spec once (late initialization), and manages it from then on. To leave unset fields
alone for good, set `spec.managementPolicies` to `[Observe, Create, Update, Delete]`.

### DNSRecord

One DNS record of the zone `zoneName`. `name` is the record's full name, the zone name itself for
the apex or a name under it, such as `www.example.com` or `*.example.com`, in lower case; `type` is
`A`, `AAAA`, `CNAME`, `MX` or `TXT`. Neither the zone, the name nor the type can change.
`content` is the record's value exactly as Cloudflare stores it, such as `192.0.2.1`,
`www.example.com` or `"v=spf1 -all"` with the quotes Cloudflare keeps around TXT content, because
it is compared as it is.

The other fields are optional, and only those you set are compared and sent:

| Field          | Cloudflare field         | Values                                           |
|----------------|--------------------------|--------------------------------------------------|
| `ttl`          | `ttl`                    | `1` (automatic), or 30 to 86400 seconds          |
| `proxied`      | `proxied`                | `true`, `false`; `A`, `AAAA` and `CNAME` records |
| `priority`     | `priority`               | 0 to 65535; `MX` records only                    |
| `comment`      | `comment`                | any text; `""` for none                          |
| `flattenCname` | `settings.flatten_cname` | `true`, `false`; `CNAME` records only            |

A TTL below 60 seconds needs an Enterprise plan. A proxied record's `ttl` is always `1`, and
Cloudflare always flattens a proxied `CNAME`, so `flattenCname: true` is only for records that are
not proxied. A new record gets `ttl: 1` when the spec leaves it unset. With the default management
policies (`*`) the live `ttl` and `proxied` are copied into the spec once (late initialization),
like a zone's type. Changing `flattenCname` sends the record's other settings back with their live
values.

Without the `crossplane.io/external-name` annotation, the provider looks the record up by its name
and type. When the zone holds exactly one such record, the provider adopts it and records its ID as
the external name; adopting writes nothing to Cloudflare, and from then on only the fields the spec
sets that differ from the record are changed. When the zone holds none, `Create` makes it. When it
holds several, which `A`, `AAAA`, `MX` and `TXT` records often do, the provider adopts the one whose
content equals the spec's `content`, but only when it can save that record's ID: never for a
resource being deleted, and, when the management policies omit `LateInitialize`, only before the
resource's finalizer is saved. Otherwise, or when none or several of them have that content, the
resource reports an error until you set the annotation to the ID of the record to manage, which the API's list of the
zone's DNS records shows; it never makes another record of the set, because the one to manage may
have drifted. A record the annotation names must have the spec's name and type. Adopting by
name and type takes whichever single record is there, so for a name and type that will hold several
records, set the annotation before you add the second one. `status.atProvider` shows the live
`content`, `ttl`, `proxied`, `priority`, `comment` and `flattenCname`.

### R2Bucket

`name` is the bucket's name and `jurisdiction` is `default`, `eu` or `fedramp` (default `default`);
neither can change. `locationHint` (`apac`, `eeur`, `enam`, `weur`, `wnam` or `oc`) is only used to
create the bucket and is never compared. `storageClass` (`Standard` or `InfrequentAccess`) is the
default storage class of new objects and can change; left unset, it is not managed and is late
initialized like a zone's type. `status.atProvider` shows the bucket's `location`, `storageClass`
and `creationDate`.

### R2BucketLock, R2BucketLifecycle and R2ManagedDomain

These name their bucket by `bucketName` and `jurisdiction`, and each manages the whole of one
configuration of it, so manage each bucket with at most one of each. Every bucket has these
configurations, so they exist as soon as the bucket does; `Create` only runs, and fails, while the
bucket is missing.

- `R2BucketLock` sets the bucket's lock `rules`. Each has a unique `id`, `enabled`, an optional
  `prefix`, and a `condition`: `{type: Age, maxAgeSeconds: …}`, `{type: Date, date: …}` or
  `{type: Indefinite}`. Objects a rule matches cannot be overwritten or deleted while it holds.
- `R2BucketLifecycle` sets the bucket's lifecycle `rules`. Each has a unique `id`, `enabled`,
  `conditions.prefix`, and any of `abortMultipartUploadsTransition`, `deleteObjectsTransition` and
  `storageClassTransitions`, each with a `condition` of `{type: Age, maxAge: …}` (seconds) or
  `{type: Date, date: …}`; aborting uploads takes only `Age`, and a storage class transition names
  its `storageClass`, `InfrequentAccess`. Cloudflare gives new buckets a rule that aborts multipart
  uploads after 7 days; list it to keep it.
- `R2ManagedDomain` sets `enabled`: whether every object of the bucket is publicly readable at its
  managed `r2.dev` domain. The status shows only `enabled`, never the domain.

Rules are compared in any order, and Cloudflare's rules that the spec does not list are removed;
`rules: []` removes them all. `status.atProvider.ruleIds` lists the IDs of the live rules.

### AccountToken

An account API token, found by its `name`. Its definition — the policies, with their permission group
IDs and resources, the IP conditions and the dates — is private, so it is never in the managed
resource, its status, its events or its errors: the provider reads it from the key
`definitionSecretRef.key` of the Secret `definitionSecretRef.name` in the resource's namespace, which
should come from a secret store, for example through an ExternalSecret. The value is the JSON that
the Cloudflare API takes; see [`accounttoken.yaml`](examples/accounttoken.yaml). `condition`,
`not_before` and `expires_on` are optional, and what the definition leaves out is not managed.
Policies, permission groups and IP ranges are compared in any order, resources as JSON values. An
error about the Secret names the Secret and the key, never its content.

Cloudflare shows a token's value only once, when it is created. The provider writes it to the key
`token` of the Secret that `spec.writeConnectionSecretToRef` names, and refuses to create a token
without one. An adopted token's value is never known: to get a new value, delete the token in
Cloudflare and let the provider create it again. `Update` changes the definition only, never the
token's name or its active or disabled status. `status.atProvider` shows the token's `status` and
its dates. Cloudflare's token list leaves out expired tokens, so the provider cannot see one: it
creates a new token of the same name if Create is allowed, and otherwise reports that none exists.

### External names

Every kind's external name (`crossplane.io/external-name`) is the name in its spec: the setting ID
for a `ZoneSetting`, the zone name for a `Zone` and a `BotManagement`, the bucket name for the R2
kinds, and the token name for an `AccountToken`. `Create` records it; an annotation with any other
value is an error. The provider finds the object by the spec, never by the annotation.

A `DNSRecord` is the exception: its external name is the record's Cloudflare ID, which `Create` or
adoption records, and the provider finds the record by it. A record ID is 32 lowercase hexadecimal
digits; any other value is an error.

## Deleting

What deleting a resource does in Cloudflare depends on the kind, and happens only when
`spec.managementPolicies` include `Delete` (the default `*` does):

| Kind                | Deleting the resource                                         |
|---------------------|---------------------------------------------------------------|
| `Zone`              | deletes the zone and everything in it                         |
| `ZoneSetting`       | changes nothing: the setting keeps its last value             |
| `BotManagement`     | changes nothing: the configuration keeps its last values      |
| `DNSRecord`         | deletes the record                                            |
| `R2Bucket`          | deletes the bucket; Cloudflare refuses while it holds objects |
| `R2BucketLock`      | removes every lock rule                                       |
| `R2BucketLifecycle` | removes every lifecycle rule                                  |
| `R2ManagedDomain`   | turns public access at the `r2.dev` domain off                |
| `AccountToken`      | deletes the token, which stops working at once                |

Cloudflare has no API to delete or reset a zone setting or a bot management configuration, so those
two never wait on Cloudflare and finish even when the zone or the token is gone; to restore a
default, set it explicitly before you delete the resource. The other kinds wait until Cloudflare has
done it, and retry with the reason in the resource's conditions if it refuses. Without `Delete` in
the management policies, deleting any resource changes nothing in Cloudflare.

## Operate

The provider polls each resource every 5 minutes by default (`--poll`). Observing a `Zone` costs one
request, to find it by name; a `ZoneSetting` or a `BotManagement` costs that one plus one to read the
setting or configuration. A `DNSRecord` costs the same: one to find the zone and one to read the
record by its ID, or, without one, to look it up by name and type (one per 100 such records).
Observing an R2 kind costs one request to find the token's account and one
to read the bucket or its configuration; an `AccountToken` costs one to find the account and one per
50 account tokens, plus a read of its Secret from Kubernetes. A `ZoneSetting` or `BotManagement`
change costs three more requests (it reads the live state again right before writing it); creating a
zone costs two (it finds the account first), and every other change one. The provider logs no token,
token value, zone, account or token ID, request URL or body, and puts none in conditions or events.

## Contribute

Build and test with `make` (see [`AGENTS.md`](AGENTS.md) for the layout and the checks a change must
pass). The generated files under `apis/v1alpha1/zz_generated.*` and `package/crds/` come from
`make generate`; never edit them by hand.

## Report a bug

Open an [issue](https://github.com/devantler-tech/provider-cloudflare/issues). Report a security
vulnerability privately through
[Report a vulnerability](https://github.com/devantler-tech/provider-cloudflare/security/advisories/new)
instead.

## License

Apache-2.0, see [`LICENSE`](LICENSE).
