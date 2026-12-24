#!/usr/bin/env bash
set -euo pipefail

# Looking up a package also downloads the pinned module on a fresh checkout. No
# flag of go that a person has set names another one.
ENGINE_DIR=$(GOFLAGS=-mod=readonly "${GO:-go}" list -find -f '{{if not .Module.Replace}}{{.Module.Dir}}{{end}}' github.com/MemQL/Engine/app)
if [[ -z "$ENGINE_DIR" || ! -f "$ENGINE_DIR/scripts/release-images.sh" ]]; then
    echo "the pinned Engine module must supply its image recipe" >&2
    exit 1
fi
source "$ENGINE_DIR/scripts/release-images.sh"

image_release_init OS "${1:?expected build or publish}"
release_node identity ./node identity identity
release_node api ./node bff bff
release_node sites ./node - sites
release_node workbench ./node - workbench ./deploy/workbench-image/Dockerfile
image_release_finish
