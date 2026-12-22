#!/bin/sh
# Runs CI's cheap checks at the same time and reports every failure. Run it
# before every push; it needs Go, Node and git, but no network or npm ci.
#   sh scripts/preflight.sh                   every check
#   sh scripts/preflight.sh --no-changelog    for a change users will not notice
set -eu
cd "$(git rev-parse --show-toplevel)"

changelog=1
case "${1:-}" in
    '') ;;
    --no-changelog) changelog= ;;
    *) echo 'usage: scripts/preflight.sh [--no-changelog]' >&2; exit 2 ;;
esac

# why: CI's flags, for a shell where mise does not set them.
GOFLAGS="-tags=novulkan,$(cat scripts/ts-tags.txt)"
export GOFLAGS
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
start=$(date +%s)

# why: listed by git, so worktrees and clones inside the checkout stay out.
check_gofmt() {
    unformatted=$(git ls-files -z --cached --others --exclude-standard '*.go' | xargs -0 gofmt -l) || return 1
    [ -z "$unformatted" ] || { printf 'gofmt needed:\n%s\n' "$unformatted"; return 1; }
}

# check NAME COMMAND... starts a check; its output and exit code go to $tmp.
check() {
    name=$1
    shift
    names="$names$name
"
    {
        code=0
        "$@" >"$tmp/$name.out" 2>&1 || code=$?
        echo "$code" >"$tmp/$name.code"
    } &
}
names=
[ -z "$changelog" ] || check changelog sh scripts/changelog-check.sh
check gofmt check_gofmt
check 'go vet' go vet ./...
check 'go vet for Windows' env GOOS=windows go vet ./...
check 'TypeScript SDK' node scripts/gen-ts-sdk.mjs --check
check 'go build' go build -o /dev/null ./cmd/pitwall
wait

: >"$tmp/failed"
printf '%s' "$names" | while IFS= read -r name; do
    # why: a check killed before it wrote a code has failed too.
    if [ "$(cat "$tmp/$name.code" 2>/dev/null)" = 0 ]; then
        printf 'ok   %s\n' "$name"
    else
        printf 'FAIL %s\n' "$name"
        sed 's/^/     /' "$tmp/$name.out"
        echo "$name" >>"$tmp/failed"
    fi
done
[ -z "$(git status --porcelain)" ] ||
    echo 'Note: there are uncommitted changes. The changelog check reads commits; the others read the files on disk.'
echo "Preflight took $(($(date +%s) - start))s."
[ ! -s "$tmp/failed" ]
