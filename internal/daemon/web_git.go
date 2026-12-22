package daemon

// The web protocol's git commands (docs/web-protocol.md, Git) for a chat's
// tab. Reads go straight to gitstat. Writes first make sure nothing else
// works in the checkout, check the guard's deny list when the tab is
// guarded, and take the repository's lease, so two never overlap.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.Git = chatHub{}

func (h chatHub) Git(ctx context.Context, r web.GitRequest) (map[string]any, error) {
	dir, ws, err := h.Tab(r.SessionID)
	if err != nil {
		return nil, err
	}
	switch r.Type {
	case "listRefs":
		root, ok := gitstat.RepoRoot(ctx, dir)
		if !ok {
			return nil, chatError{"not-found", "the chat's folder is not in a git repository"}
		}
		refs, err := gitstat.ListRefs(ctx, root)
		if err != nil {
			return nil, gitError(err)
		}
		page, next := gitstat.RefPage(refs, r.Query, r.Offset, r.Limit)
		data := map[string]any{"refs": page, "defaultBranch": refs.Default, "github": refs.GitHub}
		if next >= 0 {
			data["nextOffset"] = next
		}
		return data, nil
	case "gitStatus":
		s, err := gitstat.ReadStatus(ctx, dir)
		if err != nil {
			return nil, gitError(err)
		}
		return map[string]any{"gitStatus": s}, nil
	case "prChecks":
		return h.prChecks(ws)
	case "refreshPR":
		if h.d.o.PR == nil && h.d.o.PRs == nil {
			return nil, chatError{"unsupported", "this pitwall does not poll pull requests"}
		}
		h.d.mu.Lock()
		h.d.pokePR(ws)
		h.d.mu.Unlock()
		return nil, nil
	}

	checkout := checkoutOf(ctx, dir)
	release, ok := leases.write(checkout)
	if !ok {
		return nil, chatError{"busy", "another git command runs, or a turn is starting, in this checkout"}
	}
	defer release()
	// The lease keeps any new turn queued until the write ends (chatTurn).
	if names := h.d.busyIn(ctx, checkout); len(names) > 0 {
		return nil, chatError{"busy", "a turn is running in this checkout: " + strings.Join(names, ", ")}
	}
	check := h.guardCheck(r.SessionID, ws)
	if check != nil {
		ctx = gitstat.WithCheck(ctx, check)
	}
	switch r.Type {
	case "switchBranch", "createBranch":
		err = gitstat.SwitchBranch(ctx, dir, r.Branch, r.Base, r.Type == "createBranch")
	case "gitStage":
		root, ok := gitstat.RepoRoot(ctx, dir)
		if !ok {
			return nil, chatError{"not-found", "the chat's folder is not in a git repository"}
		}
		if err = gitstat.CheckPaths(root, r.Paths); err == nil {
			err = gitstat.StageFiles(ctx, root, r.Paths, r.Unstage)
		}
	case "gitCommit":
		head, err := gitstat.CommitPaths(ctx, dir, r.ExpectedBranch, r.Message, r.Paths)
		if err != nil {
			return nil, gitError(err)
		}
		return map[string]any{"head": head}, nil
	case "gitPush":
		err = gitstat.Push(ctx, dir, gitstat.PushOptions{Branch: r.ExpectedBranch, URL: r.ExpectedURL, Head: r.ExpectedHead})
		if err == nil {
			h.d.mu.Lock()
			h.d.pokePR(ws)
			h.d.mu.Unlock()
		}
	case "gitPull":
		err = gitstat.Pull(ctx, dir, r.ExpectedBranch)
	case "gitInit":
		err = gitstat.Init(ctx, dir)
	case "createPR", "editPR", "mergePR", "approveWorkflows":
		return h.prWrite(ctx, r, dir, ws, check)
	default:
		return nil, chatError{"unsupported", "pitwall does not serve " + r.Type}
	}
	return nil, gitError(err)
}

