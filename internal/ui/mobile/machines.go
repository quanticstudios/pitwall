package mobile

import (
	"context"
	"errors"
	"gioui.org/io/clipboard"
	"image"
	"image/color"
	"io"
	"slices"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
	"github.com/quanticstudios/pitwall/internal/update"
)

// machinesView is the gear's screen: the paired machines as rows (tap to
// rename in place or remove), Add machine, Updates and App version.
type machinesView struct {
	back, more, add    widget.Clickable
	copyLog            widget.Clickable
	dailyBtn           widget.Clickable
	dailyOn, dailyOff  widget.Clickable
	moreAdd, moreCheck widget.Clickable
	scrim              widget.Clickable
	menu               string // "daily", "more", or ""
	expanded           string // machine id currently expanded for rename/remove
	rows               map[string]*widget.Clickable
	names              map[string]*widget.Editor    // by machine id
	boxes              map[string]*widget.Clickable // by machine id
	remove             map[string]*widget.Clickable // by machine id
	armed              string                       // the machine whose Remove asks for a second tap
	note               string
	list               layout.List

	drags  map[string]*gesture.Drag // the rows' grips, by machine id
	drag   string                   // the machine whose row is held, or ""
	dragY0 float32                  // where the press landed
	dragDY float32                  // how far the held row has moved
	rowH   int                      // a row's height in px, from the last frame
}

// gripW is the width of a row's grip, at the row's right edge.
const gripW = 48

func (v *machinesView) editor(id, name string) *widget.Editor {
	if v.names == nil {
		v.rows = map[string]*widget.Clickable{}
		v.names = map[string]*widget.Editor{}
		v.boxes = map[string]*widget.Clickable{}
		v.remove = map[string]*widget.Clickable{}
	}
	ed := v.names[id]
	if ed == nil {
		ed = &widget.Editor{SingleLine: true, Submit: true}
		ed.SetText(name)
		v.rows[id] = new(widget.Clickable)
		v.names[id] = ed
		v.boxes[id] = new(widget.Clickable)
		v.remove[id] = new(widget.Clickable)
	}
	return ed
}

func (a *App) machinesLayout(gtx C) {
	gtx = realDp(gtx)
	v, th, u := &a.mach, a.th, &a.updates
	v.list.Axis = layout.Vertical
	leave := v.back.Clicked(gtx)
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameBack}, key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
			switch {
			case v.menu != "":
				v.menu = ""
			case v.armed != "":
				v.armed = ""
			case v.expanded != "":
				v.expanded = ""
			default:
				leave = true
			}
		}
	}
	if v.more.Clicked(gtx) {
		v.menu = "more"
	}
	if v.dailyBtn.Clicked(gtx) {
		v.menu = "daily"
	}
	if v.add.Clicked(gtx) {
		a.adding, v.menu = true, ""
		return
	}
	for _, m := range a.fleet.Machines {
		ed := v.editor(m.ID, m.Name)
		for {
			ev, ok := ed.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				gtx.Execute(key.FocusCmd{})
			}
		}
		// A name takes effect once the field lets go of the focus, or when leaving Machines.
		if name := strings.TrimSpace(ed.Text()); (!gtx.Focused(ed) || leave) && name != m.Name {
			if name == "" {
				ed.SetText(m.Name)
			} else {
				a.renameMachine(m.ID, name)
				ed.SetText(a.links[m.ID].m.Name)
			}
		}
		if v.rows[m.ID].Clicked(gtx) {
			if v.expanded == m.ID {
				v.expanded, v.armed = "", ""
			} else {
				v.expanded, v.armed = m.ID, ""
			}
		}
		if v.remove[m.ID].Clicked(gtx) {
			if v.armed != m.ID {
				v.armed = m.ID
			} else {
				a.unpairMachine(m)
				a.mach = machinesView{}
				return
			}
		}
	}
	a.machineDrags(gtx)
	if leave {
		gtx.Execute(key.FocusCmd{})
		a.machines, a.mach = false, machinesView{}
		return
	}

	if u.check.Clicked(gtx) && u.cancel == nil && !u.installing {
		a.startUpdateCheck(gtx.Now, true)
	}
	if u.install.Clicked(gtx) {
		a.startInstall()
	}

	ws := []layout.Widget{
		func(gtx C) D { return shellSection(gtx, th, color.NRGBA{}, "Machines", "", th.Muted, true) },
	}
	ws = append(ws, a.machineRows)
	if v.note != "" {
		note := v.note
		ws = append(ws, func(gtx C) D {
			return layout.Inset{Left: 20, Right: 20, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
				return label(gtx, th, th.UIFont, 13.5, th.Readable(th.Red, th.Surface), 2, note)
			})
		})
	}
	ws = append(ws,
		a.addMachineRow,
		func(gtx C) D { return shellSection(gtx, th, color.NRGBA{}, "Updates", "", th.Muted, false) },
		a.checkDailyRow,
		a.checkUpdatesRow,
		func(gtx C) D { return shellSection(gtx, th, color.NRGBA{}, "App", "", th.Muted, false) },
		a.appVersionRow,
		layout.Spacer{Height: 24}.Layout,
	)

	a.dockH = 0
	shellCollapsible(gtx, th, collapsibleShell{
		title: "Settings",
		lead:  func(gtx C) D { return topRoundButton(gtx, th, &v.back, "Back", shellBackIcon) },
		trail: []layout.Widget{
			func(gtx C) D { return topRoundButton(gtx, th, &v.more, "More", shellMoreIcon) },
		},
		body: func(gtx C, headPad int) int {
			_, scrollPx := layoutListWithHeadPad(gtx, &v.list, headPad, len(ws), func(gtx C, i int) D {
				return ws[i](gtx)
			})
			return scrollPx
		},
	})

	switch v.menu {
	case "daily":
		a.dailyDropdown(gtx)
	case "more":
		a.machinesMoreMenu(gtx)
	}
}

