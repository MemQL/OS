# Helpers sourced by scripts/live.sh. Its cleanup owns the added node process.
configure_workbench_live() {
    # The identity service in this test binds to loopback on a disposable port.
    export MEMQL_IDENTITY_ALLOW_INSECURE_BOOTSTRAP=1
    export MEMQL_DEPLOYABLES_BUILD_URL="http://127.0.0.1:$((BASE + 6))"
    MEMQL_NODE_BOOTSTRAP_TOKEN="$(head -c 32 /dev/urandom | base64)"
    export MEMQL_NODE_BOOTSTRAP_TOKEN
    local image="${MEMQL_DEPLOYABLES_BUILD_IMAGE:-node:26.15.0-bookworm-slim@sha256:4a5807762790d6e489c993634938788d597859e636be4c5219f4f3690119ba2f}"
    docker image inspect "$image" >/dev/null 2>&1 || docker pull "$image" >/dev/null
}
start_workbench_live() {
    MEMQL_PARENT_ADDRESS="127.0.0.1:$((BASE + 5))" start_node os-node workbench "$((BASE + 6))"
}
test_workbench_live() {
    MEMQL_NODE_TYPE=bff MEMQL_NODE_ID=live-bff "${GO:-go}" test -tags live -count=1 -v -run '^TestLiveBuildOnWorkbench$' ./deployables/build
}
