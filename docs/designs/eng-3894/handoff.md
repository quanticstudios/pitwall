# Handoff: exportHandoff, applyHandoff

ENG-3860. Refused at `internal/web/worktree.go:47`. The last served code
is `ExportHandoff` in `internal/gitstat/handoff.go` at `9f19495f` and
`ApplyHandoff` at `aca1eb98`.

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

## exportHandoff

1. Live chats only. The chat's tab must have a trusted `RepoID` (B2) and
   the chat's folder must not come from an import. Open the folder with
   `pinned.Open` and match its identity, as fs.md does (H4). Needs
   `git.write`: the export carries uncommitted files off the machine.
2. Every git runs with `pinned.Command` in that handle.
3. The changes go into a private index under the daemon's temp folder,
   built from scratch: `read-tree HEAD`, then `add -A`. Pitwall never
   copies `.git/index` by path (H6). A repo with a `clean` or `process`
   filter is refused, as before, so a filter's plain text cannot leak
   into the patch.
4. Output limit: a writer type with its own `[]byte` field and a `Write`
   method, no embedded buffer, so `io.Copy` cannot bypass it. Past the
   limit it cancels the git command's context, which kills git, and
   returns `ErrHandoffSize` (H5).

## applyHandoff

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
   the worst outcome is a new empty folder with a `.git` file wherever the
   agent pointed, which it could make itself.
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
   shows as uncommitted changes, as on the sending machine.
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

## Operating systems

Same steps everywhere. On Windows the root and `.worktrees` handles are
held for the whole apply, so those folders cannot be renamed during step 6
at all. Symlinks follow `core.symlinks` as above.

## What stays refused

`applyHandoff` into repos with smudge or process filters, or with
`core.autocrlf`. Submodule initialization on apply. If the apply review
does not converge, `applyHandoff` stays refused and export ships alone.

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
| `TestExportTrustedTabOnly`: an archived chat, and a live chat whose folder came from an import, are refused | H4 | l3 recheck2 #2 |
| `TestExportPinned`: the tab folder is swapped after the open; the export reads the original | H4 | l3 recheck2 #2 |
| `TestExportCapCopy`: a bundle over the limit through `io.Copy`; `ErrHandoffSize` and the buffer never exceeds the limit | H5 | l3 recheck2 #4 |
| `TestExportIndexNotByPath`: `.git/index` replaced with a symlink to a large file, then a FIFO; the export is unaffected | H6 | new |
| `TestHandoffProviders`: a round trip for each provider the exporter emits validates against the schema | H7 | l3 recheck #6 |
