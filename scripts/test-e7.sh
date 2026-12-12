#!/usr/bin/env bash
# Deploy the OS-linked node programs on a fresh, disposable local Engine instance.
# The owner claim and sample rows belong to that instance until it is removed.
set -euo pipefail
# With no supplied cluster, install exactly the Engine root version pinned by
# OS. Development may explicitly name an Engine source tree; only its private
# copy is built. Never run commands in another working checkout.
run_disposable() (
    set -euo pipefail
    umask 077
    local temp state name version
    temp=$(mktemp -d "${TMPDIR:-/tmp}/memql-d7-cluster.XXXXXXXX")
    temp=$(cd "$temp" && pwd -P)
    state="$temp/state"
    name="e7-os-$(openssl rand -hex 6)"
    # shellcheck disable=SC2329 # invoked by the EXIT trap
    dispose() {
        local rc=$?
        trap - EXIT
        if [[ -s "$state/owner" ]]; then
            if ! make -C "$temp/engine" local-down LOCAL_INSTANCE="$name" LOCAL_STATE="$state"; then
                printf 'Local cluster cleanup failed. Private recovery state: %s (instance %s)\n' "$state" "$name" >&2
                exit 1
            fi
        fi
        rm -rf "$temp" || exit 1
        exit "$rc"
    }
    trap dispose EXIT
    mkdir "$temp/engine"
    if [[ -n "${E7_ENGINE_DIR:-}" ]]; then
        [[ -f "$E7_ENGINE_DIR/scripts/local-instance.sh" ]] || { echo "E7_ENGINE_DIR must contain the Engine local instance installer" >&2; exit 1; }
        rsync -a --exclude=.git --exclude=/.cache --exclude=/bin "$E7_ENGINE_DIR/" "$temp/engine/"
    else
        version=$(GOWORK=off "${GO:-go}" list -m -f '{{if not .Replace}}{{.Version}}{{end}}' github.com/MemQL/Engine)
        [[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-+][A-Za-z0-9.+-]+)?$ ]] || { echo "OS must pin a released Engine version" >&2; exit 1; }
        git -C "$temp/engine" init -q
        GIT_TERMINAL_PROMPT=0 git -C "$temp/engine" fetch -q --depth=1 https://github.com/MemQL/Engine.git "refs/tags/$version"
        git -C "$temp/engine" checkout -q --detach FETCH_HEAD
        [[ "$(<"$temp/engine/VERSION")" == "$version" || "v$(<"$temp/engine/VERSION")" == "$version" ]] || { echo "Engine release version mismatch" >&2; exit 1; }
    fi
    GOWORK=auto make -C "$temp/engine" local-up LOCAL_INSTANCE="$name" LOCAL_STATE="$state" LOCAL_NAMESPACE=memql \
        LOCAL_DATABASE_MODE=dedicated LOCAL_DOMAIN=example.test LOCAL_IDENTITY_ORIGIN=https://identity.test
    E7_KUBECONFIG="$state/kubeconfig" E7_CLUSTER="$name" E7_NAMESPACE=memql bash scripts/test-e7.sh
)
if [[ -z "${E7_KUBECONFIG:-}" && -z "${E7_CLUSTER:-}" ]]; then
    run_disposable
    exit 0
