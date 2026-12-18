package fleet

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Inspect is what the inspector shows of the selected worker beyond the
// graph: its open question with Crew's answer buttons, its newest
// messages, and the presets it can be respawned as.
type Inspect struct {
	Question    string        // "" for none
	AskedAt     time.Time     // when the ask came: its activity's UpdatedAt; a new one re-arms the answers
	Options     []crew.Option // crew.QuestionOptions for the worker
	Feedback    string        // a sent answer's note, such as "sending…"
	FeedbackErr bool
	Messages    []Post   // newest first
	Presets     []string // Respawn as choices; none hides it
	RespawnPane string
	SignOff     *SignOff // a designer's pending sign-off; nil for none
}

// SignOff is a designer stage's pending sign-off as the inspector shows it.
type SignOff struct {
	Next    string // the stage Build it starts, "" when unknown
	Summary string
	Spec    string // the spec's path
	Thumbs  []Thumb
	Open    bool // its form is open, so Build it and Send back answer it
}

// Thumb is a sign-off screenshot: decoded, or only its name while it
// loads or when it cannot.
type Thumb struct {
	Name string
	Img  paint.ImageOp
	Size image.Point // zero while it has no picture
}

// ActKind is what the inspector or a key asked for.
type ActKind int

const (
	ActNone      ActKind = iota
	ActAnswer            // Option of Inspect.Options was clicked
	ActShow              // show the worker's tab and close Fleet
	ActPeek              // peek at the worker's tab over the map
	ActRespawn           // respawn the worker as Preset, confirmed
	ActBuild             // sign off the design: Build it
	ActSendBack          // send the design back to the designer
	ActSpec              // open the sign-off's spec in the reader
	ActAskStatus         // ask a silent worker for its status
)

// Act is one thing the user asked of the selected worker in a frame.
type Act struct {
	Kind   ActKind
	Lane   string // the worker's lane id
	Option int
	// Keyed is set when a key answered: Option indexes this frame's
	// Inspect. A click's Option indexes the one drawn last frame.
	Keyed  bool
	Preset string
	Pane   string // the pane that the user confirmed for Respawn as
}

// Inspector widths in dp: the mockup's 300, 252 in a window under 1400.
const (
	inspW      unit.Dp = 300
	inspNarrow unit.Dp = 252
	narrowAt           = 1400
)

// inspector is the inspector's state between frames.
type inspector struct {
	show, peek, respawn widget.Clickable
	close               widget.Clickable // the × in the head
	yes, no             widget.Clickable
	opts                []widget.Clickable
	rows                []widget.Clickable
	open                bool   // the Respawn as list is open
	pick, pane          string // the preset and pane waiting for Respawn or Cancel
	lane                string // the lane the pick is for
	dd                  kit.Dropdown
	list                layout.List
}

// InspectorWidth is the inspector's width in px for a window w px wide.
func InspectorWidth(gtx layout.Context, w int) int {
	if float32(w)/gtx.Metric.PxPerDp < narrowAt {
		return gtx.Dp(inspNarrow)
	}
	return gtx.Dp(inspW)
}

