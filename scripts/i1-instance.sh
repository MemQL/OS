#!/usr/bin/env bash
# Install the same released shared profile and OS-linked nodes in each test namespace.
set -euo pipefail
umask 077
die() { printf '%s\n' "$*" >&2; exit 1; }
side=${1:-}
namespace=${2:-}
mode=${3:-install}
[[ $side == a || $side == b ]] || die "instance must be a or b"
[[ $namespace =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || die "invalid namespace"
[[ $mode == install || $mode == --render-only ]] || die "unknown install mode"
: "${I1_STATE_DIR:?}" "${I1_ENGINE_DIR:?}" "${I1_NODE_IMAGE:?}"
[[ -d $I1_STATE_DIR && -s $I1_STATE_DIR/$side.dsn ]] || die "missing private state or instance DSN"
[[ $I1_NODE_IMAGE =~ ^[a-z0-9][a-z0-9./_-]*:[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || die "expected a locally tagged node image"
scripts=$(cd "$(dirname "$0")" && pwd)
template="$scripts/testdata/i1-instance"
work=$(mktemp -d "$I1_STATE_DIR/render-$side.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
source_ip=127.0.0.1
if [[ $mode == install ]]; then
    # shellcheck source=scripts/cluster-test-helpers.sh
    source "$scripts/cluster-test-helpers.sh"
    require_i1_cluster
    k=(kubectl --kubeconfig "$KUBECONFIG" --context "$I1_CONTEXT" --namespace "$namespace")
    "${k[@]}" create namespace "$namespace"
    # Allocate the fixture service address before rendering pod hostAliases.
    "${k[@]}" create -f "$template/source-service.yaml"
    source_ip=$("${k[@]}" get service source -o jsonpath='{.spec.clusterIP}')
    [[ $source_ip =~ ^[0-9A-Fa-f:.]+$ ]] || die "missing fixture service IP"
fi

mkdir "$work/instance"
cp -R "$I1_ENGINE_DIR/deploy/instance/base" "$I1_ENGINE_DIR/deploy/instance/shared" "$work/instance/"
# Go's downloaded module directories are read-only. Only the staging copy is writable.
chmod -R u+w "$work/instance"
for role in sites workbench; do
    mkdir "$work/$role"
    cp "$work/instance/base/api.yaml" "$work/$role/"
    sed "s/NODE_ROLE/$role/g" "$template/role.kustomization.yaml" > "$work/$role/kustomization.yaml"
done
cp "$template/source.yaml" "$template/source-service.yaml" "$work/"
sed -e "s/INSTANCE_NAMESPACE/$namespace/g" -e "s|NODE_IMAGE_NAME|${I1_NODE_IMAGE%:*}|g" \
    -e "s/NODE_IMAGE_TAG/${I1_NODE_IMAGE##*:}/g" -e "s/SOURCE_IP/$source_ip/g" \
    "$template/kustomization.yaml" > "$work/kustomization.yaml"

domain="$side.example.test"
cat > "$work/config.env" <<CONFIG
MEMQL_SERVICE_NAME=memql
MEMQL_DOMAIN=$domain
MEMQL_DEPLOY_PROVIDER=docker-local
MEMQL_IDENTITY_ENABLED=true
MEMQL_IDENTITY_BASE_URL=https://identity.$domain
MEMQL_IDENTITY_VERIFIER_BASE_URL=http://identity:8080
MEMQL_IDENTITY_VERIFIER_EXPECTED_ISSUER=https://identity.$domain
MEMQL_IDENTITY_VERIFIER_AUDIENCE=memql
MEMQL_IDENTITY_ALLOW_INSECURE_BOOTSTRAP=1
MEMQL_IDENTITY_BOOTSTRAP_DOMAIN=test
MEMQL_IDENTITY_BRAND_NAME=Local instance
MEMQL_IDENTITY_REGISTERED_CLIENTS=[{"clientId":"example-client","redirectURIs":["http://127.0.0.1:7421/callback"]}]
MEMQL_DEPLOYABLES_BUILD_URL=http://workbench:8080
CONFIG
printf 'I1_SITE_MARKER=sample-%s\n' "$side" > "$work/source.env"
dsn=$(<"$I1_STATE_DIR/$side.dsn")
[[ $dsn == postgres://* && $dsn != *$'\n'* && $dsn != *$'\r'* ]] || die "invalid instance DSN"
{
    printf 'MEMQL_DATABASE_DSN=%s\n' "$dsn"
    printf 'MEMQL_MASTER_KEY=%s\nMEMQL_NODE_BOOTSTRAP_TOKEN=%s\n' "$(openssl rand -hex 32)" "$(openssl rand -hex 32)"
} > "$work/node.env"
printf 'MEMQL_IDENTITY_SIGNING_KEY_B64=%s\n' "$(openssl rand -base64 32)" > "$work/identity.env"
openssl rand -hex 24 | tr -d '\n' > "$work/token"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=api.github.com' -addext 'subjectAltName=DNS:api.github.com' \
    -keyout "$work/tls.key" -out "$work/tls.crt" >/dev/null 2>&1
cp "$work/token" "$I1_STATE_DIR/$side.source-token"
manifest="$I1_STATE_DIR/$side.yaml"
kubectl kustomize "$work" > "$manifest"
if [[ $mode == --render-only ]]; then exit 0; fi

# Check every rendered resource before applying it. The live proof uses this
# same snapshot for installation. Rendered Secrets stay inside the private state.
"${k[@]}" create --dry-run=client -f "$manifest" -o json | jq -s \
    '[.[] | if .kind == "List" then .items[] else . end]' > "$work/objects.json"
jq -e --arg ns "$namespace" 'length > 0 and all(.[];
    .metadata.namespace == $ns and ((.apiVersion == "apps/v1" and .kind == "Deployment")
    or (.apiVersion == "v1" and (.kind == "Service" or .kind == "Secret" or .kind == "ConfigMap" or .kind == "PersistentVolumeClaim"))))' \
    "$work/objects.json" >/dev/null || die "instance render contains a resource outside its namespace or shared profile"
apply=( "${k[@]}" apply --server-side --field-manager=memql-i1 -f - )
jq '{apiVersion:"v1", kind:"List", items:map(select(.kind != "Deployment"))}' "$work/objects.json" | "${apply[@]}" >/dev/null
for node in source identity api workbench sites; do
    jq -e --arg n "$node" '.[] | select(.kind == "Deployment" and .metadata.name == $n)' "$work/objects.json" | "${apply[@]}" >/dev/null
    "${k[@]}" rollout status "deployment/$node" --timeout=4m
done
