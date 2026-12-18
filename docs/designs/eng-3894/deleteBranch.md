# Git: mergePR with deleteBranch, and gitCommit of new files

ENG-3859. `deleteBranch: true` is refused at
`internal/daemon/web_git.go:251`. A selective `gitCommit` that names a
file git does not have yet is refused at `internal/gitstat/commit.go:358`
("stage new files first"). The last code that served both is on
`eng-3859-git-write` up to `4f5db04e` (deletion) and `c41f4ff4` (new
files).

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

### Fix: delete by push with a lease, only after a confirmed merge

After `prWrite` merges as it does on main (`internal/daemon/web_git.go:227`),
with `--match-head-commit <expectedHead>`:

1. `auto: true` with `deleteBranch: true` stays `unsupported` (R7).
   Pitwall has nothing to wait on, and a later deletion would act on a
   branch nobody looked at.
2. Confirm the merge: `gh pr view <number> --repo <repo> --json
   state,headRefName,headRefOid,headRepository,headRepositoryOwner`. The
   state must be `MERGED` and `headRefOid` must equal `expectedHead`. An
   open pull request (queued) answers success with
   `branchKept: "queued"`; nothing is deleted (R2).
3. Find where the branch lives: `headRepositoryOwner/headRepository`,
   which is a fork's for a pull request from a fork. The remote to use is
   the one whose single push URL is that repository (compared after
   `RedactURL` and the canonical form `gitstat.RemoteURL` uses). None, or a
   remote with several push URLs, answers `branchKept` with the reason, as
   `Push` already refuses several (R4).
4. Refuse the default branch: `liveDefault` of that URL, `main` and
   `master`, as `Push` does.
