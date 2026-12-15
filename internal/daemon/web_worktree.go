package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/web"
)

// webWorktrees is the state of the web worktree commands: preview
// tokens and imports.
type webWorktrees struct {
	mu      sync.Mutex
	tokens  map[string]confirmation
	imports int // importTranscripts running
}

// WorktreeCommand serves web.WorktreeControls.
func (h chatHub) WorktreeCommand(ctx context.Context, typ string, req web.WorktreeRequest, progress func(map[string]any)) (map[string]any, error) {
	d := h.d
	switch typ {
	case "queryWorktree":
		return d.webQueryWorktree(ctx, req)
	case "listOrphanWorktrees":
		return d.webOrphans(ctx, req)
	case "removeWorktree":
		return d.webRemoveWorktree(ctx, req)
	case "deleteChat":
		return d.webDeleteChat(ctx, req)
	case "worktreeConfig":
		root, err := d.webRepo(ctx, req)
		if err != nil {
			return nil, err
		}
		return d.webWorktreeConfig(root), nil
	case "setWorktreeConfig":
		return d.webSetWorktreeConfig(ctx, req)
	case "listTranscripts":
		return d.webListTranscripts(req)
	case "importTranscript":
		return d.importTranscript(req)
	case "moveWorkspace":
		return d.webMoveWorkspace(ctx, req)
	}
	return nil, chatError{"unsupported", "pitwall does not serve " + typ}
}

// chatPlace is where a chat's folder is.
type chatPlace struct {
	c    *chat            // nil for an archived chat
	ws   *model.Workspace // a copy of its tab; nil for an archived chat
	path string           // as the tab or the archived chat records it
	tree string           // path with symlinks resolved, when it is a worktree pitwall made
	root string           // that worktree's repo, resolved too
	// imported: an import named path, so its repo is not one a web
	// client may name through this chat (webRoots).
	imported bool
}

// chatPlace finds chat id, live or archived, and whether its folder is a
// worktree pitwall made (ownedTree).
func (d *Daemon) chatPlace(ctx context.Context, id string) (chatPlace, error) {
	if id == "" {
		return chatPlace{}, invalid("a sessionId is required")
	}
	var p chatPlace
	if c, err := d.chat(id); err == nil {
		var wsID string
		if !c.run(func() { wsID = c.cfg.Workspace }) { // run, not do: reading writes nothing
			return chatPlace{}, chatError{"not-found", "chat " + id + " is closed"}
		}
		d.mu.Lock()
		w := d.workspace(wsID)
		if w == nil {
			d.mu.Unlock()
			return chatPlace{}, chatError{"not-found", "chat " + id + " has no tab"}
		}
		ws := *w
		d.mu.Unlock()
		p = chatPlace{c: c, ws: &ws, path: ws.Path, imported: d.importedCwd(c)}
	} else {
		if d.o.Chats == "" {
			return chatPlace{}, chatError{"not-found", "no chat " + id}
		}
		if err := d.archived(ctx, id); err != nil { // closed a moment ago: its folder is still moving
			return chatPlace{}, err
		}
		cfg, err := eventlog.ReadArchivedConfig(d.o.Chats, id)
		if err != nil {
			return chatPlace{}, chatError{"not-found", "no chat " + id}
		}
		p.path, p.imported = filepath.Clean(cfg.Cwd), cfg.ImportedCwd || cfg.Imported
	}
	p.tree, p.root, _ = ownedTree(ctx, p.path)
	return p, nil
}

// ownedTree resolves path to the worktree pitwall made there: with
// symlinks resolved it is <root>/.worktrees/<name>, and git's admin folder
// for it holds pitwall's mark (gitstat.MarkOwned). A worktree someone made
// by hand, the main checkout, or a symlink to either is not one. Every
// removal checks this before any teardown or git.
func ownedTree(ctx context.Context, path string) (tree, root string, err error) {
	tree, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", invalid("%s: %v", path, err)
	}
	if dir := filepath.Dir(tree); filepath.Base(dir) == ".worktrees" {
		root = filepath.Dir(dir)
	}
	if root == "" || !gitstat.Owned(ctx, root, tree) {
		return "", "", invalid("%s is not a worktree pitwall made", path)
	}
	return tree, root, nil
}

