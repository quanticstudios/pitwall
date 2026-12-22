#!/bin/sh
# Runs CI's cheap checks at the same time and reports every failure. Run it
# before every push; it needs Go, Node and git, but no network or npm ci.
#   sh scripts/preflight.sh                   every check
#   sh scripts/preflight.sh --no-changelog    for a change users will not notice
set -eu
cd "$(git rev-parse --show-toplevel)"

case "$#:${1:-}" in
    0:) changelog=1 ;;
    1:--no-changelog) changelog= ;;
    *) echo 'usage: scripts/preflight.sh [--no-changelog]' >&2; exit 2 ;;
esac

# why: CI's flags, for a shell where mise does not set them.
GOFLAGS="-tags=novulkan,$(cat scripts/ts-tags.txt)"
export GOFLAGS
tmp=$(mktemp -d)
pids=
cleanup() {
    # why: the checks still running write to $tmp, so stop them first.
    [ -z "$pids" ] || kill $pids 2>/dev/null || true
    wait
    rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
start=$(date +%s)

# why: listed by git, so worktrees and clones inside the checkout stay out. It
# lists a file deleted but not staged too, which gofmt cannot read.
check_gofmt() {
    unformatted=$(git ls-files -z --cached --others --exclude-standard '*.go' | xargs -0 sh -c '
        for f; do
            shift
            [ ! -e "$f" ] || set -- "$@" "$f"
        done
        [ $# = 0 ] || gofmt -l "$@"' sh) || return 1
    [ -z "$unformatted" ] || { printf 'gofmt needed:\n%s\n' "$unformatted"; return 1; }
}

# check NAME COMMAND... starts a check that writes its output to $tmp.
check() {
    name=$1
    shift
    "$@" >"$tmp/$name.out" 2>&1 &
    pids="$pids $!"
    checks="$checks$! $name
"
}
checks=
[ -z "$changelog" ] || check changelog sh scripts/changelog-check.sh
check gofmt check_gofmt
check 'go vet' go vet ./...
check 'go vet for Windows' env GOOS=windows go vet ./...
check 'TypeScript SDK' node scripts/gen-ts-sdk.mjs --check
check 'go build' go build -o "$tmp/pitwall" ./cmd/pitwall

failed=
while read -r pid name; do
    [ -n "$pid" ] || continue
    if wait "$pid"; then
        printf 'ok   %s\n' "$name"
    else
        failed=1
        printf 'FAIL %s\n' "$name"
        sed 's/^/     /' "$tmp/$name.out" || true
    fi
done <<EOF
$checks
EOF
pids=
[ -z "$(git status --porcelain)" ] ||
    echo 'Note: there are uncommitted changes. The changelog check reads commits; the others read the files on disk.'
echo "Preflight took $(($(date +%s) - start))s."
[ -z "$failed" ]
