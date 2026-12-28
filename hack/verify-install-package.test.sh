#!/usr/bin/env bash
set -euo pipefail

repo_root=$(cd "$(dirname "$0")/.." && pwd)
check="$repo_root/hack/verify-install-package.sh"
reference='ghcr.io/devantler-tech/provider-cloudflare:v1.6.0'
fixtures=$(mktemp -d)
cleanup() {
  rm -- "$fixtures/install.yaml" "$fixtures/invalid.yaml"
  rmdir -- "$fixtures"
}
trap cleanup EXIT

cat > "$fixtures/install.yaml" <<YAML
apiVersion: pkg.crossplane.io/v1
kind: Provider
spec:
  package: $reference
YAML
sed 's#ghcr\.io/devantler-tech/#example.invalid/other/#' "$fixtures/install.yaml" > "$fixtures/invalid.yaml"

# Stub only the Docker call. The actual command still parses each YAML fixture
# and validates its response through the same path that CI uses.
docker() {
  if [[ $# != 5 || "$1 $2 $3 $4" != 'buildx imagetools inspect --raw' || "$5" != "$reference" ]]; then
    printf '%s\n' 'unexpected registry request' >&2
    return 3
  fi
  case "$scenario" in
    present) printf '%s\n' '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json"}' ;;
    missing) printf 'ERROR: %s: not found\n' "$reference" >&2; return 1 ;;
    offline) printf '%s\n' 'connection timed out' >&2; return 1 ;;
    malformed) printf '%s\n' '{"schemaVersion":2}' ;;
  esac
}
export -f docker
export reference

expect() {
  local scenario=$1 manifest=$2 expected_status=$3 expected_text=$4 output status=0
  export scenario
  output=$(bash "$check" "$manifest" 2>&1) || status=$?
  if [[ $status != "$expected_status" || "$output" != *"$expected_text"* ]]; then
    printf 'FAIL %s: exit %s, output %s\n' "$scenario" "$status" "$output" >&2
    exit 1
  fi
}

expect present "$fixtures/install.yaml" 0 "Published package verified: $reference"
expect missing "$fixtures/install.yaml" 1 "Package not found: $reference"
expect offline "$fixtures/install.yaml" 2 "Package verification unknown: $reference"
expect malformed "$fixtures/install.yaml" 2 "Package verification unknown: $reference"
expect present "$fixtures/invalid.yaml" 2 'Expected one Crossplane Provider'
printf '%s\n' '---' >> "$fixtures/invalid.yaml"
cat "$fixtures/install.yaml" >> "$fixtures/invalid.yaml"
expect present "$fixtures/invalid.yaml" 2 'Expected one Crossplane Provider'
printf '%s\n' 'Install package verification controls passed.'
