package daemon

// mergePR with deleteBranch (docs/designs/eng-3894/deleteBranch.md): after
// the merge, the branch is deleted from the base repository by a push with
// a lease, so a push since the merge is never deleted with it.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// deletesBranches says whether mergePR serves deleteBranch on this OS:
// only where its tests gate the merge (the design's support matrix).
// shortcut: Linux only; add darwin and windows once their daemon tests run in a gating job.
var deletesBranches = runtime.GOOS == "linux"

// DeletesBranches tells the web server to offer deleteBranch.
func (h chatHub) DeletesBranches() bool { return deletesBranches }

// deleteBranchTimeout bounds the push and the ls-remote after it, which a
// closed connection does not stop.
var deleteBranchTimeout = 30 * time.Second

// mergeTimeout bounds a merge with deleteBranch, which a closed connection
// does not stop.
const mergeTimeout = 2 * time.Minute

// deleteMerged deletes branch, pull request n's head in repo, from the
// remote that pushes to repo, only while it is at head. The merge is the
// commit point (B9): the answer has merged once gh reports the pull
// request merged (false when it was only queued, absent when gh could not
// say), exactly one of branchDeleted, branchKept or branchUnknown, and a
// warning when B7's tripwire saw the config change during the push. The
// push URL and the branch's local history are read from the tab's repo,
// root and trust (webTrust); the remote is only ever asked from a scratch
// repo, so the tab's config cannot move the push. ghRead runs gh for a read.
func (h chatHub) deleteMerged(ctx context.Context, root *os.Root, trust pinned.Repo, ws, repo, branch, n, head string, ghRead func(...string) ([]byte, error)) map[string]any {
	data := map[string]any{}
	defer func() { log.Printf("tab %s: deleteBranch %s of %s: %v", ws, branch, repo, data) }()
	kept := func(why string) map[string]any {
		data["branchKept"] = why
		return data
	}
	if ctx.Err() != nil {
		return kept("cancelled")
	}
	out, err := ghRead("pr", "view", n, "--repo", repo, "--json", "state,headRefName,headRefOid,isCrossRepository")
	var v struct {
		State, HeadRefName, HeadRefOid string
		IsCrossRepository              *bool
	}
	switch {
	case ctx.Err() != nil:
		return kept("cancelled")
	case err != nil:
		return kept("could not confirm the merge: " + forgeError(err).Error())
	case json.Unmarshal(out, &v) != nil || v.State == "" || v.HeadRefName == "" || v.HeadRefOid == "" || v.IsCrossRepository == nil:
		return kept("unexpected answer from gh")
	case v.State == "OPEN":
		data["merged"] = false
		return kept("queued")
	case v.State != "MERGED" || v.HeadRefName != branch:
		return kept("unexpected answer from gh")
	}
	data["merged"] = true // why: only now that gh reports it; gh pr merge exits 0 for a queued one too
	switch {
	case v.HeadRefOid != head:
		return kept("moved")
	case *v.IsCrossRepository:
		return kept("fork")
	}
	url, err := gitstat.PushURLFor(ctx, root, trust, repo)
	if err != nil {
		return kept(gitError(err).Error())
	}
	// why: branchKept says the branch is on the remote; one GitHub already deleted is deleted, whatever would have kept it.
	switch on, err := gitstat.RemoteHasBranch(ctx, url, branch); {
	case err != nil: // the request ending during it included
		data["branchUnknown"] = "pitwall cannot tell whether " + gitstat.RedactURL(url) + " has the branch: " + gitError(err).Error()
		return data
	case !on:
		data["branchDeleted"] = true
		return data
	case ctx.Err() != nil:
		return kept("cancelled")
	}
	if why := h.keepLocal(ctx, root, trust, ws, repo, branch, head); why != "" {
		return kept(why)
	}
	def, err := gitstat.LiveDefault(ctx, url)
	if err != nil {
		return kept("pitwall cannot tell the default branch of " + gitstat.RedactURL(url) + ": " + gitError(err).Error())
	}
	if slices.Contains([]string{"main", "master", def}, branch) {
		return kept("default branch")
	}
	// why: deleting the branch closes the open pull requests from it, and GitHub may close the ones based on it.
	for _, c := range []struct{ flag, kept, failed string }{
		{"--base", "base of open pull requests: ", "could not check for pull requests based on it"},
		{"--head", "head of open pull requests: ", "could not check for pull requests from it"},
	} {
		out, err := ghRead("pr", "list", "--repo", repo, c.flag, branch, "--state", "open", "--json", "number")
		var open []struct{ Number int }
		switch {
		case ctx.Err() != nil:
			return kept("cancelled")
		case err != nil || json.Unmarshal(out, &open) != nil || slices.ContainsFunc(open, func(p struct{ Number int }) bool { return p.Number <= 0 }):
			return kept(c.failed)
		}
		var nums []string
		for _, p := range open {
			if strconv.Itoa(p.Number) != n {
				nums = append(nums, "#"+strconv.Itoa(p.Number))
			}
		}
		if len(nums) > 0 {
			return kept(c.kept + strings.Join(nums, ", "))
		}
	}
	if ctx.Err() != nil {
		return kept("cancelled")
	}
	// why: a checkout or a commit made during the calls above would recreate the branch with its next push.
	if why := h.keepLocal(ctx, root, trust, ws, repo, branch, head); why != "" {
		return kept(why)
	}
	// why: once started, the push and its ls-remote finish, so the remote's state is known and a delete is never half sent.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteBranchTimeout)
	defer cancel()
	got, err := gitstat.DeleteRemoteBranch(pctx, url, branch, head)
	if err != nil && got != (gitstat.RemoteDeletion{}) {
		data["warning"] = err.Error() // B7's tripwire: the outcome stands, the config changed under it
	}
	switch {
	case got.Deleted:
		data["branchDeleted"] = true
	case got.Kept != "":
		data["branchKept"] = got.Kept
	case got.Unknown != "":
		data["branchUnknown"] = got.Unknown
	case errors.Is(pctx.Err(), context.DeadlineExceeded):
		data["branchUnknown"] = fmt.Sprintf("git did not finish in %v", deleteBranchTimeout)
	case err != nil: // refused before the push: the guard, or the git folder moved
		return kept(gitError(err).Error())
	}
	return data
}

