package daemon

// The web protocol's git commands (docs/web-protocol.md, Git) for a chat's
// tab. Reads go straight to gitstat. Writes first make sure nothing else
// works in the checkout, check the guard's deny list when the tab is
// guarded, and take the repository's lease, so two never overlap.

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.Git = chatHub{}

// gitLeases holds the checkouts a git write runs in.
var gitLeases sync.Map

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
	if _, held := gitLeases.LoadOrStore(checkout, true); held {
		return nil, chatError{"busy", "another git command runs in this checkout"}
	}
	defer gitLeases.Delete(checkout)
	// shortcut: checked once before the command; a turn that starts while a push runs is not stopped. Hold the chats' loops if that bites.
	if names := h.d.busyIn(ctx, checkout); len(names) > 0 {
		return nil, chatError{"busy", "a turn is running in this checkout: " + strings.Join(names, ", ")}
	}
	if err := h.guarded(r, ws); err != nil {
		return nil, err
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
	case "createPR", "editPR", "mergePR":
		return h.prWrite(ctx, r, dir, ws)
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
// in checkout.
func (d *Daemon) busyIn(ctx context.Context, checkout string) []string {
	type cand struct{ name, path string }
	var cands []cand
	d.mu.Lock()
	title := map[string]string{}
	for _, ch := range d.st.Chats {
		title[ch.ID] = cmp.Or(ch.Title, "a chat")
		if w := d.workspace(ch.WorkspaceID); w != nil && (ch.State == "running" || ch.State == "waiting") {
			cands = append(cands, cand{title[ch.ID], d.st.LivePath(*w)})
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
		cands = append(cands, cand{cmp.Or(title[a.PaneID], w.Label), path})
	}
	d.mu.Unlock()
	var names []string
	for _, c := range cands {
		if !slices.Contains(names, c.name) && checkoutOf(ctx, c.path) == checkout {
			names = append(names, c.name)
		}
	}
	return names
}

// guarded refuses r in a guarded tab when the guard's deny list, with
// [agents] guard_deny, denies the command it runs.
func (h chatHub) guarded(r web.GitRequest, ws string) error {
	var env []string
	if c, err := h.d.chat(r.SessionID); err == nil {
		c.run(func() { env = c.cfg.Env })
	}
	h.d.mu.Lock()
	on := control.Guarded(h.d.st, ws) || slices.ContainsFunc(env, guard.EnvOn)
	h.d.mu.Unlock()
	if !on {
		return nil
	}
	cmds := map[string][]string{
		"switchBranch": {"git switch " + r.Branch}, "createBranch": {"git switch -c " + r.Branch},
		"gitStage": {"git add"}, "gitCommit": {"git commit"}, "gitPush": {"git push origin " + r.ExpectedBranch},
		"gitPull": {"git pull"}, "gitInit": {"git init"},
		"createPR": {"gh pr create"}, "editPR": {"gh pr ready"}, "mergePR": {"gh pr merge"},
	}[r.Type]
	if r.Type == "gitStage" && r.Unstage {
		cmds = []string{"git restore --staged"}
	}
	if r.Type == "gitCommit" && len(r.Paths) > 0 {
		cmds = append(cmds, "git add")
	}
	if r.Type == "mergePR" && r.DeleteBranch {
		cmds = append(cmds, "gh api --method DELETE")
	}
	s, _ := config.Load()
	for _, cmd := range cmds {
		for _, p := range slices.Concat(guard.Deny, s.GuardDeny) {
			if guard.Match(p, cmd) {
				return chatError{"refused", guard.Reason(cmd)}
			}
		}
	}
	return nil
}

// prWrite opens, edits or merges the tab's pull request with gh.
func (h chatHub) prWrite(ctx context.Context, r web.GitRequest, dir, ws string) (map[string]any, error) {
	gh := h.d.o.GH
	if gh == nil {
		return nil, chatError{"unsupported", "this pitwall cannot run gh"}
	}
	defer func() {
		h.d.mu.Lock()
		h.d.pokePR(ws)
		h.d.mu.Unlock()
	}()
	if r.Type == "createPR" {
		s, err := gitstat.ReadStatus(ctx, dir)
		if err != nil {
			return nil, gitError(err)
		}
		if s.Branch == "" || s.Branch == s.Default {
			return nil, chatError{"conflict", "createPR needs the chat on a branch that is not the default one"}
		}
		args := []string{"pr", "create", "--head", s.Branch, "--title", r.Title, "--body", r.Body}
		if r.Base != "" {
			args = append(args, "--base", r.Base)
		}
		if r.Draft != nil && *r.Draft {
			args = append(args, "--draft")
		}
		out, err := gh(ctx, dir, args...)
		if err != nil {
			return nil, forgeError(err)
		}
		lines := strings.Fields(string(out))
		if len(lines) == 0 {
			return nil, chatError{"forge", "gh pr create printed no URL"}
		}
		return map[string]any{"url": lines[len(lines)-1]}, nil
	}
	_, pr, err := h.pr(ws)
	if err != nil {
		return nil, err
	}
	if pr.State != model.PROpen {
		return nil, chatError{"conflict", "pull request #" + strconv.Itoa(pr.Number) + " is " + string(pr.State)}
	}
	n := strconv.Itoa(pr.Number)
	if r.Type == "editPR" {
		args := []string{"pr", "ready", n}
		if *r.Draft {
			args = append(args, "--undo")
		}
		_, err = gh(ctx, dir, args...)
		return nil, forgeError(err)
	}
	if r.DeleteBranch && r.Auto {
		return nil, chatError{"unsupported", "deleteBranch cannot wait for an auto merge: delete the branch after it merges"}
	}
	s, _ := config.Load()
	args := []string{"pr", "merge", n, "--" + cmp.Or(r.Method, s.MergeMethod, config.DefaultMergeMethod)}
	if r.Auto {
		args = append(args, "--auto")
	}
	if _, err := gh(ctx, dir, args...); err != nil {
		return nil, forgeError(err)
	}
	if r.DeleteBranch {
		// why: gh pr merge --delete-branch also checks out the default branch here, which a worktree cannot.
		h.d.mu.Lock()
		branch := ""
		if w := h.d.workspace(ws); w != nil {
			branch = w.Branch
		}
		h.d.mu.Unlock()
		if branch == "" {
			return nil, chatError{"conflict", "merged, but the tab has no branch to delete"}
		}
		if _, err := gh(ctx, dir, "api", "--method", "DELETE", "repos/{owner}/{repo}/git/refs/heads/"+branch); err != nil {
			return nil, chatError{"forge", "merged, but deleting the branch failed: " + err.Error()}
		}
	}
	return nil, nil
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

var userInfo = regexp.MustCompile(`://[^/@\s]+@`)

// gitError is a failed git command as the web answers it: conflict with
// git's words, any credentials in a URL cut out.
func gitError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return chatError{"timeout", "git did not finish in time"}
	}
	return chatError{"conflict", userInfo.ReplaceAllString(err.Error(), "://")}
}