// drawInspector draws lane l's inspector in r and returns what was asked.
func (v *View) drawInspector(gtx layout.Context, th *theme.Theme, f Frame, l *graph.Lane, base string, r image.Rectangle) (Act, bool) {
	in := &v.insp
	// The buttons clicked were drawn for the lane shown last frame.
	stale := in.lane != l.ID
	act := v.triageClicks(gtx, f, l, stale)
	act.Lane = l.ID
	if stale {
		in.lane, in.pick, in.open = l.ID, "", false
		in.list.Position = layout.Position{}
	}
	for in.show.Clicked(gtx) {
		if !stale {
			act.Kind = ActShow
		}
	}
	for in.peek.Clicked(gtx) {
		if !stale {
			act.Kind = ActPeek
		}
	}
	for in.close.Clicked(gtx) {
		if !stale {
			v.closeInspector()
		}
	}
	for in.respawn.Clicked(gtx) {
		in.open, in.pick = !in.open, ""
		if in.open {
			in.dd.Open(gtx.Now)
		} else {
			in.dd.Close(gtx)
		}
	}
	for in.no.Clicked(gtx) {
		in.pick = ""
	}
	for in.yes.Clicked(gtx) {
		if in.pick != "" {
			act.Kind, act.Preset, act.Pane = ActRespawn, in.pick, in.pane
			in.pick = ""
		}
	}
	for len(in.opts) < len(f.Inspect.Options) {
		in.opts = append(in.opts, widget.Clickable{})
	}
	for i, o := range f.Inspect.Options {
		for in.opts[i].Clicked(gtx) {
			if !o.Disabled && !stale && v.armed {
				act.Kind, act.Option = ActAnswer, i
			}
		}
	}

	paint.FillShape(gtx.Ops, th.Sidebar, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(r.Min.X, r.Min.Y, r.Min.X+max(1, gtx.Dp(1)), r.Max.Y)).Op())
	defer op.Offset(r.Min.Add(image.Pt(gtx.Dp(1), 0))).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Exact(image.Pt(r.Dx()-gtx.Dp(1), r.Dy()))
	defer clip.Rect{Max: g.Constraints.Max}.Push(gtx.Ops).Pop()
	var btn image.Rectangle // the Respawn as button in the button row
	var actsH int
	questionRow := -1
	pad := gtx.Dp(16)
	layout.UniformInset(16).Layout(g, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				in.list.Axis = layout.Vertical
				var secs []layout.Widget
				secs, questionRow = inspSections(th, f, l, base, in, v.armed)
				if b := v.triageBlock(th, f, l); b != nil {
					at := 2
					if l.Title != "" {
						at = 3
					}
					secs = slices.Insert(secs, at, b)
					if questionRow >= at {
						questionRow++
					}
				}
				return in.list.Layout(gtx, len(secs), func(gtx layout.Context, i int) layout.Dimensions {
					if i == 0 {
						return secs[i](gtx)
					}
					return layout.Inset{Top: 14}.Layout(gtx, secs[i])
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d := layout.Inset{Top: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return v.inspActs(gtx, th, f, l, &btn)
				})
				actsH = d.Size.Y
				return d
			}),
		)
	})
	// The button row sits at the inspector's foot, 16dp in.
	respawnAt := btn.Add(image.Pt(pad, g.Constraints.Max.Y-pad-actsH+gtx.Dp(10)))
	if in.open && len(f.Inspect.Presets) > 0 {
		items := make([]kit.DropdownItem, len(f.Inspect.Presets))
		for len(in.rows) < len(items) {
			in.rows = append(in.rows, widget.Clickable{})
		}
		for i, p := range f.Inspect.Presets {
			items[i] = kit.DropdownItem{Btn: &in.rows[i], Label: p}
		}
		w := max(respawnAt.Dx(), gtx.Dp(180))
		in.dd.Anchor, in.dd.Bounds = respawnAt, image.Rectangle{Max: g.Constraints.Max}
		at := image.Pt(min(respawnAt.Min.X, g.Constraints.Max.X-w), respawnAt.Max.Y+gtx.Dp(4))
		picked, done := in.dd.Layout(gtx, th, at, w, items, -1, dropdownStyle(th))
		if picked >= 0 {
			in.pick, in.pane = f.Inspect.Presets[picked], f.Inspect.RespawnPane
		}
		if done {
			in.open = false
		}
	}
	pos := in.list.Position
	end := pos.First + pos.Count - 1
	visible := questionRow >= 0 && len(f.Inspect.Options) > 0 && !f.Covered && pos.First <= questionRow && questionRow <= end &&
		(questionRow > pos.First || pos.Offset <= 0) && (questionRow < end || pos.OffsetLast >= 0)
	return act, visible
}