// keepLocal is why a checkout would recreate branch, which deleteMerged
// is about to delete, with its next push, with no pull request; "" for
// none. Another tab is on it, in this folder or in another clone of repo,
// or the tab's branch has commits past the merged head, which are in no
// pull request.
func (h chatHub) keepLocal(ctx context.Context, root *os.Root, trust pinned.Repo, ws, repo, branch, head string) string {
	h.d.mu.Lock()
	cached, live := h.d.saveSnapshotNoCwd()
	h.d.mu.Unlock()
	now := cached
	now.Panes = slices.Clone(cached.Panes)
	fillCwds(&now, live)
	// why: a tab's cached branch and repository are only as fresh as its last stats, and the PR cache starts empty after a restart, so ask git in every tab's folder, this folder included.
	var others []string
	for _, w := range cached.Workspaces {
		if w.ID == ws {
			continue
		}
		// why: the cached folder is the shell's at its last prompt, so a cd before a running command is only in the live one; the live one is that command's, which make -C moves off the shell's.
		dirs := slices.Compact([]string{now.LivePath(w), cached.LivePath(w)})
		if slices.ContainsFunc(dirs, func(dir string) bool { return gitstat.OnBranchOf(ctx, dir, repo, branch) }) {
			others = append(others, cmp.Or(w.Label, w.Name, w.ID))
		}
	}
	if len(others) > 0 {
		return "on in other tabs: " + strings.Join(others, ", ")
	}
	out, err := gitstat.PinnedGit(ctx, root, trust, "rev-list", "--count", head+"..refs/heads/"+branch, "--").Output()
	if err != nil {
		return gitError(err).Error()
	}
	if past := strings.TrimSpace(string(out)); past != "0" {
		return "commits past the merged head: " + past
	}
	return ""
}
