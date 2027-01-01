#!/bin/sh
# Installs MemQL Cockpit for the person who runs it, and adds this machine to their
# fleet. It is for a Mac and for Linux. The instance that serves this script has
# filled in its own address and the checksums of the programs it hands out.
#
# Everything is inside main, and the last line calls it: a download that breaks
# off in the middle does nothing. It needs no password, it changes nothing
# outside ~/.memql-cockpit, and running it again does no harm.
main() {
    set -eu
    umask 077
    # Some windows do not look where a system keeps its own tools.
    PATH=${PATH:-/usr/bin:/bin}:/usr/sbin:/sbin
    origin='@ORIGIN@'

    say() { printf '%s\n' "$*"; }
    stop() {
        printf '%s Nothing was installed.\n' "$*" >&2
        exit 1
    }
    has() { command -v "$1" >/dev/null 2>&1; }

    [ -n "${HOME:-}" ] && [ -d "$HOME" ] || stop 'This needs your home folder.'
    [ "$(id -u)" != 0 ] || stop 'Run this as yourself, without sudo.'
    case $(uname -s) in
        Darwin)
            system=mac here='this Mac'
            # A shell under Rosetta takes this Mac for an Intel one, so uname alone does
            # not say.
            if [ "$(uname -m)" = arm64 ] || [ "$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ]; then
                build=darwin-arm64
            else
                build=darwin-amd64
            fi
            version=$(sw_vers -productVersion)
            major=${version%%.*}
            case $major in
                '' | *[!0-9]*) stop 'This Mac does not say which macOS it has.' ;;
            esac
            [ "$major" -ge 13 ] || stop "MemQL Cockpit needs macOS 13 or later. This Mac has macOS $version."
            ;;
        Linux)
            system=linux here='this computer'
            case $(uname -r) in
                *[Mm]icrosoft*) stop 'This is a Linux inside Windows. Open PowerShell, and run the command that the Fleet page shows for Windows.' ;;
            esac
            case $(uname -m) in
                x86_64 | amd64) build=linux-amd64 ;;
                aarch64 | arm64) build=linux-arm64 ;;
                *) stop 'MemQL Cockpit needs a 64-bit processor from Intel, AMD or ARM.' ;;
            esac
            ;;
        MINGW* | MSYS* | CYGWIN*) stop 'This is Windows. Open PowerShell, and run the command that the Fleet page shows for Windows.' ;;
        *) stop 'MemQL Cockpit runs on a Mac, on Windows and on Linux.' ;;
    esac
    case $build in
        darwin-amd64) sum='@darwin-amd64@' ;;
        darwin-arm64) sum='@darwin-arm64@' ;;
        linux-amd64) sum='@linux-amd64@' ;;
        linux-arm64) sum='@linux-arm64@' ;;
    esac
    matches() {
        if has sha256sum; then
            printf '%s  %s\n' "$sum" "$1" | sha256sum -c - >/dev/null 2>&1
        else
            printf '%s  %s\n' "$sum" "$1" | shasum -a 256 -c - >/dev/null 2>&1
        fi
    }
    # Some ways to install curl on Linux keep it out of folders like this one, so cat is
    # who writes the file.
    get() {
        if has curl; then
            { curl --proto '=https' --tlsv1.2 --connect-timeout 20 --speed-limit 1 --speed-time 60 -fsS "$1" || : >"$work/broke"; } | cat >"$2"
            [ ! -e "$work/broke" ]
        else
            wget --timeout=60 --tries=2 -q -O "$2" "$1"
        fi
    }
    tell() {
        if has curl; then
            curl --proto '=https' --tlsv1.2 --max-time 20 -fsS -H 'Content-Type: application/json' -d "$1" "$origin/fleet/v1/trouble"
        else
            wget --timeout=20 --tries=1 -q -O - --header 'Content-Type: application/json' --post-data "$1" "$origin/fleet/v1/trouble"
        fi
    }
    # What nobody expected goes into the instance's log, and the person gets the
    # reference to it. It says nothing of where their files are.
    trouble() {
        detail=$(tr -cs 'A-Za-z0-9 .,:;/_()=+-' ' ' <"$1" | awk -v home="$HOME" '
            { while (i = index($0, home)) $0 = substr($0, 1, i - 1) "HOME" substr($0, i + length(home)); print substr($0, 1, 600); exit }')
        reference=$(tell "{\"step\":\"script\",\"system\":\"$system\",\"version\":\"@VERSION@\",\"detail\":\"$build: $detail\"}" 2>/dev/null |
            sed -n 's/.*"reference":"\(ERR-[0-9a-f]*\)".*/\1/p') || reference=
        printf 'Something went wrong on %s. Nothing was installed.\n' "$here" >&2
        if [ -n "$reference" ]; then
            printf 'Contact an administrator of %s with this reference:\n  %s\n' "${origin#https://}" "$reference" >&2
        else
            printf '%s could not be told of it. Run the command again in a while.\n' "${origin#https://}" >&2
        fi
        exit 1
    }

    folder=$HOME/.memql-cockpit
    if [ "${1:-}" != remove ]; then
        set -- connect "$origin" "$@"
    elif [ ! -e "$folder" ]; then
        say "MemQL Cockpit is not on $here. There is nothing to remove."
        exit 0
    fi
    program=$folder/bin/memql-cockpit
    if [ -f "$program" ] && matches "$program"; then
        say 'MemQL Cockpit is installed already.'
    else
        { mkdir -p "$folder/bin" && chmod 700 "$folder" "$folder/bin" && work=$(mktemp -d "$folder/.download.XXXXXX"); } 2>/dev/null ||
            stop "This cannot write to $folder."
        trap 'rm -rf "${work:?}"' EXIT
        trap 'exit 1' HUP INT TERM
        say "Getting MemQL Cockpit from ${origin#https://}"
        get "$origin/fleet/cockpit/program/$build" "$work/memql-cockpit" 2>/dev/null ||
            stop 'The download did not arrive. Wait a minute and run the command again.'
        matches "$work/memql-cockpit" || stop "The download is not the program that ${origin#https://} announced. Run the command again."
        # A program that does not start here is found before the old one is gone.
        { chmod 700 "$work/memql-cockpit" && "$work/memql-cockpit" help >/dev/null && mv -f "$work/memql-cockpit" "$program"; } </dev/null 2>"$work/said" ||
            trouble "$work/said"
        rm -rf "${work:?}"
        trap - EXIT HUP INT TERM
        say 'Installed in ~/.memql-cockpit, for you only.'
    fi
    say ''
    # The pipe that this script came through is not for the program to read.
    exec "$program" "$@" </dev/null
}

main "$@"
