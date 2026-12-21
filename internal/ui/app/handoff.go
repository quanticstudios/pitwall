package app

import (
	"cmp"
	"image"
	"slices"
	"strconv"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// handoffProviders are the agents Hand off offers, in its order.
var handoffProviders = [...]model.Provider{model.ProviderClaude, model.ProviderCodex, model.ProviderAntigravity}

// canMove reports whether the daemon takes Move to worktree with the
// preview its confirmation lists.
func (u *ui) canMove() bool {
	_, ok := u.b.(Worktreer)
	return ok && linkLevel(u.b) >= proto.MovePreviewLevel
}

// canHandoff reports whether the daemon takes proto.ChatHandoff.
func (u *ui) canHandoff() bool { return linkLevel(u.b) >= proto.HandoffLevel }

// moveSource is what Move to worktree moves out of tab ws, the agent pane
// pane when it is one, else the focused one; "" for nothing.
func (u *ui) moveSource(st *model.State, ws *model.Workspace, pane string) string {
	if ws == nil || !u.canMove() {
		return ""
	}
	return sidebar.MoveSource(st, *ws, cmp.Or(pane, u.nav.focused()))
}

// handoffSource is what a handoff of tab ws recaps, as moveSource picks.
func (u *ui) handoffSource(st *model.State, ws *model.Workspace, pane string) string {
	if ws == nil || !u.canHandoff() {
		return ""
	}
	return sidebar.HandoffSource(st, *ws, cmp.Or(pane, u.nav.focused()))
}

// openMove opens Move to worktree for tab id (pane as moveSource takes
// it), its name field filled from the tab's title, and asks the daemon
// what the move would carry.
func (u *ui) openMove(st *model.State, id, pane string) {
	ws := findWorkspace(st, id)
	src := u.moveSource(st, ws, pane)
	if src == "" {
		return
	}
	u.modal.open(modalMove, id)
	u.modal.then = src
	f := &u.modal.wt
	f.err = ""
	f.name.SingleLine, f.name.Submit = true, true
	f.name.SetText(gitstat.Slug(tabTitle(*ws)))
	n := f.name.Len()
	f.name.SetCaret(n, n)
	u.send(proto.WorktreeQuery{Move: src})
}

// movePreview is the daemon's preview of the open Move to worktree, and
// whether it came with no error, which Move waits for.
func (u *ui) movePreview() (proto.WorktreeInfo, bool) {
	src, _ := u.modal.then.(string)
	r, ok := u.worktreeReply(proto.WorktreeQuery{Move: src})
	return r, ok && r.Err == ""
}

// moveReady reports whether Move to worktree's preview allows Move.
func (u *ui) moveReady() bool { _, ok := u.movePreview(); return ok }

// confirmMove sends the move once the daemon's preview came and allows it.
func (u *ui) confirmMove() {
	m := &u.modal
	src, _ := m.then.(string)
	r, ok := u.movePreview()
	if !ok {
		return
	}
	name := strings.TrimSpace(m.wt.name.Text())
	if gitstat.Slug(name) == "" {
		m.wt.err = "The worktree's name needs a letter or digit"
		return
	}
	u.send(proto.MoveToWorktree{Chat: src, Name: name, Changed: r.Changed, Previewed: true})
	m.close()
}

// HandoffResulter is optionally implemented by a Backend: the daemon's
// answers to the window's MoveToWorktree and ChatHandoff that the window
// shows itself, each once: a move's refusal, and what an agent pane's
// answer says, which no chat view may be drawing.
type HandoffResulter interface {
	HandoffResults() []chatin.Result
}

// takeHandoffs shows the backend's HandoffResults: a refused move opens
// its confirmation again, with the refusal and a fresh preview, and the
// rest are the window's notice.
func (u *ui) takeHandoffs(st *model.State) {
	h, ok := u.b.(HandoffResulter)
	if !ok {
		return
	}
	for _, r := range h.HandoffResults() {
		if m, ok := r.Req.(proto.MoveToWorktree); ok && r.Message != "" && u.modal.kind == modalNone {
			if u.openMove(st, sourceTab(st, m.Chat), m.Chat); u.modal.kind == modalMove {
				f := &u.modal.wt
				f.name.SetText(m.Name)
				f.name.SetCaret(f.name.Len(), f.name.Len())
				f.err = r.Message
				continue
			}
		}
		u.sendFailed(cmp.Or(r.Message, r.Note))
	}
}

// sourceTab is the tab of chat or agent pane id.
func sourceTab(st *model.State, id string) string {
	for _, w := range st.Workspaces {
		if w.Chat == id {
			return w.ID
		}
	}
	if p := findPane(st, id); p != nil {
		return p.WorkspaceID
	}
	return ""
}

// moveUsers is a line for each other tab in the checkout: its name and the
// uncommitted files its transcripts edited, which the move takes too.
func moveUsers(r proto.WorktreeInfo) []string {
	lines := make([]string, len(r.Others))
	for i, o := range r.Others {
		switch {
		case len(o.Touched) > 0:
			lines[i] = o.Name + ": " + strings.Join(o.Touched, ", ")
		case !o.Transcript:
			lines[i] = o.Name + ": no transcript to check"
		default:
			lines[i] = o.Name + ": its transcript edited none of these files"
		}
	}
	return lines
}

// moveBody is the Move to worktree confirmation: the worktree's name, the
// files that move, and the other tabs in the checkout whose changes go too.
func (u *ui) moveBody(gtx gl.Context, ws *model.Workspace) gl.Dimensions {
	th, m := u.th, &u.modal
	note := func(col, s string) gl.FlexChild {
		c := th.Muted
		switch col {
		case "warn":
			c = th.Yellow
		case "fg":
			c = th.Fg
		}
		return gl.Rigid(func(gtx gl.Context) gl.Dimensions { return para(gtx, th, th.UIFont, th.Sp(theme.Small), c, s) })
	}
	mono := func(s string) gl.FlexChild {
		return gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.MonoFont, th.Sp(theme.Small), theme.Mix(th.Surface, th.Fg, 0.8), s)
		})
	}
	space := func(h unit.Dp) gl.FlexChild { return gl.Rigid(gl.Spacer{Height: h}.Layout) }
	kids := []gl.FlexChild{
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Move \""+tabTitle(*ws)+"\" to a worktree?")
		}),
		space(12),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, "pitwall makes the worktree from HEAD, moves the uncommitted changes into it and forks the agent there. This checkout is left clean, and a git stash entry keeps a copy. This tab stays open.")
		}),
		space(16),
		note("fg", "Worktree name"),
		space(4),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			m.stops = append(m.stops, &m.wt.name)
			return u.field(gtx, &m.wt.name, th.MonoFont, gtx.Dp(36), "")
		}),
	}
	if m.wt.err != "" {
		kids = append(kids, space(4), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Small), th.Red, m.wt.err)
		}))
	}
	kids = append(kids, space(12))
	src, _ := m.then.(string)
	r, ok := u.worktreeReply(proto.WorktreeQuery{Move: src})
	switch {
	case !ok:
		kids = append(kids, note("", "Checking for uncommitted files…"))
	case r.Err != "":
		kids = append(kids, note("warn", r.Err))
	case len(r.Changed) == 0:
		kids = append(kids, note("", "There are no uncommitted files: the worktree starts clean at HEAD."))
	default:
		kids = append(kids, note("fg", "These uncommitted files move:"), space(2))
		for i, p := range r.Changed {
			if i == maxChanged {
				kids = append(kids, note("", "and "+strconv.Itoa(len(r.Changed)-i)+" more"))
				break
			}
			kids = append(kids, mono(p))
		}
	}
	if ok && r.Err == "" && len(r.Others) > 0 {
		kids = append(kids, space(12), note("warn", "Other tabs work in this checkout. The changes they made there move too, and what they change after the move stays here:"), space(2))
		for _, l := range moveUsers(r) {
			kids = append(kids, mono(l))
		}
	}
	kids = append(kids, space(24), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		return u.buttons(gtx, "Cancel", "Move", kit.Primary.When(u.moveReady()))
	}))
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
}

