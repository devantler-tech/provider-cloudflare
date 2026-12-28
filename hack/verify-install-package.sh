#!/usr/bin/env bash
# Check that a user can resolve the package named in the install example.
set -euo pipefail

repo_root=$(cd "$(dirname "$0")/.." && pwd)
example=${1:-$repo_root/examples/install.yaml}
package_pattern='^ghcr\.io/devantler-tech/provider-cloudflare(:v[0-9]+\.[0-9]+\.[0-9]+|@sha256:[0-9a-f]{64})$'

if ! reference=$(yq eval -o=json '.' "$example" | jq -ser --arg pattern "$package_pattern" '
  select(length == 1) | .[0]
  | select(.apiVersion == "pkg.crossplane.io/v1" and .kind == "Provider")
  | .spec.package | strings | select(test($pattern))
'); then
  printf '%s\n' 'Expected one Crossplane Provider with a pinned public Cloudflare provider package.' >&2
  exit 2
fi

error_log=$(mktemp)
trap 'rm -- "$error_log"' EXIT
if ! manifest=$(docker buildx imagetools inspect --raw "$reference" 2>"$error_log"); then
  # Only an explicit registry response is evidence that the package is missing.
  if grep -Fqi -e 'manifest unknown' -e "$reference: not found" "$error_log"; then
    printf 'Package not found: %s\n' "$reference" >&2
    exit 1
  fi
  printf 'Package verification unknown: %s (registry inspection failed)\n' "$reference" >&2
  exit 2
fi

if ! jq -se 'length == 1 and (.[0] | .schemaVersion == 2 and (.mediaType | IN(
  "application/vnd.oci.image.index.v1+json",
  "application/vnd.oci.image.manifest.v1+json",
  "application/vnd.docker.distribution.manifest.list.v2+json",
  "application/vnd.docker.distribution.manifest.v2+json"
)))' <<< "$manifest" >/dev/null; then
  printf 'Package verification unknown: %s (invalid registry manifest)\n' "$reference" >&2
  exit 2
fi

printf 'Published package verified: %s\n' "$reference"
