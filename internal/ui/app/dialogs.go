package app

import (
	"errors"
	"image"
	"image/color"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

type modalKind int

const (
	modalNone modalKind = iota
	modalDelete
	modalAddProject
	modalHooks
	modalMerge // merge a tab's pull request, see pr.go
	modalNewWorktree
	modalCleanup
	modalTask
	modalProfile
	modalDiscard
	modalUndoTurn     // putting back the files of the review view's turn
	modalPinned       // closing a pinned tab, see pinned.go
	modalRestart      // restarting a daemon older than the window, see restart.go
	modalClose        // closing an agent mid-turn, see close.go
	modalPaste        // a paste into another host's pane right after focus moved there, see shared.go
	modalClipboard    // another host's OSC 52 write, see clipboard.go
	modalOpenPage     // a page a command on another host opens, see openpage.go
	modalSkillshare   // the skillshare popup, see skillshare.go
	modalChatTerminal // stopping a chat's turn for its terminal view, see chathead.go
	modalMove         // moving a tab to a worktree, see handoff.go
	modalHandoff      // handing a tab's chat off to another agent, see handoff.go
)

// modal is the window-level dialog: aide's DeleteWorkspaceModal and the
// add-project folder prompt. While one shows, panes give up key focus.
type modal struct {
	kind         modalKind
	ws           string // the workspace a delete or merge dialog is about
	removeBranch bool
	archive      bool     // the delete dialog archives a tab whose PR merged
	armed        bool     // the merge dialog was confirmed once with checks failing
	then         any      // the close request to send after confirmation
	agents       []string // agents whose turns the close stops
	focus        bool     // move key focus into the dialog this frame
	clip         clipAsk  // the write the clipboard dialog is about
	remember     bool     // the clipboard or page dialog keeps its answer for the host

	check, cancel, ok widget.Clickable
	stops             []event.Tag // the controls Tab goes round, as last drawn, in Tab order
	path              widget.Editor
	pathErr           string
	matches           []string // directories completing the path field
	matchBtn          [maxDirMatches]widget.Clickable
	wt                worktreeForm
	provs             [len(handoffProviders)]widget.Clickable // the handoff picker's agents

	backdrop, body int       // tags: the click-outside catcher, the dialog's own area
	openedAt       time.Time // for the dialog's entrance
}

func (m *modal) open(kind modalKind, ws string) {
	if m.kind == modalNone {
		m.openedAt = time.Now()
	}
	m.kind, m.ws, m.removeBranch, m.focus, m.pathErr, m.matches = kind, ws, false, true, "", nil
	m.archive, m.armed, m.remember = false, false, false
	m.wt.approved = ""
	m.wt.scroll.Position = gl.Position{}
	if kind == modalAddProject {
		m.path.SingleLine, m.path.Submit = true, true
		m.path.SetText("~/")
		m.path.SetCaret(2, 2)
		m.matches = dirMatches("~/")
	}
}

func (m *modal) close() { m.kind = modalNone }

// destructive reports whether k's OK does what can't be undone. Such a
// dialog opens with Cancel focused, so a stray Enter cancels it.
func (k modalKind) destructive() bool {
	switch k {
	case modalDelete, modalClose, modalPinned, modalDiscard, modalUndoTurn, modalRestart, modalPaste:
		return true
	}
	return false
}

// stop records c as a Tab stop when it is one of the dialog's own
// controls, in the order they draw.
func (m *modal) stop(c *widget.Clickable) {
	if m.kind != modalNone && (c == &m.check || c == &m.cancel || c == &m.ok) {
		m.stops = append(m.stops, c)
	}
}

// tab moves focus from cur to the next of the dialog's controls, or the
// one before with Shift, wrapping, so focus never leaves the dialog.
func (m *modal) tab(gtx gl.Context, cur event.Tag, back bool) {
	n := len(m.stops)
	if n == 0 {
		return
	}
	i := slices.Index(m.stops, cur)
	switch {
	case i < 0 && back:
		i = n - 1
	case i < 0:
		i = 0
	case back:
		i = (i + n - 1) % n
	default:
		i = (i + 1) % n
	}
	gtx.Execute(key.FocusCmd{Tag: m.stops[i]})
}

// layoutModal handles the dialog's input and draws it over the window.
func (u *ui) layoutModal(gtx gl.Context, st *model.State) {
	m := &u.modal
	ws := findWorkspace(st, m.ws)
	if (m.kind == modalDelete || m.kind == modalMerge || m.kind == modalPinned || m.kind == modalClose || m.kind == modalChatTerminal || m.kind == modalMove || m.kind == modalHandoff) && ws == nil {
		m.close() // deleted elsewhere
	}
	if m.kind == modalNone {
		return
	}
	if m.kind == modalTask {
		u.layoutTask(gtx, st)
		return
	}
	if m.kind == modalSkillshare {
		u.layoutSkillshare(gtx, st)
		return
	}
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &m.body, Kinds: pointer.Press}); !ok {
			break
		}
	}
	confirm := false
	for {
		ev, ok := gtx.Event(
			pointer.Filter{Target: &m.backdrop, Kinds: pointer.Press},
			key.FocusFilter{Target: &m.backdrop}, // else Gio drops the focus the dialog gives it
			key.Filter{Focus: &m.backdrop, Name: key.NameEscape},
			key.Filter{Focus: &m.backdrop, Name: key.NameReturn},
			key.Filter{Focus: &m.backdrop, Name: key.NameEnter},
			key.Filter{Focus: &m.path, Name: key.NameEscape},
			key.Filter{Focus: &m.path, Name: key.NameTab},
			key.Filter{Focus: &m.backdrop, Name: key.NameTab, Optional: key.ModShift},
			key.Filter{Focus: &m.check, Name: key.NameTab, Optional: key.ModShift},
			key.Filter{Focus: &m.cancel, Name: key.NameTab, Optional: key.ModShift},
			key.Filter{Focus: &m.ok, Name: key.NameTab, Optional: key.ModShift},
		)
		if !ok {
			break
		}
		switch e := ev.(type) {
		case pointer.Event:
			// The dialog's own area sits on top of the backdrop and takes
			// presses inside it, so only presses outside land here.
			if e.Kind == pointer.Press {
				m.close()
			}
		case key.Event:
			if e.State != key.Press {
				break
			}
			switch e.Name {
			case key.NameEscape:
				m.close()
			case key.NameTab:
				if !gtx.Focused(&m.path) {
					m.tab(gtx, focusedOf(gtx, &m.check, &m.cancel, &m.ok), e.Modifiers.Contain(key.ModShift))
					break
				}
				if done, matches := completePath(m.path.Text()); done != m.path.Text() || len(matches) > 0 {
					m.path.SetText(done)
					n := utf8.RuneCountInString(done)
					m.path.SetCaret(n, n)
					m.matches = matches
				}
			default:
				// A dialog that can't be undone confirms only from its
				// focused OK button, never from a stray Enter.
				confirm = !m.kind.destructive()
			}
		}
	}
	if m.kind == modalClipboard {
		u.clipboardEvents(gtx)
	}
	if m.kind == modalOpenPage {
		u.pageEvents(gtx, st)
	}
	if m.kind == modalNone {
		return
	}
	for {
		ev, ok := m.path.Update(gtx)
		if !ok {
			break
		}
		switch ev.(type) {
		case widget.SubmitEvent:
			confirm = true
		case widget.ChangeEvent:
			m.pathErr = ""
			m.matches = dirMatches(m.path.Text())
		}
	}
	for m.check.Clicked(gtx) {
		m.removeBranch = !m.removeBranch
	}
	for m.cancel.Clicked(gtx) {
		m.close()
	}
	for m.ok.Clicked(gtx) {
		confirm = true
	}
	if m.kind == modalNewWorktree && u.worktreeEvents(gtx) {
		confirm = true
	}
	if m.kind == modalMove {
		for {
			ev, ok := gtx.Event(key.Filter{Focus: &m.wt.name, Name: key.NameTab, Optional: key.ModShift})
			if !ok {
				break
			}
			if e, ok := ev.(key.Event); ok && e.State == key.Press {
				m.tab(gtx, &m.wt.name, e.Modifiers.Contain(key.ModShift))
			}
		}
		for {
			ev, ok := m.wt.name.Update(gtx)
			if !ok {
				break
			}
			switch ev.(type) {
			case widget.SubmitEvent:
				confirm = true
			case widget.ChangeEvent:
				m.wt.err = ""
			}
		}
	}
	if m.kind == modalHandoff {
		u.handoffEvents(gtx, st)
	}
	if confirm && m.kind != modalNone {
		u.confirmModal(st)
	}
	if m.kind == modalNone { // closed by Escape, Cancel, or a confirm above
		return
	}

	// Backdrop: catches clicks outside the dialog and holds key focus when
	// the dialog has no text field.
	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, scrim(u.th, anim.At(gtx, m.openedAt, anim.Dialog)), clip.Rect{Max: size}.Op())
	bg := clip.Rect{Max: size}.Push(gtx.Ops)
	event.Op(gtx.Ops, &m.backdrop)
	bg.Pop()
	if m.focus {
		m.focus = false
		tag := event.Tag(&m.backdrop)
		if m.kind == modalAddProject {
			tag = &m.path
		} else if m.kind.destructive() {
			tag = &m.cancel
		} else if m.kind == modalNewWorktree {
			tag = m.wt.worktreeFocus()
		} else if m.kind == modalMove {
			tag = &m.wt.name
		} else if src, _ := m.then.(string); m.kind == modalHandoff && len(handoffChoices(st, src)) > 0 {
			tag = &m.provs[slices.Index(handoffProviders[:], handoffChoices(st, src)[0])]
		}
		gtx.Execute(key.FocusCmd{Tag: tag})
	}

	var content gl.Widget
	switch m.kind {
	case modalProfile:
		content = u.profileTabBody
	case modalDelete:
		content = func(gtx gl.Context) gl.Dimensions { return u.deleteBody(gtx, st, ws) }
	case modalAddProject:
		content = u.addProjectBody
	case modalHooks:
		content = u.hooksBody
	case modalMerge:
		content = func(gtx gl.Context) gl.Dimensions { return u.mergeBody(gtx, st, ws) }
	case modalNewWorktree:
		content = func(gtx gl.Context) gl.Dimensions { return u.newWorktreeBody(gtx, st) }
	case modalCleanup:
		content = func(gtx gl.Context) gl.Dimensions { return u.cleanupBody(gtx, st) }
	case modalDiscard:
		content = u.discardBody
	case modalUndoTurn:
		content = u.undoTurnBody
	case modalPinned:
		content = func(gtx gl.Context) gl.Dimensions { return u.pinnedBody(gtx, ws) }
	case modalClose:
		content = func(gtx gl.Context) gl.Dimensions { return u.closeBody(gtx, ws) }
	case modalChatTerminal:
		content = u.chatTerminalBody
	case modalRestart:
		content = u.restartBody
	case modalPaste:
		content = u.pasteBody
	case modalClipboard:
		content = u.clipboardBody
	case modalOpenPage:
		content = u.pageBody
	case modalMove:
		content = func(gtx gl.Context) gl.Dimensions { return u.moveBody(gtx, ws) }
	case modalHandoff:
		content = func(gtx gl.Context) gl.Dimensions { return u.handoffBody(gtx, st, ws) }
	}
	m.stops = m.stops[:0]
	u.card(gtx, &m.body, m.openedAt, content)
	// Escape closes the dialog whichever of its controls a click focused.
	// Read last, so a control that takes Escape itself gets it first.
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			m.close()
			gtx.Execute(op.InvalidateCmd{})
		}
	}
}

