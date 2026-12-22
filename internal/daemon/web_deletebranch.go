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
// warning when B7's tripwire saw the config change during the push. Only
// the push URL is read from the tab's repo, root and trust (webTrust); the
// remote is asked from a scratch repo, so the tab's config cannot move the
// push. ghRead runs gh for a read.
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
	// why: another tab on the branch, in this folder or another clone, would recreate it with its next push, with no pull request.
	var others []string
	h.d.mu.Lock()
	if me := h.d.workspace(ws); me != nil {
		for _, w := range h.d.st.Workspaces {
			if w.ID != ws && w.Branch == branch && (cmp.Or(w.RepoRoot, w.Path) == cmp.Or(me.RepoRoot, me.Path) || strings.EqualFold(urlRepo(h.d.st.PRs[w.ID].URL), repo)) {
				others = append(others, cmp.Or(w.Label, w.Name, w.ID))
			}
		}
	}
	h.d.mu.Unlock()
	if len(others) > 0 {
		return kept("on in other tabs: " + strings.Join(others, ", "))
	}
	// why: commits made after the merged head are in no pull request, so deleting the branch would leave them looking merged.
	out, err = gitstat.PinnedGit(ctx, root, trust, "rev-list", "--count", head+"..refs/heads/"+branch, "--").Output()
	if err != nil {
		return kept(gitError(err).Error())
	}
	if past := strings.TrimSpace(string(out)); past != "0" {
		return kept("commits past the merged head: " + past)
	}
	url, err := gitstat.PushURLFor(ctx, root, trust, repo)
	if err != nil {
		return kept(gitError(err).Error())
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
