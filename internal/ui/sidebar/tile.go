package sidebar

import (
	"image"
	"image/color"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Quiet Rail tiles: normal, live and finished tabs sit flat on the sidebar;
// only active/selected tabs and blocked/plan/error action cards take a tinted
// surface and 1dp inset ring. Its state sits in a right column under the time:
// a 6dp dot and a word.

// tileGap is the space between two tiles.
const tileGap unit.Dp = 4

// finished reports whether a's tab reads as finished or idle: nil, Done or
// Parked. Its title dims while staying flat on the sidebar.
func finished(a *model.Activity) bool {
	return a == nil || a.State == model.StateCompleted || a.State == model.StateParked
}

// seenDone reports whether a, the state of row id (a tab or an agent pane),
// is a finished turn the user has looked at. Its row shows no state: Done
// and PR open are news, and that is over; the PR chip stays. A turn that
// resumes by itself still says when.
func (v *view) seenDone(id string, a *model.Activity) bool {
	return (a.State == model.StateCompleted || a.State == model.StatePROpen) && !a.Unseen && v.unseen[id] == nil && a.Resumes.IsZero()
}

// cardAccent returns the accent color of an elevated action card (Error,
// PendingApproval, AwaitingInput, PlanReady) and true, or false for flat rows.
func cardAccent(th *theme.Theme, a *model.Activity) (color.NRGBA, bool) {
	if a == nil {
		return color.NRGBA{}, false
	}
	switch a.State {
	case model.StateError:
		return th.Red, true
	case model.StatePendingApproval, model.StateAwaitingInput:
		return th.Yellow, true
	case model.StatePlanReady:
		return th.Purple, true
	}
	if model.Tier(a) == model.TierAttention {
		return th.Yellow, true
	}
	return color.NRGBA{}, false
}

// tileStyle is a tab tile's fill, the sidebar's for flat rows. Action cards
// outrank selection; normal live, finished and idle rows sit flat on Sidebar.
func tileStyle(th *theme.Theme, a *model.Activity, selected bool) color.NRGBA {
	if col, ok := cardAccent(th, a); ok {
		return theme.Mix(th.Sidebar, col, 0.10)
	}
	if selected {
		return theme.Mix(th.Sidebar, th.Primary, 0.13)
	}
	return th.Sidebar
}

// tileRing is a tab tile's 1dp inset ring color, or zero for flat rows.
func tileRing(th *theme.Theme, a *model.Activity, selected bool) color.NRGBA {
	if col, ok := cardAccent(th, a); ok {
		return theme.Mix(th.Sidebar, col, 0.24)
	}
	if selected {
		return theme.Mix(th.Sidebar, th.Primary, 0.28)
	}
	return color.NRGBA{}
}

// tileHairline is the 1dp divider inside an action card of fill.
func tileHairline(th *theme.Theme, fill color.NRGBA) color.NRGBA {
	return theme.Mix(fill, th.Fg, 0.07)
}

// drawerFill is the slightly deeper tint of an action card's internal drawer.
func drawerFill(th *theme.Theme, base color.NRGBA) color.NRGBA {
	if !th.IsLight() {
		return theme.Mix(base, color.NRGBA{A: 0xff}, 0.18)
	}
	return theme.Mix(base, th.Fg, 0.03)
}

// tileHover is a tile's fill under the pointer.
func tileHover(th *theme.Theme, fill color.NRGBA) color.NRGBA {
	return theme.Mix(fill, th.Fg, 0.04)
}

// titleStyle is a tab title's color and weight: dimmer and lighter once
// finished.
func titleStyle(th *theme.Theme, a *model.Activity) (color.NRGBA, bool) {
	if finished(a) {
		return theme.Mix(th.Fg, th.Muted, 0.56), false
	}
	return th.Fg, true
}

// stateMark is what the right column's line 2 says of an activity.
type stateMark struct {
	word   string      // the state, or the program a shell runs
	dot    color.NRGBA // the state's color; Muted for a ring
	loud   bool        // the word takes the dot's color; else Muted
	ring   bool        // the dot is a ring: Background, Watching
	pulses bool        // the dot pulses: Working, Connecting
}

// markOf is a's stateMark.
func markOf(th *theme.Theme, a model.Activity) stateMark {
	m := stateMark{word: PillText(a), dot: StateColor(th, a.State), pulses: model.Pulses(&a)}
	switch a.State {
	case model.StateWorking:
		m.loud, m.ring = !a.Background, a.Background
	case model.StateConnecting, model.StatePendingApproval, model.StateAwaitingInput, model.StateError:
		m.loud = true
	case model.StateWatching:
		m.ring = true
	}
	if m.ring {
		m.dot = th.Muted // why: blue means mid-turn; a ring's tab waits at its prompt while something it started runs
	}
	return m
}

// whyLine is the line a tab that needs the user adds for the reason, in
// its state's color: "" for none.
func whyLine(a *model.Activity) string {
	if model.Tier(a) != model.TierAttention && (a == nil || a.State != model.StatePlanReady) {
		return ""
	}
	return firstLine(a.Detail)
}

// stateDot draws m's 6dp dot on base, t seconds into its pulse.
func stateDot(gtx layout.Context, m stateMark, base color.NRGBA, t float64) layout.Dimensions {
	d := gtx.Dp(6)
	col := m.dot
	if m.pulses {
		col = theme.Mix(base, col, pulse(t))
	}
	if m.ring {
		w := max(gtx.Dp(1.5), 1)
		path := clip.Ellipse{Min: image.Pt(0, 0), Max: image.Pt(d, d)}.Path(gtx.Ops)
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: path, Width: float32(w)}.Op())
	} else {
		paint.FillShape(gtx.Ops, col, clip.Ellipse{Max: image.Pt(d, d)}.Op(gtx.Ops))
	}
	return layout.Dimensions{Size: image.Pt(d, d)}
}

// stateWord draws m's dot then its word, 5dp apart, h high.
func stateWord(gtx layout.Context, th *theme.Theme, m stateMark, base color.NRGBA, h int, t float64) layout.Dimensions {
	col := th.Readable(th.Muted, base)
	if m.loud {
		col = th.Readable(m.dot, base)
	}
	gtx.Constraints.Min = image.Point{}
	return hrowFit(gtx, h, gtx.Dp(5),
		item{w: func(gtx layout.Context) layout.Dimensions { return stateDot(gtx, m, base, t) }},
		item{w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, medium(th.UIFont), th.Sp(theme.Caption), col, m.word)
		}})
}

// tileRadius is a tile's corner radius.
const tileRadius unit.Dp = 8

// drawTile paints a tile's fill in rect, unless it is the sidebar's.
func drawTile(gtx layout.Context, th *theme.Theme, rect image.Rectangle, fill color.NRGBA) {
	if fill != th.Sidebar {
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, gtx.Dp(tileRadius)).Op(gtx.Ops))
	}
}

// drawTileRing paints a 1dp inset ring around rect with radius r when ring is set.
func drawTileRing(gtx layout.Context, rect image.Rectangle, r int, ring color.NRGBA) {
	if ring.A != 0 {
		kit.Border(gtx, rect, r, max(gtx.Dp(1), 1), ring)
	}
}

// subsTop and subsBottom are the space kept above and below a tab's sub-rows.
func subsTop(gtx layout.Context) int    { return gtx.Dp(2) }
func subsBottom(gtx layout.Context) int { return gtx.Dp(4) }
