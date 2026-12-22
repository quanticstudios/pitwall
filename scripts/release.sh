#!/bin/sh
# Cuts a release from main in two runs; see "To cut a release" in CHANGELOG.md.
set -eu

usage='usage: scripts/release.sh [--tag] [--dry-run] [version]'
dry=
tag=
version=
for arg in "$@"; do
    case "$arg" in
        --dry-run) dry=1 ;;
        --tag) tag=1 ;;
        -*) printf '%s\n' "$usage" >&2; exit 2 ;;
        *) version=$arg ;;
    esac
done

die() {
    printf 'release: %s\n' "$*" >&2
    exit 1
}
step() { printf '==> %s\n' "$*"; }
# run prints a command that changes something and runs it unless --dry-run.
run() {
    printf '+ %s\n' "$*"
    if [ -z "$dry" ]; then
        "$@"
    fi
}

root=$(git rev-parse --show-toplevel) || die 'not in a git repository'
cd "$root"

step 'Checking for a clean, up-to-date main'
branch=$(git symbolic-ref --short -q HEAD || true)
[ "$branch" = main ] || die "on ${branch:-a detached HEAD}, not main; run: git switch main"
# why: untracked files never reach the release commit, which stages CHANGELOG.md and tracked files under changes/ alone.
if ! git diff --quiet || ! git diff --cached --quiet; then
    die 'main has uncommitted changes; commit or stash them first'
fi
git fetch --quiet --tags origin
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] ||
    die 'main differs from origin/main; run: git pull --ff-only'

if [ -z "$version" ]; then
    # why: only the patch is guessed (v0.2.0 gives v0.2.1, v0.1.0-beta.18 gives v0.1.1); a new minor is passed by hand.
    latest=$(git tag --list 'v[0-9]*.[0-9]*.[0-9]*' --sort=-v:refname | head -n 1)
    base=${latest%%-*}
    n=${base##*.}
    case "$n" in
        '' | *[!0-9]*) die 'no vX.Y.Z tag to count from; pass the version' ;;
    esac
    version=${base%.*}.$((n + 1))
    step "Next version after ${latest:-no tags}: $version"
else
    step "Version: $version"
fi
case "$version" in
    v[0-9]*) ;;
    *) die "version $version does not start with v and a digit" ;;
esac
case "$version" in
    *[!A-Za-z0-9.+-]*) die "version $version has characters a tag should not" ;;
esac
# why: the fetch above brought every tag on origin, and a pushed tag can never move.
git rev-parse -q --verify "refs/tags/$version" >/dev/null &&
    die "tag $version already exists; pass the next version"

if [ -n "$tag" ]; then
    step "Finding the commit on origin/main that added '## $version'"
    re=$(printf '%s' "$version" | sed 's/[.+]/\\&/g')
    commit=$(git log --format=%H -G "^## $re\$" origin/main -- CHANGELOG.md | tail -n 1)
    if [ -z "$commit" ] || ! git show "$commit:CHANGELOG.md" | grep -qxF "## $version"; then
        die "no commit on main adds '## $version' to CHANGELOG.md; merge the release PR (gh pr view release-$version), run git pull --ff-only, then run this again"
    fi
    git log -1 --format='    %h %s' "$commit"
    step "Tagging $commit and pushing the tag (once: release tags are immutable)"
    run git tag -a "$version" -m "pitwall $version" "$commit"
    run git push origin "refs/tags/$version"
    step "Done. Watch the release build: gh run list --workflow release.yml"
    run sh "$root/scripts/apk-release.sh" --if-available "$version"
    exit 0
fi

step "Building '## $version' from '## Unreleased' and changes/"
grep -qxF "## $version" CHANGELOG.md && die "CHANGELOG.md already has '## $version'"
files=':(glob)changes/*.md'
# why: release.yml ends the release notes at the next '## '.
bad=$(git grep -n -G '^## ' -- "$files" || true)
[ -z "$bad" ] || die "a '## ' heading under changes/ would cut the release notes short; remove it: $bad"
skip=0
notes=
if [ "$(grep -m 1 '^## ' CHANGELOG.md || true)" = '## Unreleased' ]; then
    skip=1
    notes=$(awk '/^## /{n++; next} n==1' CHANGELOG.md)
fi
# why: git lists the files in byte order in every locale; awk ends a last line that has no newline.
added=$(git ls-files -z -- "$files" | xargs -0 awk NF)
[ -z "$added" ] || notes=${notes:+$notes
}$added
printf '%s' "$notes" | grep -q '[^[:space:]]' ||
    die "nothing to release: '## Unreleased' in CHANGELOG.md has no lines and changes/ has no notes"

pr=release-$version
run git switch --quiet -c "$pr"
if [ -z "$dry" ]; then
    {
        awk '/^## /{exit} {print}' CHANGELOG.md
        printf '## %s\n\n' "$version"
        printf '%s\n\n' "$notes" | awk 'NF {on=1} on'
        awk -v skip="$skip" '/^## /{n++} n>skip' CHANGELOG.md
    } >CHANGELOG.md.tmp
    mv CHANGELOG.md.tmp CHANGELOG.md
fi
run git add CHANGELOG.md
run git rm --quiet --ignore-unmatch -- "$files"
run git commit --quiet -m "Release $version"
run git push --quiet origin "$pr"
run gh pr create --base main --head "$pr" --title "Release $version" --body "Moves the lines under \`## Unreleased\` and the files in \`changes/\` to \`## $version\` in CHANGELOG.md. After this merges, \`sh scripts/release.sh --tag $version\` on an up-to-date main tags the merge commit and pushes the tag."
run git switch --quiet main
step "Next: merge the PR once CI passes, run git pull --ff-only, then: sh scripts/release.sh --tag $version"
