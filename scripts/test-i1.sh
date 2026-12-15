#!/usr/bin/env bash
# Two independently owned instances in one disposable local cluster.
set -euo pipefail
umask 077
source scripts/cluster-test-helpers.sh
fail() { printf '%s\n' "$*" >&2; exit 1; }

# The released Go module includes the shared instance and PostgreSQL manifests.
I1_ENGINE_DIR=$(GOWORK=off "${GO:-go}" list -m -f '{{if not .Replace}}{{.Dir}}{{end}}' github.com/MemQL/Engine)
[[ -f "$I1_ENGINE_DIR/deploy/instance/shared/kustomization.yaml" ]] || fail "the pinned Engine must supply its shared instance profile"
export I1_ENGINE_DIR
"${GO:-go}" test -tags 'live e7' -count=1 -run '^TestI1RenderIntoEachNamespace$' ./scripts
export DB_IMAGE=${DB_IMAGE:-memql-db:16-dev}
docker image inspect "$DB_IMAGE" >/dev/null || fail "build the Engine database image with make db-image"

work=$(mktemp -d "${TMPDIR:-/tmp}/memql-i1.XXXXXXXX")
work=$(cd "$work" && pwd -P)
owner=$(openssl rand -hex 12)
printf '%s\n' "$owner" > "$work/owner"
export I1_STATE_DIR="$work" I1_CLUSTER="i1-${owner:0:12}"
export KUBECONFIG="$work/kubeconfig" I1_CONTEXT="k3d-$I1_CLUSTER"
export I1_NODE_IMAGE="memql-os-acceptance:$I1_CLUSTER"
server="k3d-$I1_CLUSTER-server-0"
label=io.memql.os.isolation
pids=()
attempted=0
built=0

cleanup() {
    local rc=$? failed=0 pid
    trap - EXIT
    for pid in "${pids[@]:-}"; do [[ -z "$pid" ]] || kill "$pid" 2>/dev/null || true; done
    for pid in "${pids[@]:-}"; do [[ -z "$pid" ]] || wait "$pid" 2>/dev/null || true; done
    if ((attempted)); then
        if ! docker info >/dev/null 2>&1; then
            failed=1
        elif docker container inspect "$server" >/dev/null 2>&1; then
            if [[ $(docker inspect -f "{{index .Config.Labels \"$label\"}}" "$server") == "$owner" ]]; then
                k3d cluster delete "$I1_CLUSTER" || failed=1
            else
                failed=1
            fi
        elif docker network inspect "k3d-$I1_CLUSTER" >/dev/null 2>&1; then
            failed=1
        fi
    fi
    if ((built)); then docker image rm "$I1_NODE_IMAGE" >/dev/null || failed=1; fi
    if ((failed)); then
        printf 'Cleanup incomplete for %s. Private state retained at %s\n' "$I1_CLUSTER" "$work" >&2
        exit 1
    fi
    rm -rf "$work" || exit 1
    exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

build_test_node_image "$work/image" "$I1_NODE_IMAGE"
built=1
attempted=1
k3d cluster create "$I1_CLUSTER" --servers 1 --agents 0 --no-lb --api-port 127.0.0.1:0 \
    --image "${LOCAL_K3S_IMAGE:-rancher/k3s:v1.36.4-k3s1}" \
    --runtime-label "$label=$owner@server:0" --k3s-arg '--disable=traefik,servicelb,metrics-server@server:0' \
    --kubeconfig-update-default=false --kubeconfig-switch-context=false --wait --timeout 4m
k3d kubeconfig get "$I1_CLUSTER" > "$KUBECONFIG"
binding=$(docker port "$server" 6443/tcp)
[[ $binding =~ ^127\.0\.0\.1:[1-9][0-9]*$ ]] || fail "unexpected cluster API binding"
kubectl --kubeconfig "$KUBECONFIG" config set-cluster "$I1_CONTEXT" --server="https://$binding" >/dev/null
require_i1_cluster
cluster=(kubectl --kubeconfig "$KUBECONFIG" --context "$I1_CONTEXT")
require_absent_namespace() {
    local found
    found=$("${cluster[@]}" get namespace "$1" --ignore-not-found -o name) || return 1
    [[ -z $found ]] || fail "unexpected namespace $1"
}
docker save "$DB_IMAGE" "$I1_NODE_IMAGE" | docker exec -i "$server" ctr -n k8s.io images import - >/dev/null

bash scripts/i1-postgres.sh setup
bash scripts/i1-postgres.sh verify
for instance in a b; do
    namespace="instance-$instance"
    bash scripts/i1-instance.sh "$instance" "$namespace"
    k=("${cluster[@]}" --namespace "$namespace")
    case $instance in a) prefix=I1_A ;; b) prefix=I1_B ;; esac
    forward_service identity 8080
    export "${prefix}_IDENTITY_ADDRESS=$FORWARD_ADDRESS"
    forward_service api 50051
    export "${prefix}_API_ADDRESS=$FORWARD_ADDRESS"
    forward_service sites 8080
    export "${prefix}_SITES_ADDRESS=$FORWARD_ADDRESS"
    export "${prefix}_SITE_DOMAIN=$instance.example.test" "${prefix}_IDENTITY_ORIGIN=https://identity.$instance.example.test"
    export "${prefix}_SOURCE_TOKEN_FILE=$work/$instance.source-token"
done
require_absent_namespace memql
"${GO:-go}" test -tags 'live e7' -count=1 -v -run '^TestTwoInstancesOnSharedPostgres$' ./tests/live

# Sample B continuously during A's deletion, then perform another signed-in read.
surviving_site() {
    local code
    code=$(curl --silent --show-error --noproxy '*' --max-time 5 \
        -H "Host: e7-sample.$I1_B_SITE_DOMAIN" -o "$work/observed-page" -w '%{http_code}' "http://$I1_B_SITES_ADDRESS/")
    if [[ $code != 200 ]] || ! cmp -s "$work/expected-page" "$work/observed-page"; then
        fail "the surviving site stopped serving its published content"
    fi
}
printf '%s' sample-b > "$work/expected-page"
surviving_site
"${cluster[@]}" delete namespace instance-a --wait=true --timeout=3m &
removing=$!
pids+=("$removing")
while kill -0 "$removing" 2>/dev/null; do
    surviving_site
    sleep 0.25
done
wait "$removing"
# Leave only the port-forward processes under cleanup's ownership.
unset 'pids[${#pids[@]}-1]'
require_absent_namespace instance-a
surviving_site
"${GO:-go}" test -tags 'live e7' -count=1 -v -run '^TestRemainingInstanceOnSharedPostgres$' ./tests/live
