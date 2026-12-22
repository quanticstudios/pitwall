# Worktrees: removeWorktree, deleteChat, worktreeSetup, cancelWorktreeSetup

ENG-3860. Refused at `internal/web/worktree.go:47`. The last served code
is `webRemoveWorktree` at `696b8738` and `webDeleteChat` with
`web_confirm.go` at `1c79e633`. Setup was served at `9f19495f`. Revised
after the Opus review (removal rw-1 to rw-12 with two cuts, deleteChat
dc-1 to dc-5, setup su-1 to su-5) and the Sol review (wt-s1 to wt-s11).
Every finding of both is answered in
[Response to the reviews](#response-to-the-reviews).

Removal and deleteChat are separate deliverables (Sol wt-s1): README
build steps 5 and 2, one pull request and one review each. Neither needs
the other's code.

## removeWorktree

### Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| W1 | Removal trusted paths and git registration: a hand-made worktree under `.worktrees`, a symlink alias past the tab check, teardown before git refused the main checkout. Main's fix, the ownership mark in `.git/worktrees/<id>/` (`internal/gitstat/owned.go`), is in a folder any agent in the repo can write, so an agent can forge it for a tree it made by hand. | l3 review #1, l3 recheck7 #1 to #3, Opus rw-1 |
| W2 | `force` with `removeBranch` dropped dirty files and the only branch on unpushed commits; a clean detached worktree lost its only ref. | l3 review #2 |
| W3 | Live removal went by workspace ID and read the path again before teardown; the removal call could use another path than the one checked. | l3 recheck #1, (a) |
| W4 | The token hashed metadata only: a same-size edit with its time restored passed. The last check compared HEAD only, and git picked the branch again, so a switch to another branch at the same commit passed. | l3 recheck2 #2, recheck3 #2 |
| W5 | Recovery missed commits: a same-named tag (fixed with full ref names), checkpoint and base refs that closing the tab deletes (fixed by excluding them). Kept as tests. | l3 recheck #1 new, recheck2 #1 |
| W6 | Teardown ran after the last checks and could change the tree before git removed it. Main never runs teardown for the web, but closing a task tab through `killSession` queues `queueTaskCleanup` (`internal/daemon/tabs.go:239`), which removes the worktree with teardown (`internal/daemon/taskworktree.go:114`). | l3 recheck2 #3, Opus rw-5 |
| W7 | Pane protection read the cached `model.Pane.Cwd`, which lags the foreground process; a tab could enter during removal; an exited pane blocked removal (fixed). `Pane.Cwd()` sees a pane's foreground leader and shell only (`internal/pane/pane_unix.go:156`), not an agent's tool subprocess, an editor or a dev server. | l3 recheck3 #1, recheck2 #1, recheck3 #4, Opus rw-2 |
| W8 | Between pitwall's last check and git's removal, a pane can enter the tree or a file or the branch can change. This is the v0.6.0 refusal. | l3 recheck4, `worktree.go:61` |
| W9 | Orphan listing must not write: it pruned, then refreshed the index through `git status`, then wrote chat logs. Fixed on main. | l3 review #2, recheck (b), recheck2 #6 |
| W10 | Git run in the moved tree follows the tree's `.git`; a planted gitfile sends `repair`, `lock` and `update-ref` to another repo. | Opus rw-4, X1 |

### Fix: move to trash, never delete at confirm time

W4 and W8 cannot be closed by checking harder: whatever pitwall checks,
the tree can change right after. So a web removal deletes nothing. It
moves the tree aside in one rename under the checkout lease, keeps every
commit reachable, and leaves byte deletion to a local sweeper days later.
A change after the preview is then kept, not lost.

Ownership (W1). The daemon keeps its own record of the trees it made, in
its state folder: for each, the tree's `pinned.ID`, its admin folder's ID
and name, and the common dir's ID. It writes the record when it makes the
tree (`worktree new`, a web `start` with `worktree: true`, a task run).
The mark in `.git/worktrees/<id>/` stays as a hint for local tools; web
removal never reads it. A tree with no record answers `refused` with "not
made by this pitwall", including trees made before the upgrade; local
removal still works for those.

Preview (no `confirm`), as at `696b8738` with identities instead of paths:

- Find the record whose tree is the tab's folder: walk the tab's
  `Trust.Path` (README B2) and match its ID against the records.
- Report branch, HEAD, changed files, commits no other ref reaches
  (`Unreached`, full ref names, checkpoint and base refs excluded), users
  from live pane folders (below), and that teardown is skipped.
- The token (B6) binds: session ID, tab ID, the tree's `pinned.ID`, the
  admin folder's ID, HEAD, the branch's full ref and its commit, and the
  options. No content hash.

Confirm, in this order:

1. Checkout lease (`leases.write` on the tree, `internal/daemon/lease.go`):
   no turn is admitted and no git write runs in the tree from here on. A
   running turn answers `busy`; with `force`, the daemon interrupts the
   chat's turn and waits for it to stop first.
2. Unix only, under the lease: users from each live pane's `Pane.Cwd()`
   (the foreground process's real folder, from `/proc` on Linux and
   `proc_pidinfo` on macOS), not the cached model field; exited panes are
   skipped; a live pane whose folder cannot be read counts as inside. Any
   user answers `conflict` (W7). A macOS build without cgo cannot read
   them (`cwd_nocgo.go`), so every live pane there counts as inside.
   Windows skips this step: `Pane.Cwd()` there is the shell's OSC 7 folder
   (`internal/pane/pane_windows.go:99`), not a process folder, and the
   rename in step 3 is what refuses (Opus rw-9).
3. Open or make `.worktrees/.trash` through the root handle (exactly a
   folder), then rename `<name>` to `.trash/<name>-<random>` with B4. The
   ID of the moved folder, read through the `.trash` handle, must equal
   the token's (W3); a mismatch moves it back and answers `conflict`. There
   is no `Lstat` before the rename: the compare after it is the authority
   (Opus rw-3). On Windows a process with its folder inside the tree makes
   the rename fail; B4 retries for indexer handles, then answers
   `conflict` (Opus rw-8). A tab created after the rename cannot enter a
   path that no longer exists.
4. Git's admin files, written by pitwall, not by git (W10, Opus rw-4).
   Open the moved tree's `.git` through the `.trash` handle: it must be a
   regular file with one link whose `gitdir:` line, walked with B1,
   reaches a folder with the record's admin ID. Anything else stops here
   with `conflict`; the tree stays in the trash. Then, through the admin
   folder's handle, each written as a temporary file created `O_EXCL` and
   renamed over the name: `gitdir` (the trash path's `.git`, which is what
   `git worktree repair` would write), `locked` ("pitwall: removed by a
   web client <time>", so no `prune` drops it), and `HEAD` (the commit
   HEAD resolves to now, detached, so it stays a root for gc even if the
   branch goes). No git runs in the trash folder. A repo with
   `extensions.refStorage=reftable` keeps worktree refs outside the `HEAD`
   file, so removal there answers `unsupported` before step 3.
5. Recovery ref: when `Unreached` reports commits, or `removeBranch` is
   set, `refs/pitwall/removed/<name>-<random>` at that HEAD (`KeepCommits`)
   with `pinned.Git` in the main checkout (README A2). If HEAD moved since
   the preview, the result says so; nothing is lost either way (W2, W4).
   Recovery refs are kept until the person deletes them: they cost a ref
   each, and the sidebar's trash view lists them with a delete action
   (Opus rw-7).
6. `removeBranch`: `git update-ref -d refs/heads/<branch> <token commit>`
   (B5, README A2). A moved or switched branch is kept and the result has
   `branchKept` with the reason (W4).
7. Close the tab with `removeWorkspace` under `d.mu`, which archives the
   chat, and delete the base ref of a client tab, as at `696b8738`. Never
   through `killSession`, whose task branch queues a cleanup with teardown
   (W6, Opus rw-5).

The result adds `trash` (the path), `recoveryRef`, `branchKept`,
`purgeAfter`, and `movedFrom`: panes whose folder, read again after the
rename, is now inside the trash (Unix). Its text says that processes
pitwall cannot see (an agent's tool subprocess, an editor, a dev server)
keep running in the moved tree, and that their writes land in the trash
and are purged with it (W7, README A4, Opus rw-2). Without `force`, a tree
with changes still answers `conflict`, as git would, so the meaning of
`force` does not change.

Teardown never runs for a web removal (W6), and the sweeper does not run
it either.

### The removal record and recovery (Sol wt-s2)

The daemon's record of the tree, in its state folder, is the authority
after a partial failure. Git's admin files, the trash folder and the
tab are brought in line with it, never the other way round. The record
is written with a temporary file and a rename, then flushed, at each
change of state:

| State | Written | Means |
| --- | --- | --- |
| `owned` | when the daemon makes the tree | the tree is at its name; web removal may preview it |
| `removing` | before step 3, with the trash name, the recovery ref name, the token's HEAD and branch commit | the rename may or may not have happened |
| `trashed` | after step 7 | the tree is in the trash; the sweeper owns it |
| `purging` | before the sweeper's first `RemoveAll` | bytes may be partly gone |

The rename in step 3 is the commit point (README B9). A failure before it
leaves `owned` and answers the error. A failure after it answers `ok`
with `warning` naming the step that did not finish, and the next start
finishes it.

At start, for each `removing` record:

- The trash name holds a folder with the record's tree ID: steps 4 to 7
  run again. Each is safe twice. Step 4 writes the same bytes. Step 5
  creates the recovery ref with `update-ref <ref> <commit> <zero id>`,
  and a ref already at that commit counts as done. Step 6's
  compare-and-delete finds the branch gone or moved and records
  `branchKept`. Step 7 finds the tab closed or closes it.
- The original name holds the tree's ID and the trash name is empty: the
  rename never happened. Back to `owned`.
- Neither: the record turns `lost`. The sidebar's trash view lists it
  with its last known names, and nothing is deleted.
- Either name cannot be opened (permission, a link, out of handles): the
  record stays `removing`, the log says why, and the next start looks
  again.

A `purging` record goes back to the sweeper, which runs `RemoveAll` again.

Concurrency (Sol wt-s5). Two confirms of one tree serialize on the
checkout lease; the second finds the token used (README B6) or the name
gone and answers `conflict`. Removals of two trees take two leases and
run in parallel; both may make `.trash`, and `Mkdir` with `EEXIST` falls
back to opening it, which must still be exactly a folder.

### Trash retention, visibility and disk use (Sol wt-s3)

- Retention. The record keeps the wall-clock time of the removal. The
  sweeper purges an entry once `now - removedAt >= trash_days`. A
  `removedAt` in the future (the clock went back) is set to now at the
  next sweep, so the entry gets its full `trash_days` from then. A clock
  set forward purges early. That is accepted: only the person sets the
  clock, and the recovery ref outlives the purge.
- Visibility. The removal result carries `trash`, `purgeAfter` and
  `recoveryRef`. The sidebar's trash view lists, per repo, each entry
  with its branch, removal time, purge date and size, the `lost` records,
  and the recovery refs, with "Empty now" and a delete action per ref.
- Disk use. The sweeper measures each entry once a day through handles,
  after checking it is the tree's ID, stopping at one million entries
  ("over 1,000,000 files"). A walk that cannot read part of the entry
  keeps the last good measure, and a `measuredAt` in the future does not
  postpone the next one. Trashed
  trees use disk until the purge; the trash view's total is the number
  to look at.
- A purge that fails part way leaves the record `purging`, and the entry
  is listed as "purge incomplete: <error>". The next sweep retries.

Cut after the Opus review: `treeGate`, the read-write lock every tab
creation, `moveWorkspace`, `start` and pane spawn took (Opus rw-11). It
matched folders by path string, so a spawn through an alias skipped it,
and with nothing deleted at confirm time it bought only a nicer error.
Also cut: the Unix step that moved the tree back when a pane entered
between the check and the rename (Opus rw-12). It was a second rename
racing new tabs at the old path. A pane that entered in that window works
in the trash, which `movedFrom` reports and which nothing deletes before
`trash_days`.

### The trash sweeper

Local, with no client input. At daemon start and once a day, for each
trusted repo (README B2): open `.worktrees/.trash` through handles; for
each entry older than `[worktrees] trash_days` (default 7) that has a
daemon record, make sure a recovery ref holds its HEAD if nothing else
does, open the admin folder from the common dir's handle and check its ID
against the record, `Root.RemoveAll` it, then `Root.RemoveAll` the entry
from the `.trash` handle, then drop the record. An entry without a record
is left alone. It never runs `git worktree remove` or `prune` by path.
The sidebar shows the trash and can empty it now. A restore command is
out of scope.

`.worktrees/.trash` is inside the main checkout. pitwall adds
`/.worktrees/` to `.git/info/exclude` when it makes a worktree
(`excludeWorktrees`, `internal/gitstat/gitstat.go:326`), so git, and the
search that uses git's listing, skip it; fs.md also refuses the name.
Indexers, build globs and agents in the main checkout that do not read
git's ignore rules will see trashed trees for `trash_days` (Opus rw-6).

### Operating systems

| OS | Tested in CI | Behaviour that differs |
| --- | --- | --- |
| Linux | ext4; B4 rename; live folders from `/proc` | A process that pitwall cannot see keeps its open files and its folder through the move (README A4). The move is not a purge: the bytes stay until the sweeper's `RemoveAll` (Sol wt-s6). |
| macOS | APFS; live folders from `proc_pidinfo` (cgo); and a `CGO_ENABLED=0` build in the gating job, where every live pane counts as inside (Opus rw-10, Sol wt-s7) | as Linux for open files |
| Windows | NTFS and ReFS; no live-folder step; the rename refuses a tree that is any process's folder | B4 tells a folder in use (retried, then `conflict` listing "in use by another program") from a permission error (`refused`, not retried) by which call fails; README B4 (Sol wt-s8) |

Removal enters `welcome.capabilities` on an OS once its row passes in a
gating job.

### What stays refused

Teardown for web clients. Immediate deletion of the tree's bytes. Removal
of trees without a daemon record, and in reftable repos.

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestWebRemoveOwnedOnly` (kept): hand-made tree, symlink alias, main checkout | W1 | l3 review #1 |
| `TestWebRemoveForgedMark`: an agent makes a tree by hand and writes the ownership mark, a symlinked mark, then an over-long one; `refused` every time | W1 | Opus rw-1, l3 recheck7 #1 to #3 |
| `TestWebRemoveForceKeepsContent`: force removal of a dirty tree; the files are in the trash and purged only after `trash_days` | W2 | l3 review #2 |
| `TestWebRemoveDetachedKeepsCommit`: recovery ref at a detached HEAD | W2 | l3 review #2 |
| `TestWebRemoveByIdentity`: between preview and confirm the tree is renamed and another owned tree made at its path; the moved folder's ID differs, it is moved back, `conflict`, both intact | W3 | l3 recheck #1, (a), Opus rw-3 |
| `TestWebRemoveSameSizeEdit`: a same-size edit with its time restored after the preview; the edited bytes are in the trash | W4 | l3 recheck2 #2, recheck3 #2 |
| `TestWebRemoveBranchSwitchedSameCommit`: the tree switches to another branch at the same commit after the preview; the CAS keeps both branches | W4 | l3 recheck3 #2 |
| `TestWebRemoveTagShadow`, `TestWebRemoveCheckpointOnly` (kept) | W5 | l3 recheck #1, recheck2 #1 |
| `TestWebRemoveNoTeardown` (kept) | W6 | l3 recheck2 #3 |
| `TestWebRemoveNoTeardownOnClose`: the tab is a task run's tab with a teardown command; removal never runs it and queues no task cleanup | W6 | Opus rw-5 |
| `TestWebRemoveLivePaneCwd`: a shell in another tab `cd`s into the tree after the preview while its cached `Cwd` still says elsewhere; `conflict`, tree in place | W7 | l3 recheck3 #1 |
| `TestWebRemoveTabDuringRemoval`: a tab creation for the tree races the confirm; it lands before step 2 (`conflict`), after step 3 (the tab fails: no such folder), or between (its pane is listed in `movedFrom`, the tree is in the trash) | W7, W8 | l3 recheck2 #1, Opus rw-11 |
| `TestWebRemoveExitedPane` (kept) | W7 | l3 recheck3 #4 |
| `TestWebRemoveCwdAfterCheck` (Unix): a hook moves a pane into the tree after step 2; the tree is in the trash and the pane is in `movedFrom` | W8 | `worktree.go:61`, Opus rw-12 |
| `TestWebRemoveCwdLocked` (Windows): a process with its folder in the tree makes the rename fail | W8 | `worktree.go:61` |
| `TestWebRemoveRenameRetryWindows`: a handle held for 200 ms; the rename succeeds on a retry | W8 | Opus rw-8 |
| `TestWebRemoveGitfileRedirect`: before step 4 the moved tree's `.git` is a gitfile to another repo, then a symlink; `conflict`, the other repo's files are byte-identical | W10 | Opus rw-4, X1 |
| `TestWebRemoveTrashLocked`: after removal `git worktree list` shows the trash path locked, and `git worktree prune` keeps it | step 4 | new |
| `TestWebRemoveReftableUnsupported` | step 4 | new |
| `TestTrashSweepByHandle`: `.trash` is swapped for a symlink before the sweep; nothing outside is removed | sweeper | new |
| `TestTrashSweepSkipsUnrecorded`: an agent-made entry in `.trash` survives the sweep | sweeper | Opus rw-1 |
| `TestTrashExcludedFromSearch` | sweeper | Opus rw-6 |
| `TestOrphansReadOnly` (kept): index, Git records and chat logs untouched | W9 | l3 recheck (b), recheck2 #6 |
| `TestWebRemoveRestartAt`: the daemon is killed after the record turns `removing`, after step 3, 4, 5, 6 and 7; the next start reaches `trashed` (or `owned` when step 3 had not run), and a second start changes nothing | record | Sol wt-s2, wt-s4 |
| `TestWebRemoveLostRecord`: a `removing` record whose tree is at neither name turns `lost`, is listed, and nothing is deleted | record | Sol wt-s2 |
| `TestWebRemoveSameTreeTwice`: two confirms with one token and with two tokens race; one moves the tree, the other answers `conflict` | concurrency | Sol wt-s5 |
| `TestWebRemoveTwoTrees`: two trees in one repo removed in parallel with no `.trash` yet; both land in the trash | concurrency | Sol wt-s5 |
| `TestWebRemoveTokenReuse`: a used token, then an expired one (fake clock); `conflict` both times, nothing moved | tokens | Sol wt-s4 |
| `TestTrashRetentionBoundary`: an entry one second short of `trash_days` stays, one at it is purged | retention | Sol wt-s4 |
| `TestTrashClockBack`: `removedAt` in the future is reset to now and the entry kept | retention | Sol wt-s4 |
| `TestTrashPurgeRetry`: `RemoveAll` fails on a mode 000 folder; the record stays `purging` and listed; after a `chmod` the next sweep removes it | retention | Sol wt-s4 |
| `TestWebRemoveNoCgoCountsInside` (macOS, `CGO_ENABLED=0`): any live pane makes removal answer `conflict` | OS | Sol wt-s7 |
| `TestRenameInUseVsDenied` (Windows): a process with its folder in the tree answers `conflict` after the retries; a tree whose ACL denies the daemon `DELETE` answers `refused` at once | OS | Sol wt-s8 |

## deleteChat

### Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| D1 | `archive` with `delete: true` closed and purged a running chat. | l3 review #2 |
| D2 | The token omitted the archive's identity. | l3 recheck #2 |
| D3 | Unstaged files and archives were fingerprinted by metadata, so a same-size edit passed. | l3 recheck2 #2, recheck3 #2 |
| D4 | The token was checked before the locks that guard archive changes; a concurrent legacy `import` replaced the archive and the delete removed the replacement. This is the v0.6.0 refusal. | l3 recheck4 High |
| D5 | The fingerprint ignored open, stat and read errors, so an unreadable replacement could match. | l3 recheck4 new #1 |
| D6 | Hashing was unbounded and its open could follow a symlink added after enumeration. | l3 recheck4 #2 |
| D7 | Import's crash cleanup removes reserved `.import-` and `.replaced-` names; a new name must not collide with those. | l3 recheck5 |
| D8 | `eventlog.Archive` (`internal/session/eventlog/eventlog.go:289`) does not take `importMu`, so the lock does not cover every writer of `archive/<id>`. | new |
| D9 | An archived chat keeps its folder's ID through `unarchive`, a turn and `archive`, all renames. Within the token's two minutes, another client or the local user unarchives it, chats, and archives it again; confirm then deletes turns the preview never showed. A legacy `import` frees the archive's inode, which a later import's staging folder can get back. | Opus dc-1, dc-2, X3 |
| D10 | A crash between the rename and `RemoveAll` leaves `archive/.trash-*`, which `Archived` skips, so it leaks. | Opus dc-3 |

### Fix: a generation under the import lock

No hashing (D3, D5, D6) and no folder identity (Opus dc-5: keep one, not
both). The thing to prove is "the archive I delete is the one the preview
showed". Every writer of `chats/<id>` and `chats/archive/<id>` takes
`importMu` (`Import`, `ImportNew`, `Unarchive` already do; `Archive`
starts to, D8), and each of them bumps a per-chat generation in the
daemon's memory while it holds it (README B6). Same generation under
`importMu` means no writer touched that chat since the preview (D2, D4,
D9).

- New `eventlog.Trash(root, id string, want uint64) error`: under
  `importMu`, compare the chat's generation with `want`; a difference
  answers `conflict`. Rename `archive/<id>` with B4 to
  `archive/.trash-<id>-<random>`, a prefix import's cleanup never matches
  (D7), and check through the archive handle that the moved entry is
  exactly a folder; anything else is moved back and answers `conflict`
  (D6). Release the lock, then `Root.RemoveAll` it through the archive
  handle. Any error before the rename leaves the archive as it was.
- Preview: an archived chat's token binds its generation, read under
  `importMu`. A live chat's token binds its ID, its snapshot sequence and
  whether it is busy.
- Confirm on a live chat: on the chat loop, busy answers `busy` unless
  `force`, which interrupts the turn first (D1). The chat closes its log
  and archives as usual; `Archive` returns the generation it set. Then
  `Trash` with that generation. A legacy `import` landing between the two
  bumps it, so `Trash` answers `conflict` and the import's copy stays.
- Confirm on an archived chat: `Trash` with the token's generation.
- Leftovers (D10): at start, under `importMu`, every `archive/.trash-*`
  entry is removed with `Root.RemoveAll` through the archive handle. Only
  `Trash` makes that prefix.
- Legacy `archive` with `delete: true` keeps archiving only, as main
  documents.

Generations on failure and repeats (Sol wt-s9). A writer bumps the
generation as soon as it holds `importMu`, before it writes, and the
bump stands whether the write then succeeds or fails. A failed import
can leave a half-made folder, and a counter that skipped failures would
let a token through over it. A bump that changed nothing costs the
client one more preview. `Trash` bumps too, so a confirm that moved an
entry back still invalidates every other token for that chat. A token
is used by its first confirm, whatever the outcome (README B6), and an
expired or used one answers `conflict`.

What the client sees (Sol wt-s10). The rename to `.trash-<id>-<random>`
is the commit point (README B9). Before it, a failure leaves the archive
where it was and listed as before. After it, the chat is gone from every
listing, since `Archived` skips dot names, and the answer is `ok`. If
`RemoveAll` then fails, the answer adds `warning`, "some of the chat's
files are left; the next start removes them", and the start-up sweep
does.

Needs `git.write`.

### Operating systems

Windows refuses to rename a folder with an open file in it; an archived
chat has none, and a live one closes its log before the move, as
`Archive` already requires. Indexer handles get B4's retry (Opus dc-4).

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestWebDeleteChatRunning`: busy answers `busy`; `force` interrupts, then deletes | D1 | l3 review #2 |
| `TestWebDeleteChatReplaced`: legacy `import` replaces the archive between preview and confirm; `conflict`, replacement kept | D2, D4 | l3 recheck #2, recheck4 High |
| `TestWebDeleteChatImportRace`: a hook inside `Trash`, before it takes `importMu`, starts an import of the same ID; the import's copy is never deleted, whichever goes first | D4 | l3 recheck4 High |
| `TestWebDeleteChatIDReuse`: two imports after the preview, the second's folder given the first archive's inode by a fake ID source; `conflict` | D9 | Opus dc-1, X3 |
| `TestWebDeleteChatUnarchivedAndBack`: unarchive, one turn, archive, then confirm; `conflict`, the new turn kept | D9 | Opus dc-2 |
| `TestWebDeleteChatUnreadableReplacement`: the replacement's files are mode 000; `conflict` | D5 | l3 recheck4 new #1 |
| `TestWebDeleteChatSymlinkInside`: an archive holding a symlink to a file outside; the file survives | D6 | l3 recheck4 #2 |
| `TestWebDeleteChatArchiveIsSymlink`: `archive/<id>` is a symlink; moved back, `conflict` | D6 | l3 recheck4 #2 |
| `TestImportCleanupSkipsTrash` | D7 | l3 recheck5 |
| `TestArchiveTakesImportLock`: archive and `ImportNew` of one ID in parallel never leave two folders | D8 | new |
| `TestTrashLeftoverSwept`: a `.trash-` entry from a simulated crash is gone after start; an `.import-` entry is left to import's cleanup | D10 | Opus dc-3 |
| `TestLegacyArchiveDeleteArchives` (kept), with the live-state assertion | compat | l3 recheck #4, recheck5 Low |
| `TestWebDeleteChatFailedImportBumps`: an import that fails part way after the preview; `conflict` | generation | Sol wt-s9 |
| `TestWebDeleteChatTokenReuse`: a used token, then an expired one; `conflict` | tokens | Sol wt-s9 |
| `TestWebDeleteChatRemoveFails`: `RemoveAll` fails after the rename; `ok` with `warning`, the chat absent from `Archived` and from the sidebar, and gone after the next start | visible state | Sol wt-s10 |
| `TestWebDeleteChatRestartAt`: killed after the rename and during `RemoveAll`; the next start leaves no trace and no listing | recovery | Sol wt-s4 |
| `TestWebDeleteChatConcurrent`: two confirms for one chat (one wins, one `conflict`) and for two chats (both delete) | concurrency | Sol wt-s5 |

## worktreeSetup and cancelWorktreeSetup

Status: kept refused (Opus review verdict). Both keep answering
`unsupported` and stay out of `welcome.capabilities`. The design below is
the one reviewed, with the review's corrections marked; it comes back for
review only after every item in
[What would have to change](#what-would-have-to-change) is done.

### Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| S1 | Approval checked command text the same client sent back; a machine-configured command such as `make setup` ran code from the branch with the daemon's environment. | l3 review #6 |
| S2 | The requester could return its own token; uncommitted changes to setup's inputs left it valid. | l3 recheck #6 |
| S3 | The token checked path and HEAD, then setup ran from a folder path that could change. | l3 recheck (e) |
| S4 | The state check missed ignored inputs and dirty submodules, and ran before progress delivery, which could block before the shell started. | l3 recheck2 #6 |
| S5 | Cancelling an active setup was untested. | l3 review, closing note |
| S6 | The schema promised a preview while the handler refused. | l3 recheck3 Low |
| S7 | A CLI approval (`pitwall approve <id>`) is reachable from every pane, and the phone can type it into a shell pane (`POST /api/key`, `/api/send`, `internal/remote/server.go:310`, `:338`). | Opus su-1 |
| S8 | `LoadWorktrees` reads `.pitwall/worktree.toml` with `os.ReadFile` on a path (`internal/config/worktrees.go:134`): a FIFO blocks the daemon goroutine, a symlink reads another file. | l3 recheck3 Medium, recheck5, Opus su-3 |
| S9 | The approval key's `add -A` runs clean filters, as the daemon, with the check-then-act of README B7. | Opus su-4, X2 |

### The reviewed design

1. What runs: only the setup command for that repo, resolved by the daemon
   (`d.o.Worktrees`). A command from the repo's own `.pitwall/worktree.toml`
   (`SetupFromRepo`) runs only with the same local approval the sidebar
   asks for today. The client sends no command text.
2. Who approves: the daemon shows a form over the chat's tab in the local
   GUI (`internal/daemon/forms.go`) naming the command, the tree, its
   branch and HEAD, and the client that asked. Only a click on Run in the
   GUI approves. The CLI form `pitwall approve <id>` from the reviewed
   draft is dropped (S7). Forms of this kind are flagged local-only;
   nothing on `/ws` can answer them (S1, S2). With no GUI attached the
   request waits up to 10 minutes, then answers `timeout`. The web client
   sees `worktreeSetupProgress` frames with `phase: "awaiting-approval"`.
3. What the approval binds: the tree's `pinned.ID`, HEAD, the command
   text, a content key of the tree, and `git submodule status` (S2, S4).
   The key is built the way export builds its index (handoff.md, "The
   index without filters"), not with `add -A` (S9).
4. Run: take the checkout lease for the tree for the whole run, so no turn
   is admitted and no git write runs there. Recompute the key under the
   lease; a difference answers `conflict`. Start the shell with
   `pinned.Command` in the tree's handle (S3), with the minimal environment
   `TestMinimalEnv` covers, in its own process group (Windows: job
   object). The check finishes before any frame is queued, and frames go
   through the deadline-aware queue, so a slow client cannot hold the
   shell back (S4). Pinning the shell's folder is cheap and kept, but it
   is not the control for S3: setup runs code by design, and the control
   is the person's approval (Opus su-5).
5. `cancelWorktreeSetup` names the setup's ID. Any `git.write` connection
   may cancel; it kills the process group or job and releases the lease
   (S5). The review agrees this is fine once approval is GUI-only.

Both need `git.write`. The schema drops the preview wording (S6).

### What would have to change

Before this design comes back for review:

1. GUI-only approval that a socket client cannot answer (S7, Opus su-1).
   Today the GUI and the CLI reach the daemon over the same socket with
   the same handshake, so a program a pane runs, or one the phone types
   into a shell pane, can connect as a GUI and press Run. Either the
   daemon gets a way to tell the GUI's own connection from any other
   socket client (a design of its own), or the owner accepts in writing
   that a socket holder may approve, on the README's ground that a socket
   holder already counts as the local user. Tests:
   `TestWebSetupNotApprovableFromSocket`,
   `TestWebSetupNotApprovableFromPhoneKeys` (the phone types the old
   approve command and a GUI-handshake script into a shell pane; setup
   does not start).
2. `LoadWorktrees` reads the repo file through the tree's handle (S8, Opus
   su-3): exactly a regular file with one link, opened with
   `O_NONBLOCK`, at most 64 KiB. Parse errors reach the client as "the
   repo's worktree.toml does not parse", never the file's text. Test:
   `TestWebSetupConfigFIFO`, `TestWebSetupConfigSymlink`.
3. The approval key without filters (S9, Opus su-4), shared with export,
   so it lands after build step 7, and `pinned.Git` (README B3) for every
   git in the tree.
4. The owner accepts in writing that ignored files are outside the key
   (S4, Opus su-2). A change to an ignored file after approval is the same
   risk the sidebar's setup has today. The alternative is to include
   ignored files under a size cap, which the owner can pick instead.
5. README build step 1 (B2 origins, B3, B7) is merged.

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestWebSetupNeedsLocalApproval`: an echoed command or a client-made token never starts a shell | S1, S2 | l3 review #6, recheck #6 |
| `TestWebSetupFormLocalOnly`: the approval form cannot be answered from `/ws` | S2 | l3 recheck #6 |
| `TestWebSetupNotApprovableFromSocket`, `TestWebSetupNotApprovableFromPhoneKeys` | S7 | Opus su-1 |
| `TestWebSetupStaleAfterEdit`: a tracked edit, then an untracked file, after approval; `conflict`, no shell | S2 | l3 recheck #6 |
| `TestWebSetupDirSwap`: the tree's path becomes a symlink to another folder between approval and exec; the shell starts in the approved folder or not at all | S3 | l3 recheck (e) |
| `TestWebSetupSubmoduleDirty` | S4 | l3 recheck2 #6 |
| `TestWebSetupSlowClient`: a full progress queue does not delay the check or the shell's start | S4 | l3 recheck2 #6 |
| `TestWebSetupLeaseBlocksTurns`: a prompt sent during setup queues until it ends | S3 | new |
| `TestWebSetupCancel`: cancel kills a grandchild and frees the lease | S5 | l3 review |
| `TestWebSetupConfigFIFO`, `TestWebSetupConfigSymlink` | S8 | Opus su-3 |
| `TestWebSetupKeyNoFilters`: a clean filter added after the approval never runs | S9 | Opus su-4 |
| `TestMinimalEnv` (kept) | S1 | l3 review #6 |
| Schema example check: no preview promised | S6 | l3 recheck3 Low |
| `TestRefusedCommandsAbsent`, in the gating job of every OS: `worktreeSetup` and `cancelWorktreeSetup` are absent from `welcome.capabilities` and answer `unsupported` | refused | Sol wt-s1 |

## Response to the reviews

### Opus review (`eng-3894-opus-design-review.md`, at `37799600`)

removeWorktree:

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| rw-1 | The ownership mark in `.git/worktrees/<id>` is forgeable (W1, l3 recheck7 #1 to #3) | Closed for web removal | The daemon's own record, keyed by `pinned.ID`. The mark is a hint. The recheck7 Mediums stay open on main for local removal (README "Outside these designs"). |
| rw-2 | W7 covers panes only | Closed by honest wording, README A4 | Result text and docs. |
| rw-3 | `Lstat` before the rename is check-then-act | Closed | Dropped; B4's compare after the move is the authority. |
| rw-4 | Git in the trash follows a planted gitfile | Closed | Step 4: X1 check, then pitwall writes `gitdir`, `locked` and `HEAD` through handles; no git runs in the trash. |
| rw-5 | Closing the tab can reach teardown | Closed | `removeWorkspace`, never `killSession`; `TestWebRemoveNoTeardownOnClose`. |
| rw-6 | `.trash` is visible inside the checkout | Closed | Stated; fs refuses `.worktrees/.trash`. |
| rw-7 | Recovery refs never expire | Closed by decision | Kept until the person deletes them from the trash view. |
| rw-8 | Windows indexer handles | Closed | B4 retry. |
| rw-9 | Windows `Pane.Cwd()` is OSC 7 | Closed | No live-folder step on Windows; the rename refuses. |
| rw-10 | macOS without cgo | No change; now tested | `TestWebRemoveNoCgoCountsInside`. |
| rw-11 | Cut `treeGate` | Cut | One live-folder check under the lease, then the rename. |
| rw-12 | Cut the move back | Cut | A pane that entered in the window works in the trash; `movedFrom` lists it. |

deleteChat:

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| dc-1 | X3 reuse after two imports | Closed | Generation (README B6). |
| dc-2 | D9: unarchive, chat, archive keeps the ID | Closed | Generation. |
| dc-3 | `archive/.trash-*` leaks after a crash | Closed | Swept at start through the archive handle. |
| dc-4 | Windows indexer handles | Closed | B4 retry. |
| dc-5 | Keep one of identity and generation | Cut | Identity dropped for chats. |

worktreeSetup and cancelWorktreeSetup (kept refused):

| # | Finding | Outcome |
| --- | --- | --- |
| su-1 | Approval from the socket or phone keys is not a person | Precondition 1 |
| su-2 | Ignored inputs need the owner's acceptance | Precondition 4 |
| su-3 | `LoadWorktrees` reads by path (`internal/config/worktrees.go:134`) | Precondition 2 |
| su-4 | The approval key's `add -A` runs clean filters | Precondition 3 |
| su-5 | Pinning the shell is not the S3 fix | Recorded in "The reviewed design", item 4 |

### Sol review (`eng-3894-sol-design-review.md`, at `df2fd6ee`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| wt-s1 | Review removal and deleteChat as separate deliverables; keep setup and cancel refused | Closed | Separate build steps and pull requests; `TestRefusedCommandsAbsent` on every OS. |
| wt-s2 | A transaction and recovery contract for removal: which state is authoritative after a partial failure | Closed | "The removal record and recovery": the daemon's record is the authority. |
| wt-s3 | Trash retention, visibility and disk use clear to the user | Closed | "Trash retention, visibility and disk use". |
| wt-s4 | Tests: restart at each checkpoint, used and expired tokens, retention boundaries, clock changes, purge retry | Closed | The tests above. |
| wt-s5 | Concurrent requests for one object and for independent ones | Closed | "Concurrency"; `TestWebRemoveSameTreeTwice`, `TestWebRemoveTwoTrees`, `TestWebDeleteChatConcurrent`. |
| wt-s6 | Linux and macOS: open files outlive a move; keep move and purge distinct | Closed | OS table and README A4. |
| wt-s7 | macOS: test the no-cgo behaviour on its own | Closed | `TestWebRemoveNoCgoCountsInside` in the gating job. |
| wt-s8 | Windows: native tests for sharing; tell transient sharing failures from permission errors | Closed | README B4; `TestRenameInUseVsDenied`. |
| wt-s9 | Say how generations move on failed operations and repeated requests | Closed | "Generations on failure and repeats". |
| wt-s10 | A failed archive deletion leaves coherent visible state | Closed | "What the client sees"; `TestWebDeleteChatRemoveFails`. |
| wt-s11 | Keep recoverable trash even with `treeGate` cut; prefer the generation to folder identity for archived chats | Agreed | No change. Both reviews agree here. |