// treeUsers names the tabs, other than except, whose folders, or whose
// panes' live folders, are inside tree, comparing paths with symlinks
// resolved.
func (d *Daemon) treeUsers(tree, except string) []string {
	d.mu.Lock()
	st := model.State{Workspaces: slices.Clone(d.st.Workspaces)}
	for _, p := range d.st.Panes {
		if w := d.st.Workspace(p.WorkspaceID); w != nil && p.Cwd != "" {
			live := *w
			live.Path = p.Cwd
			st.Workspaces = append(st.Workspaces, live)
		}
	}
	d.mu.Unlock()
	for i, w := range st.Workspaces {
		if real, err := filepath.EvalSymlinks(w.Path); err == nil {
			st.Workspaces[i].Path = real
		}
	}
	users := st.WorktreeUsers(tree, except)
	slices.Sort(users)
	return slices.Compact(users)
}

func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// webRoots are the repos a web client may name by root: git groups' and
// the tabs' repos and worktree repos. They come from the daemon's own
// state; an archived chat's folder never adds one, and neither does the
// tab of an imported chat, unarchived or not, whose folder the import
// named.
func (d *Daemon) webRoots(ctx context.Context) []string {
	var cand []string
	tabs := map[string][]string{}
	d.mu.Lock()
	for _, p := range d.st.Projects {
		if p.Kind == model.ProjectGit {
			cand = append(cand, p.Root)
		}
	}
	for _, w := range d.st.Workspaces {
		switch {
		case w.Monitor:
		case w.Chat != "":
			tabs[w.Chat] = []string{w.WorktreeRoot, w.RepoRoot}
		default:
			cand = append(cand, w.WorktreeRoot, w.RepoRoot)
		}
	}
	d.mu.Unlock()
	for id, roots := range tabs {
		if c, err := d.chat(id); err == nil && !d.importedCwd(c) {
			cand = append(cand, roots...)
		}
	}
	var out []string
	for _, r := range cand {
		if r == "" || slices.Contains(out, r) {
			continue
		}
		if top, git := d.o.RepoRoot(ctx, r); git && samePath(top, r) {
			out = append(out, r)
		}
	}
	return out
}

// importedCwd is whether an import named c's folder; a chat that cannot
// say counts as imported. It reads the config alone: loading the chat
// writes its log.
func (d *Daemon) importedCwd(c *chat) bool {
	imported := true
	c.run(func() { imported = c.cfg.ImportedCwd || c.cfg.Imported })
	return imported
}

// webRoot is root when it is one of webRoots.
func (d *Daemon) webRoot(ctx context.Context, root string) (string, error) {
	if root == "" || !filepath.IsAbs(root) {
		return "", invalid("root must be an absolute path")
	}
	root = filepath.Clean(root)
	for _, r := range d.webRoots(ctx) {
		if samePath(r, root) {
			return r, nil
		}
	}
	return "", chatError{"not-found", root + " is not a repository pitwall has a tab or chat in"}
}

// webRepo is the repo a request names: its chat's, else its root. Either
// way it is a webRoot, or the repo of a worktree pitwall made that no
// import named.
func (d *Daemon) webRepo(ctx context.Context, req web.WorktreeRequest) (string, error) {
	if req.SessionID == "" {
		return d.webRoot(ctx, req.Root)
	}
	p, err := d.chatPlace(ctx, req.SessionID)
	if err != nil {
		return "", err
	}
	if p.root != "" && !p.imported {
		return p.root, nil
	}
	root, git := d.o.RepoRoot(ctx, p.path)
	if !git {
		return "", invalid("chat %s is not in a git repository", req.SessionID)
	}
	return d.webRoot(ctx, root)
}

// skippedTeardown is the teardown removing a worktree of root would run
// from the sidebar. A web client's removal never runs it: no shell
// starts for a web client (as for worktreeSetup), and a teardown that ran
// between removal's last check and git could change what git removes.
func (d *Daemon) skippedTeardown(root string) string {
	if d.o.Worktrees == nil {
		return ""
	}
	if s, _ := d.o.Worktrees(root); s.TeardownProblem == "" {
		return s.Teardown
	}
	return ""
}

