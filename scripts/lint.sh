#!/usr/bin/env bash
#
# lint.sh -- check the apps' DSL with today's linter, at the recorded commit of
# today's engine. Until the new engine can load the apps, this is their check.
#
#   bash scripts/lint.sh build <engine repository> <commit> <linter>
#   bash scripts/lint.sh run <linter> <root>
#
# build fetches exactly that commit, builds cmd/memqllint from it and keeps
# only the binary. run lints <root> and fails on an error, on a warning, and on
# a run that read no file while .memql files are there.
#
# The linter checks in two tiers. The second mounts the root on today's engine
# and leaves out every domain whose name that engine already holds (platform,
# pipelines, ...), ending with a note that names them. That note is shown, not
# failed: those domains are checked by the first tier only, so a clean run is
# read together with it.

set -euo pipefail

die() {
	echo "ERROR: $*" >&2
	exit 1
}

build() {
	local repo=$1 commit=$2 linter=$3 checkout
	[[ $commit =~ ^[0-9a-f]{40}$ ]] || die "the engine commit must be 40 hex characters, got '$commit'"
	checkout=$(mktemp -d)
	trap "rm -rf '$checkout'" EXIT # expanded now: $checkout is local and gone by exit
	echo "Building today's linter from $repo at $commit"
	git init --quiet "$checkout"
	git -C "$checkout" fetch --quiet --depth 1 "$repo" "$commit" || die "could not fetch $commit from $repo"
	git -C "$checkout" checkout --quiet --detach FETCH_HEAD
	[[ $(git -C "$checkout" rev-parse HEAD) == "$commit" ]] || die "the fetch did not give commit $commit"
	(cd "$checkout" && "${GO:-go}" build -o memqllint ./cmd/memqllint)
	mkdir -p "$(dirname "$linter")"
	mv "$checkout/memqllint" "$linter"
}

run() {
	local linter=$1 root=$2 out status=0
	if [[ -z $(find "$root" -mindepth 1 -name '.*' -prune -o -name '*.memql' -print -quit) ]]; then
		echo "No .memql file here yet: nothing to lint."
		return
	fi
	out=$("$linter" "$root" 2>&1) || status=$?
	printf '%s\n' "$out"
	((status == 0)) || die "the linter found errors"
	! grep -q '^WARNING:' <<<"$out" || die "the linter warned, and a warning fails here"
	! grep -q '^OK: 0 file' <<<"$out" || die "the linter checked no file, though .memql files are here"
}

main() {
	local cmd=${1:-}
	shift || true
	case $cmd in
	build) build "$@" ;;
	run) run "$@" ;;
	*) die "usage: lint.sh build <engine repository> <commit> <linter> | run <linter> <root>" ;;
	esac
}

main "$@"
