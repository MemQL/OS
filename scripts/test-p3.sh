#!/usr/bin/env bash
# A private context, ephemeral node and one restricted Jobs namespace.
set -euo pipefail
umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/memql-p3.XXXXXXXX")
work=$(cd "$work" && pwd -P)
owner=$(openssl rand -hex 12)
cluster="p3-${owner:0:12}"
server="k3d-$cluster-server-0"
label=io.memql.os.pipelines
export KUBECONFIG="$work/kubeconfig" P3_CONTEXT="k3d-$cluster" P3_NAMESPACE="jobs-${owner:0:12}"
export P3_CLI="$PWD/bin/os-pipeline"
attempted=0

cleanup() {
    local rc=$?
    trap - EXIT
    if ((attempted)); then
        if ! docker info >/dev/null 2>&1; then
            echo "Cannot verify cleanup of $cluster. Retained $work" >&2
            exit 1
        elif docker container inspect "$server" >/dev/null 2>&1; then
            [[ $(docker inspect -f "{{index .Config.Labels \"$label\"}}" "$server") == "$owner" ]] || {
                echo "Cluster identity mismatch. Retained $work" >&2
                exit 1
            }
            k3d cluster delete "$cluster" || exit 1
        elif docker network inspect "k3d-$cluster" >/dev/null 2>&1; then
            echo "Incomplete cluster creation. Retained $work" >&2
            exit 1
        fi
    fi
    if [[ -f "$work/kubeconfig" ]]; then unlink "$work/kubeconfig"; fi
    rmdir "$work"
    exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

digest=sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
image="alpine@$digest"
docker image inspect "$image" >/dev/null 2>&1 || docker pull "$image"

attempted=1
k3d cluster create "$cluster" --servers 1 --agents 0 --no-lb --api-port 127.0.0.1:0 \
    --image "${LOCAL_K3S_IMAGE:-rancher/k3s:v1.37.1-k3s1}" \
    --runtime-label "$label=$owner@server:0" --k3s-arg '--disable=traefik,servicelb,metrics-server@server:0' \
    --kubeconfig-update-default=false --kubeconfig-switch-context=false --wait --timeout 4m
k3d kubeconfig get "$cluster" > "$KUBECONFIG"
binding=$(docker port "$server" 6443/tcp)
[[ $binding =~ ^127\.0\.0\.1:[1-9][0-9]*$ ]]
[[ $(docker inspect -f "{{index .Config.Labels \"$label\"}}" "$server") == "$owner" ]]
[[ $(kubectl --kubeconfig "$KUBECONFIG" config current-context) == "$P3_CONTEXT" ]]
kubectl --kubeconfig "$KUBECONFIG" config set-cluster "$P3_CONTEXT" --server="https://$binding" >/dev/null
k=(kubectl --kubeconfig "$KUBECONFIG" --context "$P3_CONTEXT" -n "$P3_NAMESPACE")

# A Docker save may carry only a local tag. Verify containerd's imported
# digest before assigning the exact reference the Job will use offline.
docker save "$image" | docker exec -i "$server" ctr -n k8s.io images import --digests - >/dev/null
export P3_JOB_IMAGE="docker.io/library/alpine@$digest"
ctr=(docker exec "$server" ctr -n k8s.io images)
imported=$("${ctr[@]}" list | awk -v digest="$digest" '$3==digest && !found {print $1; found=1}')
[[ -n $imported ]] || { echo "Image digest missing from local cluster" >&2; exit 1; }
if ! "${ctr[@]}" list -q | grep -Fx "$P3_JOB_IMAGE" >/dev/null; then
    "${ctr[@]}" tag "$imported" "$P3_JOB_IMAGE" >/dev/null
fi
"${k[@]}" create namespace "$P3_NAMESPACE"
"${k[@]}" label namespace "$P3_NAMESPACE" pod-security.kubernetes.io/enforce=restricted
"${k[@]}" create -f - <<'YAML'
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: sealed}
spec:
  podSelector: {}
  policyTypes: [Ingress, Egress]
YAML

"${GO:-go}" test -tags p3 -count=1 -timeout 6m -v -run '^TestStandaloneJobs$' ./pipelines
remaining=$("${k[@]}" get jobs,secrets,pods -o name)
[[ -z "$remaining" ]] || { echo "The run left Jobs, source data or pods" >&2; exit 1; }