// inspSections are the inspector's blocks top to bottom: head, title, meter,
// question (if open), cast (for named/staged lanes), messages, crew, and facts.
// It also returns the section index of the question block, or -1 if absent.
func inspSections(th *theme.Theme, f Frame, l *graph.Lane, base string, in *inspector, armed bool) ([]layout.Widget, int) {
	var out []layout.Widget
	questionRow := -1
	out = append(out, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				s := gtx.Dp(sidebar.Face16)
				if face := sidebar.FaceFor(nil, l.Agent, l.Face); face != nil {
					return sidebar.DrawFace(gtx, th, f.Faces, f.host(l.Workspace), *face, l.Driver.Provider, s, th.Sidebar, 1)
				}
				p := pen{gtx: gtx, th: th, px: gtx.Metric.PxPerDp}
				p.mark(graph.Point{}, 16, l.Driver.Provider, 1)
				return layout.Dimensions{Size: image.Pt(s, s)}
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: 8, Right: 8}.Layout(gtx, txt(th, mono(th), theme.Small, th.Muted, cmpStr(l.Ticket, l.Branch), 1))
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return statePill(gtx, th, l, clockDelta(gtx.Now, f.Now))
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return kit.IconButton(gtx, th, &in.close, kit.Ghost, kit.Small, crossIcon)
				})
			}),
		)
	})
	if l.Title != "" {
		out = append(out, txt(th, semi(th.UIFont), theme.Large, th.Fg, l.Title, 3))
	}
	out = append(out, func(gtx layout.Context) layout.Dimensions { return meter(gtx, th, l, f.Now) })
	if f.Inspect.SignOff == nil && (f.Inspect.Question != "" || len(f.Inspect.Options) > 0 || f.Inspect.Feedback != "") {
		questionRow = len(out)
		out = append(out, func(gtx layout.Context) layout.Dimensions { return question(gtx, th, f.Inspect, in.opts, armed) })
	}
	if len(l.Stages) > 0 || l.Agent != "" || l.Face != nil {
		out = append(out, section(th, "Cast"), func(gtx layout.Context) layout.Dimensions {
			return inspCast(gtx, th, f, l)
		})
	}
	out = append(out, section(th, "Messages"), func(gtx layout.Context) layout.Dimensions {
		return posts(gtx, th, f.Inspect.Messages)
	})
	if items := f.Crew[l.ID]; len(items) > 0 {
		out = append(out, section(th, "Crew · "+strconv.Itoa(len(items))), func(gtx layout.Context) layout.Dimensions {
			return sidebar.DrawMiniCrewFaces(gtx, th, th.Sidebar, items, func(it crew.Item) model.Provider {
				if it.Worker == nil {
					return ""
				}
				return f.Agents[it.Worker.ID]
			}, f.Faces, func(it crew.Item) (*model.AgentFace, string) {
				if it.Worker == nil || f.CrewFaces == nil {
					return nil, ""
				}
				return f.CrewFaces[it.Worker.ID], f.host(it.Worker.ID)
			}, f.Now)
		})
	}
	kv := inspFacts(l, base)
	out = append(out, func(gtx layout.Context) layout.Dimensions { return facts(gtx, th, kv) })
	return out, questionRow
}

