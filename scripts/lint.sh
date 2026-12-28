#!/usr/bin/env bash
#
# lint.sh -- check the apps' DSL with today's linter, at the recorded commit of
# today's engine. Until the new engine can load the apps, this is their check.
#
#   bash scripts/lint.sh build <engine repository> <commit> <moved> <linter>
#   bash scripts/lint.sh run <linter> <root> [<moved>]
#   bash scripts/lint.sh delete <engine checkout> <moved>
#
# build fetches exactly that commit, deletes from it what <moved> lists, builds
# cmd/memqllint from it and keeps only the binary. run lints <root> and fails
# on an error, on a warning, and on a run that read no file while .memql files
# are there. delete is build's second step on its own, so it can be tested.
#
# <moved> lists what moved here from the engine, one declaration a line:
# "<engine file> <kind> <name>", such as "dsl/platform/queries.memql query
# packageById"; # starts a comment. Today's linter refuses an app here that
# declares a query or a mutation under a name the engine still declares, so the
# linter is built from a copy of the engine without them. The engine itself is
# never changed. The list cannot hide a mistake: a name the engine copy lacks
# stops the build, and a name no app here declares fails run.
#
# A fourth word, "cut", marks a declaration today's engine keeps and no app
# here takes, which cannot load once a capability row it requires has moved
# here. It is deleted from the copy too, so the copy still loads on its own;
# a cut name an app here declares fails run.
#
# A line "dsl/<name> domain <name>" names a whole domain of today's engine
# that goes with an app here. The copy loses its directory and its word in
# the embed list of dsl/embed.go, so the engine no longer holds that name.
# The app here may hold all of it, part of it, or none of it yet.
#
# A fourth word "aside", on a domain line, keeps the domain's declarations
# under the name engine<name>, for a domain other domains of the engine lean
# on: the copy could not load without it. Its directory and its word in the
# embed list take that name, and so do the imports ("use <name>.") and the ids
# ("v1:<name>:") of every .memql file under dsl and packs. The name itself is
# free for the app here.
#
# A line "packs/<dir> pack <name>" names a pack of today's engine whose domain
# <name> goes with an app here. The linter links the engine's packs, so the
# copy keeps the package and loses the rest: its directory becomes one file
# that declares the same Domain and a Register that registers nothing. Kept
# whole, the pack would hold the domain, and the second tier below would not
# check the app's, with no note saying so. A pack the copy lacks, or one that
# declares another domain, stops the build.
#
# The linter checks in two tiers. The second mounts the root on today's engine
# and leaves out every domain whose name that engine already holds (platform,
# identity, ...), ending with a note that names them. That note is shown, not
# failed: those domains are checked by the first tier only, so a clean run is
# read together with it. A dropped domain is not left out.

set -euo pipefail

die() {
	echo "ERROR: $*" >&2
	exit 1
}

# The awk function both checks share: is line the header of the declaration
# <kind> ... <name>, as in "query site siteById {" or "seed capability x { ... }"?
header='function header(line,  w, n) {
	if (line !~ /^[a-z]/) return 0
	sub(/[{].*/, "", line)
	n = split(line, w, " ")
	return n >= 2 && w[1] == kind && w[n] == name
}'