func machineGlyph(name string) string {
	n := strings.ToLower(name)
	for _, k := range []string{"desktop", "laptop", "mac", "pc", "workstation"} {
		if strings.Contains(n, k) {
			return "monitor"
		}
	}
	return "server"
}

// machineDrags runs the rows' grips: a press picks a row up, a drag moves
// it, and a release saves the order it shows.
func (a *App) machineDrags(gtx C) {
	v, ms := &a.mach, a.fleet.Machines
	for id, d := range v.drags {
		for {
			e, ok := d.Update(gtx.Metric, gtx.Source, gesture.Vertical)
			if !ok {
				break
			}
			switch {
			case e.Kind == pointer.Press:
				v.drag, v.dragY0, v.dragDY = id, e.Position.Y, 0
			case v.drag != id:
			case e.Kind == pointer.Drag:
				v.dragDY = e.Position.Y - v.dragY0
			case e.Kind == pointer.Release:
				v.drag = ""
				if from := slices.IndexFunc(ms, func(m phone.Machine) bool { return m.ID == id }); from >= 0 {
					a.moveMachine(from, chatin.DragTo(from, v.dragDY, v.rowH, len(ms)))
				}
			}
		}
		// A cancel names no finger, so Drag misses one that is not the first
		// and would never start again.
		if !d.Pressed() {
			*d = gesture.Drag{}
			if v.drag == id {
				v.drag = ""
			}
		}
	}
	// The row may go while held, and an open one hides the grips.
	if v.expanded != "" || !slices.ContainsFunc(ms, func(m phone.Machine) bool { return m.ID == v.drag }) {
		v.drag = ""
	}
}

