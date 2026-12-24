#!/usr/bin/env bash
# Runs the checks of this repository's rules, which every build of a node
# program waits for, the way the pinned Engine runs its own: by its script,
# which says what a check is and when it has passed.
set -euo pipefail

fail() { printf 'check-rules: %s\n' "$*" >&2; exit 1; }

# The Engine that judges here is the one the programs are built with. The
# Engine's script lets go look for a workspace, and one in a folder above can
# hold another Engine. A flag of go that a person has set, or that go has stored,
# can name another one too. Given the flag here, go looks at neither.
go=${GO:-go}
pinned_go() { GO="$go" GOWORK=off "$go" "$@"; }

engine=$(GOFLAGS=-mod=readonly pinned_go list -find -f '{{if not .Module.Replace}}{{.Module.Dir}}{{end}}' github.com/MemQL/Engine/app)
[[ -n "$engine" ]] || fail "go.mod has a replace for the Engine, so none is pinned. Without one the rules cannot be checked and nothing is built."
[[ -f "$engine/scripts/check-rules.sh" ]] ||
    fail "the pinned Engine module must supply scripts/check-rules.sh. This one does not, so the rules cannot be checked and nothing is built."

# The source it checks is the one the running script stands in, so it is read
# into this one. Its last line sets passed.
passed=no
GO=pinned_go
source "$engine/scripts/check-rules.sh"
[[ "$passed" == yes ]] || fail "the script of the pinned Engine has not said that the checks passed, so nothing is built."
