#!/usr/bin/env bash
# The shared PostgreSQL fixture for the two-instance test.
set -euo pipefail
umask 077
# shellcheck source=scripts/cluster-test-helpers.sh
source "$(dirname "$0")/cluster-test-helpers.sh"
require_i1_cluster
: "${KUBECONFIG:?missing private cluster kubeconfig}"
: "${I1_CONTEXT:?missing test cluster context}"
: "${I1_STATE_DIR:?missing private fixture directory}"
[[ -d $I1_STATE_DIR && -O $I1_STATE_DIR ]] || { echo "invalid fixture directory" >&2; exit 1; }
namespace=i1-postgres
k=(kubectl --kubeconfig "$KUBECONFIG" --context "$I1_CONTEXT" -n "$namespace")
work=$(mktemp -d "$I1_STATE_DIR/postgres.XXXXXXXX")
pids=()
cleanup() {
    local pid
    for pid in "${pids[@]:-}"; do
        [[ -z $pid ]] || kill "$pid" 2>/dev/null || true
        [[ -z $pid ]] || wait "$pid" 2>/dev/null || true
    done
    rm -rf "$work"
}
trap cleanup EXIT

setup() {
    : "${I1_ENGINE_DIR:?missing pinned Engine source}"
    local image=${DB_IMAGE:-memql-db:16-dev} name password role
    [[ $image =~ ^[A-Za-z0-9./:_-]+:[A-Za-z0-9._-]+$ ]] || { echo "expected a tagged local database image" >&2; return 1; }
    # Provision once. An existing namespace is never adopted by the test.
    "${k[@]}" create namespace i1-postgres >/dev/null
    openssl rand -hex 32 | tr -d '\n' > "$work/admin-password"
    "${k[@]}" create secret generic instance-secrets --from-file=POSTGRES_PASSWORD="$work/admin-password" >/dev/null

    # Render only the database workload from the pinned Engine release.
    cp "$I1_ENGINE_DIR/deploy/instance/dedicated/"{postgres.yaml,start-postgres.sh} "$work/"
    cat > "$work/kustomization.yaml" <<YAML
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: i1-postgres
resources: [postgres.yaml]
configMapGenerator:
- name: instance-postgres-start
  files: [start-postgres.sh]
images:
- name: memql-db
  newName: ${image%:*}
  newTag: "${image##*:}"
YAML
    "${k[@]}" apply -k "$work" >/dev/null
    "${k[@]}" rollout status statefulset/postgres --timeout=4m

    # The local administrative socket belongs to the fixture. The node DSNs
    # use TCP with SCRAM and contain only the assigned application's login.
    local admin=("${k[@]}" exec -i postgres-0 -- psql -Xwq -h /tmp -U memql -v ON_ERROR_STOP=1)
    "${admin[@]}" -d postgres -c 'REVOKE CONNECT ON DATABASE postgres, memql, template1 FROM PUBLIC'
    for name in a b; do
        role=i1_$name
        password=$(openssl rand -hex 32)
        {
            printf "CREATE ROLE %s LOGIN PASSWORD '%s';\n" "$role" "$password"
            printf 'CREATE DATABASE %s OWNER %s;\n' "$role" "$role"
            printf 'REVOKE ALL ON DATABASE %s FROM PUBLIC;\n' "$role"
        } | "${admin[@]}" -d postgres
        "${admin[@]}" -d "$role" -c 'CREATE EXTENSION timescaledb; CREATE EXTENSION vector'
        printf 'postgres://%s:%s@postgres.i1-postgres.svc:5432/%s?sslmode=disable\n' "$role" "$password" "$role" > "$I1_STATE_DIR/$name.dsn"
    done
}

verify() {
    forward_service postgres 5432
    I1_DATABASE_ADDRESS="$FORWARD_ADDRESS" "${GO:-go}" test -tags i1 -count=1 -v -run '^TestInstanceDatabaseRoles$' ./scripts
}

case ${1:-} in
    setup) setup ;;
    verify) verify ;;
    *) echo "expected setup or verify" >&2; exit 1 ;;
esac
