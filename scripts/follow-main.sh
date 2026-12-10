#!/bin/sh
# Move every github.com/pridkett/* requirement in go.mod to the commit its
# default branch has right now.
#
# Don't use `go get github.com/pridkett/<module>@main`: proxy.golang.org caches
# branch lookups and can answer with an older commit. This script resolves each
# branch with git ls-remote and asks for that exact commit instead, then fails
# if go.mod ends up anywhere else.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd -P)
cd "$repo"
export GOWORK=off
export GOPRIVATE="${GOPRIVATE:+$GOPRIVATE,}github.com/pridkett/*"

self=$(go list -m)
modules=$(go list -m -f '{{.Path}}' all | grep '^github.com/pridkett/' | grep -vx "$self" || true)
if [ -z "$modules" ]; then
    echo 'follow-main: no github.com/pridkett modules required' >&2
    exit 0
fi

args=
pins=
for module in $modules; do
    name=${module#github.com/pridkett/}
    rev=$(git ls-remote "https://github.com/pridkett/$name.git" HEAD | cut -f1)
    if [ -z "$rev" ]; then
        echo "follow-main: could not resolve HEAD of $module" >&2
        exit 1
    fi
    args="$args $module@$rev"
    pins="$pins $module=$rev"
done

# One go get, so every module is resolved together.
# shellcheck disable=SC2086
go get $args
go mod tidy

status=0
for pin in $pins; do
    module=${pin%%=*}
    rev=${pin#*=}
    got=$(go list -m -f '{{.Version}}' "$module" 2>/dev/null || true)
    case $got in
        '') printf '%s: no longer required\n' "$module" ;;
        *-"$(printf %.12s "$rev")") printf '%s: %s\n' "$module" "$got" ;;
        *)
            echo "follow-main: wanted $module at $rev, go.mod has $got" >&2
            status=1
            ;;
    esac
done
exit "$status"