// inspCast draws the lane's named-agent cast with 32dp faces and family corner badges.
func inspCast(gtx layout.Context, th *theme.Theme, f Frame, l *graph.Lane) layout.Dimensions {
	type castEntry struct {
		face   model.AgentFace
		prov   model.Provider
		title  string
		detail string
		alpha  float32
	}
	var entries []castEntry
	if len(l.Stages) > 0 {
		for i, st := range l.Stages {
			sf := sidebar.FaceFor(nil, st.Agent, st.Face)
			if sf == nil {
				continue
			}
			prov := st.Provider
			if prov == "" && !l.Queued && i == l.StageIndex {
				prov = l.Driver.Provider
			}
			modelTxt := ""
			if st.Model != "" {
				modelTxt = chatin.DriverLabel(st.Model, "")
			} else if st.Driver != "" {
				modelTxt = st.Driver
			} else if !l.Queued && i == l.StageIndex {
				modelTxt = DriverText(l)
			}
			var parts []string
			if modelTxt != "" {
				parts = append(parts, modelTxt)
			}
			switch {
			case !st.StartedAt.IsZero() && !st.FinishedAt.IsZero():
				parts = append(parts, st.StartedAt.Local().Format("15:04")+" to "+st.FinishedAt.Local().Format("15:04"))
			case !st.StartedAt.IsZero():
				parts = append(parts, "since "+st.StartedAt.Local().Format("15:04"))
			case l.Queued:
				parts = append(parts, "queued")
			case i > l.StageIndex:
				parts = append(parts, "next")
			}
			if !st.SignedOff.IsZero() {
				parts = append(parts, "signed off "+st.SignedOff.Local().Format("15:04"))
			}
			alpha := float32(1)
			if l.Queued || i > l.StageIndex {
				alpha = 0.6
			}
			entries = append(entries, castEntry{
				face:   *sf,
				prov:   prov,
				title:  cmp.Or(sf.Title, st.Agent),
				detail: strings.Join(parts, ", "),
				alpha:  alpha,
			})
		}
	} else if sf := sidebar.FaceFor(nil, l.Agent, l.Face); sf != nil {
		var parts []string
		if d := DriverText(l); d != "" {
			parts = append(parts, d)
		}
		if !l.Start.IsZero() {
			parts = append(parts, "since "+l.Start.Local().Format("15:04"))
		} else if l.Queued {
			parts = append(parts, "queued")
		}
		alpha := float32(1)
		if l.Queued {
			alpha = 0.6
		}
		entries = append(entries, castEntry{
			face:   *sf,
			prov:   l.Driver.Provider,
			title:  cmp.Or(sf.Title, l.Agent),
			detail: strings.Join(parts, ", "),
			alpha:  alpha,
		})
	}
	if len(entries) == 0 {
		return layout.Dimensions{}
	}
	host := f.host(l.Workspace)
	children := make([]layout.FlexChild, 0, len(entries))
	for i, e := range entries {
		topPad := unit.Dp(0)
		if i > 0 {
			topPad = 10
		}
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: topPad}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				titleCol := th.Fg
				detailCol := th.Muted
				if e.alpha < 1 {
					titleCol = theme.Mix(th.Sidebar, th.Fg, e.alpha)
					detailCol = theme.Mix(th.Sidebar, th.Muted, e.alpha)
				}
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						sz := gtx.Dp(sidebar.Face32)
						return sidebar.DrawFace(gtx, th, f.Faces, host, e.face, e.prov, sz, th.Sidebar, e.alpha)
					}),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Left: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							if e.detail == "" {
								return txt(th, semi(th.UIFont), theme.Body, titleCol, e.title, 1)(gtx)
							}
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(txt(th, semi(th.UIFont), theme.Body, titleCol, e.title, 1)),
								layout.Rigid(func(gtx layout.Context) layout.Dimensions {
									return layout.Inset{Top: 2}.Layout(gtx, txt(th, th.UIFont, theme.Small, detailCol, e.detail, 2))
								}),
							)
						})
					}),
				)
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

// titleFrom says where a lane's title came from, by Lane.TitleFrom.
var titleFrom = map[string]string{"task": "from the plan", "ticket": "from its ticket", "agent": "from the agent", "branch": "from the branch"}

// inspFacts is the inspector's key-value block: the named agent, driver, why
// it was picked, loaded skills, the one it replaced, the branch, where the
// title came from, and where the work lands.
func inspFacts(l *graph.Lane, base string) [][2]string {
	var kv [][2]string
	if l.Agent != "" {
		kv = append(kv, [2]string{"Agent", l.Agent})
	}
	if l.StageChain != "" {
		kv = append(kv, [2]string{"Stage", l.StageChain})
	}
	kv = append(kv, [2]string{"Driver", cmpStr(DriverText(l), "unknown")})
	if l.Driver.Reason != "" {
		kv = append(kv, [2]string{"Why", l.Driver.Reason})
	}
	if len(l.Skills) > 0 {
		kv = append(kv, [2]string{"Skills", strings.Join(l.Skills, ", ")})
	}
	if l.Driver.PrevPreset != "" || l.Driver.PrevModel != "" {
		kv = append(kv, [2]string{"Before", cmpStr(l.Driver.PrevPreset, l.Driver.PrevModel)})
	}
	if l.Branch != "" {
		kv = append(kv, [2]string{"Branch", l.Branch})
	}
	if s := titleFrom[l.TitleFrom]; s != "" {
		kv = append(kv, [2]string{"Title", s})
	}
	if l.Spec != "" {
		kv = append(kv, [2]string{"Spec", l.Spec})
	}
	return append(kv, [2]string{"Lands", Lands(l, base)})
}

