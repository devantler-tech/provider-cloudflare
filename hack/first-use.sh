#!/usr/bin/env bash
# Follow the README as a new user would, on a cluster that already runs the
# provider: apply the example provider config and every example resource, wait
# until all are ready, and delete them again.
#
# The examples are applied as they are. Only the placeholder token is replaced,
# and the provider talks to the tests' fake Cloudflare. The fake runs beside the
# provider in its pod, because the provider accepts plain HTTP only there. No
# account is needed and nothing leaves the cluster.
#
# Usage: make first-use, after make local-deploy. It works once per cluster: run
# make controlplane.down and make local-deploy before the next time.

set -euo pipefail

: "${KIND:=kind}" "${KUBECTL:=kubectl}" "${KIND_CLUSTER_NAME:=local-dev}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IMAGE=fake-api:first-use
TOKEN=fake-cloudflare-api-token-0123456789abcd
NAMESPACE=cloudflare-admin

# Never touch another cluster than the disposable one.
kubectl() { command "${KUBECTL}" --context "kind-${KIND_CLUSTER_NAME}" "$@"; }

work="$(mktemp -d)"
show_state() {
	status=$?
	rm -rf "${work}"
	if ((status != 0)); then
		kubectl get managed -A -o yaml || true
		kubectl -n crossplane-system get pods || true
		kubectl -n crossplane-system logs -l pkg.crossplane.io/provider=provider-cloudflare --all-containers --tail=50 || true
	fi
}
trap show_state EXIT

echo "==> Starting the fake Cloudflare beside the provider"
(cd "${ROOT}" && CGO_ENABLED=0 GOOS=linux go build -o "${work}/fake-api" ./hack/fake-api)
printf 'FROM scratch\nCOPY fake-api /fake-api\nUSER 65532\nENTRYPOINT ["/fake-api"]\n' >"${work}/Dockerfile"
docker build --quiet --tag "${IMAGE}" "${work}"
"${KIND}" load docker-image "${IMAGE}" --name "${KIND_CLUSTER_NAME}"
containers=/spec/deploymentTemplate/spec/template/spec/containers
kubectl patch deploymentruntimeconfig runtimeconfig-provider-cloudflare --type=json --patch "[
	{\"op\": \"add\", \"path\": \"${containers}/0/args\", \"value\": [\"--debug\", \"--api-base-url=http://127.0.0.1:8000/client/v4\"]},
	{\"op\": \"add\", \"path\": \"${containers}/-\", \"value\": {\"name\": \"fake-api\", \"image\": \"${IMAGE}\"}}
]"

# Go on only when the one pod left is the one with the fake: the old pod would
# talk to the real Cloudflare.
replaced=false
for _ in $(seq 60); do
	pods="$(kubectl -n crossplane-system get pods -l pkg.crossplane.io/provider=provider-cloudflare \
		-o jsonpath='{range .items[*]}{.metadata.name}: {.spec.containers[*].name}{"\n"}{end}')"
	if [[ "$(wc -l <<<"${pods}")" -eq 1 && "${pods}" == *fake-api* ]]; then
		replaced=true
		break
	fi
	sleep 5
done
if [[ "${replaced}" != true ]]; then
	echo "ERROR: the provider did not restart with the fake Cloudflare: ${pods}" >&2
	exit 1
fi

echo "==> Configuring the provider with the examples"
kubectl create namespace "${NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
sed "s|REPLACE_WITH_CLOUDFLARE_API_TOKEN|${TOKEN}|" "${ROOT}/examples/providerconfig/secret.yaml" >"${work}/secret.yaml"
grep -q "token: ${TOKEN}" "${work}/secret.yaml"
kubectl apply -f "${work}/secret.yaml"
kubectl apply -f "${ROOT}/examples/providerconfig/clusterproviderconfig.yaml"
# The definition that accounttoken.yaml says to provide.
kubectl -n "${NAMESPACE}" create secret generic velero-backups-token-definition --from-literal=definition='
	{"policies": [{"effect": "allow", "permission_groups": [{"id": "00000000000000000000000000000001"}],
	"resources": {"com.cloudflare.api.account.example": "*"}}]}'

echo "==> Creating the example resources"
examples=()
for file in "${ROOT}"/examples/*.yaml; do
	if [[ "${file}" != */install.yaml ]]; then
		examples+=("${file}")
		kubectl apply -f "${file}"
	fi
done
for file in "${examples[@]}"; do
	kubectl wait -f "${file}" --for=condition=Ready --timeout=3m
	kubectl wait -f "${file}" --for=condition=Synced --timeout=1m
done

token="$(kubectl -n "${NAMESPACE}" get secret velero-backups-token -o jsonpath='{.data.token}' | base64 --decode)"
if [[ -z "${token}" ]]; then
	echo "ERROR: the Secret velero-backups-token holds no token" >&2
	exit 1
fi

echo "==> Deleting them"
for file in "${examples[@]}"; do
	kubectl delete -f "${file}" --timeout=1m
done

echo "The examples work: all ${#examples[@]} resources became ready and were deleted again."