// machineRows is every machine's row, the tapped one's detail under it.
// With more than one, each row has a grip that drags it to another place.
// One list item, so a row opening keeps the list's place.
func (a *App) machineRows(gtx C) D {
	v, ms := &a.mach, a.fleet.Machines
	w := gtx.Constraints.Max.X
	gtx.Constraints.Min.Y = 0
	rows := make([]op.CallOp, len(ms))
	v.rowH = 0
	for i, m := range ms {
		rec := op.Record(gtx.Ops)
		d := a.machineRow(gtx, m.ID)
		rows[i] = rec.Stop()
		v.rowH = max(v.rowH, d.Size.Y)
	}
	from := slices.IndexFunc(ms, func(m phone.Machine) bool { return m.ID == v.drag })
	y, held := 0, 0
	for i, m := range ms {
		at := y
		if from >= 0 {
			at += chatin.DragShift(i, from, v.dragDY, v.rowH, len(ms))
		}
		y += v.rowH
		if i == from {
			held = at
			continue
		}
		o := op.Offset(image.Pt(0, at)).Push(gtx.Ops)
		rows[i].Add(gtx.Ops)
		o.Pop()
		if v.expanded == m.ID {
			o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
			y += a.machineDetail(gtx, m.ID).Size.Y
			o.Pop()
		}
	}
	if from >= 0 {
		o := op.Offset(image.Pt(0, held)).Push(gtx.Ops)
		r := image.Rect(0, 0, w, v.rowH)
		kit.Shadow(gtx, r, 0, kit.Raised)
		paint.FillShape(gtx.Ops, a.th.SurfaceElevated, clip.Rect(r).Op())
		rows[from].Add(gtx.Ops)
		o.Pop()
	}
	if len(ms) < 2 || v.expanded != "" {
		return D{Size: image.Pt(w, y)}
	}
	// The grips last, on top, at their rows' resting slots: a drag's
	// positions then stay in one frame of reference while the row moves.
	if v.drags == nil {
		v.drags = map[string]*gesture.Drag{}
	}
	for i, m := range ms {
		d := v.drags[m.ID]
		if d == nil {
			d = new(gesture.Drag)
			v.drags[m.ID] = d
		}
		gw := gtx.Dp(gripW)
		o := op.Offset(image.Pt(w-gw, i*v.rowH)).Push(gtx.Ops)
		area := clip.Rect{Max: image.Pt(gw, v.rowH)}.Push(gtx.Ops)
		semantic.LabelOp("Drag to reorder " + m.Name).Add(gtx.Ops)
		d.Add(gtx.Ops)
		cur := pointer.CursorGrab
		if v.drag == m.ID {
			cur = pointer.CursorGrabbing
		}
		cur.Add(gtx.Ops)
		area.Pop()
		o.Pop()
	}
	return D{Size: image.Pt(w, y)}
}

// machineRow is one paired machine row: icon tile, name over pitwall version
// (or connection status), and on the right its status dot and, when there
// are others to move it past, its grip.
func (a *App) machineRow(gtx C, id string) D {
	v, th := &a.mach, a.th
	l := a.links[id]
	c := v.rows[id]
	sub := "Connecting…"
	subCol := th.Muted
	switch {
	case l.online && l.hello.Version != "":
		sub = "pitwall " + l.hello.Version
	case l.online:
		sub = "Connected"
	case l.offline != "":
		sub = offlineStatus(l.offline, l.retryAt, gtx.Now)
		subCol = th.Readable(th.Red, th.Surface)
		if left := l.retryAt.Sub(gtx.Now); left > 0 {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(min(left, time.Second))})
		}
	}
	return c.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(l.m.Name).Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		mRec := op.Record(gtx.Ops)
		d := layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(38))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					s := gtx.Dp(32)
					paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(image.Rect(0, 0, s, s), gtx.Dp(9)).Op(gtx.Ops))
					is := gtx.Dp(18)
					o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
					sidebar.Icon(gtx, machineGlyph(l.m.Name), is, th.Fg)
					o.Pop()
					return D{Size: image.Pt(s, s)}
				}),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return label(gtx, th, weight(th.UIFont, font.Medium), 16, th.Fg, 1, l.m.Name)
						}),
						layout.Rigid(layout.Spacer{Height: 3}.Layout),
						layout.Rigid(func(gtx C) D {
							return label(gtx, th, th.UIFont, 13.5, subCol, 1, sub)
						}),
					)
				}),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Rigid(func(gtx C) D {
					s := gtx.Dp(8)
					paint.FillShape(gtx.Ops, linkColor(th, l), clip.Ellipse(image.Rect(0, 0, s, s)).Op(gtx.Ops))
					return D{Size: image.Pt(s, s)}
				}),
				layout.Rigid(func(gtx C) D {
					if len(a.fleet.Machines) < 2 {
						return D{}
					}
					return layout.Inset{Left: 12}.Layout(gtx, func(gtx C) D {
						s := gtx.Dp(16)
						if v.expanded != "" {
							return D{Size: image.Pt(s, s)} // no grip now, its space kept
						}
						return chatin.GripDots(gtx, s, th.Muted)
					})
				}),
			)
		})
		call := mRec.Stop()
		if c.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
		}
		call.Add(gtx.Ops)
		return d
	})
}

