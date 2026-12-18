# Git: mergePR with deleteBranch, and gitCommit of new files

ENG-3859. `deleteBranch: true` is refused at
`internal/daemon/web_git.go:251`; this file brings it back. A selective
`gitCommit` that names a file git does not have yet is refused at
`internal/gitstat/commit.go:358` ("stage new files first"); its design is
cut, below. The last code that served both is on `eng-3859-git-write` up
to `4f5db04e` (deletion) and `c41f4ff4` (new files). Revised after the
Opus review: db-1 to db-5, and nf-1 to nf-5 (the cut).

## deleteBranch

### Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| R1 | GitHub's REST delete-ref endpoint takes no expected commit. Pitwall read the branch's commit, then deleted by name; a push in between was deleted with it. Git's own push protocol can delete under an exact lease. This is the v0.6.0 refusal. | l2 recheck4 #1, recheck5, recheck6 Low 4 |
| R2 | With a merge queue, `gh pr merge` exits 0 after only queueing the pull request, and pitwall deleted the head right away. | l2 recheck2 #1 |
| R3 | A lookup error containing `404`, for example on a branch named `fix-404`, counted as "already gone". | l2 recheck4 #5 |
| R4 | Writes could hit the wrong repository or branch; `deleteBranch` read the workspace branch separately from the merge. Fixed for the merge by `prWrite`; the deletion must reuse its pins. | l2 review #2, recheck2 |
| R5 | The guard saw approximated commands. | l2 review #2 |
| R6 | Inherited askpass and hanging helpers. | l2 review #6 |
| R7 | Auto-merge can merge later, after more pushes, with nothing for pitwall to wait on. | l2 recheck4, recheck5 caveat |
| R8 | A pull request from a fork: a maintainer with "allow edits from maintainers" can push there, so pitwall would delete a contributor's branch in their own repository. | Opus db-1 |
| R9 | Deleting a branch other open pull requests use as their base can close them, depending on whether GitHub retargets after a deletion it did not make. | Opus db-2 |
| R10 | GitHub's "automatically delete head branches" may delete first; the leased push is then rejected and was reported as "moved". | Opus db-4 |
| R11 | The push reads `core.sshCommand`, credential helpers and `url.*.pushInsteadOf` from a repo config the agent can change between the runner's scan and the push. | Opus db-5, X2 |

### Fix: delete by push with a lease, only after a confirmed merge

After `prWrite` merges as it does on main (`internal/daemon/web_git.go:227`),
with `--match-head-commit <expectedHead>`:

1. `auto: true` with `deleteBranch: true` stays `unsupported` (R7).
   Pitwall has nothing to wait on, and a later deletion would act on a
   branch nobody looked at.
2. Confirm the merge: `gh pr view <number> --repo <repo> --json
   state,headRefName,headRefOid,isCrossRepository`. The state must be
   `MERGED` and `headRefOid` must equal `expectedHead`. An open pull
   request (queued) answers success with `branchKept: "queued"`; nothing
   is deleted (R2).
3. Forks are refused (R8, Opus db-1): `isCrossRepository` true answers
   `branchKept: "fork"`. The branch lives in the base repository, which
   `prWrite` already pinned, so the remote is the one whose single push
   URL is that repository (compared after `RedactURL` and the canonical
   form `gitstat.RemoteURL` uses). None, or a remote with several push
   URLs, answers `branchKept` with the reason, as `Push` already refuses
   several (R4). The reviewed draft's lookup of a fork's remote is cut.
4. Refuse the default branch: `liveDefault` of that URL, `main` and
   `master`, as `Push` does.
5. Stacked pull requests (R9, Opus db-2): `gh pr list --repo <repo>
   --base <branch> --state open --json number`. A non-empty list answers
   `branchKept: "base of open pull requests"` with their numbers. A pull
   request opened after this check and before the push is a window of a
   second or two. It is accepted: the deletion still needs the branch at
   `expectedHead`, and the result names the branch so the person can
   restore it from the merged pull request.