fi
: "${E7_KUBECONFIG:?name the kubeconfig written by Engine local-up}"
: "${E7_CLUSTER:?name the dedicated local k3d instance}"
namespace=${E7_NAMESPACE:-memql}
context="k3d-$E7_CLUSTER"
k=(kubectl --kubeconfig "$E7_KUBECONFIG" --context "$context" -n "$namespace")
[[ "$(kubectl --kubeconfig "$E7_KUBECONFIG" config current-context)" == "$context" ]] || { echo "The kubeconfig does not belong to the named local instance" >&2; exit 1; }
state=$(cd "$(dirname "$E7_KUBECONFIG")" && pwd -P)
owner=$(cat "$state/owner")
server_owner=$(docker inspect -f '{{index .Config.Labels "io.memql.local.install"}}' "k3d-$E7_CLUSTER-server-0")
[[ -n "$owner" && "$owner" == "$server_owner" && "$(cat "$state/name")" == "$E7_CLUSTER" ]] || { echo "Engine local instance ownership does not match" >&2; exit 1; }
umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/memql-d7-install.XXXXXXXX")
prefix="os-d7-$$-$RANDOM"
image="memql-os-acceptance:$prefix"
pids=()
patched=()
created_objects=0
built=0
imported=0
cleanup() {
    local rc=$? failed=0 pid d
    trap - EXIT
    for pid in "${pids[@]:-}"; do [[ -z "$pid" ]] || kill "$pid" 2>/dev/null || true; done
    for pid in "${pids[@]:-}"; do [[ -z "$pid" ]] || wait "$pid" 2>/dev/null || true; done
    for d in "${patched[@]:-}"; do
        [[ -z "$d" ]] || "${k[@]}" patch deployment "$d" --type=json --patch-file "$work/restore-$d.json" >/dev/null || failed=1
    done
    if ((created_objects)); then
        "${k[@]}" delete deploy,svc,secret,configmap -l "os.memql.io/acceptance=$prefix" --ignore-not-found --timeout=90s >/dev/null || failed=1
    fi
    for d in "${patched[@]:-}"; do
        [[ -z "$d" ]] || "${k[@]}" rollout status "deployment/$d" --timeout=120s >/dev/null || failed=1
    done
    if ((imported)); then
        docker exec "k3d-$E7_CLUSTER-server-0" ctr -n k8s.io images rm "docker.io/library/$image" >/dev/null || failed=1
    fi
    if ((built)); then docker image rm "$image" >/dev/null || failed=1; fi
    if ((failed)); then
        printf 'OS test cleanup failed. Restore patches are in %s (resource label os.memql.io/acceptance=%s).\n' "$work" "$prefix" >&2
        exit 1
    fi
    rm -rf "$work" || exit 1
    exit "$rc"
}
trap cleanup EXIT

# Stage both executables locally. The registry is untouched.
case "$(docker info --format '{{.Architecture}}')" in
    arm64|aarch64) arch=arm64 ;;
    amd64|x86_64) arch=amd64 ;;
    *) echo "Unsupported local Docker architecture" >&2; exit 1 ;;
esac
mkdir -p "$work/image/tmp"
chmod 1777 "$work/image/tmp"
CGO_ENABLED=0 GOOS=linux GOARCH=$arch "${GO:-go}" build -o "$work/image/node" ./node
CGO_ENABLED=0 GOOS=linux GOARCH=$arch "${GO:-go}" build -o "$work/image/source" ./scripts/testdata/e7-source
chmod 0555 "$work/image/node" "$work/image/source"
cat > "$work/image/Dockerfile" <<'DOCKERFILE'
FROM scratch
COPY node source /
COPY tmp /tmp
USER 65532:65532
ENTRYPOINT ["/node"]
DOCKERFILE
docker build --quiet -t "$image" "$work/image" >/dev/null
built=1
docker save "$image" | docker exec -i "k3d-$E7_CLUSTER-server-0" ctr -n k8s.io images import - >/dev/null
imported=1

# Only these disposable pods receive the fixture CA and the private upstream alias.
openssl rand -hex 24 | tr -d '\n' > "$work/token"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=api.github.com' \
    -addext 'subjectAltName=DNS:api.github.com' -keyout "$work/tls.key" -out "$work/tls.crt" >/dev/null 2>&1
label="os.memql.io/acceptance=$prefix"
create_labeled() {
    "${k[@]}" label --local -f - "$label" -o json | "${k[@]}" create -f - >/dev/null
}
created_objects=1
"${k[@]}" create secret generic "$prefix-source" --from-file="$work/token" --from-file="$work/tls.key" --from-file="$work/tls.crt" --dry-run=client -o json | create_labeled
"${k[@]}" create configmap "$prefix-ca" --from-file=ca.crt="$work/tls.crt" --dry-run=client -o json | create_labeled
cat <<YAML | create_labeled
apiVersion: apps/v1
kind: Deployment
metadata: {name: $prefix-source}
spec:
  selector: {matchLabels: {app: $prefix-source}}
  template:
    metadata: {labels: {app: $prefix-source}}
    spec:
      automountServiceAccountToken: false
      containers:
        - name: source
          image: $image
          imagePullPolicy: Never
          command: [/source]
          volumeMounts: [{name: fixture, mountPath: /fixture, readOnly: true}]
          readinessProbe: {tcpSocket: {port: 8443}, periodSeconds: 1}
      volumes: [{name: fixture, secret: {secretName: $prefix-source}}]
