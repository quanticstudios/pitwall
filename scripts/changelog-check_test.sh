#!/bin/sh
# Runs changelog-check.sh against a temp repo: sh scripts/changelog-check_test.sh
set -eu

script=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)/changelog-check.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# why: the developer's global git config and hooks must not change the result.
export GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=dev GIT_AUTHOR_EMAIL=dev@example.com
export GIT_COMMITTER_NAME=dev GIT_COMMITTER_EMAIL=dev@example.com
: >"$GIT_CONFIG_GLOBAL"

fail=0
bad() {
    printf 'FAIL: %s\n' "$*" >&2
    fail=1
}

git init --quiet -b main "$tmp/repo"
cd "$tmp/repo"
mkdir cmd changes
echo 'package main' >cmd/main.go
printf -- '- Someone else.\n' >changes/ENG-1.md
printf '# Changelog\n\n## Unreleased\n\n- Old.\n\n## v0.1.0\n\n- Released.\n' >CHANGELOG.md
git add .
git commit --quiet -m base
git update-ref refs/remotes/origin/main HEAD

# branch starts a branch off main that changes cmd/.
branch() {
    git switch --quiet --force-create work main
    echo "// $1" >>cmd/main.go
}
# passes and fails commit everything, then run the check: $1 names the case.
passes() {
    git add -A
    git commit --quiet --allow-empty -m "$1"
    out=$(sh "$script" 2>&1) || bad "$1: refused: $out"
}
# $2 is the exit code: 1 (default) is a missing line, which CI's no-changelog label excuses; 2 is anything else.
fails() {
    git add -A
    git commit --quiet --allow-empty -m "$1"
    code=0
    out=$(sh "$script" 2>&1) || code=$?
    if [ "$code" != "${2:-1}" ]; then
        bad "$1: exited $code, want ${2:-1}: $out"
    elif ! printf '%s' "$out" | grep -qF 'changes/'; then
        bad "$1: the refusal does not name changes/: $out"
    fi
}

git switch --quiet -c work
echo docs >README.md
passes 'no change under cmd/ or internal/'

branch a
fails 'code without a changelog line'

branch b
printf -- '- New.\n' >changes/ENG-4029.md
passes 'a new file under changes/'

branch c
printf -- '- New, no newline at the end.' >changes/fix-the-thing.md
passes 'a slug, and a file without a final newline'

branch d
printf '\n  \n' >changes/ENG-2.md
fails 'a blank file'

branch e
printf -- '- New.\n' >>changes/ENG-1.md
passes 'a line added to a file main already has'

branch f
git mv changes/ENG-1.md changes/ENG-3.md
fails 'a renamed file'

branch g
git rm --quiet changes/ENG-1.md
fails 'a deleted file'

# why: release.sh reads changes/*.md alone, so a line anywhere else would never be released.
branch h
mkdir changes/sub
printf -- '- New.\n' | tee changes/ENG-4.txt >changes/sub/ENG-4.md
fails 'files release.sh does not read'

branch i
printf -- '- New.\n## v9.9.9\n' >changes/ENG-5.md
fails 'a heading, which would cut the release notes short' 2
git config grep.patternType fixed
fails 'a heading, with git grep set to fixed strings' 2
git config --unset grep.patternType

branch j
sed 's/^- Old\.$/&\
- New./' CHANGELOG.md >c && mv c CHANGELOG.md
passes 'a new line under ## Unreleased'

branch k
sed 's/^- Released\.$/&\
- New./' CHANGELOG.md >c && mv c CHANGELOG.md
fails 'a line in a released section'

# After a release the top section is a version, until a pull request adds the heading back.
git switch --quiet main
sed 's/^## Unreleased$/## v0.1.1/' CHANGELOG.md >c && mv c CHANGELOG.md
git commit --quiet -am release
git update-ref refs/remotes/origin/main HEAD
branch l
sed 's/^- Old\.$/&\
- New./' CHANGELOG.md >c && mv c CHANGELOG.md
fails 'a line merged into the section just released'
branch m
sed 's/^## v0\.1\.1$/## Unreleased\
\
- New.\
\
&/' CHANGELOG.md >c && mv c CHANGELOG.md
passes 'a new ## Unreleased heading'
# why: a bad rebase brings back lines main has already released; they are not new.
branch o
sed 's/^## v0\.1\.1$/## Unreleased\
\
- Old.\
\
&/' CHANGELOG.md >c && mv c CHANGELOG.md
fails 'a released line back under ## Unreleased'

# CI checks the merge commit against its first parent.
branch n
printf -- '- New.\n' >changes/ENG-6.md
git add -A
git commit --quiet -m n
git switch --quiet main
echo '// main moved' >cmd/other.go
git add -A
git commit --quiet -m other
git merge --quiet --no-ff -m merge work
sh "$script" HEAD^1 >/dev/null || bad 'a merge commit against HEAD^1'
if sh "$script" HEAD^2 >/dev/null 2>&1; then bad 'the base argument is ignored'; fi

# errors runs the check with $2.. and expects exit code 2 or more, which the label does not excuse.
errors() {
    name=$1
    shift
    code=0
    sh "$script" "$@" >/dev/null 2>&1 || code=$?
    [ "$code" -ge 2 ] || bad "$name exited $code"
}
errors 'an unknown base' no-such-ref
errors 'an extra argument' HEAD^1 HEAD
[ -z "$(sh "$script" HEAD^2 2>/dev/null)" ] || bad 'the refusal goes to stdout'
git switch --quiet --orphan alone
git commit --quiet --allow-empty -m alone
errors 'a branch with no commit in common with main'

exit "$fail"
