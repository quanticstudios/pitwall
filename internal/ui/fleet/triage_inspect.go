package fleet

import (
	"cmp"
	"image"
	"image/color"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// triageClicks takes the clicks on the inspector's sign-off, spec and
// blocker buttons for lane l; stale drops them, as clicks on another
// lane's buttons.
func (v *View) triageClicks(gtx layout.Context, f Frame, l *graph.Lane, stale bool) Act {
	t := &v.tri
	clicked := func(c *widget.Clickable) bool {
		n := false
		for c.Clicked(gtx) {
			n = true
		}
		return n && !stale
	}
	var a Act
	so := f.Inspect.SignOff
	if clicked(&t.build) && so != nil && so.Open {
		a.Kind = ActBuild
	}
	if clicked(&t.back) && so != nil && so.Open {
		a.Kind = ActSendBack
	}
	if clicked(&t.spec) && so != nil && so.Spec != "" {
		a.Kind = ActSpec
	}
	for i := range t.thumbs {
		if clicked(&t.thumbs[i]) && so != nil && i < len(so.Thumbs) {
			t.zoom = i + 1
		}
	}
	if clicked(&t.box) {
		t.zoom++ // the next screenshot; past the last closes
	}
	if stale || so == nil || t.zoom > len(so.Thumbs) {
		t.zoom = 0
	}
	if clicked(&t.ask) && l.Silent {
		a.Kind = ActAskStatus
	}
	if clicked(&t.blocker) {
		if b, _ := blocker(v.full, l); b != nil {
			if !Matches(b, v.Filter) {
				v.closeFilter(gtx)
			}
			v.Selected, v.picked = b.ID, b.ID
			v.reveal, t.reveal = true, true
		}
	}
	if a.Kind != ActNone {
		a.Lane = l.ID
	}
	return a
}

// checksText lists a lane's failed checks: "Failed: test (ubuntu-latest), vet."
func checksText(l *graph.Lane) string {
	return "Failed: " + strings.Join(l.FailedChecks, ", ") + "."
}

// triageBlock is the inspector's block for what the selected lane needs:
// the designer's sign-off, a CI failure, the wait of a queued task or why
// an idle worker stopped, with the host a worker runs on under it; or
// only the host. Nil when none applies.
func (v *View) triageBlock(th *theme.Theme, f Frame, l *graph.Lane) layout.Widget {
	b, host := v.triageCallout(th, f, l), f.host(l.Workspace)
	switch {
	case host == "":
		return b
	case b == nil:
		return func(gtx layout.Context) layout.Dimensions {
			return callout(gtx, th, th.Purple,
				txt(th, semi(th.UIFont), theme.Body, th.Readable(th.Purple, th.Sidebar), "Runs on "+host, 1),
				txt(th, th.UIFont, theme.Small, th.Fg, "Peek and Show tab read "+host+"'s daemon; answers go through it.", 4))
		}
	}
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(b),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: 6}.Layout(gtx, txt(th, th.UIFont, theme.Small, th.Readable(th.Purple, th.Sidebar), "Runs on "+host+"; answers go through its daemon.", 2))
			}),
		)
	}
}