// focusedOf is the one of tags that holds key focus, nil for none.
func focusedOf(gtx gl.Context, tags ...event.Tag) event.Tag {
	for _, t := range tags {
		if gtx.Focused(t) {
			return t
		}
	}
	return nil
}

// card draws content on a dialog card in the middle of the window, easing
// in from at; tag takes the presses inside it.
func (u *ui) card(gtx gl.Context, tag event.Tag, at time.Time, content gl.Widget) {
	u.cardW(gtx, tag, 448, at, content)
}

// cardScroll is a dialog card's scroll, since the card opened at from.
type cardScroll struct {
	off  int
	from time.Time
}

// cardW is card width dp wide, narrower in a narrow window. A body taller
// than the window scrolls inside it with the wheel.
func (u *ui) cardW(gtx gl.Context, tag event.Tag, width unit.Dp, from time.Time, content gl.Widget) {
	th, size := u.th, gtx.Constraints.Max
	w := min(gtx.Dp(width), size.X-gtx.Dp(32))
	pad := gtx.Dp(24)
	rec := op.Record(gtx.Ops)
	cg := gtx
	// Unbounded, so Flex doesn't squeeze the last rows (the buttons) to nothing.
	cg.Constraints = gl.Constraints{Max: image.Pt(w-2*pad, 1<<24)}
	d := content(cg)
	call := rec.Stop()
	view := max(0, min(d.Size.Y, size.Y-2*pad-gtx.Dp(32)))
	if u.cardScroll == nil {
		u.cardScroll = map[event.Tag]*cardScroll{}
	}
	cs := u.cardScroll[tag]
	if cs == nil || !cs.from.Equal(from) { // a dialog opens at its top
		cs = &cardScroll{from: from}
		u.cardScroll[tag] = cs
	}
	sc := &cs.off
	for {
		e, ok := gtx.Event(pointer.Filter{Target: sc, Kinds: pointer.Scroll, ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20}})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok {
			*sc += int(pe.Scroll.Y)
		}
	}
	*sc = max(0, min(*sc, d.Size.Y-view))
	box := image.Pt(w, view+2*pad)
	at := size.Sub(box).Div(2)
	defer kit.PopIn(gtx, anim.At(gtx, from, anim.Dialog), image.Rectangle{Min: at, Max: at.Add(box)}, 10)()
	defer op.Offset(at).Push(gtx.Ops).Pop()

	r := gtx.Dp(theme.RadiusCard)
	rect := image.Rectangle{Max: box}
	kit.Surface(gtx, rect, r, kit.Modal, th.BorderSubtle, th.Surface)

	body := clip.Rect(rect).Push(gtx.Ops)
	event.Op(gtx.Ops, tag)
	body.Pop()
	o := op.Offset(image.Pt(pad, pad)).Push(gtx.Ops)
	if d.Size.Y > view {
		// The wheel's area holds the body, so it gets the wheel over buttons too.
		cl := clip.Rect{Min: image.Pt(-pad, 0), Max: image.Pt(w-pad, view)}.Push(gtx.Ops)
		event.Op(gtx.Ops, sc)
		so := op.Offset(image.Pt(0, -*sc)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		so.Pop()
		cl.Pop()
	} else {
		call.Add(gtx.Ops)
	}
	o.Pop()
}

