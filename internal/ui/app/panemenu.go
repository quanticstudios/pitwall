package app

import (
	"image"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

type paneMenu struct {
	pane    string
	at      image.Point
	outside int
	// The rows' buttons. edit and add are the original two.
	edit, add, openLink, copyLink, copy, paste, all, find, clear widget.Clickable
	sel                                                          int
	requested, focused                                           bool
	rows                                                         []menuRow // scratch, rebuilt each frame
}

func (m *paneMenu) close() { m.pane, m.sel, m.requested, m.focused = "", 0, false, false }

// menuRow is one row of the pane menu: its button, a lucide icon path, its
// label and what it does.
type menuRow struct {
	b     *widget.Clickable
	icon  string
	label string
	run   func()
}

// paneMenuRows lists the menu for a pane: Add to chat first when the
// selection can go to a chat, as T3 Code's terminal menu has it; the link
// right-clicked; Copy while text is selected; then Paste, Select all,
// Find, Clear and the editor.
func (u *ui) paneMenuRows(gtx gl.Context, st *model.State, rows []menuRow) []menuRow {
	m := &u.paneMenu
	id := m.pane
	p := u.panes[id]
	run := func(action string) func() {
		return func() {
			if p != nil {
				p.view.Run(action)
				gtx.Execute(op.InvalidateCmd{})
			}
		}
	}
	if u.canAddToChat(st, id) {
		rows = append(rows, menuRow{&m.add, icMessage, "Add to chat", run("add_to_chat")})
	}
	if p != nil {
		if l := p.view.ContextLink(); l != "" {
			rows = append(rows,
				menuRow{&m.openLink, icExternalLink, "Open link", run("open_link")},
				menuRow{&m.copyLink, icLink, "Copy link", func() { u.copyText(gtx, l, p.rect) }})
		}
		if p.view.Selected() {
			rows = append(rows, menuRow{&m.copy, icCopy, "Copy", run("copy")})
		}
	}
	return append(rows,
		menuRow{&m.paste, icPaste, "Paste", run("paste")},
		menuRow{&m.all, icSelectAll, "Select all", run("select_all")},
		menuRow{&m.find, icFindRow, "Find", func() {
			u.nav.setFocus(id)
			u.openFind()
		}},
		menuRow{&m.clear, icEraser, "Clear", func() { u.send(proto.ClearPane{Pane: id}) }},
		menuRow{&m.edit, icPencilRow, "Open scrollback in editor", func() { u.editScrollback(st, id) }},
	)
}

func (u *ui) layoutPaneMenu(gtx gl.Context, st *model.State) {
	m := &u.paneMenu
	if m.pane == "" {
		return
	}
	if p := findPane(st, m.pane); p == nil || p.WorkspaceID != u.nav.workspace {
		m.close()
		return
	}
	m.rows = u.paneMenuRows(gtx, st, m.rows[:0])
	n := len(m.rows)
	if m.sel < 0 || m.sel >= n {
		m.sel = 0
	}
	if !m.requested {
		gtx.Execute(key.FocusCmd{Tag: m})
		m.requested = true
	}
	activate := func(idx int) {
		m.rows[idx].run()
		m.close()
	}
	for {
		ev, ok := gtx.Event(
			pointer.Filter{Target: &m.outside, Kinds: pointer.Press},
			key.FocusFilter{Target: m},
			key.Filter{Focus: m, Name: key.NameEscape},
			key.Filter{Focus: m, Name: key.NameReturn},
			key.Filter{Focus: m, Name: key.NameEnter},
			key.Filter{Focus: m, Name: key.NameUpArrow},
			key.Filter{Focus: m, Name: key.NameDownArrow},
		)
		if !ok {
			break
		}
		switch e := ev.(type) {
		case key.FocusEvent:
			if m.focused && !e.Focus {
				m.close()
				return
			}
			m.focused = e.Focus
			continue
		case key.Event:
			if e.State != key.Press {
				continue
			}
			switch e.Name {
			case key.NameUpArrow:
				m.sel = (m.sel + n - 1) % n
				continue
			case key.NameDownArrow:
				m.sel = (m.sel + 1) % n
				continue
			case key.NameReturn, key.NameEnter:
				activate(m.sel)
				return
			}
		}
		m.close()
		return
	}
	if m.pane == "" {
		return
	}
	for i, r := range m.rows {
		if r.b.Clicked(gtx) {
			activate(i)
			return
		}
	}
	// The full-area catcher keeps presses outside the menu out of the pane.
	c := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	event.Op(gtx.Ops, &m.outside)
	c.Pop()
	p, h := gtx.Dp(4), gtx.Dp(32)
	size := image.Pt(gtx.Dp(288), n*h+2*p)
	at := kit.Place(image.Rectangle{Min: m.at, Max: m.at}, size, image.Rectangle{Max: gtx.Constraints.Max}, kit.BelowStart, 0, gtx.Dp(8))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	r := gtx.Dp(theme.RadiusPopover)
	rect := image.Rectangle{Max: size}
	kit.Surface(gtx, rect.Inset(-1), r+1, kit.Floating, u.th.BorderStrong, u.th.SurfaceSecondary)
	c = clip.Rect(rect).Push(gtx.Ops)
	event.Op(gtx.Ops, m)
	c.Pop()
	defer op.Offset(image.Pt(p, p)).Push(gtx.Ops).Pop()
	row := image.Pt(size.X-2*p, h)
	gtx.Constraints = gl.Exact(row)
	for i, mr := range m.rows {
		o := op.Offset(image.Pt(0, i*h)).Push(gtx.Ops)
		u.paneMenuRow(gtx, mr.b, row, mr.icon, mr.label, m.sel == i)
		o.Pop()
	}
}

// paneMenuRow is one row of the pane menu: an icon, a lucide path, and a
// label.
func (u *ui) paneMenuRow(gtx gl.Context, b *widget.Clickable, row image.Point, icon, label string, selected bool) {
	h := row.Y
	kit.Clickable(gtx, b, func(gtx gl.Context) gl.Dimensions {
		switch {
		case b.Hovered():
			paint.FillShape(gtx.Ops, u.th.SurfaceElevated, clip.UniformRRect(image.Rectangle{Max: row}, gtx.Dp(8)).Op(gtx.Ops))
		case selected:
			paint.FillShape(gtx.Ops, u.th.SelectedBg, clip.UniformRRect(image.Rectangle{Max: row}, gtx.Dp(8)).Op(gtx.Ops))
		}
		x := gtx.Dp(8)
		x += drawIconAt(gtx, image.Pt(x, (h-gtx.Dp(14))/2), func(gtx gl.Context) {
			sidebar.IconPath(gtx, icon, gtx.Dp(14), u.th.Muted)
		}) + gtx.Dp(8)
		call, sz := textCall(gtx, u.th, u.th.UIFont, u.th.Sp(theme.Body), u.th.Fg, label)
		off := op.Offset(image.Pt(x, (h-sz.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		return gl.Dimensions{Size: row}
	})
}

// Lucide icons for the pane menu's rows.
const (
	icExternalLink = "M15 3h6v6M10 14 21 3M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"
	icLink         = "M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"
	icCopy         = "M10 8h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10a2 2 0 0 1-2-2V10a2 2 0 0 1 2-2zM4 16a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2"
	icPaste        = "M9 2h6a1 1 0 0 1 1 1v2a1 1 0 0 1-1 1H9a1 1 0 0 1-1-1V3a1 1 0 0 1 1-1zM16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2"
	icSelectAll    = "M3 7V5a2 2 0 0 1 2-2h2M17 3h2a2 2 0 0 1 2 2v2M21 17v2a2 2 0 0 1-2 2h-2M7 21H5a2 2 0 0 1-2-2v-2M7 8h8M7 12h10M7 16h6"
	icFindRow      = "M11 3a8 8 0 1 0 0 16a8 8 0 1 0 0-16zM21 21l-4.3-4.3"
	icEraser       = "m7 21-4.3-4.3c-1-1-1-2.5 0-3.4l9.6-9.6c1-1 2.5-1 3.4 0l5.6 5.6c1 1 1 2.5 0 3.4L13 21M22 21H7M5 11l9 9"
	icPencilRow    = "M21.17 6.81a2.83 2.83 0 0 0-4-4L3.84 16.17a2 2 0 0 0-.5.83l-1.32 4.35a.5.5 0 0 0 .62.62l4.35-1.32a2 2 0 0 0 .83-.5zM15 5l4 4"
)

// Lucide's message-square, for Add to chat.
const icMessage = "M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"

func (u *ui) editScrollback(st *model.State, pane string) {
	u.nav.setFocus(pane)
	u.nav.expectPane(st)
	u.send(proto.EditScrollback{Pane: pane})
}
