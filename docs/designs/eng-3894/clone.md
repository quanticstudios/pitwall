# gitClone

ENG-3861. Refused at `internal/web/projects.go:19`. The last served code is
`clone` in `internal/web/fs.go`, `fs_pin_linux.go` and
`internal/gitstat/clone.go` at `bf0525bc`. There it ran on Linux only and
answered `unsupported` elsewhere. Revised after the Opus review: findings
cl-1 to cl-4, and X2, X5, X6 through the README's building blocks.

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
  environment, else `ssh`. The review suggested appending because "ssh
  accepts the last `-o`"; ssh in fact keeps the first value it gets for
  each option (`ssh_config(5)`). Appending is still right, since it keeps
  the person's program and arguments, but a command that sets
  `BatchMode=no` itself wins. That is the person's own setting. The daemon
  runs in its own session with no controlling terminal (`detach`,
  `cmd/pitwall/sys_unix.go:33`), so ssh has no tty to prompt on, and the
  deadline kills it.
- stderr drained to the end on every exit; progress frames go through the
  deadline-aware queue (`queueControl` with the clone's context), so the
  end of git never waits on a slow client (C2).
- `childproc.Bound`, plus the Windows job object, so ssh and credential
  helpers die with git at the deadline.

A credential helper that pops a window anyway stays a residual of C3: it
is the user's own helper, and the deadline kills it.

## Operating systems

- Linux, macOS: served once B1, B3, B4 and B7 land.
- Windows: served once the job object and the handle-relative
  no-replace rename pass their tests, and the README's manual ReFS and
  OneDrive runs pass for the destination walk (X4, X6). Until then
  `gitClone` stays out of `welcome.capabilities` there and answers
  `unsupported`, as today.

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
