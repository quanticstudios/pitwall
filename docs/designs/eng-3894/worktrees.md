# Worktrees: removeWorktree, deleteChat, worktreeSetup, cancelWorktreeSetup

ENG-3860. Refused at `internal/web/worktree.go:47`. The last served code
is `webRemoveWorktree` at `696b8738` and `webDeleteChat` with
`web_confirm.go` at `1c79e633`. Setup was served at `9f19495f`.

## removeWorktree

### Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| W1 | Removal trusted paths and git registration: a hand-made worktree under `.worktrees`, a symlink alias past the tab check, teardown before git refused the main checkout. Fixed on main by the ownership mark (`internal/gitstat/owned.go`) and canonical paths; kept as tests. | l3 review #1 |
| W2 | `force` with `removeBranch` dropped dirty files and the only branch on unpushed commits; a clean detached worktree lost its only ref. | l3 review #2 |
| W3 | Live removal went by workspace ID and read the path again before teardown; the removal call could use another path than the one checked. | l3 recheck #1, (a) |
| W4 | The token hashed metadata only: a same-size edit with its time restored passed. The last check compared HEAD only, and git picked the branch again, so a switch to another branch at the same commit passed. | l3 recheck2 #2, recheck3 #2 |
| W5 | Recovery missed commits: a same-named tag (fixed with full ref names), checkpoint and base refs that closing the tab deletes (fixed by excluding them). Kept as tests. | l3 recheck #1 new, recheck2 #1 |
| W6 | Teardown ran after the last checks and could change the tree before git removed it. Main never runs teardown for the web. | l3 recheck2 #3 |
| W7 | Pane protection read the cached `model.Pane.Cwd`, which lags the foreground process; a tab could enter during removal; an exited pane blocked removal (fixed). | l3 recheck3 #1, recheck2 #1, recheck3 #4 |
| W8 | Between pitwall's last check and git's removal, a pane can enter the tree or a file or the branch can change. This is the v0.6.0 refusal. | l3 recheck4, `worktree.go:61` |
| W9 | Orphan listing must not write: it pruned, then refreshed the index through `git status`, then wrote chat logs. Fixed on main. | l3 review #2, recheck (b), recheck2 #6 |

### Fix: move to trash, never delete at confirm time

W4 and W8 cannot be closed by checking harder: whatever pitwall checks,
the tree can change right after. So a web removal deletes nothing. It
moves the tree aside in one rename under a lock that tab creation also
takes, keeps every commit reachable, and leaves byte deletion to a local
sweeper days later. A change after the preview is then kept, not lost.

Preview (no `confirm`), as at `696b8738` with identities instead of paths:

- Resolve the owned tree (`ownedTree`) and open it with `pinned.Open` from
  the repo's trusted handle (B2): `<root>/.worktrees/<name>`.
- Report branch, HEAD, changed files, commits no other ref reaches
  (`Unreached`, full ref names, checkpoint and base refs excluded), users
  from live pane folders (below), and that teardown is skipped.
- The token (B6) binds: session ID, tab ID, the tree's `pinned.ID`, the
  admin folder's name, HEAD, the branch's full ref and its commit, and the
  options. No content hash.

Confirm, in this order:

1. Checkout lease (`leases.write` on the tree, `internal/daemon/lease.go`):
   no turn is admitted and no git write runs in the tree from here on. A
   running turn answers `busy`; with `force`, the daemon interrupts the
   chat's turn and waits for it to stop first.
2. `treeGate` (new, write side). Every tab creation, `moveWorkspace`,
   `start` with a folder, and pane spawn whose folder is under some
   `.worktrees` takes the read side. Under the write side: users are
   computed from each live pane's `Pane.Cwd()` (the foreground process's
   real folder, from `/proc` on Linux and `proc_pidinfo` on macOS), not the
   cached model field; exited panes are skipped; a live pane whose folder
   cannot be read counts as inside. Any user answers `conflict` (W7).