// triageCallout is triageBlock's callout without the host: nil when none
// applies.
func (v *View) triageCallout(th *theme.Theme, f Frame, l *graph.Lane) layout.Widget {
	t := &v.tri
	delta := v.clock
	switch {
	case f.Inspect.SignOff != nil && !l.Queued:
		so := f.Inspect.SignOff
		return func(gtx layout.Context) layout.Dimensions {
			title := "Designer is done. Sign off to start the next stage."
			if so.Next != "" {
				title = "Designer is done. Sign off to start " + so.Next + "."
			}
			ws := []layout.Widget{txt(th, semi(th.UIFont), theme.Body, th.Readable(th.Yellow, th.Sidebar), title, 3)}
			if so.Summary != "" {
				ws = append(ws, txt(th, th.UIFont, theme.Small, th.Fg, so.Summary, 8))
			}
			if len(so.Thumbs) > 0 {
				ws = append(ws, func(gtx layout.Context) layout.Dimensions { return thumbs(gtx, th, so.Thumbs, &t.thumbs) })
			}
			if so.Spec != "" {
				ws = append(ws, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
						layout.Rigid(txt(th, th.UIFont, theme.Small, th.Muted, "Spec: ", 1)),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return t.spec.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								pointer.CursorPointer.Add(gtx.Ops)
								d := txt(th, mono(th), theme.Small, th.Primary, so.Spec, 2)(gtx)
								y := d.Size.Y - gtx.Dp(1)
								paint.FillShape(gtx.Ops, theme.Mix(th.Sidebar, th.Primary, 0.6), clip.Rect(image.Rect(0, y, d.Size.X, y+max(1, gtx.Dp(1)))).Op())
								return d
							})
						}),
					)
				})
			}
			ws = append(ws, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return kit.ButtonHint(gtx, th, &t.build, kit.Primary.When(so.Open), kit.Small, "Build it", "b")
					}),
					layout.Rigid(layout.Spacer{Width: 6}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return kit.ButtonHint(gtx, th, &t.back, kit.Secondary.When(so.Open), kit.Small, "Send back", "s")
					}),
				)
			})
			note, noteC := "", th.Muted
			switch {
			case f.Inspect.Feedback != "":
				note = f.Inspect.Feedback
				if f.Inspect.FeedbackErr {
					noteC = th.Red
				}
			case !so.Open:
				note = "The sign-off form is closed. Reply on the worker's tab opens it again."
			}
			if note != "" {
				ws = append(ws, txt(th, th.UIFont, theme.Small, noteC, note, 3))
			}
			return callout(gtx, th, th.Yellow, ws...)
		}
	case l.Queued:
		return func(gtx layout.Context) layout.Dimensions {
			b, w := blocker(v.full, l)
			head := "Starts when the orchestrator starts it."
			if len(l.WaitsFor) > 0 {
				head = "Starts once " + UntilText(l)[len("until "):] + "."
			}
			ws := []layout.Widget{txt(th, semi(th.UIFont), theme.Body, th.Fg, head, 3)}
			if b != nil && !b.Queued {
				live := b.Ticket + " is " + StateText(b)
				if s := metaAt(b, delta); s != "" {
					live = cmpStr(b.Ticket, w.Task) + " is " + s
				}
				if box := int(b.Timebox.Minutes()); box > 0 {
					live += ", " + strconv.Itoa(int(laneElapsed(b, delta).Minutes())) + " of " + strconv.Itoa(box) + " min"
				}
				ws = append(ws, txt(th, th.UIFont, theme.Small, th.Fg, live+".", 3))
			} else if s := BlockerText(v.full, l, delta); s != "" {
				ws = append(ws, txt(th, th.UIFont, theme.Small, th.Fg, s+".", 3))
			}
			ws = append(ws, txt(th, th.UIFont, theme.Small, th.Muted, "pitwall does not start it. The orchestrator does, once the wait clears.", 3))
			if b != nil {
				ws = append(ws, func(gtx layout.Context) layout.Dimensions {
					return kit.Button(gtx, th, &t.blocker, kit.Secondary, kit.Small, "Select "+cmpStr(b.Ticket, b.Title))
				})
			}
			return callout(gtx, th, th.Border, ws...)
		}
	case l.Attention == graph.AttentionFailed && l.Ring != nil && l.Ring.CI == model.CheckFail:
		return func(gtx layout.Context) layout.Dimensions {
			head := "CI failed"
			if pr := prText(l); pr != "" {
				head += " on " + pr
			}
			body := "pitwall has not sent the failures yet."
			if n := f.Rows[l.ID].CISent; n > 0 {
				body = "pitwall sent the failures to the agent, " + strconv.Itoa(min(n, CISends)) + " of " + strconv.Itoa(CISends) + "."
				if n >= CISends {
					body += " Another red commit goes to fleet.escalate."
				}
			}
			if l.Escalated {
				body = "pitwall started a fresh agent on this branch after the second red run."
			}
			ws := []layout.Widget{txt(th, semi(th.UIFont), theme.Body, th.Readable(th.Red, th.Sidebar), head, 2)}
			if len(l.FailedChecks) > 0 {
				ws = append(ws, txt(th, th.UIFont, theme.Small, th.Fg, checksText(l), 6))
			}
			return callout(gtx, th, th.Red, append(ws, txt(th, th.UIFont, theme.Small, th.Fg, body, 4))...)
		}
	case stopped(l):
		return func(gtx layout.Context) layout.Dimensions {
			edge := th.StateStalled
			head := "Stopped " + idleMins(l, delta) + " ago, no report"
			body := "Its last turn ended without DONE or BLOCKED, and no shell is running."
			if !l.StateSince.IsZero() {
				body = "Its last turn ended at " + l.StateSince.Local().Format("15:04") + " without DONE or BLOCKED, and no shell is running."
			}
			ws := []layout.Widget{txt(th, semi(th.UIFont), theme.Body, th.Readable(edge, th.Sidebar), head, 2), txt(th, th.UIFont, theme.Small, th.Fg, body, 4)}
			if l.Silent {
				ws = append(ws, func(gtx layout.Context) layout.Dimensions {
					return kit.Button(gtx, th, &t.ask, kit.Secondary, kit.Small, "Ask for status")
				})
			}
			return callout(gtx, th, edge, ws...)
		}
	case l.Idle == graph.IdleReported:
		return idleCallout(th, th.Border, th.Fg, "Reported "+idleMins(l, delta)+" ago", cmp.Or(quoted(l.ReportLine), "The report has no line."))
	case l.Idle == graph.IdleUnpushed:
		body := "Its branch is not on origin. Nothing has opened a pull request."
		if a := aheadText(f.Rows[l.ID].Ahead); a != "" {
			body = "The branch is " + a + " of origin. Nothing has opened a pull request."
		}
		return idleCallout(th, th.StateDone, th.Readable(th.StateDone, th.Sidebar), "Done "+idleMins(l, delta)+" ago, not pushed", body)
	case l.Idle == graph.IdleShell:
		return idleCallout(th, th.Border, th.Fg, "Waiting on a background shell, "+idleMins(l, delta), "Its turn ended with a shell still running. The agent wakes when it exits.")
	}
	return nil
}

