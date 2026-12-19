# gitClone

ENG-3861. Refused at `internal/web/projects.go:19`. The last served code is
`clone` in `internal/web/fs.go`, `fs_pin_linux.go` and
`internal/gitstat/clone.go` at `bf0525bc`. There it ran on Linux only and
answered `unsupported` elsewhere. Revised after the Opus review (cl-1 to
cl-4, and X2, X5, X6 through the README's building blocks) and the Sol
review (cl-s1 to cl-s8). Every finding of both is answered in
[Response to the reviews](#response-to-the-reviews).

## Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| C1 | Git got an absolute staging path. A symlink swapped in for the staging folder before git opened it sent the clone outside the workspace. Fixed on Linux by starting git through `/proc/<pid>/fd`; macOS still used the path, so clone was refused there. | l4 review High #4, recheck2 #4, recheck3 |
| C2 | A stderr line over 64 KiB stopped the scanner and blocked git's write; `WaitDelay` could not unblock it. Then: completion waited on the progress callback, which could wait for queue room past the deadline. | l4 review High #4, recheck2 #4 |
| C3 | SSH was refused and HTTPS could prompt through askpass or an interactive credential helper. Then: configured helpers may still ignore the non-interactive setting. | l4 review Medium #4, recheck2, recheck3 |
| C4 | Cleanup removed the staging name even when it named a different folder by then. Then: an empty folder or a regular file at that name was still removed; the staging folder's identity was not checked at its first open; publication looked the name up again after the check. | l4 recheck2 Additional 2, recheck3 Additional 2 |
| C5 | `insteadOf` could rewrite HTTPS to SSH; absolute SCP paths were refused; a mixed-case `HTTPS://` picked the SSH allowlist, then reached git unnormalized. | l4 recheck2 #5, recheck3 #6, recheck4 Medium 6 |
| C6 | Publication fell back to a plain rename without `RENAME_NOREPLACE`, which can replace an empty folder. | l4 recheck4 Medium 2 |
| C7 | Clone shared the workspace-root authorization of F4 in fs.md, and its tests injected their own root, skipping it. | l4 recheck5 High #1 |
| C8 | The staging test read the stage path from another goroutine without synchronization. | l4 recheck3 #3 |
| C9 | Named in the code at `bf0525bc`, not fixed: git works by path inside its staging folder for the whole clone. A process that can write in the workspace can plant `repo/.git/...` symlinks while git runs and redirect its writes. A sandboxed agent could use that to write outside its sandbox. | `fs.go:545` comment |
| C10 | Two bind mounts of one file system have the same `st_dev`, and `rename` between them fails with `EXDEV` (devcontainers, Docker). | Opus cl-2 |
| C11 | A crash during the copy path leaves `.pitwall-clone-<random>` inside the agent's folder. | Opus cl-3 |
| C12 | `GIT_SSH_COMMAND="ssh -o BatchMode=yes"` replaced the person's own `core.sshCommand` (1Password agents, custom identity files). | Opus cl-4 |

## Fix

### Authorization

The same gate as fs.md: the tab's `Trust.Path` walked with `pinned.Open`
and matched against `Trust.RepoID`, in the command's goroutine. A tab a
web client or the phone made has no trust of its own (README B2, Opus
X5). Clone writes, so it needs `git.write`. The tests go through the
daemon's gate, not an injected root (C7).

### Staging outside every workspace

The clone runs in a staging folder under the daemon's own state folder,
`$XDG_STATE_HOME/pitwall/clones/<random>` (on macOS and Windows, the
matching per-user state folder), mode 0700. No tab's folder contains it.
That closes C9 for a sandboxed agent: its sandbox does not cover the state
folder, so it cannot plant links where git writes. An agent without a
sandbox could write the same bytes itself, so the clone gives it nothing.

1. The daemon opens the state folder with `pinned.Open`, makes
   `clones/<random>` with `Mkdir` through that handle, opens it, and
   checks that the opened folder is the one `Lstat` saw and is empty (C4).
   At start, the daemon removes every entry of `clones/` through that
   handle with `Root.RemoveAll`; nothing else writes there.
2. Git runs with `pinned.Command` (B3) in that handle, cloning into the
   relative name `repo` (C1). Linux and macOS use the `__exec-in` helper;
   Windows holds the handle chain open. There is no repo config yet, so
   the clone's only config is global and system, which B7 already uses.
3. When git ends, the daemon opens `repo` through the staging handle.

### Publishing into the workspace

1. Open the destination's parent through the authorized root handle with
   the fs.md walk. The final name must not exist.
2. One no-replace rename (B4) from the staging handle's `repo` to the
   parent handle's final name (C6). The rename goes through the two
   handles, so a parent renamed after the walk still receives the clone
   in the folder pitwall opened. `EXDEV` from the rename, whatever the
   devices say, takes the copy path in step 3 (C10). `EINVAL`/`ENOSYS` on
   Linux answer `unsupported`; there is no plain-rename fallback.
3. Copy path. Before it starts, the daemon writes a record into its state
   folder: the parent's `pinned.ID` and the name `.pitwall-clone-<random>`.
   Then it copies through handles into that name, which the copy creates
   with `Mkdir` and then only writes through handles it opened itself:
   folders with `Mkdir`, files with `O_CREATE|O_EXCL`, symlinks with
   `Root.Symlink`, never opening through one. A swap inside it fails the
   copy instead of redirecting it. Then one no-replace rename to the final
   name, and the record is deleted.
4. Cleanup only ever goes through handles: `Root.RemoveAll` of the staging
   folder from the state folder's handle, and of a failed copy from the
   parent handle after its identity check. Nothing in the workspace is
   removed by name (C4).
5. Leftovers (C11). At start the daemon reads each copy record, walks to
   the parent through the tab's trusted root, and only if the parent's ID
   matches the record, and the name is exactly a folder made by the copy
   (its ID was recorded once `Mkdir` returned), removes it with
   `Root.RemoveAll` from the parent handle. A name the agent made itself
   never has a record, so the daemon never removes it.

### What a published clone holds (Sol cl-s1)

`git clone` probes the file system it checks out on and writes what it
found into the new repo's config: `core.filemode`, `core.symlinks`,
`core.ignorecase` and, on macOS, `core.precomposeunicode`. The clone runs
in the state folder, which can be another file system than the
destination. So before publication the daemon probes the destination
parent through its handle, with temporary files it makes and removes
there: does a mode change to 0755 stick, does `Root.Symlink` work, does
`a` open as `A`. It then sets those four keys in the staging repo with
`git config` pinned in the staging handle, which is private. Both
publication paths do this; on the rename path the result is the same as
git's own probe unless the destination folder has per-folder case
folding (ext4 `chattr +F`, Windows `fsutil` case-sensitive folders).

The rename path moves git's checkout unchanged. The copy path copies:

| Kind | Copied as | Not copied |
| --- | --- | --- |
| Folder | `Mkdir` 0755 through the parent handle | ACLs, extended attributes, times |
| Regular file | `O_CREATE\|O_EXCL`, bytes, then mode 0644 or 0755 from the source's executable bit; on Windows the mode is not kept, as git there does with `core.filemode=false` | extended attributes, times, sparse regions (written out in full) |
| Symlink | `Root.Symlink` with the same target | nothing; a destination that cannot hold symlinks (the probe above) answers `unsupported`, "this folder's file system cannot hold the repo's symlinks", before the copy starts |
| Anything else (a FIFO, a socket, a device, a hard link) | refused, the copy fails | git makes none in a fresh clone |

Times are not kept, so the first `git status` in the published repo
refreshes the index's stat data; git does that on its own. Two names that
differ only in case collide on a case-insensitive destination: the
second `O_EXCL` fails, the copy is removed through its handle, and the
answer is `conflict`, "the repo has names that collide on this folder's
file system".

### Commit point, cancellation and recovery (Sol cl-s2)

The no-replace rename onto the final name is the commit point (README
B9). Before it, a cancel (the connection closes) or a failure removes
what this clone made and answers the error. After it, the clone is
published: cancellation is ignored, the answer is `ok`, and a failed
cleanup (the staging folder or the copy record not removed) adds
`warning` with what was left and that the next start removes it.

| Interrupted in | Left behind | Next start |
| --- | --- | --- |
| staging (git running) | `clones/<random>` in the state folder | removed through the state folder's handle |
| copy path, before the final rename | a copy record and `.pitwall-clone-<random>` in the parent | the record is matched by parent ID and folder ID, and the folder removed (step 5) |
| after the final rename, before the record is deleted | a record naming a folder that no longer exists | the record is dropped; the published clone is kept |
| after publication, before the staging folder is gone | `clones/<random>`, now empty or holding nothing of value | removed |

Every step at start is safe to run twice: each removes only what still
matches its record, and a missing name is success.

### Git and the network

Kept from `bf0525bc` and `internal/gitstat/clone.go`:

- `CloneURL` accepts https without user or password, and ssh in both URL
  forms, absolute SCP paths included. The scheme is lowercased before
  validation and the lowercased URL is what git gets (C5).
- `GIT_ALLOW_PROTOCOL` set to exactly the URL's transport. The environment
  beats `protocol.<name>.allow`, so no `insteadOf`, submodule or redirect
  can switch transports (C5).
- `GIT_ASKPASS=`, `SSH_ASKPASS=`, `SSH_ASKPASS_REQUIRE=never`,
  `GIT_TERMINAL_PROMPT=0`, `GCM_INTERACTIVE=never`,
  `credential.interactive=never`, `--no-recurse-submodules`, hooks off
  (C3).
- ssh (C12). `GIT_SSH_COMMAND` is the person's own command with
  ` -o BatchMode=yes` appended: their global or system `core.sshCommand`
  (B7, never a repo's), else `GIT_SSH_COMMAND` from the daemon's
  environment, else `ssh`. The Opus review suggested appending because
  "ssh accepts the last `-o`"; ssh in fact keeps the first value it gets
  for each option (`ssh_config(5)`), so a command that sets
  `BatchMode=no` itself wins. Appending is still right, since it keeps
  the person's program and arguments.
- No prompt is a tested outcome, not a flag (Sol cl-s3; where Opus and
  Sol differ, Sol is picked, because the appended option is exactly what
  the person's own command can undo). What holds it: the daemon's git
  has no controlling terminal (Unix: `detach`,
  `cmd/pitwall/sys_unix.go:33`, puts the daemon in its own session;
  Windows: the daemon has no console and git starts with
  `CREATE_NO_WINDOW`), so ssh and git cannot open a tty to prompt on;
  the askpass variables above are empty; and the deadline kills the
  process group or job. The supported configurations are the person's
  own ssh with any `ssh_config`, an ssh agent, and an HTTPS credential
  helper that honours `credential.interactive=never`. For each, a test
  shows the clone either succeeds or fails within the deadline with no
  prompt (`TestCloneNoPromptMatrix`). The residual is a helper that opens
  a window of its own (C3).
- stderr drained to the end on every exit; progress frames go through the
  deadline-aware queue (`queueControl` with the clone's context), so the
  end of git never waits on a slow client (C2).
- `childproc.Bound`, plus the Windows job object, so ssh and credential
  helpers die with git at the deadline.

A credential helper that pops a window anyway stays a residual of C3: it
is the user's own helper, and the deadline kills it.

## Operating systems (Sol cl-s4 to cl-s6)

`gitClone` is in `welcome.capabilities` on an OS only once that OS's row
passes in a gating CI job (README "Shared acceptance criteria").

| OS | Tested in CI | Behaviour that differs | Fails closed when |
| --- | --- | --- | --- |
| Linux | Same-volume publication on ext4; cross-volume publication from the state folder on ext4 to a tmpfs workspace (`EXDEV`, copy path); a bind mount of one file system at two paths in a user namespace (`EXDEV` with equal `st_dev`, C10) | `__exec-in` helper; `renameat2(RENAME_NOREPLACE)` | `EINVAL`/`ENOSYS` from `renameat2`: `unsupported`; no birth time on the destination: `unsupported` |
| macOS | The runner's APFS and a case-sensitive APFS image; the helper starts git; the executable bit survives both publication paths | `renameatx_np(RENAME_EXCL)` through `x/sys/unix` (already in `go.mod`); no cgo needed | as Linux |
| Windows | NTFS and a ReFS Dev Drive VHD; job object kills `ssh.exe` and a credential helper started by git; the handle-relative rename; a destination folder another program holds (sharing violation); symlinks with and without Developer Mode; case-insensitive collisions | Job object with `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, so descendants die even if the daemon dies; `SetFileInformationByHandle(FileRenameInfo)`; symlinks need `SeCreateSymbolicLinkPrivilege` or Developer Mode | no symlink right and the repo has symlinks: `unsupported` before the copy; a sharing violation after B4's retries: `conflict`, as B4 says |

Until its row passes, an OS keeps answering `unsupported`, as today.

## What stays refused

Nothing beyond the Windows gate above.

## Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestCloneStagingPrivate`: the staging folder is under the state folder, and a symlink planted in the workspace under any staging-like name is never touched | C9 | `fs.go:545` |
| `TestCloneStagingSwapBeforeExec`: the staging folder's name becomes a symlink after the open and before git starts; git still clones into the opened folder | C1 | l4 review High #4, recheck2 #4 |
| `TestCloneCopySwap`: on the copy path, a created subfolder is swapped for a symlink mid-copy; the copy fails and nothing lands outside | C9 | new |
| `TestCloneLongStderr` (kept) | C2 | l4 review High #4 |
| `TestCloneProgressQueueFull` (kept) | C2 | l4 recheck2 #4 |
| `TestCloneTimeoutCleansUp`: staging gone and the slot free after the deadline | C2 | l4 recheck2, recheck3 |
| `TestCloneNoPrompt`: HTTPS 401 with a hanging askpass, SSH to an unknown host key | C3 | l4 review Medium #4 |
| `TestCloneHelperHangs`: a configured credential helper that sleeps is killed at the deadline | C3 | l4 recheck2 #4 |
| `TestCloneSSHEndToEnd`: a fake `ssh` on `PATH` that runs `git-upload-pack` on a local bare repo; the clone succeeds and the fake saw `-o BatchMode=yes` | C3, C12 | l4 recheck2/3 SSH, Opus cl-1 |
| `TestCloneKeepsSSHCommand`: a global `core.sshCommand` with its own `-i` file is used, with `BatchMode=yes` appended; a repo-level one is ignored | C12 | Opus cl-4, X2 |
| `TestCloneCleanupKeepsReplacement`: the destination name becomes an empty folder, then a regular file, during the clone; both survive and the clone answers `conflict` | C4 | l4 recheck2 Additional 2, recheck3 |
| `TestCloneTransportPinned`: `insteadOf` HTTPS to SSH, mixed-case scheme, absolute SCP path | C5 | l4 recheck2 #5, recheck3 #6, recheck4 Medium 6 |
| `TestClonePublishNoReplace`: injected `EINVAL` answers `unsupported` and leaves nothing | C6 | l4 recheck4 Medium 2 |
| `TestClonePublishEXDEV`: injected `EXDEV` with equal devices takes the copy path and publishes | C10 | Opus cl-2 |
| `TestClonePublishParentSwap`: the destination parent is renamed between the walk and the rename; the clone lands in the opened parent or not at all | C6 | Opus clone (4) |
| `TestCloneCopyLeftover`: a crash after the copy record; the next start removes that folder, and leaves an agent-made `.pitwall-clone-x` with no record | C11 | Opus cl-3 |
| `TestCloneDaemonGate`: through the daemon, a swapped tab folder is refused, and a tab a web `start` made is refused | C7 | l4 recheck5 High #1, Opus X5 |
| The staging tests pass the stage path over a channel and run under `-race` | C8 | l4 recheck3 #3 |
| `TestCloneCapabilities`: `gitClone` is in `welcome` exactly on the OSes this file clears | gating | l4 recheck3 New 2 |
| `TestClonePublishedContents`: one fixture repo (an executable file, a symlink, a binary file, a nested folder) published by the rename path and by the copy path; `git status --porcelain` is empty in both and `ls-files -s` modes match | contents | Sol cl-s1, cl-s7 |
| `TestCloneProbeSetsConfig`: a case-insensitive destination (macOS runner disk, NTFS) gets `core.ignorecase=true` when the staging folder is case-sensitive | contents | Sol cl-s1 |
| `TestCloneCaseCollision`: a repo with `A` and `a` published to a case-insensitive folder; `conflict`, nothing left | contents | Sol cl-s6 |
| `TestCloneCancelAt`: the connection closes during staging, during the copy, just before the final rename, and just after it; before the rename nothing is left; after it the clone is kept and the answer, logged, is `ok` | cancel | Sol cl-s2, cl-s7 |
| `TestCloneRecoverAt`: the daemon is killed at each row of the recovery table; the next start leaves exactly what the table says, and a second start changes nothing | recovery | Sol cl-s2, cl-s7 |
| `TestCloneDiskFull` (Linux, a 1 MiB tmpfs in a user namespace): `ENOSPC` answers the error and leaves nothing; a retry with room succeeds | errors | Sol cl-s7 |
| `TestClonePermissionDenied`: the destination parent is mode 0555; `refused`, nothing left; a retry after `chmod` succeeds | errors | Sol cl-s7 |
| `TestCloneHTTPSLocal`: a clone from a local `git http-backend` over HTTPS with a test certificate in `GIT_SSL_CAINFO` succeeds | transport | Sol cl-s7 |
| `TestCloneNoPromptMatrix`: the person's `core.sshCommand` sets `-o BatchMode=no` and the fake `ssh` tries to read a passphrase from `/dev/tty` (Windows: `CONIN$`); an ssh agent; a credential helper; each succeeds or fails inside the deadline with no prompt | C3 | Sol cl-s3 |
| `TestCloneNoSurvivors`: the fake `ssh` starts a grandchild that sleeps; after the deadline neither is alive (Unix: `kill(pid, 0)`; Windows: the job's process list is empty) | C2, C3 | Sol cl-s5, cl-s7 |
| `TestCloneSymlinkRights` (Windows): without Developer Mode a repo with a symlink answers `unsupported` before the copy | contents | Sol cl-s6 |

## Response to the reviews

### Opus review (`eng-3894-opus-design-review.md`, at `37799600`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| cl-1 | No SSH end-to-end test | Closed | `TestCloneSSHEndToEnd` with a fake `ssh` on `PATH`. |
| cl-2 | `EXDEV` across bind mounts with equal devices | Closed | `EXDEV` from the rename takes the copy path. |
| cl-3 | A crash leaves `.pitwall-clone-*` in the workspace | Closed | Recorded in state before the copy; removed at start by handle and ID; never by name alone. |
| cl-4 | `GIT_SSH_COMMAND` overrides the person's `core.sshCommand` | Closed; reasoning corrected | Their global command gets `-o BatchMode=yes` appended. ssh keeps the first value per option, so a person's own `BatchMode=no` wins; the no-prompt guarantee rests on the tested outcome (cl-s3). |
| X2, X5, X6 | Config scan, provenance, strict walk | Closed in the README | B7, B2, B1. `TestCloneKeepsSSHCommand`, `TestCloneDaemonGate`. |

### Sol review (`eng-3894-sol-design-review.md`, at `df2fd6ee`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| cl-s1 | Specify the copy metadata contract: executable mode, symlinks, unsupported file system features | Closed | "What a published clone holds", including the destination probe that git's own probe would miss. |
| cl-s2 | Cleanup warnings and cancellation after publication; recovery at each lifecycle stage | Closed | "Commit point, cancellation and recovery". |
| cl-s3 | Non-interactive behaviour as a tested outcome, not an appended option | Closed; Sol picked over Opus | No tty, empty askpass, deadline; `TestCloneNoPromptMatrix`. |
| cl-s4 | Linux same-volume, cross-volume and mounted publication | Closed | OS table; `TestClonePublishEXDEV` runs on a real tmpfs and a user-namespace bind mount as well as an injected error. |
| cl-s5 | macOS helper and executable mode on APFS, case-sensitive too | Closed | OS table; `TestClonePublishedContents` on both volumes. |
| cl-s6 | Windows job lifetime, sharing failures, symlink privileges, case collisions; keep the gate | Closed | OS table; `TestCloneNoSurvivors`, `TestCloneSymlinkRights`, `TestCloneCaseCollision`. |
| cl-s7 | Tests: contents and modes of both paths, cancel at each boundary, disk full and permission denied then retry, HTTPS and SSH fixtures with no survivors, restart recovery and idempotence | Closed | The tests above. |
| cl-s8 | Keep the shared directory-relative abstraction and child-process ownership | Agreed | No change: README B1, B3, B8. |
