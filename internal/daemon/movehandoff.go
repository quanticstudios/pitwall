package daemon

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// moveSeed is what a chat fork that moves out of a main checkout adds:
// the commit its worktree starts from, and the carry of the checkout's
// changes into the worktree once git made it.
type moveSeed struct {
	head  string
	carry func(ctx context.Context, from, tree string) error
}

// staleMove is the refusal of a move whose confirmation listed other files.
var staleMove = chatError{"conflict", "Files changed since the preview; check the list again"}

// moveToWorktree answers proto.MoveToWorktree.
func (d *Daemon) moveToWorktree(ctx context.Context, m proto.MoveToWorktree) proto.ChatResult {
	r := d.moveTo(ctx, m)
	if r.Code != "" {
		r.Chat = m.Chat // a refusal names the source
	}
	r.Source = m.Chat
	return r
}

// moveTo is moveToWorktree before its result names the source.
func (d *Daemon) moveTo(ctx context.Context, m proto.MoveToWorktree) proto.ChatResult {
	if gitstat.Slug(m.Name) == "" {
		return chatResult(m.Chat, "", "", invalid("the worktree's name needs a letter or digit"))
	}
	var from, tree, stash string
	carry := func(ctx context.Context, src, dst string) error {
		var err error
		if m.Previewed {
			now, err := gitstat.Status(ctx, src)
			if err != nil {
				return err
			}
			if !slices.Equal(slices.Sorted(slices.Values(now)), slices.Sorted(slices.Values(m.Changed))) {
				return staleMove
			}
		}
		from, tree = src, dst
		stash, err = gitstat.MoveChanges(ctx, src, dst)
		return err
	}
	if c, err := d.chat(m.Chat); err == nil {
		var dir, turn, ws string
		var busy bool
		if !c.do(func() {
			dir, busy, ws = c.cfg.Cwd, c.snap.Busy(), c.cfg.Workspace
			if n := len(c.snap.Turns); n > 0 {
				turn = c.snap.Turns[n-1].ID
			}
		}) {
			return chatResult(m.Chat, "", "", chatError{"not-found", "chat " + m.Chat + " is closed"})
		}
		switch {
		case busy:
			return chatResult(m.Chat, "", "", chatError{"busy", "a turn is running; move the chat once it ends"})
		case turn == "":
			return chatResult(m.Chat, "", "", invalid("the chat has no turn to continue from yet"))
		}
		head, err := d.mainCheckout(ctx, dir)
		if err != nil {
			return chatResult(m.Chat, "", "", err)
		}
		others := d.checkoutUsers(ctx, dir, ws)
		r := d.chatForkWith(ctx, proto.ChatFork{Chat: m.Chat, Turn: turn, Worktree: m.Name}, &moveSeed{head: head, carry: carry})
		if r.Code == "" {
			note := movedNote(from, tree, stash, others)
			c.do(func() { c.system(note); d.chatChanged(c) })
			r.Message = strings.TrimPrefix(r.Message+"; "+note, "; ")
		}
		return r
	}
	// A refusal names the pane, so the window shows it in the pane's chat.
	if _, busy, err := d.ready(m.Chat); err != nil || busy {
		if err == nil {
			err = chatError{"busy", "the agent is working; move it once it is idle"}
		}
		return chatResult(m.Chat, "", "", err)
	}
	dir, ws := d.paneDir(m.Chat)
	if _, err := d.mainCheckout(ctx, dir); err != nil {
		return chatResult(m.Chat, "", "", err)
	}
	others := d.checkoutUsers(ctx, dir, ws)
	if err := d.forkPaneWith(ctx, proto.ForkPane{Pane: m.Chat, Worktree: m.Name}, carry); err != nil {
		return chatResult(m.Chat, "", "", err)
	}
	return chatResult("", "", movedNote(from, tree, stash, others), nil)
}

// paneDir is pane id's live folder, or its tab's, and its tab.
func (d *Daemon) paneDir(id string) (dir, ws string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 {
		p := d.liveCwd(d.st.Panes[i])
		dir, ws = p.Cwd, p.WorkspaceID
		if w := d.workspace(p.WorkspaceID); w != nil {
			dir = cmp.Or(dir, w.Path)
		}
	}
	return dir, ws
}

// checkoutTab is a tab working in a checkout: its id and name.
type checkoutTab struct{ id, name string }

