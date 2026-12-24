#!/usr/bin/env bash
# Prints the flags of go that a node program is built with: the ones its rules
# were checked with, by the script of the pinned Engine that says which count.
# None of them has a say in which Engine that is.
set -euo pipefail

engine=$(GOWORK=off GOFLAGS=-mod=readonly "${GO:-go}" list -find -f '{{if not .Module.Replace}}{{.Module.Dir}}{{end}}' github.com/MemQL/Engine/app)
exec bash -p "$engine/scripts/go-flags.sh"