// openHandoff opens the provider picker that hands tab id's chat off.
func (u *ui) openHandoff(st *model.State, id, pane string) {
	if src := u.handoffSource(st, findWorkspace(st, id), pane); src != "" {
		u.modal.open(modalHandoff, id)
		u.modal.then = src
	}
}

// handoffChoices are the agents tab ws's chat can be handed off to: all
// of handoffProviders but its own.
func handoffChoices(st *model.State, src string) []model.Provider {
	var from model.Provider
	if c := findChat(st, src); c != nil {
		from = c.Provider
	}
	return slices.DeleteFunc(slices.Clone(handoffProviders[:]), func(p model.Provider) bool { return p == from })
}

// handoffEvents hands the chat off to the agent picked in the picker, and
// moves focus on Tab from an agent's button.
func (u *ui) handoffEvents(gtx gl.Context, st *model.State) {
	m := &u.modal
	var tags []event.Tag
	var filters []event.Filter
	for i := range m.provs {
		tags = append(tags, &m.provs[i])
		filters = append(filters, key.Filter{Focus: &m.provs[i], Name: key.NameTab, Optional: key.ModShift})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			m.tab(gtx, focusedOf(gtx, tags...), e.Modifiers.Contain(key.ModShift))
		}
	}
	for i, p := range handoffProviders {
		if u.modal.provs[i].Clicked(gtx) {
			u.handoffTo(st, p)
		}
	}
}