func (u *ui) confirmModal(st *model.State) {
	m := &u.modal
	switch m.kind {
	case modalProfile:
		u.confirmProfileTab()
	case modalDelete:
		if ws := findWorkspace(st, m.ws); ws != nil && ws.WorktreeRoot != "" && u.canWorktree() {
			if r, ready := u.worktreeReply(proto.WorktreeQuery{WorkspaceID: m.ws}); !ready || r.Err != "" {
				return
			}
		}
		u.send(proto.DeleteWorkspace{WorkspaceID: m.ws, RemoveBranch: m.removeBranch, Force: u.deleteForce(m.ws), Teardown: m.wt.approved})
		m.close()
	case modalAddProject:
		p, err := resolveDir(m.path.Text())
		if err != nil {
			m.pathErr = err.Error()
			return
		}
		u.send(proto.AddProject{Path: p, SessionID: u.nav.session})
		m.close()
	case modalHooks:
		u.confirmHooks()
	case modalMerge:
		u.confirmMerge()
	case modalNewWorktree:
		u.confirmNewWorktree(st)
	case modalCleanup:
		m.close()
	case modalDiscard:
		u.discardFile()
		m.close()
	case modalUndoTurn:
		u.undoTurnFiles(false)
		m.close()
	case modalPinned:
		u.confirmPinned(st)
	case modalClose, modalPaste, modalChatTerminal:
		u.send(m.then)
		m.close()
	case modalRestart:
		u.confirmRestart()
	case modalMove:
		u.confirmMove()
	}
}

