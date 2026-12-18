# ENG-3894: bringing back the refused web commands

Status: draft design. The ticket requires a review by both model families
(Sol and Opus) before any code. Nothing here is built.

v0.6.0 answers these commands `unsupported` and leaves them out of
`welcome.capabilities`:

| Group | Commands | Refused at (main) | Design |
| --- | --- | --- | --- |
| ENG-3861 workspace files | `fsListDir`, `fsReadFile`, `fsSearchContent`, `fsWriteFile` | `internal/web/projects.go:19` | [fs.md](fs.md) |
| ENG-3861 clone | `gitClone` | `internal/web/projects.go:19` | [clone.md](clone.md) |
| ENG-3860 worktrees | `removeWorktree`, `deleteChat`, `worktreeSetup`, `cancelWorktreeSetup` | `internal/web/worktree.go:47` | [worktrees.md](worktrees.md) |
| ENG-3860 handoff | `exportHandoff`, `applyHandoff` | `internal/web/worktree.go:47` | [handoff.md](handoff.md) |
| ENG-3859 git | `mergePR` with `deleteBranch`, `gitCommit` of new files | `internal/daemon/web_git.go:251`, `internal/gitstat/commit.go:358` | [deleteBranch.md](deleteBranch.md) |

The reviews cited are in `~/handoffs/pitwall-reviews/`: `l2-*` for git,
`l3-*` for worktrees and handoff, `l4-*` for workspace files and clone.
"l3 recheck2 #3" means finding 3 of `l3-sol-recheck2.md`. The last code
each review saw is still in git: `eng-3861-pre-squash-l4` at `bf0525bc`
(workspace files and clone), `696b8738` (worktree removal with tokens),
`1c79e633` (deleteChat), `9f19495f` and `aca1eb98` (handoff), and
`2eb14c3e` (selective commit).

## Threat model

Two parties can be hostile, and pitwall must not let either reach past
what the local user gave it.

1. The web client. A paired phone or an Arke server on the tailnet. It may
   reach only what a tab the local user opened on this machine holds.
   Writes and destructive commands need the `git.write` scope, which only
   `pitwall web token --grant git.write` creates. A browser session and a
   paired phone never get it.
2. The agent in a tab. It can rewrite anything in its folder at any moment,
   including swapping a folder for a symlink between two of pitwall's
   system calls. It may be guarded (deny list) or sandboxed to its folder.
   pitwall must not act as its deputy: no web command may let it read,
   write or delete anything outside what it could reach itself.

Every review round failed on the same pattern. Pitwall checked a path, then
acted on the path again, and the path meant something else by then. The
rule for this ticket, from the ticket itself, is that every authorization
decision is bound to an opened handle, or made under the same lock as the
destructive step. The building blocks below exist to make that the only
easy way to write these handlers.

## Shared building blocks

### B1. Plain-path open (`internal/pinned`)