// inspActs is the inspector's buttons: Show tab and Peek, Respawn as
// under them; or the confirm row for a picked preset. at gets the Respawn
// as button's rectangle in the returned area.
func (v *View) inspActs(gtx layout.Context, th *theme.Theme, f Frame, l *graph.Lane, at *image.Rectangle) layout.Dimensions {
	in := &v.insp
	gtx.Constraints.Min = image.Point{}
	if in.pick != "" {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(txt(th, th.UIFont, theme.Body, th.Fg, fmt.Sprintf("Close %s and start %s on this branch?", cmpStr(DriverText(l), "the agent"), in.pick), 3)),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return layout.Flex{}.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return kit.Button(gtx, th, &in.yes, kit.Danger, kit.Small, "Respawn")
						}),
						layout.Rigid(layout.Spacer{Width: 6}.Layout),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return kit.Button(gtx, th, &in.no, kit.Secondary, kit.Small, "Cancel")
						}),
					)
				})
			}),
		)
	}
	live := l.Workspace != ""
	row1 := layout.Flex{}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return kit.ButtonHint(gtx, th, &in.show, kit.Secondary.When(live), kit.Small, "Show tab", "Enter")
		}),
		layout.Rigid(layout.Spacer{Width: 6}.Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return kit.ButtonHint(gtx, th, &in.peek, kit.Secondary.When(live), kit.Small, "Peek", "Space")
		}),
	)
	size := row1.Size
	if len(f.Inspect.Presets) > 0 && live {
		y := size.Y + gtx.Dp(6)
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		d := kit.Button(gtx, th, &in.respawn, kit.Ghost, kit.Small, "Respawn as…")
		o.Pop()
		*at = image.Rect(0, y, d.Size.X, y+d.Size.Y)
		size = image.Pt(max(size.X, d.Size.X), y+d.Size.Y)
	}
	return layout.Dimensions{Size: size}
}

// statePillText is a lane's current state word for the card and inspector
// header (keeping total elapsed time in the card header and inspector meter).
func statePillText(l *graph.Lane, delta time.Duration) string {
	switch {
	case l.Queued:
		return "Queued"
	case needsYou(l):
		return "Needs you"
	case l.Attention == graph.AttentionFailed:
		return "Failed"
	case l.Stage == graph.StageMerged:
		return "Merged"
	case stopped(l):
		return "Stopped"
	case l.Idle == graph.IdleReported:
		return "Reported"
	case l.Idle == graph.IdleShell:
		return "Background"
	case l.Idle == graph.IdleUnpushed:
		return "Done"
	case stalled(l, delta):
		return "Stalled"
	case l.State == model.LaneIdle:
		return "Idle"
	case l.State == model.LaneDone && l.Stage < graph.StagePR:
		return "Done"
	}
	return StateText(l)
}

// statePill is the lane's state in its color, as Crew's pills.
func statePill(gtx layout.Context, th *theme.Theme, l *graph.Lane, delta time.Duration) layout.Dimensions {
	col := laneColorAt(th, l, delta)
	m := op.Record(gtx.Ops)
	d := layout.Inset{Top: 2, Bottom: 2, Left: 8, Right: 8}.Layout(gtx, txt(th, th.UIFont, theme.Small, th.Readable(col, th.Sidebar), statePillText(l, delta), 1))
	call := m.Stop()
	rr := gtx.Dp(theme.RadiusControl)
	paint.FillShape(gtx.Ops, theme.Mix(th.Sidebar, col, 0.16), clip.UniformRRect(image.Rectangle{Max: d.Size}, rr).Op(gtx.Ops))
	call.Add(gtx.Ops)
	return d
}