// deleteBody is DeleteWorkspaceModal. pitwall always removes a linked
// worktree with its workspace, so where aide offers to delete the folder,
// this offers to delete the branch too. Archive, for a tab whose pull
// request merged, is the same dialog with its own words.
func (u *ui) deleteBody(gtx gl.Context, st *model.State, ws *model.Workspace) gl.Dimensions {
	th := u.th
	worktree := ws.WorktreeRoot != "" // the daemon removes only worktrees it made
	verb, what := "Delete", "Stops its terminals and agents and removes it from pitwall."
	okKind := kit.Danger
	if u.modal.archive {
		verb, what = "Archive", "Its pull request merged. Archiving stops its terminals and agents and removes it from pitwall."
		okKind = kit.Primary
	}
	kids := []gl.FlexChild{
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, verb+" \""+tabTitle(*ws)+"\"?")
		}),
		gl.Rigid(gl.Spacer{Height: 12}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, what)
		}),
	}
	if worktree {
		kids = append(kids,
			gl.Rigid(gl.Spacer{Height: 12}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Fg, "Its worktree folder is removed:")
			}),
			gl.Rigid(gl.Spacer{Height: 2}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return u.pathLines(gtx, model.ShortPath(ws.Path))
			}),
			gl.Rigid(gl.Spacer{Height: 2}.Layout),
		)
		kids = append(kids, u.deleteChanges(ws.ID)...)
		if r, ok := u.worktreeReply(proto.WorktreeQuery{WorkspaceID: ws.ID}); ok && r.Teardown != "" {
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 12}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions { return u.teardownChoice(gtx, ws.ID) }))
		}
		if ws.Branch != "" {
			kids = append(kids,
				gl.Rigid(gl.Spacer{Height: 12}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return u.checkbox(gtx, &u.modal.check, u.modal.removeBranch, "Also delete the branch "+ws.Branch, u.branchNote(ws.ID))
				}),
			)
		}
	}
	kids = append(kids,
		gl.Rigid(gl.Spacer{Height: 24}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			ok := verb
			if u.deleteForce(ws.ID) {
				ok, okKind = verb+" anyway", kit.Danger
			}
			return u.buttons(gtx, "Cancel", ok, okKind)
		}),
	)
	u.modal.wt.scroll.Axis = gl.Vertical
	return u.modal.wt.scroll.Layout(gtx, 1, func(gtx gl.Context, _ int) gl.Dimensions { return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...) })
}