// checkoutUsers names the tabs, other than except, whose folders, or
// whose panes' live folders, are in the checkout dir is in rather than in
// a worktree of it: what they write there after a move stays there.
func (d *Daemon) checkoutUsers(ctx context.Context, dir, except string) []string {
	var names []string
	for _, t := range d.checkoutTabs(ctx, dir, except) {
		names = append(names, t.name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// checkoutTabs is checkoutUsers' tabs, once each.
func (d *Daemon) checkoutTabs(ctx context.Context, dir, except string) []checkoutTab {
	root, ok := d.o.RepoRoot(ctx, dir)
	if !ok {
		return nil
	}
	type use struct {
		tab  checkoutTab
		path string
	}
	var uses []use
	d.mu.Lock()
	add := func(w *model.Workspace, path string) {
		if rel, err := filepath.Rel(root, path); w != nil && w.ID != except && err == nil && filepath.IsLocal(rel) {
			name := cmp.Or(w.Label, w.Name, w.ID)
			if w.NameSet {
				name = w.Name
			}
			uses = append(uses, use{checkoutTab{w.ID, name}, path})
		}
	}
	for i := range d.st.Workspaces {
		add(&d.st.Workspaces[i], d.st.Workspaces[i].Path)
	}
	for _, p := range d.st.Panes {
		if !p.Exited && p.Cwd != "" {
			add(d.st.Workspace(p.WorkspaceID), p.Cwd)
		}
	}
	d.mu.Unlock()
	var tabs []checkoutTab
	for _, u := range uses {
		// why: a folder under the root can be a worktree of it, such as .worktrees/<name>.
		if r, ok := d.o.RepoRoot(ctx, u.path); ok && samePath(r, root) && !slices.Contains(tabs, u.tab) {
			tabs = append(tabs, u.tab)
		}
	}
	return tabs
}

// movePreview answers a WorktreeQuery's Move: the uncommitted files a
// move of chat or agent pane id would carry, and the other tabs working in
// its checkout, each with which of those files its transcripts edited.
func (d *Daemon) movePreview(ctx context.Context, id string) (changed []string, others []proto.MoveTab, err error) {
	var dir, ws string
	if c, cerr := d.chat(id); cerr == nil {
		c.do(func() { dir, ws = c.cfg.Cwd, c.cfg.Workspace })
	} else {
		dir, ws = d.paneDir(id)
	}
	if _, err := d.mainCheckout(ctx, dir); err != nil {
		return nil, nil, err
	}
	root, _ := d.o.RepoRoot(ctx, dir)
	if changed, err = gitstat.Status(ctx, root); err != nil {
		return nil, nil, err
	}
	for _, t := range d.checkoutTabs(ctx, dir, ws) {
		edits, read := d.tabEdits(t.id)
		touched := changedOf(root, changed, edits)
		others = append(others, proto.MoveTab{ID: t.id, Name: t.name, Transcript: read, Touched: slices.Compact(slices.Sorted(slices.Values(touched)))})
	}
	slices.SortFunc(others, func(a, b proto.MoveTab) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return changed, others, nil
}

// tabEdits is the files tab ws's chat and agent panes' transcripts edited,
// as absolute paths, and whether the tab has any such transcript.
func (d *Daemon) tabEdits(ws string) (files []string, read bool) {
	var chatID string
	var panes []model.Pane
	d.mu.Lock()
	if w := d.workspace(ws); w != nil {
		chatID = w.Chat
	}
	for _, p := range d.st.Panes {
		if p.WorkspaceID == ws && model.PaneChat(p) {
			panes = append(panes, d.liveCwd(p))
		}
	}
	d.mu.Unlock()
	add := func(dir string, edited []string) {
		read = true
		for _, f := range edited {
			if !filepath.IsAbs(f) {
				f = filepath.Join(dir, f)
			}
			files = append(files, f)
		}
	}
	if c, err := d.chat(chatID); err == nil {
		c.do(func() { add(c.cfg.Cwd, editedFiles(c.snap)) })
	}
	for _, p := range panes {
		if pc, l, ok := d.paneChatOf(p.ID); ok {
			pc.mu.Lock()
			_ = pc.catchUp(l) // why: a transcript that cannot be read names what was read
			add(p.Cwd, editedFiles(pc.snap))
			pc.mu.Unlock()
		}
	}
	return files, read
}

// changedOf is the entries of changed, git status paths relative to root,
// that the absolute paths files name or are under (an untracked folder).
// shortcut: a path through a symlink to root does not match; resolve both sides if a transcript ever names one.
func changedOf(root string, changed, files []string) []string {
	var out []string
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		rel = filepath.ToSlash(rel)
		for _, c := range changed {
			if rel == c || strings.HasSuffix(c, "/") && strings.HasPrefix(rel, c) {
				out = append(out, c)
			}
		}
	}
	return out
}

// mainCheckout is the HEAD of dir's repository when dir is in its main
// checkout; an error when dir is in no repository or in a linked worktree.
func (d *Daemon) mainCheckout(ctx context.Context, dir string) (head string, err error) {
	root, ok := d.o.RepoRoot(ctx, dir)
	if dir == "" || !ok {
		return "", invalid("%s is not in a git repository", cmp.Or(dir, "the tab's folder"))
	}
	trees, err := gitstat.ListWorktrees(ctx, root)
	if err != nil {
		return "", err
	}
	if len(trees) == 0 || !samePath(trees[0].Path, root) {
		return "", invalid("%s is a worktree already: only a tab in a repository's main checkout moves to a worktree", root)
	}
	return gitstat.Head(ctx, root)
}

// movedNote is what a move says it did: where the changes went, the stash
// entry that also keeps them, and the other tabs in the checkout.
func movedNote(from, tree, stash string, others []string) string {
	note := fmt.Sprintf("Moved to %s; %s had no uncommitted changes to carry", tree, from)
	if stash != "" {
		note = fmt.Sprintf("Moved to %s with the uncommitted changes; %s is clean of them, and git stash %.12s keeps a copy", tree, from, stash)
	}
	if len(others) > 0 {
		note += fmt.Sprintf(". Other tabs still work in %s (%s): what they change there stays there", from, strings.Join(others, ", "))
	}
	return note
}

// handoffFiles is the most uncommitted files a handoff recap names.
const handoffFiles = 40

// chatHandoff answers proto.ChatHandoff.
func (d *Daemon) chatHandoff(ctx context.Context, m proto.ChatHandoff) proto.ChatResult {
	r := d.handoff(ctx, m)
	r.Source = m.Chat
	return r
}

// handoff is chatHandoff before its result names the source.
func (d *Daemon) handoff(ctx context.Context, m proto.ChatHandoff) proto.ChatResult {
	var body, dir, ws, branch string
	cached := false
	var from model.Provider
	var n proto.ChatNew
	if c, err := d.chat(m.Chat); err == nil {
		if !c.do(func() {
			ws, from = c.cfg.Workspace, c.cfg.Provider
			key := d.recapKey(ws, c.cfg.Cwd, c.snap.Revision)
			dir, branch = key.dir, key.branch
			if w := c.warm; w.fresh(key) && w.status == model.RecapReady {
				body, cached = w.body, true
			} else {
				body = recapBody(c.snap)
			}
			n = proto.ChatNew{Model: c.cfg.Model, Effort: c.cfg.Effort, Mode: c.cfg.Mode, Profile: c.cfg.Profile}
		}) {
			return chatResult(m.Chat, "", "", chatError{"not-found", "chat " + m.Chat + " is closed"})
		}
	} else if pc, l, ok := d.paneChatOf(m.Chat); ok {
		pc.mu.Lock()
		_ = pc.catchUp(l) // why: a transcript that cannot be read recaps what was read
		body = recapBody(pc.snap)
		pc.mu.Unlock()
		d.mu.Lock()
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.Chat }); i >= 0 {
			p := d.liveCwd(d.st.Panes[i])
			dir, ws, from = p.Cwd, p.WorkspaceID, p.Provider
			if w := d.workspace(ws); w != nil {
				dir, branch = cmp.Or(dir, w.Path), w.Branch
			}
		}
		d.mu.Unlock()
	} else {
		return chatResult(m.Chat, "", "", err)
	}
	if m.Provider != "" && m.Provider != from {
		// The source's model, effort and mode are its provider's.
		n.Model, n.Effort, n.Mode = "", "", ""
	}
	n.Provider = cmp.Or(m.Provider, from)
	n.Model, n.Effort = cmp.Or(m.Model, n.Model), cmp.Or(m.Effort, n.Effort)
	title := ""
	d.mu.Lock()
	if w := d.workspace(ws); w != nil {
		n.SessionID = d.st.SessionOf(w.ID)
		title = w.Name
	}
	if i := slices.IndexFunc(d.st.Chats, func(x model.Chat) bool { return x.ID == m.Chat }); i >= 0 {
		title = d.st.Chats[i].Title
	}
	d.mu.Unlock()
	n.Dir = dir
	if git := d.o.HandoffGit; !cached && git != nil {
		body = git(ctx, dir) + body
	}
	n.Prompt = handoffRecap(title, from, branch, body)
	r := d.chatCreate(ctx, n, nil)
	if r.Code != "" {
		r.Chat = m.Chat // a refusal names the source, whose composer shows it
	}
	return r
}

// handoffRecap is a new chat's first message: the recap body of the chat
// it continues, with where the work stands in git.
func handoffRecap(title string, from model.Provider, branch, body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Handoff: %s\n\n", cmp.Or(title, "an earlier chat"))
	fmt.Fprintf(&b, "This continues an earlier %s chat. pitwall wrote the recap below from its transcript, with no model call. "+
		"Read what you need from the repository, then tell me in a few lines where things were left and what you will do next.\n\n", providerName(from))
	if branch != "" {
		fmt.Fprintf(&b, "Branch: %s\n", branch)
	}
	b.WriteString(body)
	return b.String()
}

func handoffGit(ctx context.Context, dir string) string {
	var b strings.Builder
	if dir != "" {
		if head, err := gitstat.Head(ctx, dir); err == nil {
			fmt.Fprintf(&b, "HEAD: %.12s\n", head)
		}
		if files, err := gitstat.Status(ctx, dir); err == nil && len(files) > 0 {
			b.WriteString("\n## Uncommitted files (git status and git diff show them)\n\n")
			for i, f := range files {
				if i == handoffFiles {
					fmt.Fprintf(&b, "- and %d more\n", len(files)-i)
					break
				}
				b.WriteString("- " + f + "\n")
			}
		}
	}

	return b.String()
}
