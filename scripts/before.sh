#!/usr/bin/env bash
# Builds the programs of the last released version, for the test that brings an instance of it to
# this one and back (tests/live/before_live_test.go), and prints the folder they are in. They are
# built once and kept under .cache/.
#
# Usage: scripts/before.sh       (through `make test-before`)
set -euo pipefail

# The commit of the released version. Its go.mod names the engine it was released with.
readonly RELEASED=3c70fd9bd8ed3706153d9446748cf680a9dcb9d3
readonly HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
readonly GO="${GO:-go}"

made="$HERE/.cache/before/$RELEASED-$(cat "$HERE/scripts/before.sh" "$HERE/scripts/before/outside.go.txt" | git hash-object --stdin | cut -c1-12)"
if [[ ! -x "$made/os-node" ]]; then
    mkdir -p "$made"
    source="$(cd "$HERE" && "$GO" mod download -json "github.com/MemQL/OS@$RELEASED" | sed -nE 's/^[[:space:]]*"Dir": "(.*)",?$/\1/p')"
    [[ -d "$source" ]] || { echo "ERROR: the released version could not be fetched" >&2; exit 1; }
    rm -rf "$made/source"
    cp -R "$source" "$made/source" && chmod -R u+w "$made/source"
    cp "$HERE/scripts/before/outside.go.txt" "$made/source/node/zz_outside.go"
    cd "$made/source"
    export GOWORK=off
    "$GO" build -tags identity -o "$made/os-identity" ./node >&2
    "$GO" build -tags bff -o "$made/os-bff" ./node >&2
    "$GO" build -o "$made/os-node" ./node >&2
    cd "$HERE" && rm -rf "$made/source"
fi
printf '%s\n' "$made"