func (u *ui) addProjectBody(gtx gl.Context) gl.Dimensions {
	th, m := u.th, &u.modal
	kids := []gl.FlexChild{
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Open folder as group")
		}),
		gl.Rigid(gl.Spacer{Height: 8}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, "Makes a group for the folder. A git repository also gets worktree tabs.")
		}),
		gl.Rigid(gl.Spacer{Height: 16}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			d := u.field(gtx, &m.path, th.MonoFont, gtx.Dp(36), "")
			if m.pathErr != "" {
				r := gtx.Dp(8)
				kit.Border(gtx, image.Rectangle{Max: d.Size}, r, gtx.Dp(1), th.Red)
			}
			return d
		}),
		gl.Rigid(gl.Spacer{Height: 6}.Layout),
	}
	if m.pathErr != "" {
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			gtx.Constraints.Min = image.Point{}
			return widget.Label{MaxLines: 1}.Layout(gtx, th.Shaper, th.UIFont, th.Sp(theme.Small), m.pathErr, colorCall(gtx, th.Red))
		}))
	} else {
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "Tab completes a folder name. Enter adds it.")
		}))
	}
	for i := range min(len(m.matches), maxDirMatches) {
		for m.matchBtn[i].Clicked(gtx) {
			done := pathHead(m.path.Text()) + m.matches[i] + "/"
			m.path.SetText(done)
			n := utf8.RuneCountInString(done)
			m.path.SetCaret(n, n)
			m.matches, m.pathErr = dirMatches(done), ""
			gtx.Execute(key.FocusCmd{Tag: &m.path})
			break
		}
	}
	if len(m.matches) > 0 {
		kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout))
		for i, name := range m.matches {
			if i == maxDirMatches {
				kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return para(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "and more")
				}))
				break
			}
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return kit.Clickable(gtx, &m.matchBtn[i], func(gtx gl.Context) gl.Dimensions {
					c := theme.Mix(th.Surface, th.Fg, 0.8)
					if m.matchBtn[i].Hovered() {
						c = th.Fg
					}
					return para(gtx, th, th.MonoFont, th.Sp(theme.Small), c, name+"/")
				})
			}))
		}
	}
	kids = append(kids,
		gl.Rigid(gl.Spacer{Height: 20}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return u.buttons(gtx, "Cancel", "Open", kit.Primary)
		}),
	)
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
}

