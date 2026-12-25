#!/bin/sh
# Installs MemQL Cockpit for the person who runs it, and adds this Mac to their
# fleet. The instance that serves this script has filled in its own address and
# the checksum of the program it hands out.
#
# Everything is inside main, and the last line calls it: a download that breaks
# off in the middle does nothing. It needs no password, it changes nothing
# outside ~/.memql-cockpit, and running it again does no harm.
main() {
    set -eu
    umask 077
    origin='@ORIGIN@'
    sum='@SHA256@'

    say() { printf '%s\n' "$*"; }
    stop() {
        printf '%s Nothing was installed.\n' "$*" >&2
        exit 1
    }
    matches() { printf '%s  %s\n' "$sum" "$1" | shasum -a 256 -c - >/dev/null 2>&1; }

    [ "$(uname -s)" = Darwin ] || stop 'MemQL Cockpit runs on a Mac.'
    # A shell under Rosetta takes this Mac for an Intel one, so uname does not say.
    [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ] || stop 'MemQL Cockpit needs a Mac with Apple Silicon.'
    system=$(sw_vers -productVersion)
    major=${system%%.*}
    case $major in
        '' | *[!0-9]*) stop 'This Mac does not say which macOS it has.' ;;
    esac
    [ "$major" -ge 13 ] || stop "MemQL Cockpit needs macOS 13 or later. This Mac has macOS $system."
    [ "$(id -u)" != 0 ] || stop 'Run this as yourself, without sudo.'
    [ -n "${HOME:-}" ] && [ -d "$HOME" ] || stop 'This needs your home folder.'

    folder=$HOME/.memql-cockpit
    program=$folder/bin/memql-cockpit
    if [ -f "$program" ] && matches "$program"; then
        say 'MemQL Cockpit is installed already.'
    else
        if ! mkdir -p "$folder/bin" || ! chmod 700 "$folder" "$folder/bin"; then
            stop "This cannot write to $folder."
        fi
        work=$(mktemp -d "$folder/.download.XXXXXX")
        trap 'rm -rf "$work"' EXIT
        trap 'exit 1' HUP INT TERM
        say "Getting MemQL Cockpit from ${origin#https://}"
        curl --proto '=https' --tlsv1.2 --connect-timeout 20 --speed-limit 1 --speed-time 60 -fsS -o "$work/memql-cockpit" "$origin/fleet/cockpit/program" ||
            stop 'The download did not arrive. Wait a minute and run the command again.'
        matches "$work/memql-cockpit" || stop "The download is not the program that ${origin#https://} announced. Run the command again."
        chmod 700 "$work/memql-cockpit"
        mv -f "$work/memql-cockpit" "$program"
        rm -rf "$work"
        trap - EXIT HUP INT TERM
        say 'Installed in ~/.memql-cockpit, for you only.'
    fi
    say ''
    # The pipe that this script came through is not for the program to read.
    exec "$program" connect "$origin" "$@" </dev/null
}

main "$@"