5. Delete with a lease (README building block B5):
   `git push --porcelain <url> --force-with-lease=refs/heads/<branch>:<expectedHead> :refs/heads/<branch>`,
   through the existing write runner, so the guard sees this exact argv
   (R5), hooks are off, askpass is off and the command is bounded (R6).
   The server applies "delete if still at `expectedHead`" under its own ref
   lock (git's `t5533-push-cas.sh` covers this). `GIT_ALLOW_PROTOCOL` is
   the URL's transport, so `pushInsteadOf` cannot move it.
6. Read the outcome from `--porcelain`: `-` (deleted) is success; `!`
   with `stale info` or `fetch first` is `branchKept: "moved"`; anything
   else is `branchKept` with git's words, URL credentials cut. Never a
   substring match on an error text (R3).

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
| `TestDeleteBranchFork`: the head is in a fork; only the fork's remote is pushed to; with no remote for the fork, `branchKept` | R4 | l2 review #2 |
| `TestDeleteBranchErrorText`: a branch `fix-404` whose push fails with a text containing 404; not reported deleted | R3 | l2 recheck4 #5 |
| `TestDeleteBranchGuard`: a deny rule for `git push * :refs/heads/*` in a guarded tab refuses it | R5 | l2 review #2 |
| `TestDeleteBranchNoPrompt`: an askpass that would hang is never called | R6 | l2 review #6 |
| `TestDeleteBranchDefaultRefused`, `TestDeleteBranchManyPushURLs` | R4 | l2 review #4, recheck3 #4 |

## gitCommit of new files

### Threats

Every attempt that staged new files in the real index before the commit
lost staged content somewhere:

| # | Race or loss path | Review |
| --- | --- | --- |
| N1 | A separate `git add` updated the index before `git commit` refused, overwriting a partly staged file. | l2 recheck2 #6 |
| N2 | The rollback wrote a saved index without git's lock and erased another process's staging; it also fired when the commit had succeeded. | l2 recheck3 new #1 |
| N3 | A compare-then-`read-tree` rollback raced `git add`; `git commit` can fail after moving HEAD; the snapshot could include another writer's change; tree rollback dropped intent-to-add entries; a failed second snapshot left pitwall's staging; `read-tree` skipped the guard. | l2 recheck4 #2, new #1 to #4 |
| N4 | `git add -N` on a folder with a staged deletion, and on a file replaced by a folder, dropped staged blobs; a refused commit left stray intent-to-add entries; cleanup raced a concurrent stager. | l2 recheck5 #1 #2, recheck6 High, new #1 |
| N5 | A recreated file outside a real sparse cone passes the `S` tag check. Open on main. | l2 recheck6 Medium 3, recheck7 Medium 3 |
| N6 | A deadline can stop pitwall from reporting a commit git already made. | l2 recheck7 |

### Fix: hold git's own index lock, as `git commit` does

The losses came from pitwall writing the real index outside git's lock.
Git's protocol for the index is `index.lock`: a writer creates it with
`O_EXCL`, writes the new index into it, and renames it over `index`. Any
other git that wants to write the index fails with "index.lock exists"
while it is there; nothing is lost. Pitwall takes that lock for the whole
operation and changes the real index exactly once.

1. Preflight as on main (`knownFiles`, `CheckPaths`, blank message,
   expected branch), but a path may also be a new regular file that git
   does not ignore. Folders, conflicts, symlinked parents and sparse paths
   are refused before anything is written. For N5, when
   `core.sparseCheckout` is on, every path must pass
   `git sparse-checkout check-rules`; without that command (git older than
   2.41) a sparse checkout is refused.
2. Lock: resolve the worktree's git folder (`rev-parse --absolute-git-dir`),
   open it with `pinned.Open`, and create `index.lock` in it with `O_EXCL`
   through the handle. Exists: answer `busy`.
3. Copy the real index into a private file I1 by reading it through the
   same handle. With the lock held, no git can change it.
4. Commit without touching the real index. Private index I2:
   `read-tree HEAD`; `update-index --add --remove -- <paths>` (hashes the
   files on disk); `write-tree`; `commit-tree -p HEAD -F -` with the
   message on stdin; then `update-ref -m "commit: <subject>" HEAD <new>
   <old HEAD>`, which fails if HEAD moved. Each command runs through the
   write runner with its exact argv checked by the guard, hooks off.
5. New real index: from I2, read the exact entries of the paths
   (`ls-files -s -z`), and write them into I1 with
   `update-index --index-info`. The real index gets the blobs that were
   committed, not the files as they are now, and every other entry keeps
   its state: partly staged files, intent-to-add, skip-worktree.
6. Publish: write I1's bytes into the `index.lock` from step 2, sync, and
   rename it over `index` through the handle.
7. Any failure before `update-ref` removes the lock (only if its identity
   is the file from step 2) and leaves the real index and HEAD untouched
   (N1 to N4). A failure after `update-ref` reports the new HEAD with
   `indexStale: true` and the command to fix it
   (`git reset -q -- <paths>`); it never rolls back a commit that exists
   (N3, N6). A crash leaves `index.lock`, and git tells the user to remove
   it, as after any crashed git.

### Operating systems

The rename over `index` replaces the file on every OS, as git's own does
(`Root.Rename` on Windows uses replace semantics). Windows file locks only
make other writers fail sooner.

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestCommitNewFileRefusedKeepsIndex`: a partly staged file plus a new file; the commit is refused (locked branch); the index is byte-identical and the new file is still untracked | N1, N4 | l2 recheck2 #6, recheck5 #2 |
| `TestCommitConcurrentStager`: a hook runs `git add` on a selected path, then an unrelated path, during steps 3 to 6; it fails with the lock error, and after a retry its staging is all there | N2, N3, N4 | l2 recheck3 new #1, recheck4 new #1, recheck6 new #1 |
| `TestCommitFileChangedAfterHash`: a file is edited between steps 4 and 5; the index holds the committed blob and the edit stays unstaged | step 5 | new |
| `TestCommitKeepsIntentToAdd` | N3 | l2 recheck4 new #2 |
| `TestCommitStagedDeletionInFolder`, `TestCommitFileBecameFolder` | N4 | l2 recheck5 #1, recheck6 High |
| `TestCommitHeadMoved`: HEAD advances between steps 4 and the `update-ref`; refused, index untouched | N3 | l2 recheck4 #2 |
| `TestCommitSparseRecreated`: a real cone, a tracked file outside it recreated on disk; refused | N5 | l2 recheck6 Medium 3, recheck7 Medium 3 |
| `TestCommitDeadlineAfterRef`: the deadline fires after `update-ref`; the answer has the new HEAD | N6 | l2 recheck7 |
| `TestCommitGuardArgv`: a deny rule matching each plumbing command refuses before any write | N3 | l2 recheck4 new #4 |
| `TestCommitLockHeld`: an existing `index.lock` answers `busy` and is left alone | step 2 | new |
