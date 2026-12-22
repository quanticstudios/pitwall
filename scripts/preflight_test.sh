#!/bin/sh
# Runs preflight.sh in a temp repo with stub tools: sh scripts/preflight_test.sh
set -eu

scripts=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=dev GIT_AUTHOR_EMAIL=dev@example.com
export GIT_COMMITTER_NAME=dev GIT_COMMITTER_EMAIL=dev@example.com
: >"$GIT_CONFIG_GLOBAL"

fail=0
bad() {
    printf 'FAIL: %s\n' "$*" >&2
    fail=1
}

# The stubs log their call, and fail with a message when $BREAK names them.
mkdir "$tmp/bin"
cat >"$tmp/bin/go" <<EOF
#!/bin/sh
echo "go \${GOOS:-host} \$* \$GOFLAGS" >>"$tmp/calls"
if [ "\$BREAK" = hang ]; then echo \$\$ >>"$tmp/hung"; exec sleep 30; fi
# why: go and node each wait for the other, so checks run one by one never pass.
: >"$tmp/go.started"
i=0
until [ -e "$tmp/node.started" ]; do
    i=\$((i + 1))
    [ \$i -lt 50 ] || { echo 'the checks did not run at the same time'; exit 1; }
    sleep 0.1
done
case " \$BREAK " in *" \$1-\${GOOS:-host} "*) echo "broken \$1 \${GOOS:-host}"; exit 1 ;; esac
EOF
cat >"$tmp/bin/node" <<EOF
#!/bin/sh
echo "node \$*" >>"$tmp/calls"
: >"$tmp/node.started"
i=0
until [ -e "$tmp/go.started" ]; do
    i=\$((i + 1))
    [ \$i -lt 50 ] || { echo 'the checks did not run at the same time'; exit 1; }
    sleep 0.1
done
case " \$BREAK " in *' sdk '*) echo 'broken sdk'; exit 1 ;; esac
EOF
cat >"$tmp/bin/gofmt" <<EOF
#!/bin/sh
echo "gofmt \$*" >>"$tmp/calls"
shift
for f; do [ -e "\$f" ] || { echo "lstat \$f: no such file or directory"; exit 2; }; done
case " \$BREAK " in *' gofmt '*) echo cmd/main.go ;; esac
EOF
chmod +x "$tmp/bin/go" "$tmp/bin/node" "$tmp/bin/gofmt"
PATH="$tmp/bin:$PATH"
unset GOOS GOFLAGS

git init --quiet -b main "$tmp/repo"
cd "$tmp/repo"
mkdir cmd changes scripts
cp "$scripts/preflight.sh" "$scripts/changelog-check.sh" scripts/
echo ts_omit_x >scripts/ts-tags.txt
echo 'package main' >cmd/main.go
printf '# Changelog\n\n## v0.1.0\n\n- Old.\n' >CHANGELOG.md
git add .
git commit --quiet -m base
git update-ref refs/remotes/origin/main HEAD
echo '// new' >>cmd/main.go
printf -- '- New.\n' >changes/ENG-1.md
git add .
git commit --quiet -m work

# preflight runs the script with $1 broken and leaves its output in $out and its exit code in $code.
preflight() {
    export BREAK="$1"
    shift
    rm -f "$tmp/calls" "$tmp/go.started" "$tmp/node.started"
    code=0
    out=$(sh scripts/preflight.sh "$@" 2>&1) || code=$?
}
has() { printf '%s\n' "$out" | grep -qF -- "$1" || bad "$2; output: $out"; }

preflight ''
[ "$code" = 0 ] || bad "a clean run exited $code: $out"
for call in 'go host vet ./... -tags=novulkan,ts_omit_x' 'go windows vet ./...' 'go host build' 'node scripts/gen-ts-sdk.mjs --check' 'gofmt -l cmd/main.go'; do
    grep -qF -- "$call" "$tmp/calls" || bad "a clean run never called: $call"
done
printf '%s' "$out" | grep -q 'uncommitted' && bad "a clean tree was called uncommitted: $out"

git rm --quiet changes/ENG-1.md
git commit --quiet -m 'Drop the changelog file'
preflight 'gofmt vet-host vet-windows build-host sdk'
[ "$code" = 1 ] || bad "six failures exited $code"
for want in 'cmd/main.go' 'broken vet host' 'broken vet windows' 'broken build host' 'broken sdk' 'add changes/'; do
    has "$want" "the report misses '$want'"
done
[ "$(printf '%s\n' "$out" | grep -c '^FAIL ')" = 6 ] || bad "want 6 FAIL lines: $out"

preflight ''
[ "$code" = 1 ] || bad 'a missing changelog file alone passed'
preflight '' --no-changelog
[ "$code" = 0 ] || bad "--no-changelog exited $code: $out"

echo '// later' >>cmd/main.go
preflight '' --no-changelog
has 'uncommitted' 'a dirty tree got no note'

echo 'package main' >cmd/gone.go
git add cmd/gone.go
git commit --quiet -m gone
rm cmd/gone.go
preflight '' --no-changelog
[ "$code" = 0 ] || bad "a deleted file that is not staged exited $code: $out"
grep -qF 'gofmt -l cmd/main.go' "$tmp/calls" || bad 'gofmt skipped the files that are still there'

# usage expects exit code 2 for the arguments.
usage() {
    preflight '' "$@"
    [ "$code" = 2 ] || bad "arguments [$*] exited $code"
}
usage --bogus
usage --no-changelog --bogus
usage --no-changelog --no-changelog
usage ''

# Stopped while its three go commands hang, it stops them and removes its temp dir.
mkdir "$tmp/t"
BREAK=hang TMPDIR="$tmp/t" sh scripts/preflight.sh --no-changelog >/dev/null 2>&1 &
pid=$!
i=0
until [ "$(grep -c . "$tmp/hung" 2>/dev/null)" = 3 ] || [ $i = 50 ]; do
    i=$((i + 1))
    sleep 0.1
done
kill -TERM "$pid"
code=0
wait "$pid" || code=$?
[ "$code" = 1 ] || bad "a stopped run exited $code"
[ -z "$(ls "$tmp/t")" ] || bad "a stopped run left $(ls "$tmp/t")"
[ "$(grep -c . "$tmp/hung")" = 3 ] || bad 'the go commands never started'
while read -r p; do
    if kill "$p" 2>/dev/null; then bad 'a stopped run left a go command running'; fi
done <"$tmp/hung"

exit "$fail"