// idleMins is how long l has been idle: "3m".
func idleMins(l *graph.Lane, delta time.Duration) string {
	return strconv.Itoa(int(laneStateFor(l, delta).Minutes())) + "m"
}

// quoted is s in double quotes, "" for none.
func quoted(s string) string {
	if s == "" {
		return ""
	}
	return `"` + s + `"`
}

// idleCallout is a callout with head over body.
func idleCallout(th *theme.Theme, edge, headC color.NRGBA, head, body string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return callout(gtx, th, edge, txt(th, semi(th.UIFont), theme.Body, headC, head, 2), txt(th, th.UIFont, theme.Small, th.Fg, body, 4))
	}
}

// callout lays ws in a bordered box tinted with edge, 8dp apart.
func callout(gtx layout.Context, th *theme.Theme, edge color.NRGBA, ws ...layout.Widget) layout.Dimensions {
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(12).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		children := make([]layout.FlexChild, len(ws))
		for i, w := range ws {
			children[i] = layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if i == 0 {
					return w(gtx)
				}
				return layout.Inset{Top: 8}.Layout(gtx, w)
			})
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
	})
	call := m.Stop()
	r := image.Rectangle{Max: d.Size}
	rr := gtx.Dp(theme.RadiusCard)
	paint.FillShape(gtx.Ops, theme.Mix(th.Sidebar, edge, 0.4), clip.UniformRRect(r, rr).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, theme.Mix(th.Sidebar, edge, 0.07), clip.UniformRRect(r.Inset(1), rr-1).Op(gtx.Ops))
	call.Add(gtx.Ops)
	return d
}

