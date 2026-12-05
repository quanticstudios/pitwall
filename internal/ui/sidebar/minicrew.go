package sidebar

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// LaneColor is the mark color of a Crew lane in state st, its worker in
// WorkRail group g: amber waits on you, red is stuck, blue moves, purple
// has a PR open, green merged, soft green done, muted idle.
func LaneColor(th *theme.Theme, st model.LaneState, g model.WorkGroup) color.NRGBA {
	switch st {
	case model.LanePROpen:
		return th.Purple
	case model.LaneMerged:
		return th.Green
	case model.LaneDone:
		return th.StateDone
	case model.LaneIdle:
		return th.Muted
	case model.LaneFailed:
		return th.Red
	case model.LaneNeedsYou:
		return th.Yellow
	}
	switch g {
	case model.WorkNeedsYou:
		return th.Yellow
	case model.WorkBlocked:
		return th.Red
	case model.WorkMoving:
		return th.Blue
	}
	return th.Muted
}

// LaneSegment fills r, a Crew lane segment in state st, over bg with
// corner radius rad: CI is a blue hatch, the rest a flat tint.
func LaneSegment(gtx layout.Context, th *theme.Theme, r image.Rectangle, rad int, bg color.NRGBA, st model.LaneState) {
	if r.Empty() {
		return
	}
	if st == model.LaneCI {
		cl := clip.UniformRRect(r, rad).Push(gtx.Ops)
		paint.FillShape(gtx.Ops, theme.Mix(bg, th.Blue, 0.30), clip.Rect(r).Op())
		pitch := max(gtx.Dp(6), 4)
		var p clip.Path
		p.Begin(gtx.Ops)
		h := r.Dy()
		for x := r.Min.X - h; x < r.Max.X+h; x += pitch {
			p.MoveTo(f32.Pt(float32(x), float32(r.Max.Y)))
			p.LineTo(f32.Pt(float32(x+h), float32(r.Min.Y)))
		}
		paint.FillShape(gtx.Ops, theme.Mix(bg, th.Blue, 0.75), clip.Stroke{Path: p.End(), Width: float32(gtx.Dp(2.5))}.Op())
		cl.Pop()
		return
	}
	var col color.NRGBA
	switch st {
	case model.LaneWorking:
		col = theme.Mix(bg, th.Blue, 0.55)
	case model.LanePROpen:
		col = theme.Mix(bg, th.Purple, 0.60)
	case model.LaneNeedsYou:
		col = theme.Mix(bg, th.Yellow, 0.80)
	case model.LaneFailed:
		col = theme.Mix(bg, th.Red, 0.70)
	case model.LaneDone:
		col = theme.Mix(bg, th.Green, 0.55)
	case model.LaneMerged:
		col = th.Green
	default:
		col = theme.Mix(bg, th.Muted, 0.45)
	}
	paint.FillShape(gtx.Ops, col, clip.UniformRRect(r, rad).Op(gtx.Ops))
}

// LaneTrack draws a Crew lane's time track in r over bg: segs, placed by
// their fractions of its width, a green tick at mergedPos when merged,
// and the now line at its right end, reaching nowOut past r above and
// below.
func LaneTrack(gtx layout.Context, th *theme.Theme, r image.Rectangle, bg color.NRGBA, segs []crew.Seg, mergedPos float32, merged bool, nowOut unit.Dp) {
	tw := r.Dx()
	if tw <= 0 {
		return
	}
	rad := gtx.Dp(3)
	minW, tickW := max(1, gtx.Dp(3)), max(1, gtx.Dp(2))
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(r, rad).Op(gtx.Ops))
	for _, seg := range segs {
		x0 := int(math.Round(float64(seg.Start) * float64(tw)))
		x1 := int(math.Round(float64(seg.End) * float64(tw)))
		if x1-x0 < minW {
			x1 = min(tw, x0+minW)
			x0 = max(0, x1-minW)
		}
		LaneSegment(gtx, th, image.Rect(r.Min.X+x0, r.Min.Y, r.Min.X+x1, r.Max.Y), rad, bg, seg.State)
	}
	if merged {
		tx := max(0, min(tw-tickW, int(math.Round(float64(mergedPos)*float64(tw)))-tickW))
		tr := image.Rect(r.Min.X+tx, r.Min.Y-gtx.Dp(3), r.Min.X+tx+tickW, r.Max.Y+gtx.Dp(3))
		paint.FillShape(gtx.Ops, th.Green, clip.UniformRRect(tr, gtx.Dp(1)).Op(gtx.Ops))
	}
	nowW, out := max(1, gtx.Dp(1)), gtx.Dp(nowOut)
	nr := image.Rect(r.Max.X-nowW, r.Min.Y-out, r.Max.X, r.Max.Y+out)
	paint.FillShape(gtx.Ops, theme.Mix(th.Bg, th.Fg, 0.35), clip.Rect(nr).Op())
}

// crewOf is tab ws's crew for its hover card: a lane per child tab, then
// per subagent in feed (nil for none). Nil when it started no tabs.
func crewOf(st *model.State, ws model.Workspace, feed *flow.Feed, now time.Time) []crew.Item {
	rows := st.WorkRail(ws.ID, nil)
	if len(rows) == 0 {
		return nil
	}
	workers := make([]crew.Worker, 0, len(rows))
	for _, r := range rows {
		w := st.Workspace(r.ID)
		if w == nil {
			continue
		}
		started := w.Lane.Start
		if started.IsZero() {
			started = w.UpdatedAt
		}
		workers = append(workers, crew.Worker{Worker: r, State: st.WorkerLaneState(*w), History: st.WorkerHistory[w.ID], StartedAt: started})
	}
	return crew.BuildItems(workers, feed, now)
}

