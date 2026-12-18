# ENG-3894: bringing back the refused web commands

Status: draft design, revised after the Opus review
(`~/handoffs/pitwall-reviews/eng-3894-opus-design-review.md`). The ticket
requires a review by both model families (Sol and Opus) before any code. A
Sol review of this revision runs next. Nothing here is built.

v0.6.0 answers these commands `unsupported` and leaves them out of
`welcome.capabilities`:

| Group | Commands | Refused at (main) | Design | Plan |
| --- | --- | --- | --- | --- |
| ENG-3861 workspace files | `fsListDir`, `fsReadFile`, `fsSearchContent`, `fsWriteFile` | `internal/web/projects.go:19` | [fs.md](fs.md) | build |
| ENG-3861 clone | `gitClone` | `internal/web/projects.go:19` | [clone.md](clone.md) | build |
| ENG-3860 worktrees | `removeWorktree`, `deleteChat` | `internal/web/worktree.go:47` | [worktrees.md](worktrees.md) | build |
| ENG-3860 worktrees | `worktreeSetup`, `cancelWorktreeSetup` | `internal/web/worktree.go:47` | [worktrees.md](worktrees.md#worktreesetup-and-cancelworktreesetup) | keep refused |
| ENG-3860 handoff | `exportHandoff` | `internal/web/worktree.go:47` | [handoff.md](handoff.md#exporthandoff) | build |
| ENG-3860 handoff | `applyHandoff` | `internal/web/worktree.go:47` | [handoff.md](handoff.md#applyhandoff) | keep refused |
| ENG-3859 git | `mergePR` with `deleteBranch` | `internal/daemon/web_git.go:251` | [deleteBranch.md](deleteBranch.md) | build |
| ENG-3859 git | `gitCommit` of new files | `internal/gitstat/commit.go:358` | [deleteBranch.md](deleteBranch.md#gitcommit-of-new-files-cut) | cut |

The reviews cited are in `~/handoffs/pitwall-reviews/`: `l2-*` for git,
`l3-*` for worktrees and handoff, `l4-*` for workspace files and clone.
"l3 recheck2 #3" means finding 3 of `l3-sol-recheck2.md`. "Opus X1" or
"Opus rw-3" means a finding of the Opus design review, numbered in
[Response to the Opus review](#response-to-the-opus-review). The last code
each earlier review saw is still in git: `eng-3861-pre-squash-l4` at
`bf0525bc` (workspace files and clone), `696b8738` (worktree removal with
tokens), `1c79e633` (deleteChat), `9f19495f` and `aca1eb98` (handoff), and
`2eb14c3e` (selective commit).

## Threat model

Two parties can be hostile, and pitwall must not let either reach past
what the local user gave it.

1. The web client. A paired phone or an Arke server on the tailnet. It may
   reach only what a tab the local user opened on this machine holds.
   Writes and destructive commands need the `git.write` scope, which only
   `pitwall web token --grant git.write` creates. A browser session and a
   paired phone never get it. A tab a web client or the phone made gives
   no trust of its own (B2).
2. The agent in a tab. It can rewrite anything in its folder at any moment,
   including swapping a folder for a symlink between two of pitwall's
   system calls, and including the folder's `.git` and its config. It may
   be guarded (deny list) or sandboxed to its folder. pitwall must not act
   as its deputy: no web command may let it read, write or delete
   anything outside what it could reach itself.

The local socket counts as the local user. An agent that can reach it
(`PITWALL_SOCKET` is in every pane's environment) can already start a
process outside any sandbox: `pitwall new <dir>` spawns a shell the daemon
owns, and `pitwall send` types into it. Refusing such a client trust for a
folder would close nothing it cannot do another way. So the guarantees in
these designs hold against the web client, and against an agent that
cannot reach the socket (a sandbox that denies `connect` to it). An agent
with socket access is out of this ticket's scope, as it is on main today
(`webRoots` trusts every tab, `internal/daemon/web_worktree.go:161`).

Every review round failed on the same pattern. Pitwall checked a path, then
acted on the path again, and the path meant something else by then. The
rule for this ticket, from the ticket itself, is that every authorization
decision is bound to an opened handle, or made under the same lock as the
destructive step. The building blocks below exist to make that the only
easy way to write these handlers. Where a design cannot bind a decision
that way, the gap is listed under [Accepted residuals](#accepted-residuals)
and needs the owner's sign-off before its step ships.

## Shared building blocks

### B1. Plain-path open and identities (`internal/pinned`)

`pinned.Open(abs string) (*os.Root, pinned.ID, error)` opens an absolute
path one element at a time from the volume root. Each element must be
exactly a directory (`Mode()&fs.ModeType == fs.ModeDir`, from `Lstat`
through the parent's handle), and the handle it opens must have the
identity it checked. That refuses symlinks on every OS, and junctions,
mount points and other reparse points on Windows, which Go reports as
irregular. The prior version is `OpenPlain` in `internal/web/fs.go` at
`bf0525bc`; it moves to its own package so `web`, `daemon` and `gitstat`
share one copy.

B1 never walks a path a person typed. It walks the resolved path B2
stored when the tab was trusted (Opus X6). A home folder behind a symlink
(Fedora Silverblue's `/home -> var/home`) is resolved once, at that
moment, and the stored path has no link left in it. A link that appears
later still fails the walk, so a swap fails closed.

On Linux every element but the last is opened with
`O_PATH|O_DIRECTORY|O_NOFOLLOW`, which needs only search permission, so a
repo behind a traverse-only folder is served (F10, Opus fs-3). The last
element is opened for reading as before. macOS and Windows open each
element normally; Windows grants traverse to everyone by default
(`SeChangeNotifyPrivilege`), and on macOS a traverse-only ancestor answers
`refused` with the permission reason.

`pinned.ID` is an identity that is not reused while pitwall can hold it
(Opus X3, X4):

| OS | ID |
| --- | --- |
| Linux | `(st_dev, st_ino, birth time)`, the birth time from `statx(STATX_BTIME)`. A file system that reports no birth time (NFS, some FUSE) cannot bind an ID: tokens, `RepoID` and clone records refuse there with that reason. |
| macOS | `(st_dev, st_ino, st_birthtimespec)`. APFS object IDs are not reused; the birth time covers HFS+. |
| Windows | `(volume serial, 128-bit file ID)` from `GetFileInformationByHandleEx(FileIdInfo)`. The 64-bit index from `GetFileInformationByHandle` is not unique on ReFS, which Dev Drive uses. `os.SameFile` uses the 64-bit form, so `pinned` does not use it. |

Comparisons use the ID, never a path. Chat archives do not use IDs at all
(B6).

### B2. Trusted repos, recorded by the daemon

Today the web handlers authorize by asking git for a path's repo top and
comparing paths (`webRoots`, `internal/daemon/web_worktree.go:161`). Each
comparison resolves a path again, which l4 recheck5 High #1 shows cannot
prove that git checked the folder pitwall opened.

New: `model.Workspace` gains a `Trust` record:

- `Path`, the tab's folder resolved once with `filepath.EvalSymlinks`;
- `RepoID`, the `pinned.ID` of that folder, a repo top;
- `GitDir`, the ID of the folder git's metadata lives in: `<top>/.git` for
  a main checkout; for a linked worktree, its admin folder
  (`<common>/worktrees/<id>`) and the common dir (Opus X1).

Who sets it (Opus X5). The daemon records an origin for every tab it
creates, from the listener the request came in on, never from a field the
client sends: `local` (GUI and CLI over the local socket), `web` (`/ws`),
`phone` (`/api/new`). `proto.ChatNew` and the tab-creation path carry it.

- A `local` tab gets `Trust` when its folder is a repo top.
- A tab the daemon makes as a worktree gets `Trust` only when its repo's
  common dir is already the `GitDir` of a trusted tab. A web `start` with
  `worktree: true` in a trusted repo therefore gets a trusted worktree,
  which gives it nothing the repo did not already give; in an untrusted
  repo it gets none.
- A `web` or `phone` tab gets none of its own. One whose folder is
  exactly a trusted tab's `RepoID` is served as that repo, which again
  adds nothing.
- An imported chat's folder never gets `Trust`, as `webRoots` already
  excludes it today.

Git projects (`d.st.Projects`) are not roots for the commands this ticket
brings back. All of them but `applyHandoff`, which stays refused, name a
session, not a folder. `webRoots` keeps serving today's commands as it
does on main; moving those to B2 is a separate ticket.

A web handler authorizes a folder by walking `Trust.Path` with B1 and
comparing the handle's ID with `RepoID`. No path is resolved a second
time.

Restart and upgrade (Opus X7). On start the daemon walks each stored
`Trust.Path` again. A different ID (the folder was replaced, a btrfs
subvolume or NFS mount came back with another device number, an overlayfs
copy-up changed a directory inode) drops `Trust`, and web commands answer
`refused` with "this tab is not trusted for web access since <reason>".
The sidebar's tab menu gets one item, "Allow web access", which takes the
tab's current folder through the same steps as a new `local` tab. It is
the only way to restore trust. Tabs from before the upgrade have no
`Trust` and are not backfilled: every command that reads `Trust` answers
`unsupported` on v0.6.x, so no web client loses anything it has today.
Backfilling at the first start would give these commands to tabs a web
client made, which X5 forbids. This is the proposed default; the owner
decides (see [Accepted residuals](#accepted-residuals)).

### B3. Pinned exec, and git's own folders

`pinned.Command(ctx, dir *os.File, name string, args ...string) *exec.Cmd`
starts a program whose first working folder is the folder `dir` holds,
whatever its path leads to by then.

- Unix (Linux and macOS): the child is `pitwall __exec-in` with `dir` as
  fd 3. The helper calls `fchdir(3)`, closes it and `execve`s the program.
  One code path, no `/proc` needed. It replaces the Linux-only
  `/proc/<pid>/fd/<n>` trick in `fs_pin_linux.go` at `bf0525bc`, which is
  why clone was refused on macOS (l4 recheck2 #4).
- Windows: `CreateProcess` takes only a path. The daemon keeps every
  element on the path open through B1's handles for the child's lifetime.
  Windows refuses to rename or delete a directory with an open handle (the
  `os.Root` caveat in Go's docs, and the reason l4 recheck2 Additional 3's
  swap test failed there), so the path cannot change under the child. A
  test asserts that the rename fails while the chain is held.

That pins the first folder only (Opus X1). Git turns it into absolute
strings (`set_git_work_tree` stores a realpath; `setup_work_tree` does
`chdir` to that string; `GIT_DIR` becomes a realpath string), and it
follows the folder's own `.git`, which the agent writes. So before every
git run in a tab's folder, `pinned.Git` (a wrapper over `pinned.Command`):

1. Opens `.git` through the root handle without following it. For a main
   checkout it must be exactly a folder whose ID is `Trust.GitDir`. For a
   linked worktree it must be a regular file with one link whose
   `gitdir:` line, walked with B1, reaches the recorded admin folder, and
   whose `commondir` reaches the recorded common dir. Anything else
   answers `refused` with "the repo's git folder is not the one this tab
   was trusted with".
2. Sets `GIT_DIR`, `GIT_COMMON_DIR` and `GIT_WORK_TREE` to the stored
   resolved paths. `GIT_WORK_TREE` overrides `core.worktree`, so a planted
   `core.worktree` has no effect. Sets `GIT_CEILING_DIRECTORIES` to the
   parent of the top, so no discovery climbs out.
3. After git exits, repeats step 1 for every command, and a different
   answer turns a success into `conflict` (for a read, nothing is sent to
   the client).

What is left is a swap of a git folder's path, and back, while one git
runs. Which commands accept that window, and why, is listed under
[Accepted residuals](#accepted-residuals). Where a design can write git's
files itself through handles instead (removal's admin files), it does.

Every git started this way keeps the runner's settings from
`internal/gitstat/guard.go`: hooks off, `core.fsmonitor=false`, no askpass,
`credential.interactive=never`, `childproc.Bound`, and the guard's deny
check on the exact argv, plus B7.

`childproc` gets a Windows job object, so killing a command kills its
descendants (today `group_other.go` does nothing). Clone needs it.

### B4. Move aside, then verify the moved object

A destructive web command never deletes by name. Under the lock every
writer of that object takes, it renames the object to a fresh private name
through directory handles, with a no-replace rename:

| OS | Call |
| --- | --- |
| Linux | `renameat2(RENAME_NOREPLACE)`; `EINVAL` or `ENOSYS` answers `unsupported`, as at `bf0525bc` |
| macOS | `renameatx_np(RENAME_EXCL)` |
| Windows | `SetFileInformationByHandle(FileRenameInfo)` on the source handle with `RootDirectory` set to the destination folder's handle and `ReplaceIfExists` false |

The identity of the moved object, read through the destination handle
after the rename, is the authority (Opus rw-3). There is no `Lstat`
before the rename to trust: a check before it would be check-then-act.
A mismatch with what the token or record expects moves it back with the
same no-replace rename, or to a recovery name when the old name is taken
again, and the command answers `conflict`. Bytes are deleted only through
`os.Root.RemoveAll` from a handle, which never follows a symlink.

On Windows, Defender and the search indexer hold short-lived handles that
make a rename fail with a sharing violation. B4 retries up to 5 times,
100 ms apart, before it answers `conflict` (Opus rw-8, dc-4).

### B5. Compare-and-swap for refs

A local ref is deleted with `git update-ref -d <ref> <expected>`. A remote
branch is deleted with a push that carries the expected value, options
before the URL:
`git push --porcelain --force-with-lease=<ref>:<expected> <url> :<ref>`.
Both fail cleanly when the ref moved.

### B6. Preview tokens

As at `696b8738` (`internal/daemon/web_confirm.go`): a destructive command
without `confirm` answers a preview and a single-use token that lasts two
minutes, kept in the daemon's memory. The token says a person saw the
preview. It is not a second approver, so it never authorizes running a
command. It binds IDs from B1, never paths or content hashes. Content
hashes were the source of l3 recheck2 #2, l3 recheck3 #2, l3 recheck4 #1
and #2.

Chats are the exception (Opus X3, dc-2, dc-5): an archived chat keeps its
folder's ID through `unarchive`, a turn and `archive`, all of them
renames. A chat's token binds a per-chat generation the daemon keeps in
memory and bumps, under `importMu`, in `Import`, `ImportNew`,
`Unarchive` and `Archive`. Tokens die with the daemon, so the counter
needs no persistence.

### B7. Git config the agent cannot change mid-run (Opus X2)

`gitstat`'s runner reads the repo's config (`readConfig`,
`internal/gitstat/guard.go:240`), derives overrides (`overridesFrom`,
`:391`), then starts git, which reads `.git/config` again. An agent that
adds a program-valued key between the two gets it run by the daemon.
`refuseRepoFilter` (`:185`) has the same gap. For every git these designs
start:

- The program-valued keys with fixed names are set on the command line on
  every run, from `git config --global`/`--system` only (never the repo):
  `core.sshCommand`, `core.askPass`, `core.gitProxy`,
  `core.alternateRefsCommand`, `core.hooksPath` (to an empty folder),
  `gpg.program`, `gpg.ssh.program`. A sandboxed agent cannot write the
  global or system files.
- `-c credential.helper=` resets the helper list, then each global and
  system helper is added back with `-c credential.helper=<value>`.
- Subsection keys (`filter.*`, `diff.*.textconv`, `diff.*.command`,
  `credential.<url>.helper`, `merge.*.driver`) cannot be reset by name.
  These designs use no command that runs them: no `add`, no `checkout`, no
  porcelain `diff`, no `update-index --refresh` (export hashes with
  `hash-object --no-filters`, fs search reads through handles). A push and
  a fetch read `credential.<url>.helper`; for those the runner scans the
  repo config again after git exits and, if a program-valued key appeared,
  answers `conflict` and logs it. That tripwire detects, it does not
  prevent.

`gitPush` on main has the same exposure; B7 fixes it in step 1 for every
caller of the runner.

## Accepted residuals

Each needs the owner's written acceptance before the step that carries it
ships. The Sol review should test whether any of them can be closed
instead.

| # | Residual | Steps | Why it is accepted |
| --- | --- | --- | --- |
| A1 | A swap of `<top>/.git` (main checkout) to another repo's git folder and back, inside one git run. | fs search (`ls-files`), export (`rev-parse`, `bundle create`, `write-tree`, `diff-tree`), branch deletion (`push`) | B3 checks before and after. fs search reopens every listed name through the handle, so another repo's names fail to open. Export and the push read only; a swap-and-back would have to land inside one run's reads, and the bytes go to a client that holds `git.write`. No design runs a git that writes outside the tab's own objects through that path. |
| A2 | The recovery ref and the branch CAS in removal run `update-ref` in the main checkout's git folder. | removal steps 5 and 6 | `update-ref` refuses a commit the redirected repo does not have, and `-d <ref> <expected>` refuses unless the other repo has that exact branch at that exact commit. A redirect fails instead of writing. |
| A3 | `fsSearchContent` listing memory: `ls-files --others` collects every untracked entry before it prints the first. | fs search | The search deadline (10 s) bounds it in time. On Linux the `__exec-in` helper sets `RLIMIT_AS` to 2 GiB for the listing, and on Windows the job object gets `JOB_OBJECT_LIMIT_PROCESS_MEMORY` of 2 GiB. macOS enforces neither; there the deadline is the only bound. |
| A4 | Removal moves a tree from under processes pitwall cannot see (an agent's tool subprocess, an editor, a dev server). Their writes land in the trash and are purged with it. | removal | Nothing is lost until the purge, the result says so, and the sidebar lists the trash. |
| A5 | No backfill of `Trust` on upgrade (B2). | all | Owner decision the review asked for. |
| A6 | `fsReadFile` refuses work-tree files with more than one hard link, which pnpm, Bazel and `cp -al` make. | fs | Serving them would serve any file an agent hard-links in (F11). |

## Build plan

One pull request per step, in this order. Each pull request gets the
cross-family review the ticket asks for, and its tests are the ones its
design file lists, plus the rows of the
[finding-to-test table](#finding-to-test-table) it closes.

1. Building blocks. `internal/pinned` (B1 `Open` with the ID of the
   table above, the Linux `O_PATH` walk, B3 `Command` and `Git` with the
   `__exec-in` helper, B4 `RenameNoReplace` with the Windows retry), the
   Windows job object in `childproc`, B2 `Trust` with origins, the restart
   check and the "Allow web access" item, B7 in `gitstat`'s runner. No
   command changes. Also fixes `c.cfg.Workspace` read off the chat loop
   in `chatRename` and `chatArchive` (`internal/daemon/chats.go:518`,
   `:532`, l4 recheck6 Medium 3), since F7's feed reads the same state.
2. `deleteChat` ([worktrees.md](worktrees.md#deletechat)): generation
   (B6), `Archive` under `importMu`, B4, the leftover sweep. Needs B4.
3. `deleteBranch` ([deleteBranch.md](deleteBranch.md)). Needs B3's git
   folder check and B7 for the push. Without the new-files design there is
   no other dependency on step 1 (Opus X8).
4. `fsListDir` and `fsReadFile`, then `fsSearchContent`, then
   `fsWriteFile` ([fs.md](fs.md)), and the phone's `GET /api/file` moved to
   the same gate. Needs B1, B2, B3.
5. `removeWorktree` and the trash sweeper
   ([worktrees.md](worktrees.md#removeworktree)). Needs B1 to B6.
6. `gitClone` ([clone.md](clone.md)). Linux and macOS first; Windows once
   the job object and the handle rename pass their tests. Needs B1 to B4
   and B7.
7. `exportHandoff` ([handoff.md](handoff.md#exporthandoff)). Needs B1 to
   B3 and B7.

Not in the plan: `worktreeSetup`, `cancelWorktreeSetup` and
`applyHandoff` stay refused; their files list exactly what has to change
before a design can come back for review. `gitCommit` of new files is cut:
the two-step flow (`gitStage`, then `gitCommit`) is already documented in
`docs/web-protocol.md:2134`.

Each command returns to `welcome.capabilities` only in the pull request
that serves it, and only on the operating systems its design clears. The
schema and `docs/web-protocol.md` change in the same pull request,
results tables included (Opus fs-4).

## Finding-to-test table

The tests for the building blocks, and where each Opus finding is tested.
The per-command race tests are in each design file's table.

| Finding | Test | Step |
| --- | --- | --- |
| Opus X1 (git folder redirect) | `TestPinnedGitDirFile` (`.git` replaced by a gitfile to another repo), `TestPinnedGitDirSymlink`, `TestPinnedCoreWorktree` (`core.worktree` to another tree has no effect), `TestPinnedGitDirSwappedDuringRun` (a hook swaps `.git` during the run; `conflict`) | 1 |
| Opus X1, per command | `TestFSGitDirRedirect`, `TestWebRemoveGitfileRedirect`, `TestExportGitDirRedirect`, `TestDeleteBranchGitDirRedirect` | 3 to 7 |
| Opus X2 (config check-then-act) | `TestGitConfigFixedKeys` (the repo sets `core.sshCommand` between the scan and the run; the program never runs), `TestGitCredentialHelperReset`, `TestGitConfigTripwire` (a `credential.<url>.helper` added during a push answers `conflict`) | 1 |
| Opus X2, export | `TestExportFilterAddedAfterCheck` | 7 |
| Opus X3 (ID reuse) | `TestPinnedIDBirthTime` (a fake stat source gives the same `(dev, ino)` with another birth time; not equal), `TestPinnedIDNoBirthTime` (binding refused), `TestRepoIDRecloneSameInode`, `TestWebDeleteChatIDReuse` | 1, 2 |
| Opus X4 (Windows IDs) | `TestPinnedIDFileIdInfo` (Windows: the ID is the 128-bit form); a manual run on a Dev Drive (ReFS) before Windows is cleared | 1 |
| Opus X5 (provenance) | `TestWebStartGivesNoTrust`, `TestPhoneNewGivesNoTrust`, `TestWebWorktreeInTrustedRepo`, `TestWebWorktreeInUntrustedRepo`, `TestProjectsAreNotRoots` | 1 |
| Opus X6 (strict walk) | `TestTrustResolvedOnce` (a tab under a symlinked home is trusted; a link added later on the stored path is refused), `TestFSAccountFolderSymlinked`; a manual run under a OneDrive Known Folder Move `Documents` before Windows is cleared | 1, 4 |
| Opus X7 (reboot, upgrade) | `TestRepoIDRestart`, `TestUpgradeNoBackfill`, `TestAllowWebAccessRestores` | 1 |
| Opus fs-3, F10 | `TestFSTraverseOnly` (Linux: served; macOS: `refused` with the reason) | 1, 4 |
| B4 Windows retry | `TestRenameRetrySharingViolation` (Windows: a handle held for 200 ms; the rename succeeds) | 1 |

## Response to the Opus review

Every finding of `eng-3894-opus-design-review.md`, numbered here in the
order the review gives them. "Closed" says how; "rejected" says why, with
the code; "kept refused" points at the list of what must change.

### Cross-cutting

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| X1 | B3 pins git's first folder only; a planted gitfile, `.git` symlink or `core.worktree` redirects git | Closed, with residuals A1 and A2 | B2 records `GitDir`; B3's `pinned.Git` checks `.git` before and after, sets `GIT_DIR`, `GIT_COMMON_DIR`, `GIT_WORK_TREE`, `GIT_CEILING_DIRECTORIES`. Removal writes the admin files itself (worktrees.md confirm step 4). The remaining windows are written down as A1 and A2. |
| X2 | The runner's config scan is check-then-act | Closed for fixed-name keys; avoided for subsection keys | B7. Export builds its index without `add` (handoff.md). The push keeps a tripwire, which detects only. |
| X3 | `(dev, ino)` is reused | Closed | B1's ID adds the birth time on Linux and macOS and refuses to bind without one. Chats use a generation (B6). |
| X4 | Windows needs the 128-bit file ID | Closed | B1's ID table. Manual ReFS run before Windows clearance. |
| X5 | B2 cannot tell who made a tab | Closed | Origins from the listener; `web` and `phone` tabs give no trust; daemon worktrees inherit only from a trusted repo. |
| X5a | The socket is in every pane; an agent can mint trust | Rejected as a fix, decision written | Threat model: an agent with the socket can already spawn a shell outside any sandbox (`pitwall new`, socket `chatNew` at `internal/daemon/chats.go:320`), so refusing it trust closes nothing. |
| X5b | `webRoots` trusts projects | Closed | Projects are not roots for these commands; all but the refused `applyHandoff` name a session (`docs/web-protocol.md:2293`, `:2310`, `:2504`). |
| X6 | B1's strictness breaks symlinked homes, OneDrive, dotfiles | Closed (Linux, macOS); manual check before Windows | B1 walks the path B2 resolved once. fs.md resolves account folders per request and protects the targets. |
| X7 | IDs change across reboots; upgrade has no `RepoID` | Closed, owner decision A5 | "Allow web access" restores trust; no backfill proposed, since every command reading `Trust` is refused on v0.6.x. |
| X8 | Build plan says step 3 needs nothing, but new-files commit used `pinned.Open` | Closed by the cut | Step 3 now names what it needs (B3's check, B7). |

### fs.md

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| fs-1 | Phone `GET /api/file` bypasses the gate (l4 recheck6 High #2) | Closed | fs.md: `/api/file` goes through `WorkspaceRoot`; `remote.Server.folder`'s `os.OpenRoot` and pin (`internal/remote/file.go:163`) go away. Tabs without `Trust` stop serving files to the phone; recorded in fs.md. Test `TestPhoneFileUsesGate`. |
| fs-2 | Untracked listing memory is bounded in time, not memory | Accepted in writing, A3 | Memory caps on Linux and Windows; deadline on macOS. |
| fs-3 | F10: `O_PATH` serves traverse-only ancestors | Closed on Linux | B1. |
| fs-4 | Schema results table must list home and ancestor refusals | Closed | fs.md "Schema". |
| fs-5 | `c.cfg.Workspace` read off the loop (l4 recheck6 Medium 3) | Closed | Build step 1 fixes `chats.go:518`, `:532`; F7's feed is a message from the loop; `-race` test. |
| fs-6 | X1 for search: say why it is safe, test it | Closed | fs.md states it; `TestFSGitDirRedirect` asserts no name outside the handle reaches a reply or an error text. |
| fs-7 | F6 identities recorded at save time go stale | Closed | The set keeps paths; IDs are computed per request. |
| fs-8 | `.git` checked at the root only | Closed | Git's `is_ntfs_dotgit`/`is_hfs_dotgit` rules on every element, every OS. |
| fs-9 | `fsWriteFile` can plant agent config that runs programs | Closed | Writes refuse `.claude/`, `.codex/`, `.gemini/`, `.pitwall/`, `.mcp.json`, `.envrc` at any depth. |
| fs-10 | Reuse `errLinked`; nlink > 1 refusals | Closed | Reuses `errLinked` (`internal/remote/file.go:30`); A6. |
| fs-11 | Windows reserved names | Closed | Element rules. |
| fs-12 | macOS normalization | Closed | Names compared after NFC. |

### clone.md

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| cl-1 | No SSH end-to-end test | Closed | `TestCloneSSHEndToEnd` with a fake `ssh` on `PATH`. |
| cl-2 | `EXDEV` across bind mounts with equal devices | Closed | `EXDEV` from the rename takes the copy path. |
| cl-3 | A crash leaves `.pitwall-clone-*` in the workspace | Closed | Recorded in state before the copy; removed at start by handle and ID; never by name alone. |
| cl-4 | `GIT_SSH_COMMAND` overrides the person's `core.sshCommand` | Closed; reasoning corrected | The person's global command gets `-o BatchMode=yes` appended. ssh takes the first value per option (`ssh_config(5)`), not the last as the review says, so a person's own `BatchMode=no` wins; the daemon's git has no terminal and the deadline kills it. |

### worktrees.md: removeWorktree

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| rw-1 | The ownership mark in `.git/worktrees/<id>` is forgeable (W1, l3 recheck7 #1 to #3) | Closed for web removal | The daemon keeps its own record of trees it made in its state folder, keyed by `pinned.ID`. The mark is a hint. The recheck7 Mediums stay open on main for local removal; listed under "outside". |
| rw-2 | W7 covers panes only | Closed by honest wording, A4 | Result text and docs. |
| rw-3 | `Lstat` before the rename is check-then-act | Closed | Dropped; B4's compare after the move is the authority. |
| rw-4 | Step 5's git in the trash follows a planted gitfile | Closed | X1 check, then pitwall writes `gitdir`, `locked` and `HEAD` in the admin folder through handles; no git runs in the trash. |
| rw-5 | Step 8's close can reach teardown | Closed | `killSession` runs `queueTaskCleanup` for a task tab (`internal/daemon/tabs.go:239`), whose cleanup runs teardown (`taskworktree.go:114`). Web removal calls `removeWorkspace` directly. `TestWebRemoveNoTeardownOnClose` uses a task tab. |
| rw-6 | `.trash` is visible inside the checkout | Closed | Stated; fs walks refuse `.worktrees/.trash` at the root. |
| rw-7 | Recovery refs never expire | Closed by decision | Kept until the person deletes them; the sidebar's trash view lists them. |
| rw-8 | Windows indexer handles | Closed | B4 retry. |
| rw-9 | Windows `Pane.Cwd()` is OSC 7 | Closed | No live-cwd check on Windows; the rename refuses. |
| rw-10 | macOS without cgo | No change | The review agrees with the design. |
| rw-11 | Cut `treeGate` | Cut | One live-cwd check under the checkout lease, then the rename. |
| rw-12 | Cut the move back | Cut | A pane that entered in the window works in the trash; the result lists it. |

### worktrees.md: deleteChat

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| dc-1 | X3 reuse after two imports | Closed | Generation (B6). |
| dc-2 | D9: unarchive, chat, archive keeps the ID | Closed | Generation (B6). |
| dc-3 | `archive/.trash-*` leaks after a crash | Closed | Swept at start through the archive handle. |
| dc-4 | Windows indexer handles | Closed | B4 retry. |
| dc-5 | Keep one of identity and generation | Cut | Identity dropped for chats. |

### worktrees.md: worktreeSetup and cancelWorktreeSetup

Kept refused. worktrees.md lists the changes.

| # | Finding | Outcome |
| --- | --- | --- |
| su-1 | Approval from the socket or phone keys is not a person | Precondition 1 |
| su-2 | Ignored inputs need the owner's acceptance | Precondition 4 |
| su-3 | `LoadWorktrees` reads by path (`internal/config/worktrees.go:134`) | Precondition 2 |
| su-4 | The approval key's `add -A` runs clean filters | Precondition 3 |
| su-5 | Pinning the shell is not the S3 fix | Recorded in worktrees.md |

### handoff.md

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| ex-1 | Export follows a redirected git folder | Closed, A1 | `pinned.Git`. |
| ex-2 | The filter refusal is check-then-act | Closed | The index is built with `hash-object --no-filters` from handle reads; the filter refusal is dropped for export. |
| ex-3 | A whole-history bundle hits the cap | Closed | The basis is the merge base with the upstream, else the default branch, as at `9f19495f`; with none, the answer is `ErrHandoffSize` with "push the branch first". The client sends nothing. |
| ap-1 to ap-6 | Path validation, reserved names, step 6 residual, X1, X2 refresh, normalization collisions | Kept refused | handoff.md "What would have to change". |
| ap-7 | Ship export alone | Done | Build plan. |

### deleteBranch.md

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| db-1 | Fork branches | Closed, cut | Refused when the head repo is not the base repo; remote matching removed. |
| db-2 | Stacked pull requests | Closed | `gh pr list --base <branch> --state open`; non-empty keeps the branch. |
| db-3 | Option order | Closed | B5's order. |
| db-4 | Already deleted by GitHub | Closed | A stale-info rejection is followed by `ls-remote`; absent means `branchDeleted: true`. |
| db-5 | X2 for the push | Closed | B7. |
| nf-1 to nf-4 | Deletions, index formats, crash lock, Windows retry | Moot | The design is cut. |
| nf-5 | Cut the new-files design | Cut | Removed. The review asks to document the two-step flow; it already is (`docs/web-protocol.md:2134`). |

### Outside these designs

| Item | Status |
| --- | --- |
| l3 recheck7 Mediums #1 to #3 (`internal/gitstat/owned.go`) | Open on main for local removal. Web removal no longer relies on the mark (rw-1). Needs its own ticket. |
| l3 recheck5 requirement 5 (transcript reducer) | Not part of these commands; not checked here. Needs its own check. |
| l4 recheck6 Medium 3 | Fixed in build step 1 (fs-5). |
| l4 recheck7 Mediums 1 and 2 | Not part of these commands; not checked here. Needs its own check. |
| Web `start` plus `send` gives a web client an agent in any folder | Pre-existing, noticed while closing X5. X5 closes the fs route only. Needs its own ticket. |