// meter is the attempt's elapsed time against its timebox, on a bar to
// twice the timebox, when its parent hears: the mockup's meter.
func meter(gtx layout.Context, th *theme.Theme, l *graph.Lane, now time.Time) layout.Dimensions {
	if gtx.Now.After(now) {
		now = gtx.Now
	}
	el := meterElapsed(l, now)
	e, box := int(el.Minutes()), int(l.Timebox.Minutes())
	left, right := MeterText(l, now)
	if box <= 0 || l.Queued || stoppedClock(l) {
		return txt(th, th.UIFont, theme.Body, th.Muted, left, 2)(gtx)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{}.Layout(gtx,
				layout.Flexed(1, txt(th, th.UIFont, theme.Small, th.Fg, left, 1)),
				layout.Rigid(txt(th, th.UIFont, theme.Small, th.Muted, right, 1)),
			)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			w, h := gtx.Constraints.Max.X, gtx.Dp(6)
			top := gtx.Dp(6)
			defer op.Offset(image.Pt(0, top)).Push(gtx.Ops).Pop()
			rr := h / 2
			paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(image.Rect(0, 0, w, h), rr).Op(gtx.Ops))
			x := func(m int) int { return min(w, w*m/(2*box)) }
			paint.FillShape(gtx.Ops, th.Primary, clip.UniformRRect(image.Rect(0, 0, x(min(e, box)), h), rr).Op(gtx.Ops))
			if e > box {
				paint.FillShape(gtx.Ops, th.Red, clip.Rect(image.Rect(x(box), 0, x(e), h)).Op())
			}
			paint.FillShape(gtx.Ops, th.Fg, clip.Rect(image.Rect(w/2-gtx.Dp(1), -gtx.Dp(2), w/2+gtx.Dp(1), h+gtx.Dp(2))).Op())
			return layout.Dimensions{Size: image.Pt(w, top+h+gtx.Dp(2))}
		}),
	)
}

func meterElapsed(l *graph.Lane, now time.Time) time.Duration {
	el := l.Elapsed
	if runningClock(l) && !now.IsZero() {
		if d := now.Sub(l.Start); d > el {
			el = d
		}
	}
	return el
}

// stoppedClock is a finished lane whose timebox no longer counts; an
// unpushed one keeps its meter, as nothing has shipped yet.
func stoppedClock(l *graph.Lane) bool {
	return finished(l) && l.Idle != graph.IdleUnpushed
}

// MeterText is the meter's two labels: "38 of 30 min, small lane" and
// "past timebox", or one line for a finished or queued lane.
func MeterText(l *graph.Lane, now time.Time) (string, string) {
	e, box := int(meterElapsed(l, now).Minutes()), int(l.Timebox.Minutes())
	switch {
	case l.Queued:
		return "Not started yet", ""
	case stoppedClock(l):
		return fmt.Sprintf("%s after %d min", StateText(l), e), ""
	case box <= 0:
		return fmt.Sprintf("%d min, no timebox", e), ""
	}
	left := fmt.Sprintf("%d of %d min", e, box)
	if l.Lane != "" {
		left += ", " + l.Lane + " lane"
	}
	right := strconv.Itoa(box-e) + " min left"
	if e >= box {
		right = "past timebox"
	}
	return left, right
}

// question is the worker's open question with Crew's answer buttons.
func question(gtx layout.Context, th *theme.Theme, q Inspect, btns []widget.Clickable, armed bool) layout.Dimensions {
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(10).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		var ws []layout.FlexChild
		if q.Question != "" || len(q.Options) > 0 {
			ws = append(ws, layout.Rigid(txt(th, th.UIFont, theme.Body, th.Fg, cmpStr(q.Question, "Waiting for your answer."), 6)))
		}
		if len(q.Options) > 0 {
			ws = append(ws, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return wrap(gtx, 6, len(q.Options), func(gtx layout.Context, i int) layout.Dimensions {
						o := q.Options[i]
						k, hint := optionLook(o)
						return kit.ButtonHint(gtx, th, &btns[i], k.When(!o.Disabled && armed), kit.Small, o.Label, hint)
					})
				})
			}))
		}
		if q.Feedback != "" {
			c := th.Muted
			if q.FeedbackErr {
				c = th.Red
			}
			ws = append(ws, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: 6}.Layout(gtx, txt(th, th.UIFont, theme.Small, c, q.Feedback, 2))
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, ws...)
	})
	call := m.Stop()
	r := image.Rectangle{Max: d.Size}
	rr := gtx.Dp(theme.RadiusCard)
	paint.FillShape(gtx.Ops, theme.Mix(th.Sidebar, th.Yellow, 0.4), clip.UniformRRect(r, rr).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, theme.Mix(th.Sidebar, th.Yellow, 0.07), clip.UniformRRect(r.Inset(1), rr-1).Op(gtx.Ops))
	call.Add(gtx.Ops)
	return d
}

