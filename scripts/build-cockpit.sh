#!/usr/bin/env bash
# Builds MemQL Cockpit, the program people add their machines with, for a Mac, for
# Windows and for Linux into fleet/cockpit/program of the folder it is called in.
# Every node program that is built after it has them inside and hands them out.
#
# It needs a Mac: on a Mac the program uses the system's Keychain, and only
# Apple's compiler builds that. The same source gives the same files on one
# machine, so an instance that did not change its Cockpit does not hand out
# another one.
set -euo pipefail

[[ "$(uname -s)" == Darwin ]] || {
    echo "MemQL Cockpit is built on a Mac" >&2
    exit 1
}
# The oldest macOS that fleet/cockpit/install.sh lets in. The flags are named and
# not left to MACOSX_DEPLOYMENT_TARGET alone, because Go's cache goes by them.
export MACOSX_DEPLOYMENT_TARGET=13.0

# A node hands out all of them or none, so what an earlier build left goes first.
rm -f fleet/cockpit/program/*.gz fleet/cockpit/program/memql-cockpit fleet/cockpit/program/release
build() {
    local program=fleet/cockpit/program/$1-$2
    env GOOS="$1" GOARCH="$2" "${@:3}" "${GO:-go}" build -trimpath -buildvcs=false -ldflags "-s -w" -o "$program" ./cmd/memql-cockpit
    gzip -9 -n -f "$program"
}
mac=(CGO_ENABLED=1 CGO_CFLAGS="-O2 -mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0")
build darwin arm64 "${mac[@]}" CC="clang -arch arm64"
build darwin amd64 "${mac[@]}" CC="clang -arch x86_64"
for system in linux windows; do
    for processor in amd64 arm64; do
        build "$system" "$processor" CGO_ENABLED=0
    done
done

# First line: the release compiled into the programs. Then one SHA-256 line
# per compressed program, by filename. Only publish a complete stamp.
stamp=fleet/cockpit/program/release
trap 'rm -f "$stamp.tmp"' EXIT
{
    "${GO:-go}" run ./fleet/cockpit/internal/version
    (cd fleet/cockpit/program && export LC_ALL=C && shasum -a 256 -- *.gz)
} > "$stamp.tmp"
mv "$stamp.tmp" "$stamp"
