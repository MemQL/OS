#!/usr/bin/env bash
# Shared by the local OS acceptance tests. Images stay local and port forwards
# listen only on loopback. The caller supplies a scoped kubectl array (k), the
# namespace and working directory, and cleans up the tracked processes (pids).

build_test_node_image() (
    set -euo pipefail
    local build_dir=$1 image=$2 arch flags
    case "$(docker info --format '{{.Architecture}}')" in
        arm64|aarch64) arch=arm64 ;;
        amd64|x86_64) arch=amd64 ;;
        *) echo "Unsupported local Docker architecture" >&2; exit 1 ;;
    esac
    mkdir -p "$build_dir/tmp"
    chmod 1777 "$build_dir/tmp"
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch "${GO:-go}" build -o "$build_dir/source" ./scripts/testdata/e7-source
    chmod 0555 "$build_dir/source"
    if [[ ${3:-} == --source-only ]]; then
        cat > "$build_dir/Dockerfile" <<'DOCKERFILE'
FROM scratch
COPY source /source
USER 65532:65532
ENTRYPOINT ["/source"]
DOCKERFILE
    else
        # This node is the working tree's: its rules are checked first. Bash goes
        # on after a failure when the caller looks at it. The build has the Engine
        # and the flags of go that the checks have, as in make nodes.
        /usr/bin/env bash -p scripts/check-rules.sh || exit 1
        flags=$(/usr/bin/env bash -p scripts/go-flags.sh) || exit 1
        CGO_ENABLED=0 GOOS=linux GOARCH=$arch GOWORK=off GOFLAGS=$flags "${GO:-go}" build -o "$build_dir/node" ./node
        chmod 0555 "$build_dir/node"
        cat > "$build_dir/Dockerfile" <<'DOCKERFILE'
FROM scratch
COPY node source /
COPY tmp /tmp
USER 65532:65532
ENTRYPOINT ["/node"]
DOCKERFILE
    fi
    docker build --quiet -t "$image" "$build_dir" >/dev/null
)

# work, namespace and the scoped kubectl array k are supplied by the caller.
# shellcheck disable=SC2154
forward_service() {
    local service=$1 remote=$2 log="$work/forward-${namespace}-$1.log" i pid
    : >"$log"
    "${k[@]}" port-forward --address 127.0.0.1 "service/$service" ":$remote" >"$log" 2>&1 &
    pid=$!; pids+=("$pid")
    for ((i=0; i<100; i++)); do
        FORWARD_ADDRESS=$(sed -n 's/^Forwarding from \(127\.0\.0\.1:[0-9]*\) ->.*/\1/p' "$log" | head -1)
        [[ -z "$FORWARD_ADDRESS" ]] || return 0
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.1
    done
    cat "$log" >&2
    return 1
}

# Instance setup may change resources only in this test's private cluster.
require_i1_cluster() {
    local owner actual
    [[ -n ${I1_CLUSTER:-} && -n ${I1_STATE_DIR:-} && ${I1_CONTEXT:-} == "k3d-$I1_CLUSTER" &&
       ${KUBECONFIG:-} == "$I1_STATE_DIR/kubeconfig" && -s "$I1_STATE_DIR/owner" ]] || {
        echo "missing private isolation cluster state" >&2; return 1;
    }
    owner=$(<"$I1_STATE_DIR/owner")
    actual=$(docker inspect -f '{{index .Config.Labels "io.memql.os.isolation"}}' "k3d-$I1_CLUSTER-server-0") || return 1
    [[ -n $owner && $owner == "$actual" && $(kubectl --kubeconfig "$KUBECONFIG" config current-context) == "$I1_CONTEXT" ]] || {
        echo "isolation cluster ownership does not match" >&2; return 1;
    }
}
