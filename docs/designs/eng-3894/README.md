# ENG-3894: bringing back the refused web commands

Status: draft design, round 2. Round 1 answered the Opus review
(`~/handoffs/pitwall-reviews/eng-3894-opus-design-review.md`, of
`37799600`). Round 2 answers the Sol review
(`~/handoffs/pitwall-reviews/eng-3894-sol-design-review.md`, of
`df2fd6ee`) and moves each file's answers to the Opus review into that
file. The ticket requires a review by both model families before any
code. Nothing here is built.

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

## Review status

| Command | Opus verdict | Sol verdict | Status after round 2 |
| --- | --- | --- | --- |
| Building blocks B1 to B9 (build step 1) | cross-cutting X1 to X8 | prerequisites, to be reviewed on their own | Built (step 1, PR TBD). Every refused command still answers `unsupported`. Not yet run: the Windows and macOS tests on their own OS, and a ReFS Dev Drive job (`PITWALL_TEST_REFS`). Its own cross-family review comes before any command step. |
| `fsListDir`, `fsReadFile`, `fsSearchContent`, `fsWriteFile` | BUILD AFTER FIXES | BUILD AFTER FIXES | Built (step 4, PR TBD): served on Linux; the phone's `/api/file` passes the same gate. macOS (tracked files only in search) waits on its case-sensitive APFS job; Windows on one OneDrive run. Needs A6. |
| `gitClone` | BUILD AFTER FIXES | BUILD AFTER FIXES | Answered in [clone.md](clone.md#response-to-the-reviews). Build step 6, per OS as its row passes. |
| `removeWorktree` and the trash sweeper | BUILD AFTER FIXES, with cuts | BUILD AFTER FIXES | Built on Linux (step 5, PR TBD); macOS and Windows still answer `unsupported`. The sweeper measures each trashed tree once a day into its record. Not built yet: the sidebar's trash view (entries, `lost` records, Empty now, deleting recovery refs) and `[worktrees] trash_days` (fixed at 7; it will be read from config.toml only, never a repo's worktree.toml). A2, A4, A7 accepted. |
| `deleteChat` | BUILD AFTER FIXES | BUILD AFTER FIXES | Built (step 2, PR TBD). In `welcome.capabilities` for a `git.write` connection on every OS: its tests run in the gating Linux, macOS (`other`) and Windows (`windows-test`) jobs, and passed there on PR #823. `TestWebDeleteChatUnreadableReplacement`, `TestWebDeleteChatFailedImportBumps` and `TestWebDeleteChatRemoveFails` make their failures with Unix permissions, so they skip on Windows. |
| `worktreeSetup`, `cancelWorktreeSetup` | KEEP REFUSED | keep refused | Kept refused. |
| `exportHandoff` | BUILD AFTER FIXES | BUILD AFTER FIXES (export only) | Built (step 7, PR TBD), on Linux only; see [handoff.md](handoff.md#built-step-7). Needs A1. |
| `applyHandoff` | KEEP REFUSED | keep refused | Kept refused. |
| `mergePR` with `deleteBranch` | BUILD AFTER FIXES | BUILD AFTER FIXES | Built (step 3, PR TBD), on Linux only: the macOS and Windows daemon tests do not gate the merge yet, so `deleteBranch` stays `unsupported` there. Not yet run: `TestDeleteBranchCredentialFails`, `TestDeleteBranchNoDotGit`, `TestDeleteBranchTransportDrop`, `TestDeleteBranchNoPrompt`, `TestHandlesReleased`. Needs A1, A8 (accepted). |
| `gitCommit` of new files | KEEP REFUSED (cut the design) | keep cut | Cut. The two-step flow stays. |

"Build step" is the [build plan](#build-plan). "Needs" names the
[accepted residuals](#accepted-residuals) the owner signs before that
step enables its command; A5 applies to every command that reads
`Trust`, which is all of them but `deleteChat`. The next round is a re-review of this revision
by both families.

The reviews cited are in `~/handoffs/pitwall-reviews/`: `l2-*` for git,
`l3-*` for worktrees and handoff, `l4-*` for workspace files and clone.
"l3 recheck2 #3" means finding 3 of `l3-sol-recheck2.md`. "Opus X1" or
"Opus rw-3" means a finding of the Opus design review, and "Sol fs-s2" or
"Sol sh-s4" one of the Sol review. Cross-cutting ones (X, sh-s) are
numbered in this file's responses, the rest in each design file's
"Response to the reviews". The last code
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
   the client). This is a diagnostic, not a control (Sol sh-s9): it sees a
   swap that is still in place, not one undone in time. Steps 1 and 2 are
   the control, and no decision in these designs rests on step 3.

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
100 ms apart, before it answers `conflict` (Opus rw-8, dc-4). B4 tells a
thing in use from a thing it may not touch by which call fails (Sol
wt-s8):

- Opening the source with `DELETE` access fails with
  `ERROR_ACCESS_DENIED`: the daemon lacks the right. `refused`, no retry.
- That open fails with `ERROR_SHARING_VIOLATION`, or the open succeeds
  and `SetFileInformationByHandle` fails with `ERROR_ACCESS_DENIED` or
  `ERROR_SHARING_VIOLATION` (Windows reports a folder some process is
  in as access denied): in use. Retried, then `conflict`, "in use by
  another program".

`TestRenameInUseVsDenied` checks both on NTFS and ReFS.

### B5. Compare-and-swap for refs

A local ref is deleted with `git update-ref -d <ref> <expected>`. A remote
branch is deleted with a push that carries the expected value, options
before the URL:
`git push --porcelain --force-with-lease=<ref>:<expected> <url> :<ref>`.
Both fail cleanly when the ref moved.

### B6. Preview tokens

As at `696b8738` (`internal/daemon/web_confirm.go`): a destructive command
without `confirm` answers a preview and a single-use token that lasts two
minutes, kept in the daemon's memory. A token is used by its first
confirm, whatever that confirm's outcome, so a confirm that failed
needs a new preview; a used or expired token answers `conflict` with the
existing "the confirmation is stale" text (Sol wt-s4, wt-s9). The token says a person saw the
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
  answers `conflict` and logs it. That tripwire is a diagnostic: it
  detects, it does not prevent, and nothing here counts it as a fix (Sol
  sh-s9).

`gitPush` on main has the same exposure; B7 fixes it in step 1 for every
caller of the runner.

### B8. Handle and process lifetime (Sol sh-s4)

Every handle a command opens (folders, files, the git folder check's
handles, B3's Windows chain) belongs to that command's slot goroutine and
is closed by `defer` on every return path, cancellation included.
Nothing is kept in daemon state across commands, with two named
exceptions: clone's staging handle, until publication or cleanup, and
B3's Windows chain, until `Wait` returns for the child. Every child runs
under `childproc.Bound` (Unix process group) or a job object with
`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` (Windows), so a cancel kills its
descendants and a daemon that dies takes them with it on Windows. A
command ends when its connection closes: its context is cancelled and it
sends nothing more. `TestHandlesReleased` runs 200 failing and 200
cancelled requests of each command and checks that the daemon's handle
count (Linux `/proc/self/fd`, Windows `GetProcessHandleCount`, macOS
`proc_pidinfo(PROC_PIDLISTFDS)`) and its child count return to where
they started.

### B9. Commit point and warnings (Sol sh-s10)

Each command that changes something has one commit point, named in its
file: `fsWriteFile`'s rename, clone's publication rename, removal's
rename into the trash, deleteChat's rename to `.trash-`, and the merge in
`mergePR`. Before it, a failure or a cancel undoes what the command did
and answers an error code. After it, the answer is `ok`, a cancel is
ignored, and anything left undone (a cleanup, a flush, a follow-up step)
adds a `warning` string to the result and is finished at the next start.
A client therefore never sees an error for a change that happened, nor
`ok` for one that did not. Export changes nothing and has no commit
point.

## Shared acceptance criteria (Sol review)

These hold for every command, on top of each file's own tests.

1. Support matrix, failing closed (Sol sh-s1, sh-s5). Each design file
   has a table of the OSes and file systems it is tested on and what
   differs. A command enters `welcome.capabilities` on an OS only once
   every row for that OS passes in a CI job that gates the merge. A
   capability missing at run time (no birth time, no `RENAME_NOREPLACE`,
   no symlink right) answers `unsupported` for that request, with the
   reason.
2. Native tests on each OS, not cross-compiles (Sol sh-s6). CI already
   runs native `windows-test` shards. The `macos-test` shards for
   `cmd/pitwall` and "the rest" run with `continue-on-error: true`
   (`.github/workflows/ci.yml:280`, `:284`) because that suite has never
   passed, so they gate nothing. The tests of `internal/pinned` and of
   each command's package go into the gating `build` shard's explicit
   package list, as `internal/agent` and `internal/pane` already are,
   before any command is advertised on macOS. File systems the runners
   lack are made in the job: xfs and btrfs loop images and user-namespace
   mounts on Linux, a case-sensitive APFS image with `hdiutil` on macOS,
   a ReFS Dev Drive VHD on Windows (the runner is admin). Only a OneDrive
   Known Folder Move folder stays a manual run, recorded in the pull
   request.
3. Assumptions checked on the Go version in `go.mod` (Sol sh-s7). Every
   claim here about what Go or the OS does has a test that fails if it
   stops being true: `TestPinnedShareMode` (Windows share modes),
   `TestPinnedIDFileIdInfo` (128-bit IDs), `TestPinnedIrregular` (Go
   reports a junction and a OneDrive placeholder as `ModeIrregular`),
   `TestRenameInUseVsDenied`, the `RLIMIT_AS` test on Linux and its
   absence on macOS.
4. Prerequisites reviewed on their own (Sol sh-s2, sh-s8). Build step 1
   is its own pull request with its own cross-family review, and no
   command step starts before it merges. A command step enables its
   command only once the owner has signed the residuals the status table
   names for it.
5. Commands kept refused stay refused (Sol wt-s1, ho-s6, db-s9):
   `TestRefusedCommandsAbsent` runs in every OS's gating job and checks
   that `worktreeSetup`, `cancelWorktreeSetup` and `applyHandoff` are
   absent from `welcome.capabilities` and answer `unsupported`, and that
   a selective `gitCommit` of a new file answers "stage new files first".

## Accepted residuals

Each needs the owner's written acceptance before the step that carries it
enables its command. Round 2 closed A3 (fs.md) and added A7 and A8; the
Sol review found no other residual it could close.

The owner accepted A1, A2 and A4 to A8 on 2026-12-19.

| # | Residual | Steps | Why it is accepted |
| --- | --- | --- | --- |
| A1 | A swap of `<top>/.git` (main checkout) to another repo's git folder and back, inside one git run. | fs search (`ls-files`), export (`rev-parse`, `bundle create`, `write-tree`, `diff-tree`), branch deletion (`push`) | B3 checks before and after. fs search reopens every listed name through the handle, so another repo's names fail to open. Export and the push read only; a swap-and-back would have to land inside one run's reads, and the bytes go to a client that holds `git.write`. No design runs a git that writes outside the tab's own objects through that path. |
| A2 | The recovery ref and the branch CAS in removal run `update-ref` in the main checkout's git folder. | removal steps 5 and 6 | `update-ref` refuses a commit the redirected repo does not have, and `-d <ref> <expected>` refuses unless the other repo has that exact branch at that exact commit. A redirect fails instead of writing. |
| A3 | Closed in round 2. Was: `fsSearchContent` listing memory unbounded on macOS. | fs search | No longer a residual: Linux and Windows cap the listing's memory, and macOS lists tracked files only (fs.md, Sol fs-s2). |
| A4 | Removal moves a tree from under processes pitwall cannot see (an agent's tool subprocess, an editor, a dev server). Their writes land in the trash and are purged with it. | removal | Nothing is lost until the purge, the result says so, and the sidebar lists the trash. |
| A5 | No backfill of `Trust` on upgrade (B2). | all | Owner decision the review asked for. |
| A6 | `fsReadFile` refuses work-tree files with more than one hard link, which pnpm, Bazel and `cp -al` make. | fs | Serving them would serve any file an agent hard-links in (F11). |
| A7 | A clock set forward purges trashed trees early. | removal sweeper | Only the person sets the clock, and the recovery ref outlives the purge (worktrees.md, Sol wt-s3). |
| A8 | A pull request opened on the branch in the second between the stacked check and the push. | branch deletion | The push still needs the branch at `expectedHead`, and the result names the branch so it can be restored from the merged pull request (deleteBranch.md step 5). Round 1 accepted it in that file; round 2 lists it here so the owner signs it. |

## Build plan

One pull request per step, in this order. Each pull request gets the
cross-family review the ticket asks for, and its tests are the ones its
design file lists, plus the rows of the
[finding-to-test table](#finding-to-test-table) it closes.

1. Building blocks. `internal/pinned` (B1 `Open` with the ID of the
   table above, the Linux `O_PATH` walk, B3 `Command` and `Git` with the
   `__exec-in` helper, B4 `RenameNoReplace` with the Windows retry and
   the in-use or denied split), the Windows job object in `childproc`, B2
   `Trust` with origins, the restart check and the "Allow web access"
   item, B7 in `gitstat`'s runner, B8's handle count test, B9's `warning`
   field in the schema, and `TestRefusedCommandsAbsent`. No command
   changes. Reviewed by both families on its own before step 2 starts. Also fixes `c.cfg.Workspace` read off the chat loop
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
| B4 in use or denied (Sol wt-s8) | `TestRenameInUseVsDenied` (Windows, NTFS and ReFS) | 1 |
| B6 single use (Sol wt-s4) | `TestTokenSingleUse`: a confirm that fails uses the token; a second confirm and an expired one answer `conflict` | 1 |
| B8 lifetime (Sol sh-s4) | `TestHandlesReleased` per command | 1 to 7 |
| Go and OS assumptions (Sol sh-s7) | `TestPinnedShareMode`, `TestPinnedIrregular` | 1 |
| Refused stay refused (Sol) | `TestRefusedCommandsAbsent` on every OS | 1 |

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

### Per design

Round 2 moved each file's answers into that file, under "Response to the
reviews", next to its answers to the Sol review: fs-1 to fs-12 in
[fs.md](fs.md#response-to-the-reviews), cl-1 to cl-4 in
[clone.md](clone.md#response-to-the-reviews), rw-1 to rw-12, dc-1 to dc-5
and su-1 to su-5 in [worktrees.md](worktrees.md#response-to-the-reviews),
ex-1 to ex-3 and ap-1 to ap-7 in
[handoff.md](handoff.md#response-to-the-reviews), db-1 to db-5 and nf-1
to nf-5 in [deleteBranch.md](deleteBranch.md#response-to-the-reviews).

## Response to the Sol review

The Sol review's shared acceptance criteria, numbered sh-s1 to sh-s10 in
the order the review gives them. Its findings per design are answered in
each file (fs-s, cl-s, wt-s, ho-s, db-s).

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| sh-s1 | Name the supported OS and file system pairs; fail closed on a missing capability | Closed | Criterion 1; a table in each file. |
| sh-s2 | Review the shared pinned API, provenance, limits and lifecycle as prerequisites on their own | Closed | Criterion 4; build step 1. |
| sh-s3 | Directory-relative APIs with an explicit link policy and stable identities, exclusive publication, bounded children | Agreed | B1 to B4 already do this; no change. |
| sh-s4 | Who owns each handle and for how long, cancellation included | Closed | B8. |
| sh-s5 | Advertise capabilities from the tested matrix | Closed | Criterion 1. |
| sh-s6 | Linux local and mounted; macOS both case modes and cgo; Windows NTFS, ReFS, sharing, reparse points, process lifetime; native tests on each OS | Closed | Criterion 2, including the macOS `continue-on-error` gap; the OS tables. |
| sh-s7 | Check assumptions against the Go version in use and the native APIs | Closed | Criterion 3. |
| sh-s8 | Owner acceptance and reviewed prerequisites before a command is enabled | Closed | Criterion 4; the status table's "Needs". |
| sh-s9 | A postcondition check is a diagnostic, not enforcement | Agreed, wording | B3 step 3 and B7's tripwire say so; no decision rests on them. |
| sh-s10 | Tell a failure before publication from a success with a cleanup warning | Closed | B9. |

## Where the reviews disagree

Both reviews reach the same verdicts. They differ in five places, each
decided in the file named:

| Topic | Opus | Sol | Picked | Why | Where |
| --- | --- | --- | --- | --- | --- |
| Search listing memory on macOS | Bound it or accept it in writing | Make the limit an acceptance criterion | Sol | A limit a test can see beats a residual nobody can; macOS lists tracked files only. | [fs.md](fs.md#fssearchcontent) |
| Clone's no-prompt guarantee | Append `-o BatchMode=yes` to the person's ssh command | A tested outcome under the supported configurations | Sol | ssh keeps the first value per option, so the appended flag is exactly what the person's command can undo; no tty, no askpass and the deadline are what hold. | [clone.md](clone.md#git-and-the-network) |
| Handoff on each OS | Nothing beyond X4 and X6 | The format's meaning on each OS | Sol | A handoff is bytes read on another machine; line endings, modes, symlinks and names decide whether it applies. | [handoff.md](handoff.md#what-a-handoff-carries-sol-ho-s1) |
| deleteBranch on each OS | None | Credentials, termination, encoding, program lookup | Sol | Those run on the local machine and decide the result the client gets. | [deleteBranch.md](deleteBranch.md#operating-systems-sol-db-s8) |
| How Windows is cleared | Manual runs on a Dev Drive and under OneDrive | Native NTFS and ReFS tests | Sol, for ReFS | The runner can make a Dev Drive VHD, so ReFS moves into CI. OneDrive cannot run in CI and stays one manual run. | Criterion 2 |

## Outside these designs

| Item | Status |
| --- | --- |
| l3 recheck7 Mediums #1 to #3 (`internal/gitstat/owned.go`) | Open on main for local removal. Web removal no longer relies on the mark (rw-1). Needs its own ticket. |
| l3 recheck5 requirement 5 (transcript reducer) | Not part of these commands; not checked here. Needs its own check. |
| l4 recheck6 Medium 3 | Fixed in build step 1 (fs-5). |
| l4 recheck7 Mediums 1 and 2 | Not part of these commands; not checked here. Needs its own check. |
| Web `start` plus `send` gives a web client an agent in any folder | Pre-existing, noticed while closing X5. X5 closes the fs route only. Needs its own ticket. |