// thumbs lays up to three sign-off screenshots side by side, each with
// its name under it and a click in btns that zooms it; the third says
// how many more there are.
func thumbs(gtx layout.Context, th *theme.Theme, all []Thumb, btns *[3]widget.Clickable) layout.Dimensions {
	const n, gap = 3, 6
	ts := all[:min(len(all), n)]
	w := (gtx.Constraints.Max.X - gtx.Dp(gap)*(n-1)) / n
	h := w * 10 / 16
	rr := gtx.Dp(theme.RadiusControl)
	maxY := 0
	for i, t := range ts {
		x := i * (w + gtx.Dp(gap))
		o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		box := image.Rect(0, 0, w, h)
		paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(box, rr).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(box.Inset(1), rr-1).Op(gtx.Ops))
		if t.Size.X > 0 && t.Size.Y > 0 {
			// Cover the box, cropping the overflow.
			s := max(float32(w)/float32(t.Size.X), float32(h)/float32(t.Size.Y))
			cl := clip.UniformRRect(box.Inset(1), rr-1).Push(gtx.Ops)
			sc := op.Affine(f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(s, s))).Push(gtx.Ops)
			t.Img.Add(gtx.Ops)
			paint.PaintOp{}.Add(gtx.Ops)
			sc.Pop()
			cl.Pop()
		}
		g := gtx
		g.Constraints = layout.Exact(box.Max)
		btns[i].Layout(g, func(gtx layout.Context) layout.Dimensions {
			pointer.CursorPointer.Add(gtx.Ops)
			return layout.Dimensions{Size: box.Max}
		})
		name := t.Name
		if more := len(all) - n; i == n-1 && more > 0 {
			name = "+" + strconv.Itoa(more) + " more"
		}
		g.Constraints = layout.Constraints{Max: image.Pt(w, gtx.Dp(20))}
		lo := op.Offset(image.Pt(0, h+gtx.Dp(4))).Push(gtx.Ops)
		d := txt(th, th.UIFont, theme.Caption, th.Muted, name, 1)(g)
		lo.Pop()
		maxY = max(maxY, h+gtx.Dp(4)+d.Size.Y)
		o.Pop()
	}
	return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, maxY)}
}

// drawZoom draws the zoomed sign-off screenshot over the view in size:
// fit inside it on a scrim, with its name and place under it. A click
// shows the next one, and past the last closes it, as Esc does.
func (v *View) drawZoom(gtx layout.Context, th *theme.Theme, f Frame, size image.Point) {
	so := f.Inspect.SignOff
	if v.tri.zoom <= 0 || so == nil || v.tri.zoom > len(so.Thumbs) {
		return
	}
	t := so.Thumbs[v.tri.zoom-1]
	paint.FillShape(gtx.Ops, theme.Mix(th.Bg, color.NRGBA{A: 255}, 0.4), clip.Rect{Max: size}.Op())
	g := gtx
	g.Constraints = layout.Exact(size)
	v.tri.box.Layout(g, func(gtx layout.Context) layout.Dimensions {
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: size}
	})
	pad := gtx.Dp(48)
	capH := gtx.Dp(28)
	area := image.Rect(pad, pad, size.X-pad, size.Y-pad-capH)
	if area.Dx() <= 0 || area.Dy() <= 0 {
		return
	}
	if t.Size.X > 0 && t.Size.Y > 0 {
		s := min(float32(area.Dx())/float32(t.Size.X), float32(area.Dy())/float32(t.Size.Y))
		w, h := int(float32(t.Size.X)*s), int(float32(t.Size.Y)*s)
		at := image.Pt(area.Min.X+(area.Dx()-w)/2, area.Min.Y+(area.Dy()-h)/2)
		o := op.Offset(at).Push(gtx.Ops)
		cl := clip.Rect{Max: image.Pt(w, h)}.Push(gtx.Ops)
		sc := op.Affine(f32.Affine2D{}.Scale(f32.Point{}, f32.Pt(s, s))).Push(gtx.Ops)
		t.Img.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
		sc.Pop()
		cl.Pop()
		o.Pop()
	}
	label := t.Name + "  " + strconv.Itoa(v.tri.zoom) + " of " + strconv.Itoa(len(so.Thumbs)) + ". Click for the next, Esc to close."
	g.Constraints = layout.Constraints{Max: image.Pt(area.Dx(), capH)}
	o := op.Offset(image.Pt(area.Min.X, area.Max.Y+gtx.Dp(8))).Push(gtx.Ops)
	txt(th, th.UIFont, theme.Small, th.Fg, label, 1)(g)
	o.Pop()
}