// field is aide's field: h tall, field-background, field-border and a
// primary focus ring, with e in f and placeholder while it is empty. A
// single-line editor sits in its middle, a multi-line one at its top.
func (u *ui) field(gtx gl.Context, e *widget.Editor, f font.Font, h int, placeholder string) gl.Dimensions {
	th := u.th
	w := gtx.Constraints.Max.X
	rect := image.Rect(0, 0, w, h)
	r := gtx.Dp(8)
	border := th.BorderSubtle
	if gtx.Focused(e) {
		border = theme.Mix(th.SurfaceSecondary, th.Primary, 0.6)
	}
	paint.FillShape(gtx.Ops, border, clip.UniformRRect(rect, r).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(rect.Inset(1), r-1).Op(gtx.Ops))
	pad, dir := image.Pt(gtx.Dp(12), 0), gl.W
	if !e.SingleLine {
		pad.Y, dir = gtx.Dp(8), gl.NW
	}
	eg := gtx
	eg.Constraints = gl.Exact(image.Pt(w-2*pad.X, h-2*pad.Y))
	o := op.Offset(pad).Push(gtx.Ops)
	if e.Len() == 0 && placeholder != "" {
		dir.Layout(eg, func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Body), th.Muted, placeholder)
		})
	}
	dir.Layout(eg, func(gtx gl.Context) gl.Dimensions {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
		return e.Layout(gtx, th.Shaper, f, th.Sp(theme.Body), colorCall(gtx, th.Fg), colorCall(gtx, theme.Mix(th.SurfaceSecondary, th.Primary, 0.35)))
	})
	o.Pop()
	return gl.Dimensions{Size: rect.Size()}
}

// buttons is a dialog footer: an optional secondary button and the one
// the dialog is for, of kind ok, right-aligned.
func (u *ui) buttons(gtx gl.Context, cancel, ok string, kind kit.Kind) gl.Dimensions {
	return u.buttonPair(gtx, &u.modal.cancel, &u.modal.ok, cancel, ok, kind)
}

// buttonPair is buttons with its own clickables.
func (u *ui) buttonPair(gtx gl.Context, cancelC, okC *widget.Clickable, cancel, ok string, kind kit.Kind) gl.Dimensions {
	bs := []dialogButton{{okC, ok, kind}}
	if cancel != "" {
		bs = append(bs, dialogButton{cancelC, cancel, kit.Secondary})
	}
	return u.buttonRow(gtx, bs...)
}

// dialogButton is one button of a dialog footer.
type dialogButton struct {
	c    *widget.Clickable
	text string
	kind kit.Kind
}

// buttonRow draws bs right-aligned, the first rightmost.
func (u *ui) buttonRow(gtx gl.Context, bs ...dialogButton) gl.Dimensions {
	ws := make([]gl.Widget, len(bs))
	for i := range bs {
		if b := bs[len(bs)-1-i]; b.kind.Disabled() != b.kind { // left to right; a disabled button takes no focus
			u.modal.stop(b.c)
		}
	}
	for i, b := range bs {
		ws[i] = func(gtx gl.Context) gl.Dimensions {
			d := kit.Button(gtx, u.th, b.c, b.kind, kit.Large, b.text)
			if gtx.Focused(b.c) {
				// The button's own ring falls outside its clip; draw it here.
				kit.FocusRing(gtx, u.th, image.Rectangle{Max: d.Size}, gtx.Dp(theme.RadiusControl))
			}
			return d
		}
	}
	return kit.Row(gtx, theme.SpaceS, ws...)
}

