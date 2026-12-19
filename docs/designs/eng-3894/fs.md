# Workspace files: fsListDir, fsReadFile, fsSearchContent, fsWriteFile

ENG-3861. Refused at `internal/web/projects.go:19`. The last served code is
`internal/web/fs.go` and `internal/daemon/web_workspace.go` at
`bf0525bc` (branch `eng-3861-pre-squash-l4`). Revised after the Opus
review (fs-1 to fs-12, X1, X5, X6) and the Sol review (fs-s1 to fs-s9).
Every finding of both is answered in
[Response to the reviews](#response-to-the-reviews).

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
   resolved `os.UserHomeDir()` and each parent. Every element below the
   root is compared with the home ID too, so a bind mount of the home
   folder inside the repo is refused (Sol fs-s5).

One function, `WorkspaceRoot` plus the element rules below, serves `/ws`
and the phone. Neither entry point has a check of its own, and
`TestFSPolicyWebAndPhone` runs one table of cases through both (Sol
fs-s1).

Handle lifetime (README B8). The root handle, every element handle and
every file handle belong to the command's slot goroutine and are closed
by `defer` on every return, cancellation included. Nothing here keeps a
handle in daemon state.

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
  daemon kills it at the file cap or the deadline (10 s). There is no
  non-git walker any more: the root is always a repo top.
- Listing memory (Opus fs-2, Sol fs-s2). On Linux the `__exec-in` helper
  sets `RLIMIT_AS` to 2 GiB for the listing; on Windows the job object
  sets `JOB_OBJECT_LIMIT_PROCESS_MEMORY` to 2 GiB. git killed by either
  answers `ok` with `truncatedBy: "memory"`. macOS accepts `RLIMIT_AS`
  but does not enforce it, so there is no bound to test, and macOS fails
  closed: the listing is `--cached` only and the reply says
  `untrackedSearched: false`. The index git loads is the repo's own, and
  every `git status` in the sidebar loads it too. This replaces the
  reviewed draft's written acceptance (README A3): where both reviews
  differ, Opus offered "accept it in writing" and Sol asked for an
  acceptance criterion, and a criterion we can test beats a residual we
  cannot.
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
  `invalid`. The table below says which.

### Limits, truncation, cancellation and errors (Sol fs-s2, fs-s3)

A limit pitwall sets ends the command with `ok`, what it has so far,
`truncated: true` and `truncatedBy` naming the limit. A resource the
operating system ran out of is not a limit pitwall set: it answers `busy`
with no partial result, because a silent gap in a search would look like
"no match".

| Command | Limit | Value | When hit |
| --- | --- | --- | --- |
| `fsListDir` | entries returned | `limit`, default 1000, at most 5000, after sorting | `truncatedBy: "entries"` |
| `fsListDir` | entries scanned | 100,000 (`maxListScan`) | `truncatedBy: "scan"` |
| `fsReadFile` | size | 1 MiB (`maxFileBytes`) | `tooLarge`, no text |
| `fsWriteFile` | size | 1 MiB | `tooLarge`, nothing written |
| `fsSearchContent` | files | 20,000 | `truncatedBy: "files"` |
| `fsSearchContent` | bytes read | 64 MiB, each read capped at what is left | `truncatedBy: "bytes"` |
| `fsSearchContent` | matches | `limit`, default 100, at most 1000 | `truncatedBy: "matches"` |
| `fsSearchContent` | reply | 2 MiB encoded (`maxSearchReply`) | `truncatedBy: "reply"` |
| `fsSearchContent` | time | 10 s | `truncatedBy: "deadline"` |
| `fsSearchContent` | listing memory | 2 GiB on Linux and Windows | `truncatedBy: "memory"` |
| all | path length | 4096 bytes | a listed name is skipped; a requested one is `invalid` |
| all | `EMFILE`, `ENFILE`, `ENOMEM`, Windows `ERROR_NO_SYSTEM_RESOURCES` | | `busy`, "the daemon is out of <resource>; try again" |

Cancellation. A command ends when its connection closes or the daemon
stops. The slot's context is cancelled, git is killed with its process
group or job, every handle closes through its `defer`, the slot is free,
and no reply is sent. The next request, on any connection, starts from
nothing: `TestFSCancelLargeListing` checks that it answers `ok`.

Enumeration errors and partial reads:

- `fsListDir`. An empty folder answers `entries: []`, never `null`. A
  `ReadDir` error part way answers the error and no partial list:
  `ENOENT` or `ESTALE` (the folder went away) is `conflict`, `EACCES` is
  `refused`. An entry whose type cannot be read is listed with `kind:
  "other"`. A name that is not valid UTF-8 cannot travel in JSON and
  could not be named back: it is left out and counted in `skipped`. On
  Windows that covers names with an unpaired surrogate.
- `fsReadFile` is all or nothing. A read error answers the error with no
  text. The handle's size and modification time, from `fstat` before and
  after the read, must match, or the answer is `conflict` with "the file
  changed while pitwall read it".
- `fsSearchContent`. A listed file that fails to open or read is skipped,
  charged for what was read and counted in `skipped`; its name never
  appears (F14).

### Durability (Sol fs-s3)

`fsWriteFile` answers `ok` only after the temporary file is flushed with
`File.Sync` (Go uses `F_FULLFSYNC` on macOS, `FlushFileBuffers` on
Windows), renamed over the final name, and, on Linux and macOS, the
parent folder is flushed through its handle. After `ok` the new bytes
survive a daemon crash or restart, and a power loss on a file system
that honours flushes. Windows has no folder flush; NTFS and ReFS journal
the rename. The rename is the commit point (README B9):

- A failure before it removes the temporary file through the parent
  handle and answers the error. The old file is untouched.
- A failure of the folder flush after it answers `ok` with `warning:
  "written; the folder was not flushed to disk"`.

`bf0525bc` closed the file without a flush; that changes here. One write
covers one file. There is no transaction across files.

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
hard link, no stable file identity (Opus fs-4). The new reply fields
`truncatedBy`, `skipped`, `untrackedSearched` and `warning` go in the
same pull request.

## Operating systems and file systems (Sol fs-s4 to fs-s6)

A command is advertised on an OS only when every row for that OS below
passes in a CI job that gates the merge (README "Shared acceptance
criteria"). A capability missing at run time fails closed for that
request.

| OS | Tested in CI | Behaviour that differs | Fails closed when |
| --- | --- | --- | --- |
| Linux | ext4 (the runner's disk), tmpfs, and xfs and btrfs loop images in the job; a tmpfs mounted inside a repo in a user namespace | B1 opens ancestors with `O_PATH`, so a traverse-only ancestor is served. The walk crosses mount points (a mount point is a plain folder to `Lstat`); IDs carry `st_dev`, and each element is compared with the home and account IDs, so a protected folder bind-mounted inside the repo is refused. | `statx` gives no birth time (NFS, many FUSE file systems): `unsupported`, "this file system gives no stable file identity". |
| macOS | APFS case-insensitive (the runner's disk) and a case-sensitive APFS disk image made with `hdiutil` in the job | Case: refused-name checks fold case and NFC whatever the volume; replies carry names as `readdir` gives them (NFD on HFS+, as created on APFS), and a request opens either form on APFS. A traverse-only ancestor answers `refused` with the permission reason. Search lists tracked files only (`untrackedSearched: false`), since `RLIMIT_AS` is not enforced. | as Linux, for a volume with no birth time |
| Windows | NTFS (the runner's `C:`) and ReFS (a Dev Drive VHD made in the job, which runs as admin) | Handle sharing: `pinned` opens every folder on the chain with `FILE_SHARE_READ\|FILE_SHARE_WRITE`, never `FILE_SHARE_DELETE`, and `TestPinnedShareMode` checks, on the Go version in `go.mod`, that a rename of each held folder fails. If Go's `os.Root` opens with `FILE_SHARE_DELETE`, `pinned` holds one more handle per folder, opened through `x/sys/windows` without it. While a command runs, the agent cannot rename a folder on the chain; commands are bounded by their deadline. A file another program holds without `FILE_SHARE_READ` answers `busy` ("another program has the file open"), not `refused`; search skips it. Long names: every open is relative to a handle, so `MAX_PATH` does not apply; an element over 255 UTF-16 units is `invalid`. Case: NTFS folders are case-insensitive unless made case-sensitive with `fsutil`; the name rules fold case either way. Tests set `USERPROFILE`, not `HOME` (l4 recheck5 #5). | an ID that does not bind, as above |

Not in CI: a OneDrive Known Folder Move `Documents` folder (X6). One
manual run there, recorded in the pull request, clears Windows. Until
then the fs commands stay out of `welcome.capabilities` on Windows.

## What stays refused

Nothing, once B1 to B3 land. A tab with no `Trust` is refused per tab until
the local user picks "Allow web access". On macOS, search of untracked
files, until macOS has a memory bound a test can see. Windows, until the
OneDrive run.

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
| `TestFSPolicyWebAndPhone`: one table (untrusted tab, swapped folder, account folder, hard link, `.git` alias, reserved name) through `/ws` and `/api/file`; the same verdict and code from both | gate | Sol fs-s1 |
| `TestFSCancelLargeListing`: the connection closes during a search of a 200,000-file tree; git is gone, the handle count is back where it was, and the next request answers `ok` | cancel | Sol fs-s7 |
| `TestFSByteBudgetBoundary`: files that sum to exactly the budget, then one byte over; `TestFSReadFileSizeBoundary` at 1 MiB and 1 MiB + 1 | limits | Sol fs-s7 |
| `TestFSInvalidUTF8Names` (Linux): a name with byte `0xff` is left out of a listing and counted in `skipped`; `TestFSEmptyDir`: `entries: []` | enum | Sol fs-s7 |
| `TestFSHandlesReleased`: 200 failed and 200 cancelled requests; the daemon's open handle count (Linux `/proc/self/fd`, Windows `GetProcessHandleCount`) and child process count return to their start | lifetime | Sol fs-s7 |
| `TestFSWriteDurability`: a fake syncer sees file flush, rename, folder flush, in that order; a failure before the rename leaves the old bytes and no temporary file; a failed folder flush answers `ok` with the warning | durability | Sol fs-s3, fs-s7 |
| `TestFSReadChangedDuringRead`: a file grows while it is read; `conflict`, no text | partial | Sol fs-s3 |
| `TestFSListDirReadError`: the folder is removed part way through `ReadDir`; `conflict`, no partial list | enum | Sol fs-s3 |
| `TestFSOutOfHandles` (Linux): in a child test process with `RLIMIT_NOFILE` lowered, a search answers `busy`, not `truncated` | limits | Sol fs-s2 |
| `TestFSNoBirthTime`: a fake stat source with no birth time; every fs command answers `unsupported` | identity | Sol fs-s4 |
| `TestFSMountBoundary` (Linux, user namespace): a tmpfs at `repo/sub` is listed and read; a bind mount of the home folder at `repo/h` is refused | mounts | Sol fs-s5 |
| `TestFSMacCaseSensitiveVolume` (macOS image): `README` and `readme` are two files there and one on the runner's disk; the name rules refuse `.GIT` on both | case | Sol fs-s5 |
| `TestFSMacUntrackedNotSearched` (macOS): an untracked file's match is absent and `untrackedSearched` is false | memory | Sol fs-s2 |
| `TestPinnedShareMode` (Windows): each held folder refuses a rename | sharing | Sol fs-s6 |
| `TestFSWindowsSharing`: a file held open without `FILE_SHARE_READ` answers `busy` to a read and is skipped by search | sharing | Sol fs-s6 |
| `TestFSWindowsLongPath`: a file 400 characters deep is read; a 256-unit element is `invalid` | names | Sol fs-s6 |
| `TestFSWindowsCase`: `.Git` and `GIT~1` refused on NTFS and ReFS; a case-sensitive folder made with `fsutil` holds `a` and `A`, both listed | case | Sol fs-s6 |

## Response to the reviews

### Opus review (`eng-3894-opus-design-review.md`, at `37799600`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| fs-1 | Phone `GET /api/file` bypasses the gate (l4 recheck6 High #2) | Closed | `/api/file` goes through `WorkspaceRoot`; `remote.Server.folder`'s `os.OpenRoot` and pin (`internal/remote/file.go:163`) go away. Tabs without `Trust` stop serving files to the phone. `TestPhoneFileUsesGate`. |
| fs-2 | Untracked listing memory is bounded in time, not memory | Closed (was accepted as A3 in round 1) | Memory caps on Linux and Windows; macOS lists tracked files only. |
| fs-3 | F10: `O_PATH` serves traverse-only ancestors | Closed on Linux | README B1. macOS answers `refused` with the reason. |
| fs-4 | Schema results table must list home and ancestor refusals | Closed | "Schema". |
| fs-5 | `c.cfg.Workspace` read off the loop (l4 recheck6 Medium 3) | Closed | README build step 1 fixes `chats.go:518`, `:532`; the account set is fed from the loop; `-race` test. |
| fs-6 | X1 for search: say why it is safe, test it | Closed | fsSearchContent says it; `TestFSGitDirRedirect`. |
| fs-7 | Account IDs recorded at save time go stale | Closed | The set keeps paths; IDs are taken per request. |
| fs-8 | `.git` checked at the root only | Closed | git's `is_ntfs_dotgit`/`is_hfs_dotgit` on every element. |
| fs-9 | `fsWriteFile` can plant agent config that runs programs | Closed | Writes refuse `.claude/`, `.codex/`, `.gemini/`, `.pitwall/`, `.mcp.json`, `.envrc` at any depth. |
| fs-10 | Reuse `errLinked`; nlink > 1 refusals | Closed | `errLinked` (`internal/remote/file.go:30`); README A6. |
| fs-11 | Windows reserved names | Closed | Element rules. |
| fs-12 | macOS normalization | Closed | Names compared after NFC. |
| X1, X5, X6 | Git folder redirect, provenance, strict walk | Closed in the README | README B2, B3; `TestFSGitDirRedirect`, `TestWebStartGivesNoTrust`, `TestFSAccountFolderSymlinked`. |

### Sol review (`eng-3894-sol-design-review.md`, at `df2fd6ee`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| fs-s1 | Keep traversal, access and name rules inside one abstraction with one policy for every entry point | Closed | `WorkspaceRoot` and the element rules serve `/ws` and the phone; `TestFSPolicyWebAndPhone`. |
| fs-s2 | Consistent truncation and cancellation for every search limit, resource exhaustion included; make resource limits an acceptance criterion, not an optional follow-up | Closed; Sol picked over Opus | The limits table and `truncatedBy`; OS exhaustion is `busy`; macOS fails closed on untracked files instead of the written acceptance Opus allowed. |
| fs-s3 | Present enumeration errors and partial reads; say whether writes survive a restart | Closed | "Limits, truncation, cancellation and errors"; "Durability". |
| fs-s4 | A support matrix for file systems without reliable identities | Closed | The OS table; no birth time answers `unsupported`. |
| fs-s5 | Linux mount boundaries and traverse-only; macOS case, normalization and the resource-limit difference | Closed | The OS table; `TestFSMountBoundary`, `TestFSMacCaseSensitiveVolume`, `TestFSMacUntrackedNotSearched`. |
| fs-s6 | Windows handle sharing, name policy on NTFS and ReFS, sharing failures, long names, case | Closed | The OS table; ReFS is now in CI, not manual; the Windows tests above. |
| fs-s7 | Tests: web and phone parity, cancel then succeed, byte boundaries, invalid UTF-8, empty folders, handles released, write status and durability | Closed | The tests above. |
| fs-s8 | OS-specific tests must not be optional | Closed | README "Shared acceptance criteria": advertisement follows gating CI jobs per OS. |
| fs-s9 | A postcondition check is a diagnostic, not enforcement | Agreed, wording | README B3 step 3 and B7's tripwire are labelled as diagnostics; no decision here rests on them. |
