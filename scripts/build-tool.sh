#!/usr/bin/env bash
# Build the linter or run the generated client tests with the same tooling pin.
set -euo pipefail

tool=$1 repo=$2 commit=$3 moved=$4 output=$5
shift 5
[[ $commit =~ ^[0-9a-f]{40}$ ]] || { echo "invalid tool source commit: $commit" >&2; exit 1; }
script_dir=$(cd "$(dirname "$0")" && pwd)
scratch=$(mktemp -d)
trap 'rm -r "$scratch" </dev/null' EXIT
checkout=$scratch/source

if [[ $tool == client ]]; then
	# Freeze the inputs before computing the cache key. Git hashes names and bytes,
	# so a rename or deletion also rebuilds, even across branch switches.
	inputs=$scratch/inputs
	mkdir -p "$inputs/dsl"
	cp -R "$@" "$inputs/dsl/"
	cp "$script_dir/testdata/deployables-client/client_test.go" "$inputs/"
	cp "$moved" "$inputs/moved.txt"
	moved=$inputs/moved.txt
	git init --quiet "$inputs"
	git -C "$inputs" add --force -- dsl client_test.go moved.txt
	key=$({
		git -C "$inputs" write-tree
		git hash-object "$0" "$script_dir/lint.sh"
		"${GO:-go}" env GOVERSION GOOS GOARCH GOFLAGS CGO_ENABLED
	} | git hash-object --stdin)
	output="$output/deployables-client-$commit-$key"
	if [[ -x $output ]]; then
		"$output" -test.v
		exit
	fi
fi

echo "Building $tool from $repo at $commit"
git init --quiet "$checkout"
git -C "$checkout" fetch --quiet --depth 1 "$repo" "$commit"
git -C "$checkout" checkout --quiet --detach FETCH_HEAD
[[ $(git -C "$checkout" rev-parse HEAD) == "$commit" ]] || { echo "unexpected tool source commit" >&2; exit 1; }
bash "$script_dir/lint.sh" delete "$checkout" "$moved"

case $tool in
linter)
	(cd "$checkout" && "${GO:-go}" build -o tool ./cmd/memqllint)
	;;
client)
	# Compile the test as a consumer of the SDK just generated in the pinned module.
	mkdir "$checkout/os-client-check"
	module=$(awk '$1 == "module" {print $2; exit}' "$checkout/go.mod")
	sed "s|\"pinned/|\"$module/|" "$inputs/client_test.go" > "$checkout/os-client-check/client_test.go"
	(
		cd "$checkout"
		"${GO:-go}" run ./scripts/sdk-gen --dsl dsl --dsl "$inputs/dsl" --ts-out= --out sdk/go/client
		"${GO:-go}" test -c -o tool ./os-client-check
	)
	;;
*) echo "unknown tool: $tool" >&2; exit 1 ;;
esac

mkdir -p "$(dirname "$output")"
# Publish by rename on the cache volume, even when TMPDIR is on another disk.
(
	stage=$(mktemp -d "$(dirname "$output")/.build-XXXXXXXX")
	trap 'rm -r "$stage" </dev/null' EXIT
	mv "$checkout/tool" "$stage/tool"
	mv "$stage/tool" "$output"
)
if [[ $tool == client ]]; then
	"$output" -test.v
fi