// checkbox draws a 16px box and a label with a muted second line.
func (u *ui) checkbox(gtx gl.Context, c *widget.Clickable, on bool, text, note string) gl.Dimensions {
	th := u.th
	u.modal.stop(c)
	return kit.Clickable(gtx, c, func(gtx gl.Context) gl.Dimensions {
		box := gtx.Dp(16)
		rect := image.Rect(0, gtx.Dp(2), box, gtx.Dp(2)+box)
		r := gtx.Dp(4)
		if on {
			paint.FillShape(gtx.Ops, th.Primary, clip.UniformRRect(rect, r).Op(gtx.Ops))
			var p clip.Path
			p.Begin(gtx.Ops)
			s := float32(box) / 16
			o := f32.Pt(0, float32(gtx.Dp(2)))
			p.MoveTo(o.Add(f32.Pt(4*s, 8.5*s)))
			p.LineTo(o.Add(f32.Pt(7*s, 11.5*s)))
			p.LineTo(o.Add(f32.Pt(12*s, 5*s)))
			paint.FillShape(gtx.Ops, th.OnPrimary, clip.Stroke{Path: p.End(), Width: 2 * s}.Op())
		} else {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.25), clip.UniformRRect(rect, r).Op(gtx.Ops))
			paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(rect.Inset(1), r-1).Op(gtx.Ops))
		}
		x := box + gtx.Dp(8)
		g := gtx
		g.Constraints = gl.Constraints{Max: image.Pt(gtx.Constraints.Max.X-x, gtx.Constraints.Max.Y)}
		o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		d1 := para(g, th, th.UIFont, th.Sp(theme.Large), th.Fg, text)
		o.Pop()
		o = op.Offset(image.Pt(x, d1.Size.Y+gtx.Dp(2))).Push(gtx.Ops)
		d2 := para(g, th, th.UIFont, th.Sp(theme.Small), th.Muted, note)
		o.Pop()
		size := image.Pt(gtx.Constraints.Max.X, d1.Size.Y+gtx.Dp(2)+d2.Size.Y)
		return gl.Dimensions{Size: size}
	})
}

// keycap is aide's .keycap: 20px tall, surface-3 to surface-1 gradient, a
// border-token ring, 12px body text.
func keycap(gtx gl.Context, th *theme.Theme, s string) (op.CallOp, image.Point) {
	m := op.Record(gtx.Ops)
	call, ts := textCall(gtx, th, th.UIFont, th.Sp(theme.Small), theme.Mix(th.Muted, th.Fg, 0.54), s)
	h := gtx.Dp(20)
	sz := image.Pt(max(ts.X+2*gtx.Dp(6), h), h)
	r := gtx.Dp(4)
	paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(image.Rectangle{Max: sz}, r).Op(gtx.Ops))
	in := clip.UniformRRect(image.Rect(1, 1, sz.X-1, sz.Y-1), r-1).Push(gtx.Ops)
	paint.LinearGradientOp{
		Stop1: f32.Pt(0, 0), Color1: th.SurfaceElevated,
		Stop2: f32.Pt(0, float32(sz.Y)), Color2: th.Surface,
	}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	in.Pop()
	o := op.Offset(sz.Sub(ts).Div(2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return m.Stop(), sz
}

// pathLines draws path in the small mono font, wrapped after path
// separators to the constraints' width rather than inside a name.
func (u *ui) pathLines(gtx gl.Context, path string) gl.Dimensions {
	th := u.th
	const n = 40
	g := gtx
	g.Constraints.Max.X = 1 << 20 // measure n characters uncut
	_, w := textCall(g, th, th.MonoFont, th.Sp(theme.Small), th.Muted, strings.Repeat("0", n))
	cols := gtx.Constraints.Max.X * n / max(w.X, 1)
	return para(gtx, th, th.MonoFont, th.Sp(theme.Small), th.Muted, strings.Join(wrapPath(path, cols-1), "\n"))
}

// wrapPath cuts path into lines of at most cols characters, each ending
// after a separator where one fits; a name longer than a line is cut
// where the line ends.
func wrapPath(path string, cols int) []string {
	cols = max(cols, 1)
	var lines []string
	for utf8.RuneCountInString(path) > cols {
		rs := []rune(path)
		cut := cols
		for i := cols; i > 0; i-- {
			if rs[i-1] == '/' || rs[i-1] == filepath.Separator {
				cut = i
				break
			}
		}
		lines = append(lines, string(rs[:cut]))
		path = string(rs[cut:])
	}
	return append(lines, path)
}

// para draws wrapping text at the constraints' width.
func para(gtx gl.Context, th *theme.Theme, f font.Font, size unit.Sp, c color.NRGBA, s string) gl.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return widget.Label{}.Layout(gtx, th.Shaper, f, size, s, colorCall(gtx, c))
}

