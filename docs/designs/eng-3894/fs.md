# Workspace files: fsListDir, fsReadFile, fsSearchContent, fsWriteFile

ENG-3861. Refused at `internal/web/projects.go:19`. The last served code is
`internal/web/fs.go` and `internal/daemon/web_workspace.go` at
`bf0525bc` (branch `eng-3861-pre-squash-l4`).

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
| F11 | Not in the reviews. A hard link in the repo to a file outside it (`ln ~/.ssh/id_ed25519 repo/x`) would be served by `fsReadFile`. On Windows and macOS, `.GIT`, `.git.` and the 8.3 name `GIT~1` name the same folder as `.git`. | new |

## Fix

### Authorization: the opened handle against the tab's stored identity

`WorkspaceRoot(sessionID)` in the daemon:

1. Find the chat's tab under `d.mu`. Copy `RepoID` (B2) and the tab's path.
   A tab without `RepoID`, or whose chat's folder came from an import,
   answers `refused`.
2. Outside `d.mu`, inside the command's slot goroutine (not the reader, F9),
   resolve the path once with `filepath.EvalSymlinks` as a hint, and open
   it with `pinned.Open` (B1).
3. Compare the handle's `pinned.ID` with `RepoID`. Equal means this is the
   folder the local user's tab named when the user opened it. Anything
   else answers `refused`. Nothing after this resolves a path (F1 to F4).
4. Refuse when the handle is the home folder or one of its ancestors. The
   daemon records those identities once at start, from `pinned.Open` of
   `os.UserHomeDir()` and each parent.

There is no git probe in the authorization. `RepoID` was a repo top when
the user opened the tab; a later `git rev-parse --show-prefix` through the
pinned handle (B3) only reports whether it still is, for the error text.

### Paths below the root

Kept from `bf0525bc` (`relPath`, `openDir`): slash-separated, relative,
no `..`, `.` or empty element, no `.git` element, each element opened
through the previous handle and checked to be what `Lstat` saw. Added:

- Each element must be exactly a directory or, at the end, exactly a
  regular file. On Windows that refuses junctions too.
- A regular file with a link count above 1 is refused (F11). Git never
  makes hard links in a work tree. On Windows the count is
  `NumberOfLinks` from the handle.
- Name rules are not enough on case-folding file systems, so the walk
  also compares each element's identity with the root's `.git` entry,
  taken through the root handle at the start (F11). On Windows any element
  containing `:`, or ending in `.` or a space, is refused before the open.
- Account folders (F6). The daemon keeps an `accountDirs` set of
  identities: the folders of every profile in config, of every live chat's
  saved `ProfileEnv`, and of every archived chat's saved folders (read from
  `config.json` at start, then updated on save, archive, unarchive and
  import). An entry leaves the set only when a full recompute (config
  reload, archive deletion) finds no record naming that folder, so the
  archive ordering in l4 recheck4 cannot open a gap. Each element of the
  walk, and each ancestor `pinned.Open` passed for the root, is compared
  with the set; a match answers `refused`. The set has its own mutex and
  is fed from the chat loop by message, so it never reads `c.cfg` from
  another goroutine (F7).

### fsSearchContent

- Enumeration: `git ls-files -z --cached --others --exclude-standard`
  started with `pinned.Command` in the root handle, read as a stream. The
  daemon kills it at the file cap or the deadline; git's own memory for
  untracked files is bounded by that kill, not by pitwall (F8). There is
  no non-git walker any more: the root is always a repo top.
- Each listed name is opened through the handle walk above, so a listing
  of the wrong folder could only produce names that fail to open.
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

### Error codes

`EACCES` and `EPERM` from the walk answer `refused` with "pitwall cannot
open a folder on the way", not `conflict` (F10). A repo top behind a
traverse-only folder is then refused, with that reason, rather than served
through a path-based open.

## Operating systems

- Linux, macOS: as above. macOS uses the `__exec-in` helper for the git
  listing; nothing reads `/proc`.
- Windows: `os.Root` handles block renames of every opened folder, so the
  swap races cannot happen while a command holds them. The swap tests are
  skipped there and replaced by a test that the rename fails while held.
  Tests set `USERPROFILE`, not `HOME` (l4 recheck5 #5).

## What stays refused

Nothing, once B1 to B3 land. A tab with no `RepoID`, or one that lost it on
restart, is refused per tab until the user opens it again on the machine.

## Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestFSRootSwapBeforeOpen`: the tab folder becomes a symlink to another repo between `EvalSymlinks` and `pinned.Open` | F1 | l4 review High #1 |
| `TestFSRootPlainReplacement`: a hook between open and the identity check replaces the tab folder with a plain folder that is another repo's top | F2, F4 | l4 recheck3 #1, recheck5 High #1 |
| `TestFSProtectedRetarget`: an account folder's path is re-pointed during the check; the handle is still refused | F3 | l4 recheck4 #1 |
| `TestFSAllCommandsKeepHandle`: after the open, the tab folder is renamed away and another put in its place; list, read, search and write all act on the original | F1 | l4 review High #1 |
| `TestFSSearchListingSwap`: the folder is swapped while git lists it; results come only from files opened through the handle | F1 | l4 review High #1, recheck2 #1 |
| `TestFSWriteParentSwapToGit` (kept from `bf0525bc`) | F5 | l4 review High #2 |
| `TestFSGitAliases`: `.GIT`, `.git.`, `GIT~1`, `.git::$INDEX_ALLOCATION` are refused | F11 | new |
| `TestFSHardLinkRefused` | F11 | new |
| `TestFSAccountMovedOrRemoved`: profile edited, then removed, while a chat keeps its saved folder | F6 | l4 recheck3 New 1 |
| `TestFSAccountArchiveWindow`: a request between archive and provider close, and after archive, is refused | F6 | l4 recheck4 New 1 |
| `TestFSAccountInsideRepo`, `TestFSAccountIsRepoTop` | F6 | l4 recheck5 New 2 |
| `TestFSAccountSetRace` under `-race`: a failed provider switch during requests | F7 | l4 recheck4 new #1 |
| `TestFSSearchBounds`: a huge untracked folder is killed at the deadline with `truncated`; the last file stops at the budget; skipped bytes count; the reply stays under its cap; long paths are skipped | F8 | l4 review Medium #3 #9, recheck2, recheck3 |
| `TestFSAuthOffReader`: a 5 s fake probe on one request does not delay the next frame on the connection | F9 | l4 recheck5 Medium 4 |
| `TestFSTraverseOnly`: a traverse-only ancestor answers `refused` with the permission reason | F10 | l4 recheck3 Medium 5 |
| `TestFSRenameBlockedWhileOpen` (Windows) | F1 to F4 | l4 recheck2 Additional 3 |
| `TestFSRepoIDRestart`: a tab whose folder was replaced while the daemon was down is refused until reopened | B2 | new |