// machineDetail is the inline panel shown when a machine row is tapped: rename
// field, server URL, connection status, and two-tap Remove.
func (a *App) machineDetail(gtx C, id string) D {
	v, th := &a.mach, a.th
	l := a.links[id]
	if v.copyLog.Clicked(gtx) {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(strings.Join(l.history, "\n")))})
		a.showToast(gtx.Now, "Copied the connection log.")
	}
	status := "Connecting…"
	statusCol := th.Muted
	switch {
	case l.online:
		status = "Connected"
		if l.hello.Device != "" {
			status += " as " + l.hello.Device
		}
	case l.offline != "":
		status = offlineStatus(l.offline, l.retryAt, gtx.Now)
		statusCol = th.Readable(th.Red, th.SurfaceSecondary)
	}
	removeText := "Remove"
	if v.armed == id {
		removeText = "Tap again to remove"
	}
	return layout.Inset{Left: 16, Right: 16, Top: 2, Bottom: 8}.Layout(gtx, func(gtx C) D {
		return box(gtx, th.SurfaceSecondary, color.NRGBA{}, 18, layout.Inset{Left: 14, Right: 14, Top: 12, Bottom: 10}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return shellEditorBox(gtx, th, v.names[id], v.boxes[id], "Machine name")
				}),
				layout.Rigid(layout.Spacer{Height: 8}.Layout),
				layout.Rigid(func(gtx C) D {
					return label(gtx, th, th.MonoFont, 12.5, th.Muted, 1, l.m.Server)
				}),
				layout.Rigid(layout.Spacer{Height: 6}.Layout),
				layout.Rigid(func(gtx C) D {
					return midFlex(gtx,
						layout.Flexed(1, func(gtx C) D {
							return label(gtx, th, th.UIFont, 13, statusCol, 2, status)
						}),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Rigid(func(gtx C) D {
							return redButton(gtx, th, v.remove[id], removeText)
						}),
					)
				}),
				layout.Rigid(func(gtx C) D { return linkButtonWhen(gtx, th, &v.copyLog, "Copy connection log", len(l.history) > 0) }),
			)
		})
	})
}

func shellEditorBox(gtx C, th *theme.Theme, ed *widget.Editor, click *widget.Clickable, hint string) D {
	ring := th.SurfaceElevated
	if gtx.Focused(ed) {
		ring = theme.Mix(th.Surface, th.Primary, 0.65)
	}
	if click.Clicked(gtx) {
		gtx.Execute(key.FocusCmd{Tag: ed})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
	}
	return click.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.Y = gtx.Dp(minTap)
		return box(gtx, th.Surface, ring, 12, layout.Inset{Left: 12, Right: 12, Top: 10, Bottom: 10}, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Stack{}.Layout(gtx,
				layout.Stacked(func(gtx C) D {
					if ed.Len() > 0 {
						return D{}
					}
					return label(gtx, th, th.UIFont, 15, th.Muted, 1, hint)
				}),
				layout.Stacked(func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return ed.Layout(gtx, th.Shaper, th.UIFont, 15, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Surface, th.Primary, 0.35)))
				}),
			)
		})
	})
}

func (a *App) addMachineRow(gtx C) D {
	v, th := &a.mach, a.th
	return v.add.Layout(gtx, func(gtx C) D {
		semantic.LabelOp("Add machine").Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		mRec := op.Record(gtx.Ops)
		d := layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(38))
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					s := gtx.Dp(32)
					is := gtx.Dp(20)
					o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
					sidebar.Icon(gtx, "plus", is, th.Fg)
					o.Pop()
					return D{Size: image.Pt(s, s)}
				}),
				layout.Rigid(layout.Spacer{Width: 12}.Layout),
				layout.Flexed(1, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 16, th.Fg, 1, "Add machine")
				}),
			)
		})
		call := mRec.Stop()
		if v.add.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
		}
		call.Add(gtx.Ops)
		return d
	})
}

