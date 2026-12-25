#!/usr/bin/env bash
# Builds MemQL Cockpit, the program people add their Macs with, into
# fleet/cockpit/program of the folder it is called in. Every node program that is
# built after it has it inside and hands it out.
#
# It needs a Mac: the program uses the system's Keychain, and only Apple's
# compiler builds that. The same source gives the same file on one machine, so an
# instance that did not change its Cockpit does not hand out another one.
set -euo pipefail

[[ "$(uname -s)" == Darwin ]] || {
    echo "MemQL Cockpit is built on a Mac" >&2
    exit 1
}
# The oldest macOS that fleet/cockpit/install.sh lets in. The flags are named and
# not left to MACOSX_DEPLOYMENT_TARGET alone, because Go's cache goes by them.
export MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-O2 -mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"
GOOS=darwin GOARCH=arm64 CGO_ENABLED=1 "${GO:-go}" build -trimpath -buildvcs=false -ldflags "-s -w" \
    -o fleet/cockpit/program/memql-cockpit ./cmd/memql-cockpit