3. Still under the gate: `Lstat` `<name>` through the `.worktrees` handle;
   its identity must equal the token's (W3). Open or make `.worktrees/.trash`
   (exactly a folder), then rename `<name>` to `.trash/<name>-<random>`
   with B4. On Windows a process with its folder inside the tree makes the
   rename fail, which answers `conflict`. Release the gate: new tabs
   cannot enter a path that no longer exists.
4. Unix: read every live pane's folder again. One inside the trash path
   (a shell that `cd`ed in before step 2 and whose foreground changed)
   moves the tree back with a no-replace rename and answers `conflict`.
5. With `pinned.Command` in the trash folder: `git worktree repair .`
   (git's admin record now names the trash path), `git worktree lock
   --reason "pitwall: removed by a web client <time>"` (no prune drops it),
   and `git update-ref --no-deref HEAD <its current commit>` (HEAD stays a
   root for gc even if the branch goes).
6. Recovery ref: when `Unreached` reports commits, or `removeBranch` is
   set, `refs/pitwall/removed/<name>-<random>` at the trash HEAD
   (`KeepCommits`). If HEAD moved since the preview, the result says so;
   nothing is lost either way (W2, W4).
7. `removeBranch`: `git update-ref -d refs/heads/<branch> <token commit>`
   (B5). A moved or switched branch is kept and the result has
   `branchKept` with the reason (W4).
8. Close the tab, which archives the chat, and delete the base ref of a
   client tab, as at `696b8738`.

The result adds `trash` (the path), `recoveryRef`, `branchKept`, and
`purgeAfter`. Without `force`, a tree with changes still answers
`conflict`, as git would, so the meaning of `force` does not change.

Teardown never runs for a web removal (W6), and the sweeper does not run
it either.

### The trash sweeper

Local, with no client input. At daemon start and once a day, for each repo
with a trusted `RepoID`: open `.worktrees/.trash` through handles; for each
entry older than `[worktrees] trash_days` (default 7), make sure a recovery
ref holds its HEAD if nothing else does, delete git's admin folder for it
through `openAdmin` (`internal/gitstat/owned.go:103`), then
`Root.RemoveAll` the entry from the `.trash` handle. It never runs
`git worktree remove` or `prune` by path. The sidebar shows the trash and
can empty it now. A restore command is out of scope.

### Operating systems

- Linux and macOS: B4 renames; live folders from `Pane.Cwd()`. A build
  without cgo on macOS cannot read them (`cwd_nocgo.go`), so every live
  pane there counts as inside and removal answers `conflict`.
- Windows: the rename itself refuses a tree that is any process's folder.
  Step 4 is not needed.

### What stays refused

Teardown for web clients. Immediate deletion of the tree's bytes.

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestWebRemoveOwnedOnly` (kept): hand-made tree, symlink alias, main checkout | W1 | l3 review #1 |
| `TestWebRemoveForceKeepsContent`: force removal of a dirty tree; the files are in the trash and purged only after `trash_days` | W2 | l3 review #2 |
| `TestWebRemoveDetachedKeepsCommit`: recovery ref at a detached HEAD | W2 | l3 review #2 |
| `TestWebRemoveByIdentity`: between preview and confirm the tree is renamed and another owned tree made at its path; `conflict`, both intact | W3 | l3 recheck #1, (a) |
| `TestWebRemoveSameSizeEdit`: a same-size edit with its time restored after the preview; the edited bytes are in the trash | W4 | l3 recheck2 #2, recheck3 #2 |
| `TestWebRemoveBranchSwitchedSameCommit`: the tree switches to another branch at the same commit after the preview; the CAS keeps both branches | W4 | l3 recheck3 #2 |
| `TestWebRemoveTagShadow`, `TestWebRemoveCheckpointOnly` (kept) | W5 | l3 recheck #1, recheck2 #1 |
| `TestWebRemoveNoTeardown` (kept) | W6 | l3 recheck2 #3 |
| `TestWebRemoveLivePaneCwd`: a shell in another tab `cd`s into the tree after the preview while its cached `Cwd` still says elsewhere; `conflict`, tree in place | W7 | l3 recheck3 #1 |
| `TestWebRemoveTabDuringRemoval`: a tab creation for the tree races the confirm; either the tab wins and removal answers `conflict`, or removal wins and the tab fails | W7, W8 | l3 recheck2 #1 |
| `TestWebRemoveExitedPane` (kept) | W7 | l3 recheck3 #4 |
| `TestWebRemoveCwdAfterMove` (Unix): a hook moves a pane into the tree after the gate check; the tree is moved back | W8 | `worktree.go:61` |
| `TestWebRemoveCwdLocked` (Windows): a process with its folder in the tree makes the rename fail | W8 | `worktree.go:61` |
| `TestWebRemoveTrashLocked`: after removal `git worktree list` shows the trash path locked, and `git worktree prune` keeps it | step 5 | new |
| `TestTrashSweepByHandle`: `.trash` is swapped for a symlink before the sweep; nothing outside is removed | sweeper | new |
| `TestOrphansReadOnly` (kept): index, Git records and chat logs untouched | W9 | l3 recheck (b), recheck2 #6 |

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

### Fix: identity under the import lock

No hashing at all (D3, D5, D6). The thing to prove is "the folder I delete
is the one the preview showed", and the folder's identity proves that: an
import never edits an archive in place, it renames a new folder over it
(`importChat`, `eventlog.go:355`), so a replacement always has a new
identity.

- Every writer of `chats/<id>` and `chats/archive/<id>` takes `importMu`:
  `Import`, `ImportNew`, `Unarchive` already do, `Archive` starts to (D8).
- New `eventlog.Trash(root, id string, want pinned.ID) error`: under
  `importMu`, `Lstat` `archive/<id>` through the `chats/archive` handle;
  it must be exactly a folder with identity `want`; rename it with B4 to
  `archive/.trash-<id>-<random>`, a prefix import's cleanup never matches
  (D7). Release the lock, then `Root.RemoveAll` it through the archive
  handle. Any error before the rename leaves the archive as it was.
- Preview: an archived chat's token binds its folder's identity. A live
  chat's token binds its ID, its snapshot sequence and whether it is
  busy.
- Confirm on a live chat: on the chat loop, busy answers `busy` unless
  `force`, which interrupts the turn first (D1). The chat closes its log,
  takes its folder's identity, and archives it as usual. Then `Trash` with
  that identity. A legacy `import` landing between the two makes a new
  folder, so `Trash` answers `conflict` and the import's copy stays.
- Confirm on an archived chat: `Trash` with the token's identity (D2, D4).
- Legacy `archive` with `delete: true` keeps archiving only, as main
  documents.

Needs `git.write`.

### Operating systems

Windows refuses to rename a folder with an open file in it; an archived
chat has none, and a live one closes its log before the move, as
`Archive` already requires.

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestWebDeleteChatRunning`: busy answers `busy`; `force` interrupts, then deletes | D1 | l3 review #2 |
| `TestWebDeleteChatReplaced`: legacy `import` replaces the archive between preview and confirm; `conflict`, replacement kept | D2, D4 | l3 recheck #2, recheck4 High |
| `TestWebDeleteChatImportRace`: a hook inside `Trash`, before it takes `importMu`, starts an import of the same ID; the import's copy is never deleted, whichever goes first | D4 | l3 recheck4 High |
| `TestWebDeleteChatUnreadableReplacement`: the replacement's files are mode 000; `conflict` | D5 | l3 recheck4 new #1 |
| `TestWebDeleteChatSymlinkInside`: an archive holding a symlink to a file outside; the file survives | D6 | l3 recheck4 #2 |
| `TestWebDeleteChatArchiveIsSymlink`: `archive/<id>` is a symlink; refused | D6 | l3 recheck4 #2 |
| `TestImportCleanupSkipsTrash` | D7 | l3 recheck5 |
| `TestArchiveTakesImportLock`: archive and `ImportNew` of one ID in parallel never leave two folders | D8 | new |
| `TestLegacyArchiveDeleteArchives` (kept), with the live-state assertion | compat | l3 recheck #4, recheck5 Low |

## worktreeSetup and cancelWorktreeSetup

### Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| S1 | Approval checked command text the same client sent back; a machine-configured command such as `make setup` ran code from the branch with the daemon's environment. | l3 review #6 |
| S2 | The requester could return its own token; uncommitted changes to setup's inputs left it valid. | l3 recheck #6 |
| S3 | The token checked path and HEAD, then setup ran from a folder path that could change. | l3 recheck (e) |
| S4 | The state check missed ignored inputs and dirty submodules, and ran before progress delivery, which could block before the shell started. | l3 recheck2 #6 |
| S5 | Cancelling an active setup was untested. | l3 review, closing note |
| S6 | The schema promised a preview while the handler refused. | l3 recheck3 Low |

### Fix: the machine approves, the run is pinned

A token cannot fix S1 and S2: the client holding it is the one asking. So
the approval moves to the machine.

1. What runs: only the setup command for that repo, resolved by the daemon
   (`d.o.Worktrees`). A command from the repo's own `.pitwall/worktree.toml`
   (`SetupFromRepo`) runs only with the same local approval the sidebar
   asks for today. The client sends no command text.
2. Who approves: the daemon shows a form over the chat's tab in the local
   GUI (`internal/daemon/forms.go`) naming the command, the tree, its
   branch and HEAD, and the client that asked. Only the local user can
   press Run, or `pitwall approve <id>` on the local socket. Forms of this
   kind are flagged local-only; nothing on `/ws` can answer them (S1, S2).
   With no GUI attached the request waits up to 10 minutes, then answers
   `timeout`. The web client sees `worktreeSetupProgress` frames with
   `phase: "awaiting-approval"`.
3. What the approval binds: the tree's `pinned.ID`, HEAD, the command
   text, a content key of the tree (the tree id `git write-tree` gives for
   a private index built with `read-tree HEAD` and `add -A`, so tracked
   and untracked files count), and `git submodule status` (S2, S4).
4. Run: take the checkout lease for the tree for the whole run, so no turn
   is admitted and no git write runs there. Recompute the key under the
   lease; a difference answers `conflict`. Start the shell with
   `pinned.Command` in the tree's handle, never its path (S3), with the
   minimal environment `TestMinimalEnv` covers, in its own process group
   (Windows: job object). The check finishes before any frame is queued,
   and frames go through the deadline-aware queue, so a slow client
   cannot hold the shell back (S4).
5. Ignored files are not in the key. A change to one after approval is the
   same risk the sidebar's setup has today; the docs say so.
6. `cancelWorktreeSetup` names the setup's ID. Any `git.write` connection
   may cancel; it kills the process group or job and releases the lease
   (S5).

Both need `git.write`. The schema drops the preview wording (S6).

### Operating systems

Linux and macOS as above. Windows serves both once `childproc` has a job
object; until then they stay out of `welcome` there.

### What stays refused

Any setup a person at the machine did not approve.

### Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestWebSetupNeedsLocalApproval`: an echoed command or a client-made token never starts a shell | S1, S2 | l3 review #6, recheck #6 |
| `TestWebSetupFormLocalOnly`: the approval form cannot be answered from `/ws` | S2 | l3 recheck #6 |
| `TestWebSetupStaleAfterEdit`: a tracked edit, then an untracked file, after approval; `conflict`, no shell | S2 | l3 recheck #6 |
| `TestWebSetupDirSwap`: the tree's path becomes a symlink to another folder between approval and exec; the shell starts in the approved folder or not at all | S3 | l3 recheck (e) |
| `TestWebSetupSubmoduleDirty` | S4 | l3 recheck2 #6 |
| `TestWebSetupSlowClient`: a full progress queue does not delay the check or the shell's start | S4 | l3 recheck2 #6 |
| `TestWebSetupLeaseBlocksTurns`: a prompt sent during setup queues until it ends | S3 | new |
| `TestWebSetupCancel`: cancel kills a grandchild and frees the lease | S5 | l3 review |
| `TestMinimalEnv` (kept) | S1 | l3 review #6 |
| Schema example check: no preview promised | S6 | l3 recheck3 Low |