func (a *App) checkDailyRow(gtx C) D {
	v, th, u := &a.mach, a.th, &a.updates
	val := "Off"
	if u.settings.CheckUpdates {
		val = "On"
	}
	return v.dailyBtn.Layout(gtx, func(gtx C) D {
		semantic.LabelOp("Check daily").Add(gtx.Ops)
		pointer.CursorPointer.Add(gtx.Ops)
		mRec := op.Record(gtx.Ops)
		d := layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(38))
			return midFlex(gtx,
				layout.Flexed(1, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.Medium), 16, th.Fg, 1, "Check daily")
				}),
				layout.Rigid(func(gtx C) D {
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 14, th.Muted, 1, val) }),
						layout.Rigid(layout.Spacer{Width: 4}.Layout),
						layout.Rigid(func(gtx C) D { return sidebar.Icon(gtx, "chevron-down", gtx.Dp(16), th.Muted) }),
					)
				}),
			)
		})
		call := mRec.Stop()
		if v.dailyBtn.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
		}
		call.Add(gtx.Ops)
		return d
	})
}

func (a *App) checkUpdatesRow(gtx C) D {
	th, u := a.th, &a.updates
	note := u.checkText()
	if u.checked && u.installNote == "" && u.cancel == nil && u.checkError == "" && !u.release.available(Version) && !update.Newer(u.release.Tag, phoneVersion(Version)) {
		note = "Up to date"
	}
	spin := u.cancel != nil || u.installSpinning()
	noteCol := th.Muted
	switch {
	case u.checkError != "" || (u.installNote != "" && !u.installing && u.installNote != "Update installed."):
		noteCol = th.Readable(th.Red, th.Surface)
	case u.release.available(Version) || u.installing:
		noteCol = th.Fg
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return u.check.Layout(gtx, func(gtx C) D {
				semantic.LabelOp("Check for updates").Add(gtx.Ops)
				pointer.CursorPointer.Add(gtx.Ops)
				mRec := op.Record(gtx.Ops)
				d := layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
					gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(38))
					return midFlex(gtx,
						layout.Flexed(1, func(gtx C) D {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(func(gtx C) D {
									return label(gtx, th, weight(th.UIFont, font.Medium), 16, th.Fg, 1, "Check for updates")
								}),
								layout.Rigid(layout.Spacer{Height: 3}.Layout),
								layout.Rigid(func(gtx C) D {
									return label(gtx, th, th.UIFont, 13.5, noteCol, 2, note)
								}),
							)
						}),
						layout.Rigid(func(gtx C) D {
							if spin {
								return layout.Inset{Left: 10}.Layout(gtx, func(gtx C) D {
									return spinner(gtx, 16, th.Readable(th.Blue, th.Surface))
								})
							}
							if u.canInstall() {
								return layout.Inset{Left: 10}.Layout(gtx, func(gtx C) D {
									return pillButton(gtx, th, &u.install, th.Primary, th.OnPrimary, "Install", false, true)
								})
							}
							return D{}
						}),
					)
				})
				call := mRec.Stop()
				if u.check.Pressed() && !u.install.Pressed() {
					paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.05), clip.Rect{Max: d.Size}.Op())
				}
				call.Add(gtx.Ops)
				return d
			})
		}),
		layout.Rigid(func(gtx C) D {
			if u.downloadCancel == nil {
				return D{}
			}
			return layout.Inset{Left: 20, Right: 20, Bottom: 8}.Layout(gtx, a.updateProgress)
		}),
	)
}

func (a *App) appVersionRow(gtx C) D {
	th := a.th
	return layout.Inset{Left: 20, Right: 20, Top: 10, Bottom: 10}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(38))
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, weight(th.UIFont, font.Medium), 16, th.Fg, 1, "pitwall phone")
			}),
			layout.Rigid(layout.Spacer{Height: 3}.Layout),
			layout.Rigid(func(gtx C) D {
				return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, Version)
			}),
		)
	})
}

func (a *App) setCheckDaily(on bool) {
	u := &a.updates
	if u.settings.CheckUpdates == on {
		return
	}
	s := u.settings
	s.CheckUpdates = on
	if a.saveUpdates(s) {
		if u.cancel != nil {
			u.cancel()
			u.cancel = nil
			u.request++
		}
		u.next = time.Time{}
	}
}