YAML
"${k[@]}" expose deployment "$prefix-source" --port=443 --target-port=8443 --dry-run=client -o json | create_labeled
"${k[@]}" rollout status deployment/"$prefix-source" --timeout=120s
source_ip=$("${k[@]}" get service "$prefix-source" -o jsonpath='{.spec.clusterIP}')

for d in identity api; do
    "${k[@]}" get deploy "$d" -o json > "$work/$d.json"
    jq '[{op:"replace",path:"/spec/template",value:.spec.template}]' "$work/$d.json" > "$work/restore-$d.json"
done
# Derive app node pods from the E7 API pod. The common config, scoped secrets,
# restricted security context, readiness probe and mounted file claim stay the same.
render_template() {
    local kind=$1 base=$2
    jq --arg kind "$kind" --arg image "$image" --arg prefix "$prefix" --arg ip "$source_ip" '
      .spec.template |
      (.spec.containers[] | select(.name == "node")) |=
        (.image = $image | .imagePullPolicy = "Never" | .command = ["/node"] | del(.args)) |
      if any(.spec.containers[] | select(.name == "node") | .volumeMounts[]?; .mountPath == "/tmp") then . else
        .spec.volumes += [{name:"os-tmp",emptyDir:{}}] |
        (.spec.containers[] | select(.name == "node")).volumeMounts += [{name:"os-tmp",mountPath:"/tmp"}]
      end |
      if $kind == "identity" then . else
        .spec.hostAliases = ((.spec.hostAliases // []) + [{ip:$ip,hostnames:["api.github.com"]}]) |
        .spec.volumes += [{name:"source-ca",configMap:{name:($prefix+"-ca")}}] |
        (.spec.containers[] | select(.name == "node")) |=
          (.volumeMounts += [{name:"source-ca",mountPath:"/test-source",readOnly:true}] |
           .env = ((.env // []) | map(select(.name != "SSL_CERT_FILE" and .name != "NO_PROXY"))) + [{name:"SSL_CERT_FILE",value:"/test-source/ca.crt"},{name:"NO_PROXY",value:"api.github.com,api,identity,.svc,localhost,127.0.0.1"}])
      end |
      if $kind == "sites" or $kind == "workbench" then
        .metadata.labels = {app:($prefix+"-"+$kind)} |
        (.spec.containers[] | select(.name == "node")) |=
          (.env = ((.env // []) | map(select(.name != "MEMQL_NODE_TYPE" and .name != "MEMQL_NODE_ID" and .name != "MEMQL_PARENT_ADDRESS"))) +
            [{name:"MEMQL_NODE_TYPE",value:$kind},{name:"MEMQL_NODE_ID",value:($prefix+"-"+$kind)},{name:"MEMQL_PARENT_ADDRESS",value:"api:9090"}])
      else . end' "$work/$base.json"
}
for d in identity api; do
    render_template "$d" "$d" | jq '[{op:"replace",path:"/spec/template",value:.}]' > "$work/install-$d.json"
    "${k[@]}" patch deploy "$d" --type=json --patch-file "$work/install-$d.json" >/dev/null
    patched+=("$d")
    "${k[@]}" rollout status deployment/"$d" --timeout=180s
done
for d in workbench sites; do
    name="$prefix-$d"
    render_template "$d" api | jq --arg name "$name" \
      '{apiVersion:"apps/v1",kind:"Deployment",metadata:{name:$name},spec:{replicas:1,selector:{matchLabels:{app:$name}},template:.}}' | create_labeled
    "${k[@]}" rollout status deployment/"$name" --timeout=180s
done
"${k[@]}" expose deployment "$prefix-sites" --port=8080 --target-port=8080 --dry-run=client -o json | create_labeled

# Ask kubectl to allocate a free loopback port; keep it open through the test.
forward() {
    local service=$1 remote=$2 log="$work/forward-$1.log" i pid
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
forward identity 8080; export E7_IDENTITY_ADDRESS="$FORWARD_ADDRESS"
forward api 50051; export E7_API_ADDRESS="$FORWARD_ADDRESS"
forward "$prefix-sites" 8080; export E7_SITES_ADDRESS="$FORWARD_ADDRESS"
E7_SITE_DOMAIN=$("${k[@]}" get configmap instance-config -o jsonpath='{.data.MEMQL_DOMAIN}')
export E7_SITE_DOMAIN
E7_SOURCE_TOKEN=$(cat "$work/token")
export E7_SOURCE_TOKEN
"${GO:-go}" test -tags 'live e7' -count=1 -run '^TestDeployCommandOnE7$' -v .