func medium(f font.Font) font.Font { f.Weight = font.Medium; return f }

func colorCall(gtx gl.Context, c color.NRGBA) op.CallOp {
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	return m.Stop()
}

// expandHome turns a leading "~" into the home directory.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return home + p[1:]
}

// splitPath cuts what the user typed into the directory to list (expanded,
// home for a bare name) and the name prefix after the last slash.
func splitPath(in string) (dir, prefix string) {
	i := strings.LastIndexAny(in, `/`+string(filepath.Separator))
	dir, prefix = in[:i+1], in[i+1:]
	if in == "~" {
		dir, prefix = "~/", ""
	}
	dir = expandHome(dir)
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	return dir, prefix
}

// dirMatches lists the subdirectories of in's directory whose names start
// with its last segment, hidden ones only when that segment starts with ".".
func dirMatches(in string) []string {
	if curHost() != "" { // the folders are on the host
		return nil
	}
	dir, prefix := splitPath(in)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if !strings.HasPrefix(n, prefix) || strings.HasPrefix(n, ".") && !strings.HasPrefix(prefix, ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(dir, n)); err == nil && fi.IsDir() {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// completePath is Tab in the path field: a single match completes to it with
// a trailing slash, several extend to their common prefix. It keeps "~" as
// typed and returns the matches left.
// maxDirMatches is how many folders the Add folder dialog lists.
const maxDirMatches = 6

// pathHead is in up to and including its last separator.
func pathHead(in string) string {
	return in[:strings.LastIndexAny(in, `/`+string(filepath.Separator))+1]
}

func completePath(in string) (string, []string) {
	if in == "~" {
		in = "~/"
	}
	matches := dirMatches(in)
	if len(matches) == 0 {
		return in, nil
	}
	head := pathHead(in)
	if len(matches) == 1 {
		done := head + matches[0] + "/"
		return done, dirMatches(done)
	}
	common := matches[0]
	for _, m := range matches[1:] {
		for !strings.HasPrefix(m, common) {
			common = common[:len(common)-1]
		}
	}
	return head + common, matches
}

// resolveDir turns the field's text into the absolute folder to add.
// Relative paths are taken from the home directory.
func resolveDir(in string) (string, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return "", errors.New("Type a folder path.")
	}
	if curHost() != "" { // the folder is on the host, whose daemon checks it
		if !strings.HasPrefix(in, "/") {
			return "", errors.New("Type the folder's full path on " + curHost() + ".")
		}
		return path.Clean(in), nil
	}
	p := expandHome(in)
	if !filepath.IsAbs(p) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p)
	}
	p = filepath.Clean(p)
	fi, err := os.Stat(p)
	switch {
	case err != nil:
		return "", errors.New("No folder at " + model.ShortPath(p) + ".")
	case !fi.IsDir():
		return "", errors.New(model.ShortPath(p) + " is a file, not a folder.")
	}
	return p, nil
}