# entries <moved>: its lines, without comments and blank lines, each checked
# to be "<file> <kind> <name>", "<file> <kind> <name> cut" or
# "dsl/<name> domain <name> aside".
entries() {
	local moved=$1 line n=0 file kind name extra
	while IFS= read -r line || [[ -n $line ]]; do
		n=$((n + 1))
		line=${line%%#*}
		[[ -n ${line//[[:space:]]/} ]] || continue
		read -r file kind name extra <<<"$line"
		[[ -n $name && ( -z $extra || ( $extra == cut && $kind != domain ) || ( $extra == aside && $kind == domain ) ) ]] || die "line $n of $moved: want '<engine file> <kind> <name> [cut]' or 'dsl/<name> domain <name> aside', got '$line'"
		echo "$file $kind $name $extra"
	done <"$moved"
}

# drop <checkout> <file> <name> [aside]: removes a whole domain from the engine
# checkout: its directory, and its word in the embed list. With aside, both are
# renamed to engine<name> instead, with every import and id of the domain.
drop() {
	local checkout=$1 file=$2 name=$3 aside=${4:-} as=
	[[ -z $aside ]] || as=engine$3
	[[ $file == "dsl/$name" ]] || die "want 'dsl/<name> domain <name>', got '$file domain $name'"
	[[ -d $checkout/$file ]] || die "$file is not in the engine copy"
	awk -v word="all:$name" -v as="${as:+all:$as}" '
		/^\/\/go:embed / {
			n = split($0, w, " "); line = w[1]
			for (i = 2; i <= n; i++) if (w[i] != word) line = line " " w[i]; else { found = 1; if (as != "") line = line " " as }
			$0 = line
		}
		{ print }
		END { exit !found }
	' "$checkout/dsl/embed.go" >"$checkout/dsl/embed.go.next" 2>/dev/null || die "$name is not in the embed list of dsl/embed.go"
	mv "$checkout/dsl/embed.go.next" "$checkout/dsl/embed.go"
	if [[ -z $as ]]; then
		rm -r "${checkout:?}/$file"
		return
	fi
	[[ ! -e $checkout/dsl/$as ]] || die "dsl/$as is already in the engine copy"
	mv "$checkout/$file" "$checkout/dsl/$as"
	rename "$checkout" "$name" "$as"
}

# rename <checkout> <name> <as>: every import and id of the domain <name>, in
# the .memql files of the engine checkout, becomes one of <as>.
rename() {
	local checkout=$1 name=$2 as=$3 dirs=() dir source
	for dir in "$checkout/dsl" "$checkout/packs"; do
		[[ ! -d $dir ]] || dirs+=("$dir")
	done
	while IFS= read -r -d '' source; do
		sed -e "s/^use $name\./use $as./" -e "s/v1:$name:/v1:$as:/g" "$source" >"$source.next"
		mv "$source.next" "$source"
	done < <(find "${dirs[@]}" -name '*.memql' -print0)
}

# stub <checkout> <dir> <name>: leaves a pack of the engine checkout a stub:
# its package, its Domain and a Register that registers nothing, so what links
# the pack still builds and the engine no longer holds its domain.
stub() {
	local checkout=$1 dir=$2 name=$3 pkg
	pkg=${dir#packs/}
	[[ $dir == packs/* && -n $pkg && $pkg != */* ]] || die "want 'packs/<dir> pack <name>', got '$dir pack $name'"
	[[ -d $checkout/$dir ]] || die "$dir is not in the engine copy"
	grep -qsxF "const Domain = \"$name\"" "$checkout/$dir"/*.go || die "$dir does not declare const Domain = \"$name\""
	rm -r "${checkout:?}/$dir"
	mkdir "$checkout/$dir"
	printf 'package %s\n\nconst Domain = "%s"\n\nfunc Register(string) {}\n' "$pkg" "$name" >"$checkout/$dir/$pkg.go"
}

# delete <checkout> <moved>: removes each listed declaration from the engine
# checkout, with the doc comments and annotations right above it, each listed
# domain whole, and leaves each listed pack a stub.
delete() {
	local checkout=$1 moved=$2 file kind name cut list
	list=$(entries "$moved")
	while read -r file kind name cut; do
		[[ -n $file ]] || continue
		if [[ $kind == domain ]]; then
			drop "$checkout" "$file" "$name" "$cut"
			continue
		fi
		if [[ $kind == pack ]]; then
			stub "$checkout" "$file" "$name"
			continue
		fi
		[[ -f $checkout/$file ]] || die "$file is not in the engine copy"
		awk -v kind="$kind" -v name="$name" "$header"'
			function braces(s,  open) { open = gsub(/[{]/, "", s); return open - gsub(/[}]/, "", s) }
			skip { depth += braces($0); if (depth <= 0) skip = 0; next }
			!found && header($0) { found = 1; held = ""; depth = braces($0); skip = depth > 0; next }
			/^(\/\/\/|@|[ \t]|\))/ { held = held $0 "\n"; next }
			{ printf "%s", held; held = ""; print }
			END { printf "%s", held; exit !found }
		' "$checkout/$file" >"$checkout/$file.next" || die "$kind $name is not in $file"
		mv "$checkout/$file.next" "$checkout/$file"
	done <<<"$list"
}

# declared_here <root> <moved>: every listed name is declared by an app here,
# and no cut name is. A domain or pack line names no declaration, so it is not
# checked.
declared_here() {
	local root=$1 moved=$2 file kind name cut list here
	list=$(entries "$moved")
	while read -r file kind name cut; do
		[[ -n $file && $kind != domain && $kind != pack ]] || continue
		here=yes
		find "$root" -mindepth 1 -name '.*' -prune -o -name '*.memql' -print0 |
			xargs -0 cat /dev/null |
			awk -v kind="$kind" -v name="$name" "$header"' header($0) { found = 1 } END { exit !found }' ||
			here=
		[[ -n $cut || -n $here ]] || die "$moved lists $kind $name as moved here, but no app here declares $kind $name"
		[[ -z $cut || -z $here ]] || die "$moved lists $kind $name as cut, but an app here declares $kind $name: list it as moved"
	done <<<"$list"
}

build() {
	bash "$(dirname "$0")/build-tool.sh" linter "$@"
}

# for_today <root> <copy>: what the linter reads of root, without the one key of a rule
# that the new engine has and today's has not: gatedQueries beside owner=. It says that
# a query decides whom it answers, so without it a rule shows less and never more.
for_today() {
	local root=$1 copy=$2 source
	(cd "$root" && find . -mindepth 1 -name '.*' -prune -o -type f \( -name '*.memql' -o -name memql.toml -o -name namespace.pin \) -print0 |
		tar --null -T - -cf -) | tar -xf - -C "$copy"
	while IFS= read -r -d '' source; do
		sed -e '/^@rowAuthz(owner=/s/, gatedQueries)$/)/' "$source" >"$source.next"
		mv "$source.next" "$source"
	done < <(find "$copy" -name '*.memql' -print0)
}

run() {
	local linter=$1 root=$2 moved=${3:-} out status=0 copy
	[[ -z $moved ]] || declared_here "$root" "$moved"
	if [[ -z $(find "$root" -mindepth 1 -name '.*' -prune -o -name '*.memql' -print -quit) ]]; then
		echo "No .memql file here yet: nothing to lint."
		return
	fi
	copy=$(mktemp -d)
	for_today "$root" "$copy"
	out=$("$linter" "$copy" 2>&1) || status=$?
	rm -r "$copy"
	printf '%s\n' "${out//"$copy"/$root}"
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
	delete) delete "$@" ;;
	*) die "usage: lint.sh build <engine repository> <commit> <moved> <linter> | run <linter> <root> [<moved>] | delete <engine checkout> <moved>" ;;
	esac
}

main "$@"
