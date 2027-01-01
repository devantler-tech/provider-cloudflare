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
| `DNSRecord`         | one DNS record of a zone: an `A`, `AAAA`, `CNAME`, `MX`, `NS` or `TXT` record          |
| `R2Bucket`          | an R2 bucket: its existence, jurisdiction and default storage class                    |
| `R2BucketLock`      | the lock rules of an R2 bucket                                                         |
| `R2BucketLifecycle` | the lifecycle rules of an R2 bucket                                                    |
| `R2ManagedDomain`   | whether an R2 bucket is public at its managed `r2.dev` domain                          |
| `AccountToken`      | an account-owned API token: watch its expiry and last use, or manage it from a Secret  |

All are namespaced, in the API group `cloudflare.m.crossplane.io/v1alpha1`.

This manages one DNS record:

```yaml
apiVersion: cloudflare.m.crossplane.io/v1alpha1
kind: DNSRecord
metadata:
  name: example-com-apex
  namespace: cloudflare-admin
spec:
  # Without Delete, removing this resource leaves the record in Cloudflare.
  managementPolicies: ["Observe", "Create", "Update", "LateInitialize"]
  forProvider:
    zoneName: example.com
    name: example.com
    type: CNAME
    content: www.example.com
    proxied: true
    ttl: 1
```

## Install

You need a Kubernetes cluster with Crossplane v2 installed. To check who built the package before you
install it, see [Check the package first](#check-the-package-first). Apply
[`examples/install.yaml`](examples/install.yaml), which names a recent
[release](https://github.com/devantler-tech/provider-cloudflare/releases):

```sh
kubectl apply -f https://raw.githubusercontent.com/devantler-tech/provider-cloudflare/main/examples/install.yaml
kubectl get providers.pkg.crossplane.io provider-cloudflare
```

The provider is ready when the second command shows `INSTALLED` and `HEALTHY` as `True`. Installing
the provider only adds resource types to the cluster; nothing reaches Cloudflare until you configure
it and create a resource.

Browse released versions and resource documentation in the
[Cloudflare provider listing on Upbound Marketplace](https://marketplace.upbound.io/providers/devantler-tech/provider-cloudflare).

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

### Check the package first

Every release is signed by this repository's
[publishing workflow](.github/workflows/publish-provider-package.yml). With
[Cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 3 you can check that before
you install the provider. The commands read the version from `install.yaml`, so you check the
release that file installs:

```sh
curl -fsSLO https://raw.githubusercontent.com/devantler-tech/provider-cloudflare/main/examples/install.yaml
VERSION=$(sed -n 's/^ *package: .*provider-cloudflare:\(v[0-9.]*\)$/\1/p' install.yaml)
cosign verify \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity "https://github.com/devantler-tech/provider-cloudflare/.github/workflows/publish-provider-package.yml@refs/tags/$VERSION" \
  "ghcr.io/devantler-tech/provider-cloudflare:$VERSION"
```

Cosign prints the package's `docker-manifest-digest` when the signature is right. It stops with an
error when the package was signed by anything else, also by another release of this provider. To
install exactly the package you checked, put `@` and that digest after the version in the file you
downloaded, and apply that file. This checks the package on GHCR, where the file installs it from. It
does not check the copy on Upbound Marketplace.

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
- [`accounttoken-observe.yaml`](examples/accounttoken-observe.yaml) — see when an existing account
  API token expires and when it was last used.
- [`accounttoken.yaml`](examples/accounttoken.yaml) — manage an account API token whose definition
  comes from a Secret that you create first; the file shows its content.

[Resources](docs/resources.md) explains each kind's fields, how an existing object is found and
adopted, and how to only observe one.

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

Delete each `DNSRecord` before deleting its zone. If the zone disappears from the token's list,
the provider cannot tell whether the zone is gone or the token has lost `Zone Read`. It keeps
the finalizer on the `DNSRecord`, reports the lookup error and retries. Restore access to let
the provider delete the record.

If you have confirmed that the zone is gone, set `spec.managementPolicies: [Observe]` on the
`DNSRecord` before deleting it or while it is waiting for deletion. With management policies
enabled, this removes `Delete` (including the default `*`) and lets Crossplane finish without
calling Cloudflare. Any record that still exists will remain in Cloudflare.

## Operate

The provider polls each resource every 5 minutes by default (`--poll`). Observing a `Zone` costs one
request, to find it by name; a `ZoneSetting` or a `BotManagement` costs that one plus one to read the
setting or configuration. A `DNSRecord` costs the same: one to find the zone and one to read the
record by its ID, or, without one, to look it up by name and type (one per 100 such records).
Observing an R2 kind costs one request to find the token's account and one
to read the bucket or its configuration; an `AccountToken` costs one to find the account and one per
50 account tokens, plus a read of its definition Secret from Kubernetes if it names one. A
`ZoneSetting` or `BotManagement` change costs three more requests (it reads the live state again right
before writing it); creating a zone costs two (it finds the account first), and every other change
one. The provider logs no token, token value, zone, account or token ID, request URL or body, and puts
none in conditions or events.

Only one provider pod works at a time, even during a rollout (`--leader-election`, on by default).
A pod that runs without it, such as one from a version where it was off by default, does not take
part: the old and the new pod can then overlap briefly during an upgrade or a rollback.

The provider reads a Secret directly when a resource or provider config names it, and keeps no
others in memory; `--enable-secret-cache` caches every Secret it may list instead.

## Contribute

Build and test with `make` (see [`AGENTS.md`](AGENTS.md) for the layout and the checks a change must
pass). The generated files under `apis/v1alpha1/zz_generated.*` and `package/crds/` come from
`make generate`; never edit them by hand.

## Maintainer and integration help

[Devantler Tech](https://devantler.tech/about/) maintains this provider. If you need help connecting
Cloudflare to your other systems, see the [integration service](https://devantler.tech/integrations/).

## Report a bug

Open an [issue](https://github.com/devantler-tech/provider-cloudflare/issues). Report a security
vulnerability privately through
[Report a vulnerability](https://github.com/devantler-tech/provider-cloudflare/security/advisories/new)
instead.

## License

Apache-2.0, see [`LICENSE`](LICENSE).
