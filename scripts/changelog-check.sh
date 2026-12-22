#!/bin/sh
# Fails when the commits on HEAD change cmd/ or internal/ without a changelog
# line. CI's changelog job and scripts/preflight.sh both run it.
#   sh scripts/changelog-check.sh         checks HEAD since it left main
#   sh scripts/changelog-check.sh BASE    checks HEAD against BASE
# Exits 1 only for a missing line, which CI's no-changelog label excuses, and
# 2 or more for anything else.
set -eu
cd "$(git rev-parse --show-toplevel)"

[ $# -le 1 ] || { echo 'usage: scripts/changelog-check.sh [base]' >&2; exit 2; }
if [ $# -gt 0 ]; then
    base=$(git rev-parse --verify "$1^{commit}")
else
    # why: in a fork's clone, origin/main is the fork's and can be old.
    main=origin/main
    git rev-parse -q --verify refs/remotes/upstream/main >/dev/null && main=upstream/main
    base=$(git merge-base "$main" HEAD) || { echo "HEAD has no commit in common with $main." >&2; exit 2; }
fi
# why: release.sh reads the same files, so a line it would miss does not count.
notes=':(glob)changes/*.md'

# why: release.yml ends the release notes at the next '## '.
if git grep -n -G '^## ' HEAD -- "$notes" >&2; then
    echo "A file under changes/ has a '## ' heading, which would cut the release notes short. Remove it." >&2
    exit 2
fi
code=0
git diff --quiet "$base" HEAD -- cmd internal || code=$?
case $code in
    0) echo 'No change under cmd/ or internal/.'; exit 0 ;;
    1) ;;
    *) exit 2 ;;
esac
added=$(git diff-tree -p -M -U0 "$base" HEAD -- "$notes" | grep '^+' | grep -v '^+++ ' | cut -c 2- | grep '[^[:space:]]' || true)
if [ -z "$added" ]; then
    tmp=$(mktemp) || exit 2
    trap 'rm -f "$tmp"' EXIT
    # why: all of it, so a released line a bad rebase brings back is not new.
    git show "$base:CHANGELOG.md" >"$tmp"
    added=$(git show HEAD:CHANGELOG.md | awk '/^## /{on = !n++ && $0 == "## Unreleased"; next} on' |
        grep -vxFf "$tmp" | grep '[^[:space:]]' || true)
fi
if [ -n "$added" ]; then
    printf 'New changelog lines:\n%s\n' "$added"
    exit 0
fi
echo "This changes cmd/ or internal/ without a changelog line: add changes/<ticket or slug>.md with a '- ' line, or ask a maintainer for the no-changelog label and re-run CI's changelog job." >&2
exit 1