// handoffTo sends the picker's chat to agent p, one it offers, and closes it.
func (u *ui) handoffTo(st *model.State, p model.Provider) {
	m := &u.modal
	if src, _ := m.then.(string); m.kind == modalHandoff && slices.Contains(handoffChoices(st, src), p) {
		u.send(proto.ChatHandoff{Chat: src, Provider: p})
		m.close()
	}
}

// runHandoff runs the move_to_worktree, hand_off or fresh_thread action
// nav asked for on the open tab.
func (u *ui) runHandoff(st *model.State) {
	switch u.nav.handoff {
	case "move_to_worktree":
		u.openMove(st, u.nav.workspace, "")
	case "hand_off":
		u.openHandoff(st, u.nav.workspace, "")
	case "fresh_thread":
		u.freshThread(st, u.nav.workspace, "")
	}
	u.nav.handoff = ""
}

// handoffBody is the provider picker: a button for each agent the chat
// can go to.
func (u *ui) handoffBody(gtx gl.Context, st *model.State, ws *model.Workspace) gl.Dimensions {
	th, m := u.th, &u.modal
	src, _ := m.then.(string)
	kids := []gl.FlexChild{
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Hand off \""+tabTitle(*ws)+"\"")
		}),
		gl.Rigid(gl.Spacer{Height: 12}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, "A new chat in the same folder picks up the work. Its first message is a recap of this chat with the branch, HEAD and the uncommitted files, which pitwall writes with no model call. This tab stays open.")
		}),
		gl.Rigid(gl.Spacer{Height: 16}.Layout),
	}
	if c := findChat(st, src); c != nil {
		if label := chatin.RecapLabel(c.HandoffRecap); label != "" {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return para(gtx, th, th.UIFont, th.Sp(theme.Body), th.Muted, label)
			}), gl.Rigid(gl.Spacer{Height: 8}.Layout))
		}
	}
	for i, p := range handoffProviders {
		if !slices.Contains(handoffChoices(st, src), p) {
			continue
		}
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			m.stops = append(m.stops, &m.provs[i])
			d := kit.Button(gtx, th, &m.provs[i], kit.Secondary, kit.Large, "Hand off to "+sidebar.AgentName(p))
			if gtx.Focused(&m.provs[i]) {
				// The button's own ring falls outside its clip; draw it here, as buttonRow does.
				kit.FocusRing(gtx, th, image.Rectangle{Max: d.Size}, gtx.Dp(theme.RadiusControl))
			}
			return d
		}), gl.Rigid(gl.Spacer{Height: 8}.Layout))
	}
	kids = append(kids, gl.Rigid(gl.Spacer{Height: 16}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		return u.buttonRow(gtx, dialogButton{&m.cancel, "Cancel", kit.Secondary})
	}))
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
}

// freshThread continues tab id's chat in a fresh thread on its own agent.
func (u *ui) freshThread(st *model.State, id, pane string) {
	if src := u.handoffSource(st, findWorkspace(st, id), pane); src != "" {
		u.send(proto.ChatHandoff{Chat: src})
	}
}