`pinned.Open(abs string) (*os.Root, pinned.ID, error)` opens an absolute
path one element at a time from the volume root. Each element must be
exactly a directory (`Mode()&fs.ModeType == fs.ModeDir`, from `Lstat`
through the parent's handle), and the handle it opens must have the
identity it checked. That refuses symlinks on every OS, and junctions and
mount points on Windows, which Go reports as irregular. The prior version
is `OpenPlain` in `internal/web/fs.go` at `bf0525bc`; it moves to its own
package so `web`, `daemon` and `gitstat` share one copy.

`pinned.ID` is a directory or file identity: `(dev, ino)` on Unix,
`(volume serial, file index)` on Windows. Comparisons use it, never a path.

### B2. Trusted repo identity in the tab

Today the web handlers authorize by asking git for a path's repo top and
comparing paths (`webRoots`, `internal/daemon/web_worktree.go:146`). Each
comparison resolves a path again, which l4 recheck5 High #1 shows cannot
prove that git checked the folder pitwall opened.

New: `model.Workspace` gains `RepoID pinned.ID`. The daemon sets it when
the local user makes the tab (sidebar, local socket CLI) and when the
daemon itself creates a worktree, by opening the repo top with B1 and
storing the handle's identity. A web handler authorizes a folder by
opening it with B1 and comparing the handle's identity with the stored
`RepoID`. No path is resolved a second time.

On restart the daemon opens each stored repo top again. If the identity no
longer matches (the folder was replaced, a disk was remounted), the tab
loses web trust until the local user opens it again. Web commands then
answer `refused` with that reason. An imported chat's folder never sets
`RepoID`, as `webRoots` already excludes it today.

### B3. Pinned exec

`pinned.Command(ctx, dir *os.File, name string, args ...string) *exec.Cmd`
starts a program whose working folder is the folder `dir` holds, whatever
its path leads to by then.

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

Every git started this way keeps the runner's settings from
`internal/gitstat/guard.go`: hooks off, `core.fsmonitor=false`, no askpass,
`credential.interactive=never`, `childproc.Bound`, and the guard's deny
check on the exact argv.

`childproc` gets a Windows job object, so killing a command kills its
descendants (today `group_other.go` does nothing). Setup and clone need it.

### B4. Move aside, verify, then purge

A destructive web command never deletes by name. Under the lock every
writer of that object takes, it renames the object to a fresh private name
through directory handles, with a no-replace rename:

| OS | Call |
| --- | --- |
| Linux | `renameat2(RENAME_NOREPLACE)`; `EINVAL` or `ENOSYS` answers `unsupported`, as at `bf0525bc` |
| macOS | `renameatx_np(RENAME_EXCL)` |
| Windows | `SetFileInformationByHandle(FileRenameInfo)` on the source handle with `RootDirectory` set to the destination folder's handle and `ReplaceIfExists` false |

It then compares the moved object's identity with the one the preview
recorded. A mismatch moves it back, or to a recovery name when the old name
is taken again, and the command answers `conflict`. Bytes are deleted only
through `os.Root.RemoveAll` from a handle, which never follows a symlink.

### B5. Compare-and-swap for refs

A local ref is deleted with `git update-ref -d <ref> <expected>`. A remote
branch is deleted with a push that carries the expected value:
`git push --force-with-lease=<ref>:<expected> <url> :<ref>`. Both fail
cleanly when the ref moved.

### B6. Preview tokens

As at `696b8738` (`internal/daemon/web_confirm.go`): a destructive command
without `confirm` answers a preview and a single-use token that lasts two
minutes. The token says a person saw the preview. It is not a second
approver, so it never authorizes running a command (see `worktreeSetup`).
New: the token binds identities from B1 (`pinned.ID`), never paths or
content hashes. Content hashes were the source of l3 recheck2 #2,
l3 recheck3 #2, l3 recheck4 #1 and #2.

## Build plan

One pull request per step, in this order. Each step lists what it needs
from the steps before it. Each pull request gets the cross-family review
the ticket asks for, and its tests are the ones its design file lists.

1. Building blocks. `internal/pinned` (B1 `Open`, `ID`, B3 `Command` with
   the `__exec-in` helper, B4 `RenameNoReplace`), the Windows job object
   in `childproc`, and `RepoID` (B2) with the restart check. No command
   changes. Tests: the B1 swap tests from fs.md, the B3 Windows rename
   test, the B4 per-OS no-replace test.
2. `deleteChat` ([worktrees.md](worktrees.md#deletechat)). Smallest
   change: `eventlog.Trash` under `importMu`, B4 and B6. Needs B4.
3. `deleteBranch` and selective commit of new files
   ([deleteBranch.md](deleteBranch.md)). Git only, no file system races
   beyond git's own index lock. Needs nothing from step 1 but the argv
   guard that exists.
4. `fsListDir` and `fsReadFile`, then `fsSearchContent`, then
   `fsWriteFile` ([fs.md](fs.md)). Needs B1, B2, B3.
5. `removeWorktree` and the trash sweeper ([worktrees.md](worktrees.md#removeworktree)).
   Needs B1, B2, B3, B4, B5, B6.
6. `gitClone` ([clone.md](clone.md)). Linux and macOS first; Windows once
   the job object and the handle rename pass their tests. Needs B1 to B4.
7. `exportHandoff` ([handoff.md](handoff.md#exporthandoff)). Needs B1 to B3.
8. `worktreeSetup` and `cancelWorktreeSetup`
   ([worktrees.md](worktrees.md#worktreesetup-and-cancelworktreesetup)).
   Needs B3, the job object, and a local-only approval form.
9. `applyHandoff` ([handoff.md](handoff.md#applyhandoff)). The largest:
   pitwall writes the checkout itself. Needs everything above. If its
   review does not converge, it stays refused and the rest ships.

Each command returns to `welcome.capabilities` only in the pull request
that serves it, and only on the operating systems its design clears. The
schema and `docs/web-protocol.md` change in the same pull request.
