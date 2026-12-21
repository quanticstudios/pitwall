# Handoff: exportHandoff, applyHandoff

ENG-3860. Refused at `internal/web/worktree.go:47`. The last served code
is `ExportHandoff` in `internal/gitstat/handoff.go` at `9f19495f` and
`ApplyHandoff` at `aca1eb98`. Revised after the Opus review (export
ex-1 to ex-3 and ships alone; apply stays refused, ap-1 to ap-7) and the
Sol review (ho-s1 to ho-s7). Every finding of both is answered in
[Response to the reviews](#response-to-the-reviews).

## Threats

| # | Race or loss path | Review |
| --- | --- | --- |
| H1 | A symlinked `.worktrees` put the checkout outside the repo. With submodule initialization on, the incoming commit could point git at a new URL and keep it in the repo's config. | l3 review #3 |
| H2 | Imported chat metadata could grant repo access and replace a chat: an imported `dir` added a repo to the allowlist, a matching ID replaced an archive. Then: legacy `import` could replace the handoff's archive; an ID collision was found only after checkout; a concurrent unarchive could duplicate an ID. | l3 review #4, recheck #4, recheck (c), recheck3 #3 |
| H3 | The path check came before checkout and the canonical recheck after, leaving a folder-swap window. Git writes the checkout by path, which an agent in the repo can redirect while it runs. This is the v0.6.0 refusal for apply. | l3 recheck #3, `worktree.go:50` |
| H4 | Export read git state, untracked files included, from the chat's recorded folder, which could come from an archived import and never passed `webRoot`. This is the v0.6.0 refusal for export. | l3 recheck2 #2 |
| H5 | The export buffer embedded `bytes.Buffer`, so `io.Copy` used its promoted `ReadFrom` and skipped the capped `Write`. | l3 recheck2 #4 |
| H6 | Not in the reviews. Export copied `.git/index` with `os.ReadFile` on a path (`handoff.go:104` at `9f19495f`); a symlink or FIFO there redirects or blocks the read. | new |
| H7 | The schema rejected providers the exporter emits. Closed; kept as a test. | l3 recheck #6 |
| H8 | Export's git follows the folder's own `.git`: a planted gitfile or `core.worktree` exports another repo's commits and another tree's files. | Opus ex-1, X1 |
| H9 | The filter refusal is check-then-act: an agent adds `filter.x.clean` after the check, and `add -A` runs it as the daemon. | Opus ex-2, X2 |

## exportHandoff

1. Live chats only. The chat's tab must have `Trust` (README B2) and the
   chat's folder must not come from an import. Walk `Trust.Path` with
   `pinned.Open` and match its ID, as fs.md does (H4). Needs `git.write`:
   the export carries uncommitted files off the machine.
2. Every git runs with `pinned.Git` (README B3) in that handle, so a
   gitfile, a `.git` symlink or `core.worktree` planted before the run is
   refused, and one planted during it turns the export into `conflict`
   (H8, Opus ex-1). A swap and swap back inside one run is README A1.
3. Commits: a bundle of `HEAD ^<base>`, where the base is the merge base
   with the upstream, else with the default branch, as `ExportHandoff`
   picked it at `9f19495f`. The client sends no basis; the daemon picks it
   from refs the receiving side can fetch. A branch with neither has no
   base, the bundle is its whole history, and over the limit the answer is
   `ErrHandoffSize` with "push the branch first" (Opus ex-3).
4. The index without filters (H9, Opus ex-2). Pitwall never runs `add`, so
   no clean filter runs, and the filter refusal of the reviewed draft is
   dropped for export:
   - `git ls-files -z --cached --others --exclude-standard` lists the
     names; it runs no program with `core.fsmonitor=false`.
   - Each name is opened through the handle walk of fs.md (the same
     element rules). A regular file is read through its handle, turned
     into git's form as "What a handoff carries" says, and its blob ID
     computed in Go (`blob <size>\0` plus those bytes, hashed with the
     repo's object format). A symlink's blob is its target, read with
     `Root.Readlink`. A gitlink keeps HEAD's entry. A name that fails to
     open is left out, as a deletion if HEAD has it.
   - Only blobs that differ from HEAD's entry (`ls-tree -r -z HEAD`) are
     written, each with `git hash-object -w --no-filters --stdin` fed from
     the bytes already converted. Bytes count against the export limit as they
     are read, so a huge untracked file stops the export at the limit.
   - A private index under the daemon's temp folder: `read-tree HEAD`,
     then `update-index --index-info` with one line per changed, new or
     deleted path, then `write-tree`, giving T. Pitwall never reads
     `.git/index` (H6).
   - The patch is `diff-tree -p --binary --full-index --no-ext-diff
     --no-textconv HEAD T`. Plumbing runs no textconv, and
     `--no-ext-diff` keeps `diff.<x>.command` from running.
5. Output limit: a writer type with its own `[]byte` field and a `Write`
   method, no embedded buffer, so `io.Copy` cannot bypass it. Past the
   limit it cancels the git command's context, which kills git, and
   returns `ErrHandoffSize` (H5). Exactly the limit is accepted; one byte
   more is `ErrHandoffSize`.
6. Cancellation. When the connection closes, the context kills git, the
   private index and the bundle file are removed through the temp
   folder's handle, every handle closes (README B8), and nothing is sent.
   Export writes nothing in the repo but blobs from step 4, which are
   unreferenced objects git's own gc drops; the checkout, the real index
   and every ref are as they were, on success and on failure.

### What a handoff carries (Sol ho-s1)

The handoff gains `format: 1` and `objectFormat` (`sha1` or `sha256`). A
handoff without `format` is the one `9f19495f` made and means the same.
A reader refuses a `format` it does not know.

The patch carries git's own bytes, the bytes `git add` would store, not
the bytes on this machine's disk. So it applies the same on Linux, macOS
and Windows, and the receiving side's checkout turns them into its own
platform's form. Export reads raw bytes through handles and turns them
into git's form itself, without running a program:

- Line endings. Pitwall applies git's end-of-line rules on the way in
  (`convert.c`, `crlf_to_git`): `core.autocrlf`, `core.eol` and the
  `text` and `eol` attributes, `text=auto`'s binary detection (a NUL in
  the first 8000 bytes, or a lone CR), and git's rule that a file whose
  blob in HEAD already holds a CR is not converted. Attributes come from
  `git check-attr -z --stdin text eol filter ident working-tree-encoding`
  pinned in the root handle, which runs no program. `TestExportEOLMatchesGitAdd`
  checks pitwall's blob against `git hash-object --path` in a scratch
  repo for every case. Git for Windows sets `core.autocrlf=true` by
  default, so this is the common case there, not an edge.
- Conversions pitwall does not do: a changed path whose attributes set
  `filter`, `ident` or `working-tree-encoding` answers `unsupported` with
  the paths, "git would convert these files with a program or an
  encoding pitwall does not run". The attributes are read once, so an
  agent that changes them during the export only changes how its own
  bytes are labelled: no program runs either way (B7).
- Modes. With `core.filemode=true` the executable bit comes from the
  file's `fstat`: 100755 or 100644. With `core.filemode=false` (Windows
  by default) a path keeps HEAD's mode, and a new file is 100644.
