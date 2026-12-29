# Resources

How `provider-cloudflare` finds, creates and changes each kind. For installing and configuring it,
see the [README](../README.md); for one manifest per kind, see [`examples/`](../examples/).

## Names and adoption

Every kind finds its object in Cloudflare by name, and the name cannot change once set: a zone's
`name` or `zoneName`, a bucket's `name` or `bucketName` with its `jurisdiction`, a token's `name`.
The name must match exactly one object the token can see; several is an error that names the object,
until you fix the name or the token. A zone, R2 bucket, bucket lock, lifecycle, managed domain or
account token that already exists is adopted, never created again, so its resource can start with
`spec.managementPolicies: [Observe]` and take over the object later. A `DNSRecord` is the exception,
because a zone may hold several records of one name and type: see [DNSRecord](#dnsrecord).

A zone always has every setting and a bot management configuration, so for a `ZoneSetting` and a
`BotManagement` nothing is created: `Create` sets the values and records the external name. To only
observe one, with `spec.managementPolicies: [Observe]`, set its
`crossplane.io/external-name` annotation yourself, to the setting ID for a `ZoneSetting` or the zone name for a `BotManagement`.
Without it, the provider reads the live values but reports that the object does not exist. When the
policies allow `Update` but not `Create`, the annotation is required: without it nothing is written,
and the resource shows an error that says so.

## Zone

`name` is the zone's domain. `type` is `full`, `partial` or `secondary`. Left unset, it is not
managed: a new zone is created as `full`, and with the default management policies (`*`) the live
type is copied into the spec once (late initialization). Cloudflare lets only some plans change the
type of an existing zone; a refusal shows in the resource's conditions. `Create` adds the zone to the
token's account. `status.atProvider` shows the zone's `status`, `type` and `nameServers`.

## ZoneSetting

`settingId` is the setting's ID in the
[zone settings API](https://developers.cloudflare.com/api/resources/zones/subresources/settings/),
and `value` is its value exactly as that API takes it: a string such as `"off"`, a boolean, a
number, or an object such as `{enabled: false}`. A string, boolean or number must equal the live
value. An object is compared by the keys it sets, at every level; keys it leaves out are not managed
and keep their live values, because the provider merges the object onto the live one before it sends
it. `status.atProvider` shows the live `value`, whether the setting is `editable` on the zone's plan,
and `modifiedOn`.

## BotManagement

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

## DNSRecord

One DNS record of the zone `zoneName`. `name` is the record's full name, the zone name itself for
the apex or a name under it, such as `www.example.com` or `*.example.com`, in lower case; `type` is
`A`, `AAAA`, `CNAME`, `MX`, `NS` or `TXT`. Neither the zone, the name nor the type can change.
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
holds several, which `A`, `AAAA`, `MX`, `NS` and `TXT` records often do, the provider adopts the one whose
content equals the spec's `content`, but only when it can save that record's ID: never for a
resource being deleted, and, when the management policies omit `LateInitialize`, only before the
resource's finalizer is saved. Otherwise, or when none or several of them have that content, the
resource reports an error until you set the annotation to the ID of the record to manage, which the API's list of the
zone's DNS records shows; it never makes another record of the set, because the one to manage may
have drifted. A record the annotation names must have the spec's name and type. Adopting by
name and type takes whichever single record is there, so for a name and type that will hold several
records, set the annotation before you add the second one. `status.atProvider` shows the live
`content`, `ttl`, `proxied`, `priority`, `comment` and `flattenCname`.

## R2Bucket

`name` is the bucket's name and `jurisdiction` is `default`, `eu` or `fedramp` (default `default`);
neither can change. `locationHint` (`apac`, `eeur`, `enam`, `weur`, `wnam` or `oc`) is only used to
create the bucket and is never compared. `storageClass` (`Standard` or `InfrequentAccess`) is the
default storage class of new objects and can change; left unset, it is not managed and is late
initialized like a zone's type. `status.atProvider` shows the bucket's `location`, `storageClass`
and `creationDate`.

## R2BucketLock, R2BucketLifecycle and R2ManagedDomain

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

## AccountToken

An account API token, found by its `name`. To only watch one, set
`spec.managementPolicies: [Observe]` and leave `definitionSecretRef` out.
`status.atProvider` shows when the token expires and when it was last used. To be warned in time,
alert on `status.atProvider.expiresOn`. See [`accounttoken-observe.yaml`](../examples/accounttoken-observe.yaml).

`Ready` reflects the token's last observed status. An active token is ready. Disabling it in
Cloudflare sets `Ready` to `False` with a message. The provider leaves that setting alone, so a
successful observation still shows `Synced` as `True`, with or without a definition Secret.
Re-enabling the token restores `Ready` to `True` on the next observation. When Cloudflare stops
listing an expired token, an Observe-only resource shows `Synced` as `False` and keeps the last
`Ready` condition and dates.

To create or update a token, the provider needs its definition: the policies, with their permission
group IDs and resources, the IP conditions and the dates. The definition is private, so it is never
in the managed resource, its status, its events or its errors: the provider reads it from the key
`definitionSecretRef.key` of the Secret `definitionSecretRef.name` in the resource's namespace, which
should come from a secret store, for example through an ExternalSecret. The value is the JSON that
the Cloudflare API takes; see [`accounttoken.yaml`](../examples/accounttoken.yaml). `condition`,
`not_before` and `expires_on` are optional, and what the definition leaves out is not managed.
Policies, permission groups and IP ranges are compared in any order, resources as JSON values. An
error about the Secret names the Secret and the key, never its content.

Cloudflare shows a token's value only once, when it is created. The provider writes it to the key
`token` of the Secret that `spec.writeConnectionSecretToRef` names, and refuses to create a token
without one. An adopted token's value is never known: to get a new value, delete the token in
Cloudflare and let the provider create it again. `Update` changes the definition only, never the
token's name or its active or disabled status. `status.atProvider` shows the token's `status` and
its dates. Cloudflare's token list leaves out expired tokens, so the provider cannot see one: it
creates a new token of the same name if `Create` is allowed.

## External names

Every kind's external name (`crossplane.io/external-name`) is the name in its spec: the setting ID
for a `ZoneSetting`, the zone name for a `Zone` and a `BotManagement`, the bucket name for the R2
kinds, and the token name for an `AccountToken`. `Create` records it; an annotation with any other
value is an error. The provider finds the object by the spec, never by the annotation.

A `DNSRecord` is the exception: its external name is the record's Cloudflare ID, which `Create` or
adoption records, and the provider finds the record by it. A record ID is 32 lowercase hexadecimal
digits; any other value is an error.
