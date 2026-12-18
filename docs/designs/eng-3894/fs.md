# Workspace files: fsListDir, fsReadFile, fsSearchContent, fsWriteFile

ENG-3861. Refused at `internal/web/projects.go:19`. The last served code is
`internal/web/fs.go` and `internal/daemon/web_workspace.go` at
`bf0525bc` (branch `eng-3861-pre-squash-l4`). Revised after the Opus
review: findings fs-1 to fs-12 and X1, X5, X6 (README, "Response to the
Opus review").

## Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| F1 | The daemon validated a pathname and the worker opened it later. A symlink swapped in between let all four commands work on the replacement. Search also reopened its folder by path to enumerate it. | l4 review High #1 |
| F2 | The daemon authorized a resolved path before it captured a directory identity, so a plain-directory replacement in that interval passed. | l4 recheck3 #1 |
| F3 | The guard received the path resolved before the open, and resolved protected paths separately. A protected path re-pointed meanwhile left the handle outside the comparison. | l4 recheck4 #1 |
| F4 | Git's repo-top probe ran on a pathname the daemon resolved again, so it could not show that git checked the opened folder. This is the reason for the v0.6.0 refusal. | l4 recheck5 High #1, New 1 |
| F5 | `src` swapped to a relative symlink to `.git` after the link check let a write replace `.git/config`. Fixed at `bf0525bc` by writing through the parent handle; kept as a test. | l4 review High #2 |
| F6 | Saved account folders lost protection: a profile moved or removed while a chat still used its folder; archive dropped the chat from the inventory before its provider closed; archived records were never in it; an account folder inside an allowed repo, or one that is a repo top, was not checked. | l4 recheck3 New 1, recheck4 New 1, recheck5 New 2 |
| F7 | The account-folder guard read `c.cfg.ProfileEnv` under `d.mu` while a failed provider switch rewrote `c.cfg` on the chat loop. | l4 recheck4 new #1 |
| F8 | Search budgets: git output fully buffered and sorted before the cap; skipped files not charged; long paths could push a reply over the transport limit; a deadline returned `invalid`; untracked enumeration and `WalkDir` read whole folders before the cap; the last file could cross the byte budget. | l4 review Medium #3 and #9, recheck2, recheck3 |
| F9 | The git probe ran on the WebSocket reader for up to 5 s, before the command slot. | l4 recheck5 Medium 4 |
| F10 | A readable workspace behind a traverse-only ancestor failed, reported as `conflict`. | l4 recheck3 Medium 5 |
| F11 | Not in the l4 reviews. A hard link in the repo to a file outside it (`ln ~/.ssh/id_ed25519 repo/x`) would be served by `fsReadFile`. On Windows and macOS, `.GIT`, `.git.` and the 8.3 name `GIT~1` name the same folder as `.git`, in the root and in any nested repo. | new, Opus fs-8 |
| F12 | The phone's `GET /api/file` serves markdown and images from any tab's folder through `os.OpenRoot` (follows links on the path) with a pin taken at first read, outside every gate here. | l4 recheck6 High #2, Opus fs-1 |
| F13 | `fsWriteFile` can write agent config (`.claude/settings.json`, `.mcp.json`, `.envrc`, ...). A hook planted there runs at the next agent start, outside the guarded tab's deny list, which checks tool calls only. | Opus fs-9 |
| F14 | A git folder redirect (a gitfile, a `.git` symlink, `core.worktree`) makes `ls-files` list another tree. | Opus X1, fs-6 |

## Fix

### Authorization: the opened handle against the tab's stored identity

`WorkspaceRoot(sessionID)` in the daemon:

1. Find the chat's tab under `d.mu`. Copy its `Trust` (README B2). A tab
   without `Trust` answers `refused` with the reason: made by a web client
   or the phone, from an import, from before the upgrade, or dropped at a
   restart. Only the sidebar's "Allow web access" gives it trust.
2. Outside `d.mu`, inside the command's slot goroutine (not the reader, F9),
   walk `Trust.Path` with `pinned.Open` (B1). That path was resolved once
   when the tab was trusted; nothing resolves it again (Opus X6).
3. Compare the handle's `pinned.ID` with `Trust.RepoID`. Anything else
   answers `refused`. Nothing after this resolves a path (F1 to F4).
4. Refuse when the handle is the home folder or one of its ancestors. The
   daemon records those IDs once at start, from `pinned.Open` of the
   resolved `os.UserHomeDir()` and each parent.

There is no git probe in the authorization. `RepoID` was a repo top when
the tab was trusted; a later `git rev-parse --show-prefix` through
`pinned.Git` (B3) only reports whether it still is, for the error text.

The phone's `GET /api/file` (`internal/remote/file.go:211`) goes through
the same `WorkspaceRoot` and the same element rules (F12). `Server.folder`
(`file.go:163`), its `os.OpenRoot` of a path and its first-read pin go
away. A consequence: the phone stops showing files from tabs without
`Trust`, a plain non-repo folder included. Those tabs would need their own
trust record, which B2 gives only to repo tops; the phone shows the
reason instead.

### Paths below the root

Kept from `bf0525bc` (`relPath`, `openDir`): slash-separated, relative,
no `..`, `.` or empty element, each element opened through the previous
handle and checked to be what `Lstat` saw. Added:

- Each element must be exactly a directory or, at the end, exactly a
  regular file. On Windows that refuses junctions and other reparse
  points too.
- Git's own name rules on every element at every depth, on every OS, since
  repos move between machines (F11, Opus fs-8): git's `is_ntfs_dotgit`
  (`.git` in any case, trailing dots and spaces, `GIT~1`, an alternate
  data stream suffix such as `::$INDEX_ALLOCATION`) and `is_hfs_dotgit`
  (`.git` with HFS+ ignorable code points removed). Names are compared
  after NFC normalization, since APFS ignores the difference (Opus fs-12).
- On every OS: any element containing `:` or `\`, or ending in `.` or a
  space, is refused. Windows reserved device names (`CON`, `PRN`, `AUX`,
  `NUL`, `COM1` to `COM9`, `LPT1` to `LPT9`, in any case, with or without
  an extension) are refused (Opus fs-11).
- `.worktrees/.trash` at the root is refused, so removed trees never show
  in listings or search (Opus rw-6).
- A regular file with a link count above 1 is refused with the existing
  `errLinked` (`internal/remote/file.go:30`), not a second copy (F11, Opus
  fs-10). On Windows the count is `NumberOfLinks` from the handle. Git
  never makes hard links in a work tree, but pnpm, Bazel and `cp -al` do;
  reads of those files are refused (README A6).
- Account folders (F6, Opus fs-7, X6). The daemon keeps the paths of every
  account folder: every profile in config, every live chat's saved
  `ProfileEnv`, every archived chat's saved folders. A path leaves the
  list only when a full recompute (config reload, archive deletion) finds
  no record naming it, so the archive ordering in l4 recheck4 cannot open
  a gap. The list is fed from the chat loop by message and has its own
  mutex, so it never reads `c.cfg` from another goroutine (F7). Per
  request, each path is resolved with `filepath.EvalSymlinks` and the
  target's ID taken; following links is the safe direction here, because
  it protects the folder the provider actually uses (`~/.claude` linked
  into a dotfiles repo protects the dotfiles copy). A path that does not
  exist protects nothing, since no provider can use it either. Any other
  resolve error refuses every fs command with that reason. Each element of
  the walk, and each ancestor the root's walk passed, is compared with
  those IDs; a match answers `refused`. Recomputing per request costs a
  handful of `stat` calls and removes the stale-ID gap of a profile folder
  deleted and recreated.

### fsSearchContent

- Enumeration: `git ls-files -z --cached --others --exclude-standard`
  started with `pinned.Git` in the root handle, read as a stream. The
  daemon kills it at the file cap or the deadline (10 s). Memory: see
  README A3 (Opus fs-2). There is no non-git walker any more: the root is
  always a repo top.
- Each listed name is opened through the handle walk above. That is why a
  git folder redirect is harmless here (F14, Opus fs-6): a listing of
  another tree can only produce names that fail to open, or open the
  file of that name in this tree. A name that fails to open is skipped
  silently; it never appears in a reply or an error text. `pinned.Git`'s
  `.git` check turns a redirect it sees into `refused` before that.
- Byte budget: each file is read through `io.LimitReader` with the budget
  left, so a read never crosses it. Skipped binary and oversized files are
  charged for what was read. A listed path over 4096 bytes is skipped.
- Reply: each match is measured encoded before it is added; the reply
  stops below `maxSearchReply`.
- Deadline or any bound answers `ok` with `truncated: true`, never
  `invalid`.

### fsWriteFile

Needs `git.write`. Writes through the verified parent handle, as at
`bf0525bc`: a temporary file created `O_EXCL` in the parent, written,
synced, then `Root.Rename` onto the final name. An existing final name must
be a regular file with one link; a symlink there is refused, not replaced.
Missing parent folders are created one at a time with `Mkdir` through the
handle, then opened and checked like any other element.

Writes also refuse, at any depth and after case folding and NFC, the
folders `.claude`, `.codex`, `.gemini` and `.pitwall`, and the files
`.mcp.json` and `.envrc` (F13). A web client that wants to change agent
config does it on the machine.

### Error codes

`EACCES` and `EPERM` from the walk answer `refused` with "pitwall cannot
open a folder on the way", not `conflict` (F10). On Linux B1 opens
ancestors with `O_PATH`, so a traverse-only ancestor no longer fails at
all (Opus fs-3).

### Schema

The results table in `docs/web-protocol.schema.json` and `docs/web-protocol.md` lists every
`refused` reason the gate gives: no trust (and why), home folder or an
ancestor of it, account folder, git folder mismatch, a refused name, a
hard link (Opus fs-4).

## Operating systems

- Linux, macOS: as above. macOS uses the `__exec-in` helper for the git
  listing; nothing reads `/proc`.
- Windows: `os.Root` handles block renames of every opened folder, so the
  swap races cannot happen while a command holds them. The swap tests are
  skipped there and replaced by a test that the rename fails while held.
  Tests set `USERPROFILE`, not `HOME` (l4 recheck5 #5). Windows is cleared
  only after the README's manual runs on a Dev Drive (X4) and under a
  OneDrive `Documents` folder (X6).

## What stays refused

Nothing, once B1 to B3 land. A tab with no `Trust` is refused per tab until
the local user picks "Allow web access".

## Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestFSRootSwapBeforeOpen`: the tab folder becomes a symlink to another repo before `pinned.Open` | F1 | l4 review High #1 |
| `TestFSRootPlainReplacement`: a hook between open and the identity check replaces the tab folder with a plain folder that is another repo's top | F2, F4 | l4 recheck3 #1, recheck5 High #1 |
| `TestFSProtectedRetarget`: an account folder's path is re-pointed during the check; the handle is still refused | F3 | l4 recheck4 #1 |
| `TestFSAllCommandsKeepHandle`: after the open, the tab folder is renamed away and another put in its place; list, read, search and write all act on the original | F1 | l4 review High #1 |
| `TestFSSearchListingSwap`: the folder is swapped while git lists it; results come only from files opened through the handle | F1 | l4 review High #1, recheck2 #1 |
| `TestFSGitDirRedirect`: `.git` becomes a gitfile to another repo, then `core.worktree` names another tree; search answers `refused` or returns only names opened through the handle, and no other tree's name is in any reply or error | F14 | Opus X1, fs-6 |
| `TestFSWriteParentSwapToGit` (kept from `bf0525bc`) | F5 | l4 review High #2 |
| `TestFSGitAliases`: `.GIT`, `.git.`, `.git` with a trailing space, `GIT~1`, `.git::$INDEX_ALLOCATION`, `.g\u200cit` are refused | F11 | new |
| `TestFSNestedDotGit`: the same names inside `vendor/x/` are refused | F11 | Opus fs-8 |
| `TestFSNormalization`: an NFD spelling of a refused name is refused | F11 | Opus fs-12 |
| `TestFSWindowsReservedNames`: `nul`, `CON.txt`, `com1.log` at the end and in the middle of a path | names | Opus fs-11 |
| `TestFSTrashHidden`: `.worktrees/.trash` is refused and absent from search | names | Opus rw-6 |
| `TestFSHardLinkRefused`: the answer carries `errLinked`'s text | F11 | new, Opus fs-10 |
| `TestFSWriteAgentConfigRefused`: `.claude/settings.json`, `sub/.mcp.json`, `.ENVRC` | F13 | Opus fs-9 |
| `TestFSAccountMovedOrRemoved`: profile edited, then removed, while a chat keeps its saved folder | F6 | l4 recheck3 New 1 |
| `TestFSAccountArchiveWindow`: a request between archive and provider close, and after archive, is refused | F6 | l4 recheck4 New 1 |
| `TestFSAccountInsideRepo`, `TestFSAccountIsRepoTop` | F6 | l4 recheck5 New 2 |
| `TestFSAccountFolderSymlinked`: `~/.claude` is a link into a repo the tab trusts; the target is refused | F6 | Opus X6 |
| `TestFSAccountFolderRecreated`: the profile folder is deleted and made again; the new folder is refused | F6 | Opus fs-7 |
| `TestFSAccountSetRace` under `-race`: a failed provider switch and a rename during requests | F7 | l4 recheck4 new #1, recheck6 Medium 3 |
| `TestFSSearchBounds`: a huge untracked folder is killed at the deadline with `truncated`; the last file stops at the budget; skipped bytes count; the reply stays under its cap; long paths are skipped | F8 | l4 review Medium #3 #9, recheck2, recheck3 |
| `TestFSSearchMemoryCap` (Linux): a listing over the cap is killed and answers `truncated` | F8 | Opus fs-2 |
| `TestFSAuthOffReader`: a 5 s fake check on one request does not delay the next frame on the connection | F9 | l4 recheck5 Medium 4 |
| `TestFSTraverseOnly`: a traverse-only ancestor is served on Linux and answers `refused` with the permission reason on macOS | F10 | l4 recheck3 Medium 5, Opus fs-3 |
| `TestFSRenameBlockedWhileOpen` (Windows) | F1 to F4 | l4 recheck2 Additional 3 |
| `TestFSRepoIDRestart`: a tab whose folder was replaced while the daemon was down is refused until "Allow web access" | B2 | new |
| `TestWebStartGivesNoTrust`: a web `start` in `~/other-repo`, then every fs command; all `refused` | gate | Opus X5 |
| `TestPhoneFileUsesGate`: `/api/file` on an untrusted tab, a swapped tab folder, an account folder, a hard link; all refused | F12 | l4 recheck6 High #2, Opus fs-1 |
| Schema check: every `refused` reason above is in the results table | schema | l4 recheck5 Low 6, Opus fs-4 |