- Symlinks. With `core.symlinks=true` a symlink's blob is its target from
  `Root.Readlink`. With `core.symlinks=false` (Windows without the
  right), a regular file at a path HEAD has as 120000 is read as the
  target, which is what git checked out there, and keeps mode 120000.
- Names. The names git lists, as git stores them: UTF-8, NFC on macOS
  where `core.precomposeunicode` is on by default. A name that is not
  valid UTF-8, or on Windows has an unpaired surrogate, is left out and
  listed in `skipped`. On a case-insensitive volume, two index names that
  open the same file (equal `pinned.ID`) answer `unsupported` with both
  names, since one file cannot carry two contents.
- Gitlinks keep HEAD's entry. A submodule's own changes are not carried;
  the result lists the submodules.

### Snapshot or capture (Sol ho-s2)

A handoff is a per-file capture of a tree that may be changing, not a
snapshot of the whole tree at one moment. What it does promise:

- HEAD is read once, as H, at the start. The bundle, the private index
  and the patch are all relative to H. After the export, HEAD is read
  again; a different commit answers `conflict`, "HEAD moved during the
  export".
- Each file is read once, through one handle. Its size and modification
  time from `fstat` before and after the read must match; a mismatch
  reads it once more, and a second mismatch answers `conflict` with the
  path. A file is never sent torn.
