# Git: mergePR with deleteBranch, and gitCommit of new files

ENG-3859. `deleteBranch: true` is refused at
`internal/daemon/web_git.go:251`; this file brings it back. A selective
`gitCommit` that names a file git does not have yet is refused at
`internal/gitstat/commit.go:358` ("stage new files first"); its design is
cut, below. The last code that served both is on `eng-3859-git-write` up
to `4f5db04e` (deletion) and `c41f4ff4` (new files). Revised after the
Opus review (db-1 to db-5, and nf-1 to nf-5, the cut) and the Sol review
(db-s1 to db-s9). Every finding of both is answered in
[Response to the reviews](#response-to-the-reviews).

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
with `--match-head-commit <expectedHead>`. A repeated request (Sol db-s2)
with `deleteBranch: true` first runs step 2's `gh pr view`: a pull
request already `MERGED` at `expectedHead` skips the merge, answers
`merged: true, alreadyMerged: true`, and goes on to step 3, so a deletion
that failed last time can be retried. Without `deleteBranch` nothing
changes from main.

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
   restore it from the merged pull request. This check is best effort
   (Sol db-s5): GitHub does not let a client delete a branch only if no
   pull request is based on it, and whether GitHub retargets or closes a
   stacked pull request after a deletion it did not make is GitHub's
   behaviour, not pitwall's. A `gh pr list` that fails, times out or
   gives JSON that does not parse keeps the branch: `branchKept: "could
   not check for pull requests based on it"`. Then `gh pr list --repo
   <repo> --head <branch> --state open --json number`, without the pull
   request being merged: another open pull request from the same branch,
   to another base, would close with the branch, so a non-empty list
   answers `branchKept: "head of open pull requests"` with their numbers,
   and a failed list `"could not check for pull requests from it"`.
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
   Built differently (step 3's Codex review): `GIT_ALLOW_PROTOCOL` does
   not stop an `insteadOf` or `pushInsteadOf` to another repository over
   the same transport, added after the push URL is read. So only the push
   URL is read from the tab's repo; the push and both `ls-remote` calls
   run through `PinnedGit` in an empty repo the daemon makes for them,
   where no repo config applies. A leased delete needs no objects.
7. Read the outcome from `--porcelain`'s status flag, never git's text
   (R3, Sol db-s6): `-` (deleted) is success. Anything else, a `!` line
   or a push that exits non-zero with no line for the ref (a transport
   failure), runs `git ls-remote --exit-code <url> refs/heads/<branch>`
   the same way and decides by what the remote says now, not by git's
   reason text, which can be translated:
   Only a line for exactly `refs/heads/<branch>` counts: git's pattern
   also matches the end of a longer ref, such as
   `refs/heads/archive/refs/heads/fix` for `fix`.
   - exit 2, or no such line: the branch is gone. GitHub deleted it first (R10,
     Opus db-4), or this push did and its answer was lost. `branchDeleted:
     true`.
   - a line at `expectedHead`: the push was refused for another reason.
     `branchKept` with git's words, URL credentials cut.
   - a line at another commit: `branchKept: "moved"`.
   - any other exit (network, credentials, timeout): `branchUnknown` with
     git's words.

The local branch stays; the checkout is on it.

### Result model (Sol db-s1)

The merge is the commit point (README B9). Once `gh` reports the pull
request `MERGED`, the answer is `ok` with `merged: true`, whatever
happens to the branch, and exactly one of:

| Field | Means |
| --- | --- |
| `branchDeleted: true` | the remote has no such branch now |
| `branchKept: "<why>"` | the branch is on the remote and pitwall did not delete it: `queued`, `fork`, `on in other tabs` (with names), `commits past the merged head` (with the count), `default branch`, `base of open pull requests` (with numbers), `head of open pull requests` (with numbers), `could not check for pull requests based on it`, `could not check for pull requests from it`, `moved`, `no single push URL`, `cancelled`, or git's own words |
| `branchUnknown: "<why>"` | the first `ls-remote`, the push or the follow-up `ls-remote` failed, or the request ended during the first, so pitwall cannot say; the person checks on GitHub or repeats the request |

A failure before the merge (`gh pr merge` refused, the head moved) is an
error, as on main, and nothing is deleted.

Cancellation (Sol db-s3). A cancel before the push starts (the
connection closes) answers `branchKept: "cancelled"` in the log and runs
nothing more; one during the first `ls-remote`, before pitwall knows
whether the remote has the branch, answers `branchUnknown`. Once the push has started it is not killed by the cancel:
it and its `ls-remote` run to their own 30 s deadline, so the remote's
state is always known to the daemon and logged, and a cancel never
leaves a delete half sent. A deadline hit is `branchUnknown`.

`gh` answers that do not parse, or lack a field step 2 needs, keep the
branch: `branchKept: "unexpected answer from gh"` (Sol db-s4).

The shared git runner (README build step 1: B3's git folder check, B7,
the job object) gets its own cross-family review before this step
enables deletion (Sol db-s7).

### Operating systems (Sol db-s8)

The server applies the same lease on every OS. What is local, and
differs:

| Concern | Linux and macOS | Windows |
| --- | --- | --- |
| Credentials | the person's git credential helper from global or system config (B7); `credential.interactive=never`; an ssh agent | Git Credential Manager from Git for Windows' system config, with `GCM_INTERACTIVE=never`; a missing credential answers `branchUnknown` or `branchKept` with git's words, never a window (the residual of clone's C3 applies) |
| Termination | `childproc.Bound` kills the process group at the deadline | the job object kills git, `ssh.exe`, `git-credential-manager.exe` and `gh.exe` |
| Output | parsing reads only porcelain flags, object IDs and `gh`'s JSON; git and gh run with `LC_ALL=C` and an empty `LANGUAGE`, so the words copied into `branchKept` are stable | the same; JSON from `gh` is UTF-8 |
| Finding the programs | `exec.LookPath("git")` and `"gh"` once at start from the daemon's `PATH` | the same; Go refuses a program found through the current folder (`exec.ErrDot`), so a `git.exe` the agent drops in its folder is never run |

Versions. Supported means tested: git 2.43 (the oldest the CI images
carry: Ubuntu 24.04 and the qs-ci lanes) up to the newest, and the `gh`
the CI images carry. The Linux job runs these tests on both ends. Every
flag used here is older than git 2.20, and an unknown flag makes git or
gh exit with a usage error, which lands in `branchKept` with their
words, so an older tool fails closed without a version check. The push
uses the person's git credentials, not `gh`'s token, so a person with
`gh` but no git credentials gets `branchKept` or `branchUnknown` with
git's reason.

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
| `TestDeleteBranchRetryAfterFailure`: the merge succeeds and the push fails (the remote refuses writes); the answer is `merged: true` with `branchKept`; after the remote allows writes, the same request answers `alreadyMerged: true, branchDeleted: true` | result | Sol db-s2 |
| `TestDeleteBranchLookupFailsVsEmpty`: `ls-remote` exits 2 (gone: `branchDeleted`) and exits 128 (network: `branchUnknown`) | result | Sol db-s6 |
| `TestDeleteBranchTransportDrop`: the fake remote drops the connection after receiving the push; `ls-remote` decides; the merge result is kept | result | Sol db-s3 |
| `TestDeleteBranchTimeout`: the push hangs past its deadline; `branchUnknown`, `merged: true`, no git left running | result | Sol db-s3 |
| `TestDeleteBranchCancel`: the connection closes before the push (`cancelled`, no push runs) and during it (the push finishes and is logged) | cancel | Sol db-s3 |
| `TestDeleteBranchBadGhJSON`: `gh pr view` and `gh pr list` give truncated JSON, then JSON without `headRefOid`; the branch is kept | result | Sol db-s4 |
| `TestDeleteBranchLocalized`: `LANG=de_DE.UTF-8` in the daemon's environment; the outcome is the same and the words in `branchKept` are English | output | Sol db-s6 |
| `TestDeleteBranchCredentialFails`, in each OS's gating job: a helper that fails, then one that hangs; `branchUnknown` or `branchKept` within the deadline, no prompt, no survivor | OS | Sol db-s8 |
| `TestDeleteBranchNoDotGit` (Windows): a `git.exe` in the tab's folder is never run | OS | Sol db-s8 |
| `TestCommitTwoStep` (new, next to `TestCommitKeepsIndex` and `TestCommitRefusesPaths` at `internal/gitstat/commit_test.go:233`, `:285`): `gitStage` of a new file, then `gitCommit` with `paths`, commits it and leaves the rest of the index | compat | Sol db-s9 |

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

## Response to the reviews

### Opus review (`eng-3894-opus-design-review.md`, at `37799600`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| db-1 | Fork branches | Closed, cut | Refused when the head repo is not the base repo; remote matching removed. |
| db-2 | Stacked pull requests | Closed | `gh pr list --base <branch> --state open`; non-empty keeps the branch. |
| db-3 | Option order | Closed | B5's order. |
| db-4 | Already deleted by GitHub | Closed | `ls-remote` after any non-success; absent means `branchDeleted: true`. |
| db-5 | X2 for the push | Closed | B7. |
| Platform: "None" | Opus found no OS-specific issue | Superseded; Sol picked | Credentials, termination, output and program lookup are local to each OS and part of the end-to-end feature, so they get a table and tests. |
| nf-1 to nf-4 | Deletions, index formats, crash lock, Windows retry | Moot | The design is cut. |
| nf-5 | Cut the new-files design | Cut | Removed; the two-step flow is already documented (`docs/web-protocol.md:2134`). |

### Sol review (`eng-3894-sol-design-review.md`, at `df2fd6ee`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| db-s1 | A complete result model for a merge that succeeds and a deletion that fails, transport failure, cancellation, an outcome nobody knows | Closed | "Result model": `branchDeleted`, `branchKept`, `branchUnknown`. |
| db-s2 | A repeated request returns a coherent result | Closed | An already-merged pull request at `expectedHead` skips the merge and retries the deletion. |
| db-s3 | Network interruption, timeout and cancellation keep the merge result | Closed | "Cancellation"; the push is never half killed. |
| db-s4 | A malformed or incomplete `gh` answer gives a conservative result | Closed | The branch is kept. |
| db-s5 | The stacked-PR policy is best effort, bound by GitHub's guarantees | Closed | Step 5 says so. |
| db-s6 | Tell a failed lookup from an empty one; stable reading of porcelain and localized messages | Closed | `ls-remote --exit-code`; no reason text is parsed; `LC_ALL=C`. |
| db-s7 | The shared git execution contract is reviewed before deletion is enabled | Closed | Build step 1 gets its own review first (README). |
| db-s8 | Native credential, termination, encoding and program lookup; supported git and gh versions | Closed; Sol picked over Opus | OS table and versions above. |
| db-s9 | Keep selective commit of new files cut, keep the two-step flow working | Agreed | `TestCommitTwoStep`. |