func (a *App) dailyDropdown(gtx C) {
	v, th, u := &a.mach, a.th, &a.updates
	if v.dailyOn.Clicked(gtx) {
		a.setCheckDaily(true)
		v.menu = ""
		return
	}
	if v.dailyOff.Clicked(gtx) {
		a.setCheckDaily(false)
		v.menu = ""
		return
	}
	if v.scrim.Clicked(gtx) {
		v.menu = ""
		return
	}
	full := gtx.Constraints.Max
	v.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: full}.Op())
		return D{Size: full}
	})
	w := min(full.X-2*gtx.Dp(20), gtx.Dp(220))
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, full.Y)}
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(6).Layout(g, func(gtx C) D {
		row := func(c *widget.Clickable, name string, on bool) layout.FlexChild {
			return layout.Rigid(func(gtx C) D {
				return shellMenuRow(gtx, th, c, on, func(gtx C) D {
					return midFlex(gtx,
						layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 1, name) }),
						layout.Rigid(func(gtx C) D {
							if !on {
								return D{}
							}
							return sidebar.Icon(gtx, "check", gtx.Dp(16), th.Primary)
						}),
					)
				})
			})
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(shellMenuHeading(th, "Check daily")),
			row(&v.dailyOn, "On", u.settings.CheckUpdates),
			row(&v.dailyOff, "Off", !u.settings.CheckUpdates),
		)
	})
	call := m.Stop()
	at := image.Pt((full.X-d.Size.X)/2, (full.Y-d.Size.Y)/2)
	defer op.Offset(at).Push(gtx.Ops).Pop()
	rect := image.Rectangle{Max: d.Size}
	kit.Surface(gtx, rect, gtx.Dp(16), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}

func (a *App) machinesMoreMenu(gtx C) {
	v, th := &a.mach, a.th
	if v.moreAdd.Clicked(gtx) {
		a.adding, v.menu = true, ""
		return
	}
	if v.moreCheck.Clicked(gtx) {
		v.menu = ""
		a.startUpdateCheck(gtx.Now, true)
		return
	}
	if v.scrim.Clicked(gtx) {
		v.menu = ""
		return
	}
	full := gtx.Constraints.Max
	v.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: full}.Op())
		return D{Size: full}
	})
	w := min(full.X-2*gtx.Dp(14), gtx.Dp(240))
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, full.Y)}
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(6).Layout(g, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return shellMenuRow(gtx, th, &v.moreAdd, false, func(gtx C) D {
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D {
							return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "plus", gtx.Dp(16), th.Fg) })
						}),
						layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 1, "Add machine") }),
					)
				})
			}),
			layout.Rigid(func(gtx C) D {
				return shellMenuRow(gtx, th, &v.moreCheck, false, func(gtx C) D {
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D {
							return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "rotate-ccw", gtx.Dp(16), th.Fg) })
						}),
						layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 15, th.Fg, 1, "Check for updates") }),
					)
				})
			}),
		)
	})
	call := m.Stop()
	anchor := image.Rect(gtx.Dp(14), 0, full.X-gtx.Dp(14), gtx.Dp(54))
	at := kit.Place(anchor, d.Size, image.Rectangle{Max: full}, kit.BelowEnd, gtx.Dp(4), gtx.Dp(12))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	rect := image.Rectangle{Max: d.Size}
	kit.Surface(gtx, rect, gtx.Dp(16), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}

// redButton is textButton in the danger color.
func redButton(gtx C, th *theme.Theme, c *widget.Clickable, s string) D {
	t := *th
	t.Primary = th.Readable(th.Red, th.SurfaceSecondary)
	return realTextButton(gtx, &t, c, s)
}

// unpairMachine removes m here and ends this phone's pairing on it, so the
// computer no longer lists the phone. Removing never waits on the machine:
// one offline, or too old to unpair, keeps the pairing until it is revoked
// in its Settings, Phone, and the app says so. One that already revoked the
// phone answers ErrUnpaired, which is the outcome asked for.
func (a *App) unpairMachine(m phone.Machine) {
	a.do(m.ID, func(ctx context.Context, c *phone.Client) error { return c.Unpair(ctx) }, func(err error) {
		if err == nil || errors.Is(err, phone.ErrUnpaired) {
			return
		}
		msg := "Removed " + m.Name + " here, but its pitwall still lists this phone: revoke it in Settings, Phone there."
		if a.fleet == nil {
			a.pair.note = msg
		} else {
			a.list.note = msg
		}
	})
	a.removeMachine(m.ID, "")
}