// checkoutOf is the top level of the checkout at dir, or dir outside one,
// with symbolic links resolved.
func checkoutOf(ctx context.Context, dir string) string {
	if root, ok := gitstat.RepoRoot(ctx, dir); ok {
		dir = root
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return filepath.Clean(dir)
}

// busyIn names the chats and agent panes with a turn running whose tab is
// in checkout. A chat answers from its own snapshot, which a turn's
// admission sets before it lets the lease go; the list's state follows later.
func (d *Daemon) busyIn(ctx context.Context, checkout string) []string {
	type cand struct {
		name, path string
		c          *chat
	}
	var cands []cand
	d.mu.Lock()
	title := map[string]string{}
	for _, ch := range d.st.Chats {
		title[ch.ID] = cmp.Or(ch.Title, "a chat")
		if w := d.workspace(ch.WorkspaceID); w != nil && d.chats[ch.ID] != nil {
			cands = append(cands, cand{title[ch.ID], d.st.LivePath(*w), d.chats[ch.ID]})
		}
	}
	for _, a := range d.st.Activities {
		w := d.workspace(a.WorkspaceID)
		if w == nil || !busy(a.State) {
			continue
		}
		path := d.st.LivePath(*w)
		// why: a tab's panes can sit in different checkouts; the agent's own pane says where it works.
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == a.PaneID }); i >= 0 && d.st.Panes[i].Cwd != "" {
			path = d.st.Panes[i].Cwd
		}
		cands = append(cands, cand{cmp.Or(title[a.PaneID], w.Label), path, nil})
	}
	d.mu.Unlock()
	var names []string
	for _, c := range cands {
		if slices.Contains(names, c.name) || checkoutOf(ctx, c.path) != checkout {
			continue
		}
		busy := c.c == nil
		if c.c != nil {
			c.c.run(func() { busy = c.c.snap.Busy() })
		}
		if busy {
			names = append(names, c.name)
		}
	}
	return names
}

// guardCheck is what each command a git write runs meets in a guarded
// tab, nil in any other: the guard's deny list with [agents] guard_deny.
func (h chatHub) guardCheck(sessionID, ws string) func([]string) error {
	var env []string
	if c, err := h.d.chat(sessionID); err == nil {
		c.run(func() { env = c.cfg.Env })
	}
	h.d.mu.Lock()
	on := control.Guarded(h.d.st, ws) || slices.ContainsFunc(env, guard.EnvOn)
	h.d.mu.Unlock()
	if !on {
		return nil
	}
	s, _ := config.Load()
	return denyCheck(slices.Concat(guard.Deny, s.GuardDeny))
}

// denyCheck refuses a command line, as it will run, that a pattern of deny
// matches.
func denyCheck(deny []string) func([]string) error {
	return func(argv []string) error {
		cmd := strings.Join(argv, " ")
		for _, p := range deny {
			if guard.Match(p, cmd) {
				return chatError{"refused", guard.Reason(cmd)}
			}
		}
		return nil
	}
}

// ghView is gh pr view's answer that prWrite pins a pull request by.
type ghView struct {
	Number      int    `json:"number"`
	State       string `json:"state"`
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
}