- Two files changed by one save of the agent's can land on either side
  of the capture. The result says `capture: "per-file"`, and the docs say
  to export from an idle chat.

### Repository states (Sol ho-s3)

| State | Export |
| --- | --- |
| HEAD on a branch, or detached, at a commit | served |
| HEAD unborn (no commit yet) | `invalid`, "the repo has no commits" |
| A merge, rebase, cherry-pick, revert or bisect in progress (`MERGE_HEAD`, `rebase-merge/`, `rebase-apply/`, `CHERRY_PICK_HEAD`, `REVERT_HEAD`, `BISECT_LOG`, looked up through the git folder's handle) | `unsupported`, "finish the <operation> first": a patch cannot carry it |
| Unmerged index entries (`ls-files -u` not empty) | `unsupported`, same reason |
| Sparse checkout: `skip-worktree` entries (`ls-files -t` tag `S`) | served; those paths keep HEAD's entry, they are not deletions |
| A shallow repo whose base is outside its history | `ErrHandoffSize` or `unsupported`, "the repo is shallow; push the branch first" |
| Submodules | served; gitlinks keep HEAD's entry (above) |
| `sha256` object format | served; `objectFormat` says so |

## applyHandoff

Status: kept refused (Opus review verdict). `applyHandoff` keeps
answering `unsupported`. The steps below are the reviewed design with the
review's corrections marked; it comes back for review only after every
item in [What would have to change](#what-would-have-to-change) is done.

Git's `worktree add` and `checkout` write the work tree by path for as
long as they run (H3). Pitwall cannot hold that path still on Linux or
macOS. So pitwall writes the checkout itself, through handles, and lets
git write only its own metadata.

### Steps

1. Authorize. `git.write`. The request's `dir` must name a repo whose tab
   has a trusted `RepoID`; open it with `pinned.Open` and match.
2. Reserve the chat ID first (H2): `ImportNew` of a placeholder archived
   chat, under `importMu`, with `Imported` false so a later legacy
   `Import` cannot replace it. Any live or archived chat with that ID
   answers `conflict` before git runs. `Unarchive` shares `importMu`,
   which closes the duplicate in l3 recheck3 #3.
3. Fetch the bundle. Write it to a private temp file (0600). With
   `pinned.Command` in the root handle:
   `git fetch --no-tags --no-write-fetch-head --no-recurse-submodules
   <bundle> +HEAD:refs/pitwall/handoff/<head>` with `GIT_ALLOW_PROTOCOL=file`.
   Check that `<head>` is a commit now.
4. Build the final tree without touching any work tree: a private index,
   `read-tree <head>`, `apply --cached --binary` of the patch, then
   `write-tree`. Call it T.
5. Make the folder through handles: open or make `.worktrees` in the root
   handle (exactly a folder, H1), `Mkdir` `<name>` (fails if it exists),
   open it, keep its identity.
6. Register with git. `git worktree add --no-checkout -b <branch>
   .worktrees/<name> <head>` (or `--detach`) with `pinned.Command` in the
   root handle. Git accepts the empty folder made in step 5. This is the
   one step git does by path, and it writes only metadata: the admin
   folder under `.git/worktrees/` and a one-line `.git` file. Then check:
   `.worktrees/<name>` opened again through handles from the root must
   have the identity from step 5, and git's admin `gitdir` must lead to
   it. Any mismatch rolls back (below) before a byte of the incoming
   content is written. If an agent swapped `.worktrees` during this step,
   git creates a new empty folder and a `.git` file wherever the agent
   pointed. The reviewed draft said the agent "could make itself"; that is
   wrong for a sandboxed agent, which cannot write outside its folder
   (Opus ap-3). Item 1 below removes this step's by-path write.
7. Write the checkout of T through the handle from step 5. Stream `git
   ls-tree -r -z -l T` and `git cat-file --batch`, both pinned in the root
   handle. Folders with `Mkdir`, files with `O_CREATE|O_EXCL` and mode 644
   or 755, symlinks with `Root.Symlink` (on Windows without symlink rights,
   a file holding the target, as git does with `core.symlinks=false`),
   submodule entries as empty folders. Pitwall opens only folders it made
   in this walk, so a swap inside the new folder fails the write instead
   of redirecting it (H3).
8. Index. Pinned in the new folder: `git read-tree <head>`, then
   `git update-index -q --refresh`. The index matches HEAD, so the patch
   shows as uncommitted changes, as on the sending machine. `--refresh`
   hashes stat-dirty files through clean filters (Opus ap-5, X2); item 5
   below replaces it.
9. Own it. `MarkOwned`, then set the new tab's `RepoID` from the handle.
10. Fill the reserved chat: the snapshot, with `Cwd` set to the new folder
    by the daemon and `ImportedCwd` false, since the daemon chose that
    folder and it is in a trusted repo. Any `dir` or `cwd` in the request's
    chat metadata is ignored (H2). The write replaces only the reserved
    placeholder, checked by its folder identity as `eventlog.Trash` does.
11. Open the tab. Submodules are never initialized (H1); the result lists
    them so the user can run `git submodule update` on the machine.

Rollback, for a failure after step 5, goes only through handles:
`Root.RemoveAll` of the new folder from the `.worktrees` handle after its
identity check, git's admin folder through `openAdmin`, the branch with
`git update-ref -d refs/heads/<branch> <head>` (B5), the fetch ref, and
the placeholder chat with `eventlog.Trash`.

### Limits of a checkout pitwall writes

Pitwall writes blob bytes as stored. It runs no smudge filter and converts
no line endings. Rather than produce a tree git then sees as modified:

- A repo whose config defines a `filter.<name>.smudge` or `.process`
  (Git LFS, for one) is refused, with the reason.
- A repo with `core.autocrlf` set to `true` or `input` is refused.
- After step 8, any file `update-index --refresh` reports as changed
  against the index plus T is listed in the result as `conversionNeeded`,
  so the user can run `git checkout -- <paths>` on the machine.

### What would have to change

Before this design comes back for review:

1. README build step 1 is merged: `pinned.Git` (X1) for the fetch in
   step 3 and every later git, and B7 for every git (Opus ap-4). Then
   step 6 stops using `git worktree add`: pitwall writes git's admin
   folder (`HEAD`, `commondir`, `gitdir`) in the verified common dir and
   the new tree's `.git` gitfile itself, through handles, as removal
   already does for its admin files. That removes the last by-path git
   write and the residual of step 6 (Opus ap-3).
2. The fetch in step 3 runs with `-c transfer.fsckObjects=true`, so git's
   fsck refuses `.git` aliases in trees (`hasDotgit`, the NTFS and HFS+
   checks) and a symlinked `.gitmodules` (Opus ap-1).
3. The checkout writer in step 7 checks every path of T, not only the
   patch's, since `apply --cached` checks the patch's paths only. It
   refuses what git's `verify_path` refuses (Opus ap-1): `.git` in any
   case and its NTFS aliases (`GIT~1`, `.git::$INDEX_ALLOCATION`,
   trailing dots and spaces) and HFS+ aliases (ignorable code points) at
   every depth, `..`, `.`, empty elements, absolute paths, backslashes and
   `:`. It also refuses Windows reserved device names on every OS (Opus
   ap-2), and compares names after NFC so an NFC and NFD pair collides in
   pitwall's check instead of in `O_EXCL` (Opus ap-6). fs.md's element
   rules are the same list; the writer reuses that code.
4. The pitwall writer's rollback is tested at every step, including a
   normalization collision on macOS.
5. Step 8 drops `update-index --refresh`. The writer records each file's
   stat data as it closes it and feeds the index the entries with that
   data through `update-index --index-info` plus a stat refresh pitwall
   computes itself, or leaves the index stat-dirty for the person's own
   git to refresh (Opus ap-5). `conversionNeeded` goes with it; the
   filter and `core.autocrlf` refusals stay, as a usability check only,
   since pitwall runs no smudge filter whatever the config says by then.
6. A review of the revised design by both families converges.

## Operating systems

Export (Sol ho-s4). The steps are the same everywhere; what differs is
what the disk holds, and "What a handoff carries" turns it into git's
form. Export enters `welcome.capabilities` on an OS once its row passes
in a gating job.

| OS | Tested in CI | Behaviour that differs |
| --- | --- | --- |
| Linux | ext4 | Executable bit from `fstat`; symlinks read as links. |
| macOS | APFS case-insensitive and a case-sensitive image | NFC names from `core.precomposeunicode`; an NFD name on disk is found under its NFC spelling. Two index names differing in case open one file on the default volume and answer `unsupported`; on the case-sensitive image they are two files. |
| Windows | NTFS and ReFS | `core.filemode=false`: HEAD's modes kept, new files 100644, so a new script cannot be marked executable from Windows. `core.autocrlf=true`: CRLF turned back into LF as git would. `core.symlinks=false`: link files read as targets. Names round-trip as UTF-8. B3's held handle chain and job object as everywhere. |

Apply, if it comes back: on Windows the root and `.worktrees` handles
are held for the whole apply, so those folders cannot be renamed during
step 6. Symlinks follow `core.symlinks` as above.

## What stays refused

`applyHandoff`, until the list above is done. After that: repos with
smudge or process filters, or with `core.autocrlf`, and submodule
initialization. Export ships alone (Opus ap-7).

## Regression tests

| Test | Race | Review |
| --- | --- | --- |
| `TestApplyWorktreesSymlink`: `.worktrees` is a symlink before the request; refused, nothing written | H1 | l3 review #3 |
| `TestApplySwapDuringRegister`: a hook swaps `.worktrees` for a symlink to an empty folder outside between steps 5 and 6; rollback, no content file outside | H3 | l3 recheck #3 |
| `TestApplySwapDuringCheckout`: a hook replaces a folder pitwall made in step 7 with a symlink; the write fails, nothing lands outside, rollback | H3 | l3 recheck #3 |
| `TestApplyNoSubmoduleInit`: the commit's `.gitmodules` names a URL; no fetch runs and the repo's config is unchanged | H1 | l3 review #3 |
| `TestApplyIDCollision`: a live chat, then an archived one, with the ID; `conflict` before any git write | H2 | l3 review #4, recheck (c) |
| `TestApplyUnarchiveRace`: an unarchive of the same ID runs during step 2; exactly one folder exists after | H2 | l3 recheck3 #3 |
| `TestApplyCwdFromDaemon`: the request's chat metadata names another repo; the chat's folder is the new tree and no other repo becomes reachable | H2 | l3 review #4, recheck #4 |
| `TestApplyLegacyImportCannotReplace`: a legacy `import` of the same ID after apply is refused | H2 | l3 recheck #4 |
| `TestApplyRefusesFilters`: `filter.lfs.smudge`, then `core.autocrlf=true` | limits | new |
| `TestApplyRollback`: a failure at each step from 5 to 10 leaves no folder, admin folder, branch, ref or chat | rollback | new |
| `TestApplyDotGitAliasesInTree`: a bundle whose tree has `.GIT/config`, `GIT~1/hooks/x`, `.git\u200c/x`, `sub/.git/x` | apply | Opus ap-1 |
| `TestApplyFsckRejects`: a bundle with a symlinked `.gitmodules`; the fetch fails, nothing written | apply | Opus ap-1 |
| `TestApplyPatchAddsDotGit`: the patch, not the bundle, adds `x/.git/config`; refused before any write | apply | Opus ap-1 |
| `TestApplyReservedNamesWindows`: tree entries `nul`, `con.txt`, `aux` | apply | Opus ap-2 |
| `TestApplyGitDirRedirect`: `.git` of the target repo is a gitfile to another repo; refused, the other repo unchanged | apply | Opus ap-4, X1 |
| `TestApplyNormalizationCollision`: an NFC and an NFD name in one tree; refused before any write | apply | Opus ap-6 |
| `TestApplyNoRefreshFilters`: a clean filter added during the apply never runs | apply | Opus ap-5, X2 |
| `TestExportTrustedTabOnly`: an archived chat, and a live chat whose folder came from an import, are refused | H4 | l3 recheck2 #2 |
| `TestExportPinned`: the tab folder is swapped after the open; the export reads the original | H4 | l3 recheck2 #2 |
| `TestExportGitDirRedirect`: `.git` becomes a gitfile to another repo, then `core.worktree` names another tree; refused, or swapped during the run and `conflict`; nothing of the other repo is sent | H8 | Opus ex-1, X1 |
| `TestExportFilterAddedAfterCheck`: a `filter.x.clean` added to the repo config during the export; no program runs and the patch has the raw bytes | H9 | Opus ex-2, X2 |
| `TestExportFileSwappedForSymlink`: an untracked file becomes a symlink to `~/.ssh/id_ed25519` while the export reads; the key's bytes are never in the patch | H9 | Opus ex-2 |
| `TestExportBasis`: with an upstream, without one but with a default branch, and with neither over the limit (`ErrHandoffSize`, "push the branch first") | limit | Opus ex-3 |
| `TestExportCapCopy`: a bundle over the limit through `io.Copy`; `ErrHandoffSize` and the buffer never exceeds the limit | H5 | l3 recheck2 #4 |
| `TestExportIndexNotByPath`: `.git/index` replaced with a symlink to a large file, then a FIFO; the export is unaffected | H6 | new |
| `TestHandoffProviders`: a round trip for each provider the exporter emits validates against the schema | H7 | l3 recheck #6 |
| `TestExportFixtureKinds`: a binary file, an executable file, a symlink, a new file, a deleted file and a gitlink; the patch applied with `git apply --cached` on the bundle's commit gives the tree `git add -A` gives in a scratch copy | format | Sol ho-s5 |
| `TestExportEOLMatchesGitAdd`: `core.autocrlf` true, input and false; `text=auto`, `eol=crlf`, `-text`; a binary file with CR; a HEAD blob that already holds CR; pitwall's blob equals `git hash-object --path` for each | format | Sol ho-s1, ho-s4 |
| `TestExportRefusesConversions`: a changed path with `filter=lfs`, then `ident`, then `working-tree-encoding=UTF-16`; `unsupported` with the path; no program runs | format | Sol ho-s1 |
| `TestExportModes`: with `core.filemode` true and false; `TestExportSymlinksOff`: `core.symlinks=false` and a link file | format | Sol ho-s4 |
| `TestExportRoundTrip`: the same fixture exported in the Linux, macOS and Windows gating jobs gives one tree ID, checked in as the expected value | format | Sol ho-s5 |
| `TestExportEmptyRepo` (`invalid`), `TestExportNoBase` (whole history over the limit: `ErrHandoffSize`), `TestExportInProgress` (merge, rebase, cherry-pick), `TestExportUnmerged`, `TestExportShallowNoBase`, `TestExportSparse` | states | Sol ho-s3, ho-s5 |
| `TestExportSizeBoundary`: a bundle plus patch of exactly the limit is sent; one byte more is `ErrHandoffSize` | limit | Sol ho-s5 |
| `TestExportCancel`: the connection closes during `bundle create`, then during hashing; git is gone, the temp files are gone, the handle count is back | cancel | Sol ho-s5 |
| `TestExportLeavesCheckout`: `.git/index`, `HEAD`, every ref and every work-tree file are byte-identical before and after, on success and on each failure above | state | Sol ho-s5 |
| `TestExportTornFile`: a file rewritten in place during the read is read again; rewritten twice, `conflict` with its path | capture | Sol ho-s2 |
| `TestExportHeadMoved`: a commit lands during the export; `conflict` | capture | Sol ho-s2 |
| `TestExportCaseCollision` (macOS runner disk, NTFS): `A` and `a` in the index; `unsupported` with both | names | Sol ho-s4 |
| `TestExportFormatField`: `format: 1` and `objectFormat` are present; a reader given `format: 2` refuses | format | Sol ho-s1 |
| `TestRefusedCommandsAbsent` (README): `applyHandoff` is absent from `welcome.capabilities` on every OS | refused | Sol ho-s6 |

## Built (step 7)

`exportHandoff` is built in `internal/gitstat/handoff.go` and served on
Linux only: the macOS and Windows rows of [Operating systems](#operating-systems)
have no gating job yet, so there it answers `unsupported` and stays out of
`capabilities`. Where the build differs from the text above:

- The index (H6, `TestExportIndexNotByPath`). Step 4 lists names with
  `ls-files --cached`, and the unmerged and sparse checks need the real
  index too. Pitwall copies `.git/index` through the git folder's handle,
  without following a link or waiting on a FIFO, to its temp folder, and
  every git reads the copy (`GIT_INDEX_FILE`), so a swap during the export
  changes nothing. An index that is not a regular file is left out and
  `read-tree HEAD` stands for it, so the export is unaffected. The patch's
  `diff-tree` runs with no index at all: with one, git reads a file whose
  entry looks clean from the work tree, by path, in place of HEAD's blob
  (`TestExportDiffReadsNoWorkTree`).
- Objects (README A1). `hash-object -w` and `write-tree` write through
  git's object folder by path, which an agent can point elsewhere for the
  whole export. Every git of the export runs with `GIT_OBJECT_DIRECTORY`
  in the temp folder and the repo's objects as an alternate to read, so
  the export writes no object in the repo or through a link from it
  (`TestExportWritesNoRepoObjects`). Step 6's "blobs from step 4" are gone.
- The bundle (`TestExportBundleIsHead`). `bundle create` names `HEAD` and
  reads it itself, so its header's one ref must be H; another answers
  `conflict`, as the last HEAD check does.
- The base comes from a remote's refs only, the upstream included: a local
  `main` or a local upstream is no base, since the receiving side cannot
  fetch it.
- A repo with `objects/info/alternates` answers `unsupported`, a deviation
  from "Repository states": git reads that file wherever a link there
  leads and quotes its lines, and the agent can write it.
- Binary detection for `text=auto` follows git's `convert_is_binary` over
  the whole file (a NUL, a lone CR, or more than one nonprintable byte per
  128 printable ones), not "a NUL in the first 8000 bytes": that is
  `buffer_is_binary`, which git uses for diffs. `TestExportEOLMatchesGitAdd`
  compares against `git add -A`.
- A changed file with more than one hard link answers `refused`, fs.md's
  rule (README A6). An unchanged one is compared with HEAD's blob and not
  sent.
- The bundle streams through the capped writer; there is no bundle file.
- `core.safecrlf` is not applied: where git add would stop on an
  irreversible conversion, the export converts.
- After the Codex review of the build: every git runs with
  `GIT_NO_LAZY_FETCH=1`, so a promisor remote added after the runner's
  config scan cannot start a fetch; a failing git's output goes to the
  daemon's log, not the client, since it can quote files git read; the
  alternates check runs through the common dir's handle before any git
  runs (a file planted after that check is the same window as README A1);
  and each git's output is read up to 64 MiB, past which the export
  answers `tooLarge`.
- Gitlinks keep HEAD's entry when the index no longer has them, a staged
  submodule removal included (`TestExportStagedSubmoduleRemoval`), and a
  file's executable bit and size come from the opened file's `fstat`, not
  the `Lstat` before the open (`TestExportModeFromOpenedFile`).
- Kept as designed, against two review findings: the end-of-line rule and
  `core.filemode=false` read HEAD's entry, not the real index's, so a
  change staged and then edited again can come out as git would store it
  from HEAD; and a file whose bytes equal HEAD's blob is not converted
  again, as `git add -A` leaves a file whose stat data is clean, though
  git would renormalize one that was rewritten with the same bytes after
  a `text` attribute was added.
- `TestExportRoundTrip` checks the Linux tree ID in; the macOS and
  Windows jobs that must match it do not exist yet. Its fixture has no
  executable and no symlink, which Windows writes differently.
- Not built: `TestExportCaseCollision` (it needs the macOS or Windows
  job), `TestExportPinned` (the tab's walk is `webTrust`'s, tested in step
  1), and a reader of `format: 2`, since pitwall reads no handoff while
  `applyHandoff` stays refused. `TestExportCancel` cancels just before
  `bundle create`, during the reads and with the private index made, 20
  times each, not inside git's own run, and not B8's 200 failing and 200
  cancelled.

## Response to the reviews

### Opus review (`eng-3894-opus-design-review.md`, at `37799600`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| ex-1 | Export follows a redirected git folder | Closed, README A1 | `pinned.Git`; `TestExportGitDirRedirect`. |
| ex-2 | The filter refusal is check-then-act | Closed | The index is built with `hash-object --no-filters` from handle reads; the filter refusal is dropped for export. |
| ex-3 | A whole-history bundle hits the cap | Closed | The basis is the merge base with the upstream, else the default branch; with none, `ErrHandoffSize` with "push the branch first". |
| ap-1 | Path validation for the writer (`verify_path`, fsck) | Kept refused | "What would have to change", items 2 and 3. |
| ap-2 | Windows reserved names | Kept refused | Item 3. |
| ap-3 | Step 6's "could make itself" is wrong for a sandboxed agent | Kept refused; wording fixed | Step 6 and item 1. |
| ap-4 | X1 for the fetch and the admin write | Kept refused | Item 1. |
| ap-5 | X2 for `update-index --refresh` | Kept refused | Item 5. |
| ap-6 | Normalization collisions | Kept refused | Items 3 and 4. |
| ap-7 | Ship export alone | Done | README build plan. |

### Sol review (`eng-3894-sol-design-review.md`, at `df2fd6ee`)

| # | Finding | Outcome | Change |
| --- | --- | --- | --- |
| ho-s1 | The format's compatibility contract: raw bytes or platform-converted checkout contents | Closed | "What a handoff carries": git's bytes, `format` and `objectFormat`, git's end-of-line rules applied by pitwall, other conversions refused. |
| ho-s2 | A consistent snapshot or a best-effort capture | Closed | "Snapshot or capture": per-file capture, HEAD fixed, no torn files. |
| ho-s3 | Which repository states export supports | Closed | "Repository states". |
| ho-s4 | Platform section beyond identities: modes, symlinks, normalization and case, line endings, Unicode | Closed; Sol picked over Opus | Opus found nothing beyond X4 and X6. Sol is right that a handoff is a data format read on another OS, so its platform rules are part of the design: OS table. |
| ho-s5 | Tests: kinds fixture, empty repo and no base, size boundaries and cancel, round trip across OSes, checkout unchanged, apply absent | Closed | The tests above. |
| ho-s6 | Keep apply refused | Agreed | `TestRefusedCommandsAbsent`. |
| ho-s7 | Use the shared access and process building blocks | Agreed | No change: B1, B3, B8. |