// optionLook is how an answer button draws: an approval's Allow as the
// primary action with its y key, Deny as a danger one with d, the rest
// as plain buttons.
func optionLook(o crew.Option) (kit.Kind, string) {
	switch {
	case o.Approval && o.Allow:
		return kit.Primary, "y"
	case o.Approval:
		return kit.Danger, "d"
	}
	return kit.Secondary, ""
}

// crossIcon is a close ×, size px square, in c.
func crossIcon(gtx layout.Context, c color.NRGBA, size int) { sidebar.Icon(gtx, "x", size, c) }

// closeInspector drops the selection, which closes the inspector.
func (v *View) closeInspector() {
	v.Selected, v.insp.pick, v.insp.open, v.tri.zoom = "", "", false, 0
}

// posts lists messages, newest first, "None yet" for none.
func posts(gtx layout.Context, th *theme.Theme, ms []Post) layout.Dimensions {
	if len(ms) == 0 {
		return txt(th, th.UIFont, theme.Small, th.TextQuiet, "None yet", 1)(gtx)
	}
	var ws []layout.FlexChild
	for i, m := range ms {
		ws = append(ws, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			top := unit.Dp(0)
			if i > 0 {
				top = 8
			}
			return layout.Inset{Top: top}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{}.Layout(gtx,
							layout.Flexed(1, txt(th, mono(th), theme.Small, th.Muted, m.From+" → "+m.To, 1)),
							layout.Rigid(txt(th, mono(th), theme.Small, th.TextQuiet, m.At.Local().Format("15:04"), 1)),
						)
					}),
					layout.Rigid(txt(th, th.UIFont, theme.Small, th.Fg, cmpStr(m.Text, "(no text)"), 3)),
				)
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, ws...)
}

// facts is the key-value block: Driver, Why, Before, Branch, Lands.
func facts(gtx layout.Context, th *theme.Theme, kv [][2]string) layout.Dimensions {
	var ws []layout.FlexChild
	for i, p := range kv {
		ws = append(ws, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			top := unit.Dp(0)
			if i > 0 {
				top = 5
			}
			f := th.UIFont
			if p[0] == "Branch" || p[0] == "Spec" {
				f = mono(th)
			}
			return layout.Inset{Top: top}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Dp(64)
						return txt(th, th.UIFont, theme.Small, th.TextQuiet, p[0], 1)(gtx)
					}),
					layout.Flexed(1, txt(th, f, theme.Small, th.Fg, p[1], 3)),
				)
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, ws...)
}

func section(th *theme.Theme, s string) layout.Widget {
	return txt(th, th.UIFont, theme.Small, th.TextQuiet, s, 1)
}

// wrap lays n widgets left to right, wrapping to a new row, gap dp apart.
func wrap(gtx layout.Context, gap unit.Dp, n int, w func(gtx layout.Context, i int) layout.Dimensions) layout.Dimensions {
	g, maxW := gtx.Dp(gap), gtx.Constraints.Max.X
	x, y, rowH := 0, 0, 0
	for i := range n {
		m := op.Record(gtx.Ops)
		c := gtx
		c.Constraints.Min = image.Point{}
		d := w(c, i)
		call := m.Stop()
		if x > 0 && x+d.Size.X > maxW {
			x, y, rowH = 0, y+rowH+g, 0
		}
		o := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		x += d.Size.X + g
		rowH = max(rowH, d.Size.Y)
	}
	return layout.Dimensions{Size: image.Pt(maxW, y+rowH)}
}

// txt is a label of at most lines lines.
func txt(th *theme.Theme, f font.Font, size theme.Step, c color.NRGBA, s string, lines int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		m := op.Record(gtx.Ops)
		paint.ColorOp{Color: c}.Add(gtx.Ops)
		col := m.Stop()
		gtx.Constraints.Min.Y = 0
		return widget.Label{MaxLines: lines}.Layout(gtx, th.Shaper, f, th.Sp(size), s, col)
	}
}

func cmpStr(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}