// prWrite opens, edits or merges the tab's pull request with gh, or
// approves its head's workflow runs. Every gh names the repository the
// poller reads for dir (--repo), never one gh would pick itself. An edit,
// merge or approval goes ahead only when the pull
// request the client saw is in that repository, and GitHub's pull request
// for the branch the checkout is on now is that one, open, on the tab's
// branch; a merge also needs its head to be expectedHead, the commit the
// client saw, and pins it; so does an approval. A merge with deleteBranch
// then deletes the branch from the base repository only while it is at
// that commit (deleteMerged), and needs the tab trusted (B2); a pull
// request already merged at expectedHead skips the merge, so a deletion
// that failed can be asked again.
// check, when set, meets each gh write's arguments.
func (h chatHub) prWrite(ctx context.Context, r web.GitRequest, dir, ws string, check func([]string) error) (map[string]any, error) {
	gh := h.d.o.GH
	if gh == nil {
		return nil, chatError{"unsupported", "this pitwall cannot run gh"}
	}
	runIn := func(ctx context.Context, args ...string) ([]byte, error) {
		if check != nil {
			if err := check(append([]string{"gh"}, args...)); err != nil {
				return nil, err
			}
		}
		out, err := gh(ctx, dir, args...)
		return out, forgeError(err)
	}
	run := func(args ...string) ([]byte, error) { return runIn(ctx, args...) }
	repo, headRepo, branch, err := forge.Repository(ctx, dir)
	if err != nil {
		return nil, chatError{"unsupported", "the chat's checkout has no GitHub remote to open pull requests in"}
	}
	defer func() {
		h.d.mu.Lock()
		h.d.pokePR(ws)
		h.d.mu.Unlock()
	}()
	deleting := r.Type == "mergePR" && r.DeleteBranch
	switch {
	case deleting && !deletesBranches:
		return nil, chatError{"unsupported", "deleteBranch: this pitwall does not delete branches on " + runtime.GOOS + " yet; turn on the repository's automatic branch deletion, or delete it after the merge"}
	case deleting && r.Auto:
		return nil, chatError{"unsupported", "deleteBranch with auto: pitwall has nothing to wait on, and a later deletion would act on a branch nobody looked at"}
	}
	if r.Type == "createPR" {
		if branch == "" || branch == gitstat.OriginDefaultBranch(ctx, dir) || slices.Contains([]string{"main", "master"}, branch) {
			return nil, chatError{"conflict", "createPR needs the chat on a branch that is not the default one"}
		}
		head := branch
		if headRepo != repo {
			head = strings.SplitN(headRepo, "/", 2)[0] + ":" + branch
		}
		args := []string{"pr", "create", "--repo", repo, "--head", head, "--title", r.Title, "--body", r.Body}
		if r.Base != "" {
			args = append(args, "--base", r.Base)
		}
		if r.Draft != nil && *r.Draft {
			args = append(args, "--draft")
		}
		out, err := run(args...)
		if err != nil {
			return nil, err
		}
		lines := strings.Fields(string(out))
		if len(lines) == 0 {
			return nil, chatError{"forge", "gh pr create printed no URL"}
		}
		return map[string]any{"url": lines[len(lines)-1]}, nil
	}
	h.d.mu.Lock()
	tabBranch := ""
	if w := h.d.workspace(ws); w != nil {
		tabBranch = w.Branch
	}
	h.d.mu.Unlock()
	_, seen, err := h.pr(ws)
	switch {
	case err != nil:
		return nil, err
	case branch == "" || branch != tabBranch:
		return nil, chatError{"conflict", "the checkout is on " + cmp.Or(branch, "no branch") + " now, not the tab's " + tabBranch + ": wait for its pull request to update"}
	case seen.State != model.PROpen && !(deleting && seen.State == model.PRMerged):
		return nil, chatError{"conflict", "pull request #" + strconv.Itoa(seen.Number) + " is " + string(seen.State)}
	case !strings.EqualFold(urlRepo(seen.URL), repo):
		return nil, chatError{"conflict", fmt.Sprintf("pull request #%d shown is in %s, not %s, where the checkout's branch is now: refresh it", seen.Number, cmp.Or(urlRepo(seen.URL), "no repository"), repo)}
	}
	out, err := gh(ctx, dir, "pr", "view", branch, "--repo", repo, "--json", "number,state,headRefName,headRefOid")
	if r.Type == "approveWorkflows" && errors.Is(err, forge.ErrNoGH) {
		return nil, chatError{"unsupported", "gh is missing or logged out, so pitwall cannot approve workflow runs"}
	}
	if err != nil {
		return nil, forgeError(err)
	}
	var v ghView
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, chatError{"forge", "gh pr view: " + err.Error()}
	}
	already := deleting && v.State == "MERGED"
	if v.Number != seen.Number || v.HeadRefName != branch || v.State != "OPEN" && !already {
		return nil, chatError{"conflict", fmt.Sprintf("%s's pull request for %s is #%d (%s), not the #%d shown: refresh it", repo, branch, v.Number, v.State, seen.Number)}
	}
	n := strconv.Itoa(v.Number)
	if r.Type == "editPR" {
		args := []string{"pr", "ready", n, "--repo", repo}
		if *r.Draft {
			args = append(args, "--undo")
		}
		_, err := run(args...)
		return nil, err
	}
	if r.ExpectedHead == "" {
		return nil, chatError{"invalid", r.Type + " needs the expectedHead the client shows"}
	}
	if v.HeadRefOid != r.ExpectedHead {
		return nil, chatError{"conflict", fmt.Sprintf("pull request #%d's head is %s now, not the %s shown: refresh it", v.Number, cmp.Or(v.HeadRefOid, "unknown"), r.ExpectedHead)}
	}
	if r.Type == "approveWorkflows" {
		return approveRuns(ctx, repo, v.HeadRefOid, run)
	}
	if !deleting {
		return nil, h.merge(r, n, repo, v.HeadRefOid, run)
	}
	// why: without trust nothing can be deleted, so refuse before the merge, not after it.
	root, trust, err := h.d.webTrust(ws)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if !already {
		if ctx.Err() != nil {
			return nil, chatError{"canceled", "the request ended before the merge: nothing merged"}
		}
		// why: a merge once started runs to its end, so a closed connection never leaves its outcome unknown.
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mergeTimeout)
		defer cancel()
		if err := h.merge(r, n, repo, v.HeadRefOid, func(args ...string) ([]byte, error) { return runIn(mctx, args...) }); err != nil {
			return nil, err
		}
	}
	data := h.deleteMerged(ctx, root, trust, ws, repo, branch, n, v.HeadRefOid, func(args ...string) ([]byte, error) { return gh(ctx, dir, args...) })
	if already {
		data["alreadyMerged"] = true
	}
	return data, nil
}