// crewTitle is the mini crew's heading: "Crew · 3 workers, 1 subagent".
func crewTitle(items []crew.Item) string {
	w, s := crew.SplitSections(items)
	out := fmt.Sprintf("Crew · %d %s", len(w), plural(len(w), "worker", "workers"))
	if len(s) > 0 {
		out += fmt.Sprintf(", %d %s", len(s), plural(len(s), "subagent", "subagents"))
	}
	return out
}

// miniLaneH is a mini lane's height.
const miniLaneH unit.Dp = 20

// miniLaneLabel is a mini lane's name column, its mark included.
const miniLaneLabel unit.Dp = 124

// drawMiniCrew draws one 20dp lane per item in the width, on a shared time
// axis ending now: the agent's mark (agentOf, "" for a subagent's dot),
// its name and a track as Crew draws it. It returns the size.
func drawMiniCrew(gtx layout.Context, th *theme.Theme, bg color.NRGBA, items []crew.Item, agentOf func(crew.Item) model.Provider, now time.Time) layout.Dimensions {
	return drawMiniCrewFaces(gtx, th, bg, items, agentOf, nil, nil, now)
}

func drawMiniCrewFaces(gtx layout.Context, th *theme.Theme, bg color.NRGBA, items []crew.Item, agentOf func(crew.Item) model.Provider, faces *FaceCache, faceOf func(crew.Item) (*model.AgentFace, string), now time.Time) layout.Dimensions {
	w, h := gtx.Constraints.Max.X, gtx.Dp(miniLaneH)
	span, _ := crew.AxisSpan(crew.AxisEarliest(items, now), now)
	axisStart := now.Add(-span)
	lw, mark := min(gtx.Dp(miniLaneLabel), w/2), gtx.Dp(12)
	trackH := gtx.Dp(8)
	trackBg := theme.Mix(bg, th.Fg, 0.06)
	for i, it := range items {
		o := op.Offset(image.Pt(0, i*h)).Push(gtx.Ops)
		var face *model.AgentFace
		var host string
		if faceOf != nil {
			face, host = faceOf(it)
		}
		a := agentOf(it)
		if face != nil {
			d := gtx.Dp(Face16)
			mo := op.Offset(image.Pt((mark-d)/2, (h-d)/2)).Push(gtx.Ops)
			DrawFace(gtx, th, faces, host, *face, a, d, bg, 1)
			mo.Pop()
		} else {
			mo := op.Offset(image.Pt(0, (h-mark)/2)).Push(gtx.Ops)
			if a != "" {
				AgentMark(gtx, a, mark, th.Fg)
			} else if it.State == model.LaneDone {
				drawIcon(gtx, icCircleCheck, gtx.Dp(11), th.Readable(th.StateDone, bg), 0)
			} else {
				d := gtx.Dp(6)
				paint.FillShape(gtx.Ops, LaneColor(th, it.State, it.Group), clip.Ellipse{Min: image.Pt((mark-d)/2, (mark-d)/2), Max: image.Pt((mark+d)/2, (mark+d)/2)}.Op(gtx.Ops))
			}
			mo.Pop()
		}
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(lw-mark-gtx.Dp(14), h)}
		m := op.Record(gtx.Ops)
		col := theme.Mix(bg, th.Fg, 0.85)
		if it.State == model.LaneNeedsYou {
			col = th.Readable(th.Yellow, bg)
		}
		ld := label(g, th, th.UIFont, th.Sp(theme.Small), col, it.Name)
		call := m.Stop()
		lo := op.Offset(image.Pt(mark+gtx.Dp(6), (h-ld.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		lo.Pop()
		segs, mergedPos, merged := crew.BuildSegments(it.History, it.State, it.Start, axisStart, now)
		ty := (h - trackH) / 2
		LaneTrack(gtx, th, image.Rect(lw, ty, w, ty+trackH), trackBg, segs, mergedPos, merged, 3)
		o.Pop()
	}
	return layout.Dimensions{Size: image.Pt(w, len(items)*h)}
}

// DrawMiniCrewFaces draws mini crew lanes with named-agent faces where present.
func DrawMiniCrewFaces(gtx layout.Context, th *theme.Theme, bg color.NRGBA, items []crew.Item, agentOf func(crew.Item) model.Provider, faces *FaceCache, faceOf func(crew.Item) (*model.AgentFace, string), now time.Time) layout.Dimensions {
	return drawMiniCrewFaces(gtx, th, bg, items, agentOf, faces, faceOf, now)
}

// DrawMiniCrew draws items as the hover card's mini lanes, for cards
// outside the sidebar such as the fleet map's.
func DrawMiniCrew(gtx layout.Context, th *theme.Theme, bg color.NRGBA, items []crew.Item, agentOf func(crew.Item) model.Provider, now time.Time) layout.Dimensions {
	return drawMiniCrew(gtx, th, bg, items, agentOf, now)
}

// MiniLaneH is a mini crew lane's height.
const MiniLaneH = miniLaneH
