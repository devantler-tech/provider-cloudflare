# provider-cloudflare

`provider-cloudflare` lets you manage the settings and the bot management configuration of your
[Cloudflare](https://www.cloudflare.com) zones as Kubernetes resources. It is for people who already
run [Crossplane](https://crossplane.io/), a Kubernetes add-on that keeps external systems in line
with resources you declare, and who want those zone settings configured from Git instead of by hand
in the Cloudflare dashboard or with OpenTofu.

It is a native Crossplane *provider*, the plug-in that teaches Crossplane one external system. It
talks to the Cloudflare API through the official Go SDK
([`cloudflare-go`](https://github.com/cloudflare/cloudflare-go)) with an API token from a Secret.
You name zones by their domain, such as `example.com`; the provider looks up the zone ID itself, so
no zone ID is ever written down, and it never puts one in a status, an event or an error.

| Kind            | Manages                                                                                |
|-----------------|----------------------------------------------------------------------------------------|
| `ZoneSetting`   | one setting of a zone, such as `email_obfuscation` or `nel`                            |
| `BotManagement` | a zone's bot management: Bot Fight Mode, JavaScript detections and the AI bot controls |

Both are namespaced, in the API group `cloudflare.m.crossplane.io/v1alpha1`.

## Install

You need a Kubernetes cluster with Crossplane v2 installed. Apply
[`examples/install.yaml`](examples/install.yaml), with the tag changed to a
[released version](https://github.com/devantler-tech/provider-cloudflare/releases):

```sh
kubectl apply -f examples/install.yaml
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

Create an API token in the Cloudflare dashboard (My Profile > API Tokens > Create Token, custom
token), limited to the zones the provider manages, with these permissions:

| Permission                   | Needed for             |
|------------------------------|------------------------|
| Zone > Zone > Read           | finding a zone by name |
| Zone > Zone Settings > Edit  | `ZoneSetting`          |
| Zone > Bot Management > Edit | `BotManagement`        |

The provider reads the token from a Secret; the value of the key is the token itself. Keep the real
token out of Git, for example with SOPS or an external secret store. It never appears in the
provider's logs, conditions or events.

### 2. A ClusterProviderConfig or a ProviderConfig

Managed resources use the `ClusterProviderConfig` named `default` unless they set
`spec.providerConfigRef`. Whoever can create a managed resource of this provider can change every zone
the token may edit, so a `ClusterProviderConfig` lists the namespaces whose resources may use it in
`spec.allowedNamespaces`, and the provider refuses every other namespace before it reads the token.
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

- [`zonesetting-email-obfuscation.yaml`](examples/zonesetting-email-obfuscation.yaml) — turn off
  Email Address Obfuscation (a string value).
- [`zonesetting-nel.yaml`](examples/zonesetting-nel.yaml) — turn off Network Error Logging (an object
  value).
- [`botmanagement.yaml`](examples/botmanagement.yaml) — turn off Bot Fight Mode, the JavaScript
  detections, the AI Labyrinth, AI bot blocking and the AI training policy.

`spec.forProvider.zoneName` must match exactly one zone the token can see; none or several is an
error that names the zone, until you fix the name or the token. `zoneName` and `settingId` cannot
change once set.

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

### External names

A zone always has every setting and a bot management configuration, so nothing is created:
`Create` sets the values and records the external name (`crossplane.io/external-name`), which is the
setting ID for a `ZoneSetting` and the zone name for a `BotManagement`. An annotation with any other
value is an error. To only observe, with `spec.managementPolicies: [Observe]`, set the annotation to
that value yourself.

## Deleting

Cloudflare has no API to delete or reset a zone setting or a bot management configuration, so
deleting a resource changes nothing in Cloudflare: the setting or configuration keeps its last
values, and the provider just stops managing it. Deletion never waits on Cloudflare, so it completes
even when the zone or the token is gone. To restore a default, set it explicitly before you delete the
resource.

## Operate

The provider polls each resource every 5 minutes by default (`--poll`); observing one costs two
requests, one to find the zone by name and one to read the setting or configuration, and a change
costs three more: two to read the live state again right before writing it, and the write. The
provider logs no token, zone ID, request URL or body, and puts none in conditions or events.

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