6. Delete with a lease (README B5), options before the URL (Opus db-3):
   `git push --porcelain --force-with-lease=refs/heads/<branch>:<expectedHead> <url> :refs/heads/<branch>`,
   with `pinned.Git` (README B3) and B7 (R11), through the write runner,
   so the guard sees this exact argv (R5), hooks are off, askpass is off
   and the command is bounded (R6). The server applies "delete if still at
   `expectedHead`" under its own ref lock (git's `t5533-push-cas.sh`
   covers this). `GIT_ALLOW_PROTOCOL` is the URL's transport, and B7 sets
   the program-valued keys from global config, so neither
   `pushInsteadOf` nor a repo `core.sshCommand` can move or run anything.
   `pushInsteadOf` and `credential.<url>.helper` are subsection keys B7
   cannot reset by name; `GIT_ALLOW_PROTOCOL` makes the first harmless,
   and the second is caught by B7's tripwire after the push.
7. Read the outcome from `--porcelain`'s status flag, never git's text
   (R3): `-` (deleted) is success. `!` whose summary is `stale info` or
   `fetch first`: run `git ls-remote <url> refs/heads/<branch>` the same
   way. No line means GitHub deleted it first (R10, Opus db-4): answer
   `branchDeleted: true`. A line means it moved: `branchKept: "moved"`.
   Anything else is `branchKept` with git's words, URL credentials cut.

The local branch stays; the checkout is on it. The result is
`{branchDeleted: true}` or `{branchKept: "<why>"}`, and the merge itself
counts as done either way.

### Operating systems

None specific. The push uses the user's git credentials, not `gh`'s token,
so a user with `gh` but no git credentials gets `branchKept` with git's
reason.

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestDeleteBranchLeaseMoved`: against a local bare remote, the branch advances after the merge check; the push is rejected, the branch is intact, `branchKept: "moved"` | R1 | l2 recheck4 #1, recheck5, recheck6 Low 4 |
| `TestDeleteBranchQueued`: `gh pr merge` succeeds and the pull request is still open; no push runs | R2 | l2 recheck2 #1 |
| `TestDeleteBranchAuto`: `auto` with `deleteBranch` answers `unsupported` and runs no `gh` | R7 | l2 recheck4 caveat |
| `TestDeleteBranchForkRefused`: the pull request is cross-repository; no push runs, `branchKept: "fork"` | R8 | l2 review #2, Opus db-1 |
| `TestDeleteBranchStackedBase`: another open pull request has the branch as its base; no push runs, `branchKept` names it | R9 | Opus db-2 |
| `TestDeleteBranchAlreadyGone`: the bare remote's branch is deleted before the push; `branchDeleted: true` | R10 | Opus db-4 |
| `TestDeleteBranchRepoSSHCommand`: the repo config gains `core.sshCommand` before the push; it never runs | R11 | Opus db-5, X2 |
| `TestDeleteBranchGitDirRedirect`: `.git` is a gitfile to another repo; refused before the push | R11 | Opus X1 |
| `TestDeleteBranchErrorText`: a branch `fix-404` whose push fails with a text containing 404; not reported deleted | R3 | l2 recheck4 #5 |
| `TestDeleteBranchGuard`: a deny rule for `git push * :refs/heads/*` in a guarded tab refuses it | R5 | l2 review #2 |
| `TestDeleteBranchNoPrompt`: an askpass that would hang is never called | R6 | l2 review #6 |
| `TestDeleteBranchDefaultRefused`, `TestDeleteBranchManyPushURLs` | R4 | l2 review #4, recheck3 #4 |

## gitCommit of new files: cut

Cut after the Opus review (nf-5). The design reimplemented git's index
protocol (taking `index.lock` itself, copying and rewriting the index) to
save one round trip, and the review found three more ways it loses
state: a committed deletion stays in the real index (nf-1), split and
sparse indexes and the untracked-cache and fsmonitor extensions do not
survive a byte copy (nf-2), and a daemon killed mid-way leaves
`index.lock` behind (nf-3); Windows would also need git's rename retry
(nf-4). None of that is needed.

A web client commits a new file in two steps that main already serves:
`gitStage` with the new path (`internal/web/git.go:35`), then `gitCommit`
with `paths`, which commits through `git commit --only` and leaves the
rest of the index as it was (l2 recheck7's SHIP). The error on main
already says so ("stage new files first", `internal/gitstat/commit.go:358`),
and `docs/web-protocol.md:2134` already documents the flow, so no doc
change is needed. The selective `gitCommit` keeps refusing new files.
