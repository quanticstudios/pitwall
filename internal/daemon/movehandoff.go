package daemon

import (
	"cmp"
	"context"
	"fmt"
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

// moveToWorktree answers proto.MoveToWorktree.
func (d *Daemon) moveToWorktree(ctx context.Context, m proto.MoveToWorktree) proto.ChatResult {
	if gitstat.Slug(m.Name) == "" {
		return chatResult(m.Chat, "", "", invalid("the worktree's name needs a letter or digit"))
	}
	var from, tree, stash string
	carry := func(ctx context.Context, src, dst string) error {
		var err error
		from, tree = src, dst
		stash, err = gitstat.MoveChanges(ctx, src, dst)
		return err
	}
	if c, err := d.chat(m.Chat); err == nil {
		var dir, turn string
		var busy bool
		if !c.do(func() {
			dir, busy = c.cfg.Cwd, c.snap.Busy()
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
		r := d.chatForkWith(ctx, proto.ChatFork{Chat: m.Chat, Turn: turn, Worktree: m.Name}, &moveSeed{head: head, carry: carry})
		if r.Code == "" {
			note := movedNote(from, tree, stash)
			c.do(func() { c.system(note); d.chatChanged(c) })
			r.Message = strings.TrimPrefix(r.Message+"; "+note, "; ")
		}
		return r
	}
	if _, busy, err := d.ready(m.Chat); err != nil || busy {
		if err == nil {
			err = chatError{"busy", "the agent is working; move it once it is idle"}
		}
		return chatResult("", "", "", err)
	}
	d.mu.Lock()
	dir := ""
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.Chat }); i >= 0 {
		p := d.liveCwd(d.st.Panes[i])
		dir = p.Cwd
		if w := d.workspace(p.WorkspaceID); w != nil {
			dir = cmp.Or(dir, w.Path)
		}
	}
	d.mu.Unlock()
	if _, err := d.mainCheckout(ctx, dir); err != nil {
		return chatResult("", "", "", err)
	}
	if err := d.forkPaneWith(ctx, proto.ForkPane{Pane: m.Chat, Worktree: m.Name}, carry); err != nil {
		return chatResult("", "", "", err)
	}
	return chatResult("", "", movedNote(from, tree, stash), nil)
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

// movedNote is what a move says it did: where the changes went, and the
// stash entry that also keeps them.
func movedNote(from, tree, stash string) string {
	if stash == "" {
		return fmt.Sprintf("Moved to %s; %s had no uncommitted changes to carry", tree, from)
	}
	return fmt.Sprintf("Moved to %s with the uncommitted changes; %s is clean, and git stash %.12s keeps a copy of what it had", tree, from, stash)
}

// handoffFiles is the most uncommitted files a handoff recap names.
const handoffFiles = 40

// chatHandoff answers proto.ChatHandoff.
func (d *Daemon) chatHandoff(ctx context.Context, m proto.ChatHandoff) proto.ChatResult {
	var body, dir, ws string
	var from model.Provider
	var n proto.ChatNew
	if c, err := d.chat(m.Chat); err == nil {
		if !c.do(func() {
			body, dir, ws, from = recapBody(c.snap), c.cfg.Cwd, c.cfg.Workspace, c.cfg.Provider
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
	title, branch := "", ""
	d.mu.Lock()
	if w := d.workspace(ws); w != nil {
		n.SessionID, branch, dir = d.st.SessionOf(w.ID), w.Branch, cmp.Or(dir, w.Path)
		title = w.Name
	}
	if i := slices.IndexFunc(d.st.Chats, func(x model.Chat) bool { return x.ID == m.Chat }); i >= 0 {
		title = d.st.Chats[i].Title
	}
	d.mu.Unlock()
	n.Dir = dir
	n.Prompt = handoffRecap(ctx, title, from, branch, dir, body)
	return d.chatCreate(ctx, n, nil)
}

// handoffRecap is a new chat's first message: the recap body of the chat
// it continues, with where the work stands in git.
func handoffRecap(ctx context.Context, title string, from model.Provider, branch, dir, body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Handoff: %s\n\n", cmp.Or(title, "an earlier chat"))
	fmt.Fprintf(&b, "This continues an earlier %s chat. pitwall wrote the recap below from its transcript, with no model call. "+
		"Read what you need from the repository, then tell me in a few lines where things were left and what you will do next.\n\n", providerName(from))
	if branch != "" {
		fmt.Fprintf(&b, "Branch: %s\n", branch)
	}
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
	b.WriteString(body)
	return b.String()
}