// webQueryWorktree answers queryWorktree (threads PG-02): what the chat's
// worktree holds that removing it would lose. It changes nothing.
func (d *Daemon) webQueryWorktree(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	p, err := d.chatPlace(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	info := map[string]any{"path": p.path, "owned": p.tree != "", "archived": p.c == nil}
	out := map[string]any{"worktree": info}
	if p.tree == "" {
		return out, nil
	}
	st, err := gitstat.ReadTreeState(ctx, p.tree)
	if err != nil {
		return nil, invalid("%v", err)
	}
	unmerged := false
	if st.Branch != "" {
		merged, err := gitstat.Merged(ctx, p.root, st.Branch)
		if err != nil {
			return nil, invalid("%v", err)
		}
		unmerged = !merged
	}
	except := ""
	if p.ws != nil {
		except = p.ws.ID
	}
	info["root"], info["branch"], info["changed"], info["unmerged"] = p.root, st.Branch, nonNil(st.Changed), unmerged
	info["usedBy"], info["teardown"], info["teardownSkipped"] = nonNil(d.treeUsers(p.tree, except)), "", d.skippedTeardown(p.root)
	if d.o.Worktrees != nil {
		s, _ := d.o.Worktrees(p.root)
		info["setup"], info["setupFromRepo"] = s.Setup, s.SetupFromRepo
	}
	return out, nil
}

// webOrphans answers listOrphanWorktrees: the worktrees under .worktrees
// that no tab uses, with the archived chat that last used each. It only
// reads: git worktree prune is the sidebar's.
func (d *Daemon) webOrphans(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	roots := d.webRoots(ctx)
	if req.Root != "" {
		r, err := d.webRoot(ctx, req.Root)
		if err != nil {
			return nil, err
		}
		roots = []string{r}
	}
	chatOf := map[string]string{}
	if d.o.Chats != "" {
		for _, cfg := range eventlog.Archived(d.o.Chats) {
			chatOf[filepath.Clean(cfg.Cwd)] = cfg.ID
		}
	}
	orphans := []map[string]any{}
	var issues []string
	for _, root := range roots {
		list, err := gitstat.Orphans(ctx, root, func(p string) bool {
			tree, err := filepath.EvalSymlinks(p)
			return err == nil && len(d.treeUsers(tree, "")) > 0
		})
		if err != nil {
			issues = append(issues, fmt.Sprintf("%s: %v", root, err))
		}
		for _, o := range list {
			_, _, err := ownedTree(ctx, o.Path)
			e := map[string]any{"root": o.Root, "path": o.Path, "branch": o.Branch, "dirty": o.Dirty, "owned": err == nil, "teardown": ""}
			if !o.Committed.IsZero() {
				e["committedAt"] = o.Committed.UTC().Format(time.RFC3339)
			}
			if id := chatOf[filepath.Clean(o.Path)]; id != "" {
				e["sessionId"] = id
			}
			orphans = append(orphans, e)
		}
	}
	out := map[string]any{"orphans": orphans}
	if len(issues) > 0 {
		out["issues"] = issues
	}
	return out, nil
}

// webRemoveWorktree answers removeWorktree (threads PG-02). Without
// confirm it previews what would be lost and gives a token; with that
// token, and nothing changed since, it removes. A live chat's tab closes,
// as deleting a worktree tab in the sidebar does, which archives the
// chat; an archived chat's or orphan's worktree goes alone. Commits no
// other ref reaches get a recovery ref first.
func (d *Daemon) webRemoveWorktree(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	var p chatPlace
	path := req.Path
	if req.SessionID != "" {
		var err error
		if p, err = d.chatPlace(ctx, req.SessionID); err != nil {
			return nil, err
		}
		path = p.path
	} else if !filepath.IsAbs(path) {
		return nil, invalid("path must be an absolute path, or send sessionId")
	}
	tree, root, err := ownedTree(ctx, path)
	if err != nil {
		return nil, err
	}
	held, err := os.Stat(tree)
	if err != nil {
		return nil, invalid("%v", err)
	}
	if req.SessionID == "" {
		r, err := d.webRoot(ctx, req.Root)
		if err != nil {
			return nil, err
		}
		if !samePath(r, root) {
			return nil, invalid("%s is not a worktree of %s", path, req.Root)
		}
	} else if p.imported {
		if _, err := d.webRoot(ctx, root); err != nil {
			return nil, err
		}
	}
	except, running := "", false
	if p.ws != nil {
		if p.ws.Pinned {
			return nil, chatError{"conflict", "the chat's tab is pinned; unpin it first"}
		}
		except = p.ws.ID
		p.c.do(func() { running = p.c.snap.Busy() })
		if running && !req.Force {
			return nil, chatError{"busy", "a turn runs in the worktree; interrupt it first, or send force"}
		}
	}
	if users := d.treeUsers(tree, except); len(users) > 0 {
		return nil, chatError{"conflict", fmt.Sprintf("tabs %v use %s", users, tree)}
	}
	st, err := gitstat.ReadTreeState(ctx, tree)
	if err != nil {
		return nil, invalid("%v", err)
	}
	gone := ""
	if req.RemoveBranch {
		gone = st.BranchRef
	}
	unreached, err := gitstat.Unreached(ctx, root, st.Head, gone)
	if err != nil {
		return nil, invalid("%v", err)
	}
	skipped := d.skippedTeardown(root)
	// The token is bound to the chat and its tab, the worktree's real path
	// and state, and the options.
	tab := ""
	if p.ws != nil {
		tab = p.ws.ID
	}
	key := fmt.Sprintf("removeWorktree\x00%s\x00%s\x00%s\x00%s\x00%t %t %t %t %q", req.SessionID, tab, tree, st.Key,
		req.RemoveBranch, req.Force, req.SkipTeardown, running, unreached)
	if req.Confirm == "" {
		return d.preview(key, map[string]any{"command": "removeWorktree", "sessionId": req.SessionID, "path": tree, "branch": st.Branch,
			"head": st.Head, "changed": nonNil(st.Changed), "unreached": nonNil(unreached), "running": running,
			"teardown": "", "teardownSkipped": skipped}), nil
	}
	if err := d.confirmed(req.Confirm, key); err != nil {
		return nil, err
	}
	out := map[string]any{"removed": true}
	if len(unreached) > 0 {
		ref, err := gitstat.KeepCommits(ctx, root, filepath.Base(tree), st.Head)
		if err != nil {
			return nil, invalid("keep the commits only this worktree has: %v", err)
		}
		out["recoveryRef"] = ref
	}
	var notices []string
	ctx = context.WithValue(ctx, worktreeNoticeKey{}, func(text string, _ bool) { notices = append(notices, text) })
	// The exact folder checked above, still pitwall's, still the same
	// folder at the HEAD the recovery ref keeps, with no tab come into it
	// since. What is left is the moment between this check and git's own,
	// which refuses a folder whose .git does not lead back to the
	// worktree's admin folder.
	if now, err := os.Stat(tree); err != nil || !os.SameFile(held, now) {
		return nil, chatError{"conflict", tree + " changed since the preview"}
	}
	if now, err := gitstat.ReadTreeState(ctx, tree); err != nil || now.Head != st.Head {
		return nil, chatError{"conflict", tree + " changed since the preview"}
	}
	if again, _, err := ownedTree(ctx, tree); err != nil || again != tree {
		return nil, chatError{"conflict", tree + " changed since the preview"}
	}
	if users := d.treeUsers(tree, tab); len(users) > 0 {
		return nil, chatError{"conflict", fmt.Sprintf("tabs %v use %s", users, tree)}
	}
	err = d.removeWorktree(ctx, root, tree, model.PortBlock{}, req.RemoveBranch, req.Force, true, "")
	if err == nil || errors.Is(err, gitstat.ErrBranchKept) {
		if p.ws != nil { // as deleteWorkspace closes a removed worktree's tab, which archives the chat
			d.mu.Lock()
			closing := d.removeWorkspace(p.ws.ID)
			d.changed()
			d.mu.Unlock()
			closeAll(closing)
		}
		if p.ws != nil && p.ws.ClientID {
			gitstat.DeleteRef(ctx, root, gitstat.BaseRef(p.ws.ID))
		}
	}
	switch {
	case errors.Is(err, gitstat.ErrBranchKept):
		out["branchKept"] = true
		notices = append(notices, err.Error())
	case errors.Is(err, context.Canceled):
		return nil, err
	case err != nil:
		return nil, chatError{"conflict", err.Error()}
	}
	if len(notices) > 0 {
		out["notices"] = notices
	}
	return map[string]any{"removal": out}, nil
}

// webDeleteChat answers deleteChat (threads PG-01): without confirm it
// previews the chat it would delete; with the token it archives a live
// chat and removes the archived folder for good.
func (d *Daemon) webDeleteChat(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	if d.o.Chats == "" {
		return nil, chatError{"unsupported", "this daemon keeps no chats on disk"}
	}
	p, err := d.chatPlace(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	var running bool
	var cfg session.Config
	var items int
	if p.c != nil {
		p.c.do(func() { running, cfg, items = p.c.snap.Busy(), p.c.cfg, len(p.c.snap.Content) })
	} else if cfg, err = eventlog.ReadArchivedConfig(d.o.Chats, req.SessionID); err != nil {
		return nil, chatError{"not-found", "no chat " + req.SessionID}
	}
	stamp := ""
	if p.c == nil {
		stamp = folderStamp(filepath.Join(d.o.Chats, "archive", req.SessionID))
	}
	key := fmt.Sprintf("deleteChat\x00%s\x00%t %t %d %s %s\x00%s", req.SessionID, p.c == nil, running, items, cfg.Created, cfg.Updated, stamp)
	if req.Confirm == "" {
		return d.preview(key, map[string]any{"command": "deleteChat", "sessionId": req.SessionID, "path": p.path,
			"title": cfg.Title, "archived": p.c == nil, "running": running}), nil
	}
	if err := d.confirmed(req.Confirm, key); err != nil {
		return nil, err
	}
	return nil, d.chatDelete(ctx, proto.ChatArchive{Chat: req.SessionID, Delete: true})
}

// repoGitReason is why [git] has no per-repo settings (threads PG-09).
const repoGitReason = "pitwall has no per-repo [git] settings: gitDefaults are this machine's config.toml, which only the machine edits"

// webWorktreeConfig answers worktreeConfig (threads PG-09): root's
// worktree settings as they apply, what its own file sets, and [git].
func (d *Daemon) webWorktreeConfig(root string) map[string]any {
	out := map[string]any{"root": root, "file": config.WorktreeFile}
	issues := []string{}
	if d.o.Worktrees != nil {
		s, probs := d.o.Worktrees(root)
		for _, p := range probs {
			issues = append(issues, p.String())
		}
		out["settings"] = map[string]any{"portBase": s.PortBase, "portStep": s.PortStep, "copy": nonNil(s.Copy), "link": nonNil(s.Link),
			"sparseCheckout": nonNil(s.SparseCheckout), "submodules": cmp.Or(s.Submodules, "none"), "setup": s.Setup, "setupFromRepo": s.SetupFromRepo,
			"teardown": s.Teardown, "teardownFromRepo": s.TeardownFromRepo}
	}
	repo := map[string]any{}
	if c, err := config.ReadRepoWorktrees(root); err != nil {
		issues = append(issues, err.Error())
	} else if c != nil {
		set := func(k string, v any, ok bool) {
			if ok {
				repo[k] = v
			}
		}
		set("portBase", c.PortBase, c.PortBase != nil)
		set("portStep", c.PortStep, c.PortStep != nil)
		set("copy", c.Copy, c.Copy != nil)
		set("link", c.Link, c.Link != nil)
		set("sparseCheckout", c.SparseCheckout, c.SparseCheckout != nil)
		set("submodules", c.Submodules, c.Submodules != "")
		set("setup", c.Setup, c.Setup != "")
		set("teardown", c.Teardown, c.Teardown != "")
	}
	out["repo"] = repo
	s, _ := config.Load()
	out["gitDefaults"] = map[string]any{"mergeMethod": s.MergeMethod, "archiveOnMerge": s.ArchiveOnMerge}
	out["repoGit"] = map[string]any{"supported": false, "reason": repoGitReason}
	out["issues"] = issues
	return map[string]any{"worktreeConfig": out}
}

// webSetWorktreeConfig answers setWorktreeConfig: it edits the keys of
// the repo's .pitwall/worktree.toml that config.RepoWorktreeKeys allows.
func (d *Daemon) webSetWorktreeConfig(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	if len(req.Git) > 0 {
		return nil, chatError{"unsupported", repoGitReason}
	}
	root, err := d.webRepo(ctx, req)
	if err != nil {
		return nil, err
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(req.Settings, &patch); err != nil || len(patch) == 0 {
		return nil, invalid("settings must be an object with at least one key")
	}
	if err := config.SetRepoWorktrees(root, patch); err != nil {
		return nil, invalid("%v", err)
	}
	return d.webWorktreeConfig(root), nil
}

// importNew stores cfg and s as an archived chat whose id no chat has,
// live or archived: a web import never replaces a chat.
func (d *Daemon) importNew(cfg session.Config, s session.Snapshot) error {
	if d.o.Chats == "" {
		return chatError{"unsupported", "this daemon keeps no chats on disk"}
	}
	if !validChatID(cfg.ID) {
		return invalid("%q is not a chat id", cfg.ID)
	}
	if _, err := d.chat(cfg.ID); err == nil {
		return chatError{"conflict", "chat " + cfg.ID + " is here already"}
	}
	ok, err := eventlog.ImportNew(d.o.Chats, cfg, s)
	switch {
	case err != nil:
		return invalid("import %s: %v", cfg.ID, err)
	case !ok:
		return chatError{"conflict", "chat " + cfg.ID + " is here already; delete it first to import it again"}
	}
	return nil
}

// webMoveWorkspace answers moveWorkspace (threads PG-13): an idle chat's
// tab moves to dir, as when its folder moved. The provider restarts
// there; a session it cannot resume from dir falls back to a text recap,
// as after any failed resume. The old worktree, if any, stays for
// removeWorktree.
func (d *Daemon) webMoveWorkspace(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	p, err := d.chatPlace(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	if p.c == nil {
		return nil, chatError{"conflict", "chat " + req.SessionID + " is archived; unarchive it first"}
	}
	if !filepath.IsAbs(req.Dir) {
		return nil, invalid("dir must be an absolute path to a folder")
	}
	dir, err := filepath.EvalSymlinks(req.Dir)
	if fi, serr := os.Stat(dir); err != nil || serr != nil || !fi.IsDir() {
		return nil, invalid("dir must be an absolute path to a folder")
	}
	root, git := d.o.RepoRoot(ctx, dir)
	if !git {
		root = dir
	} else if root, err = d.webRoot(ctx, root); err != nil {
		// A repo becomes one web clients may change only from this machine.
		return nil, err
	}
	var moveErr error
	p.c.do(func() {
		switch {
		case p.c.snap.Busy():
			moveErr = chatError{"busy", "a turn is running; move the chat once it ends"}
			return
		case p.c.term != "":
			moveErr = chatError{"busy", "the chat is in the terminal view; flip back to the chat first"}
			return
		}
		d.mu.Lock()
		if w := d.workspace(p.ws.ID); w != nil {
			// Ports stay: the provider's environment still names them.
			w.Path, w.RepoRoot, w.WorktreeRoot, w.Branch = dir, root, "", ""
			d.changed()
		}
		d.mu.Unlock()
		p.c.stop("moved")
		p.c.cfg.Cwd = dir
		p.c.cfgDirty = true
		p.c.system("Moved to " + dir)
		p.c.save()
		moveErr = d.chatStart(p.c)
		d.chatChanged(p.c)
	})
	return nil, moveErr
}