// merge runs gh pr merge for pull request n of repo at head.
func (h chatHub) merge(r web.GitRequest, n, repo, head string, run func(...string) ([]byte, error)) error {
	s, _ := config.Load()
	args := []string{"pr", "merge", n, "--repo", repo, "--" + cmp.Or(r.Method, s.MergeMethod, config.DefaultMergeMethod), "--match-head-commit", head}
	if r.Auto {
		args = append(args, "--auto")
	}
	_, err := run(args...)
	return err
}

// approveRuns approves each workflow run on head that waits for a
// maintainer's approval (a fork's, or a first-time contributor's), and
// only those: GitHub lists them by head_sha, and each is checked again.
// shortcut: reads the first 100 such runs; page if a head ever has more.
func approveRuns(ctx context.Context, repo, head string, run func(...string) ([]byte, error)) (map[string]any, error) {
	out, err := run("api", "repos/"+repo+"/actions/runs?status=action_required&per_page=100&head_sha="+url.QueryEscape(head))
	if err != nil {
		return nil, err
	}
	var list struct {
		Runs []struct {
			ID         int64  `json:"id"`
			HeadSHA    string `json:"head_sha"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, chatError{"forge", "gh api actions/runs: " + err.Error()}
	}
	approved := 0
	for _, wr := range list.Runs {
		if wr.HeadSHA != head || wr.Status != "action_required" && wr.Conclusion != "action_required" {
			continue
		}
		if _, err := run("api", "-X", "POST", "repos/"+repo+"/actions/runs/"+strconv.FormatInt(wr.ID, 10)+"/approve"); err != nil {
			return nil, err
		}
		approved++
	}
	return map[string]any{"approved": approved}, nil
}

// prChecks is the tab's pull request's checks in full, and why the last
// poll failed, if it did.
func (h chatHub) prChecks(ws string) (map[string]any, error) {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	w := h.d.workspace(ws)
	pr, ok := h.d.st.PRs[ws]
	if w == nil || !ok {
		return nil, chatError{"not-found", "this tab's branch has no pull request"}
	}
	checks := []map[string]any{}
	approvals := 0
	for _, c := range pr.Checks {
		e := map[string]any{"name": c.Name, "state": c.State, "status": c.Status, "url": c.URL, "workflow": c.Workflow}
		if !c.Started.IsZero() {
			e["startedAt"] = c.Started
		}
		if !c.Finished.IsZero() {
			e["completedAt"] = c.Finished
		}
		if c.Status == "action-required" {
			approvals++
		}
		checks = append(checks, e)
	}
	data := map[string]any{"number": pr.Number, "head": pr.Head, "checks": checks, "workflowApprovalsRequired": approvals}
	out := map[string]any{"prChecks": data}
	if seen := h.d.prs.seen[prKey(h.d.st.LivePath(*w), w.Branch)]; seen != nil && seen.err != nil {
		switch {
		case errors.Is(seen.err, forge.ErrNoGH):
			data["fetchError"] = "no-gh"
		case errors.Is(seen.err, forge.ErrRateLimited):
			data["fetchError"] = "rate-limited"
		default:
			data["fetchError"] = "failed"
		}
	}
	return out, nil
}

// urlRepo is the owner/name of the repository a pull request's URL is in,
// "" when it names none.
func urlRepo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "pull" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

var userInfo = regexp.MustCompile(`://[^/@\s]+@`)

// gitError is a failed git command as the web answers it: conflict with
// git's words, any credentials in a URL cut out.
func gitError(err error) error {
	var answered chatError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &answered): // the guard's refusal
		return answered
	case errors.Is(err, context.DeadlineExceeded):
		return chatError{"timeout", "git did not finish in time"}
	case errors.Is(err, gitstat.ErrInvalid):
		return chatError{"invalid", err.Error()}
	}
	return chatError{"conflict", userInfo.ReplaceAllString(err.Error(), "://")}
}
