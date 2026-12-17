package chatin

import (
	"image"
	"image/color"
	"time"

	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// icCopy is Lucide's copy icon path, for the model menu's Copy branch footer button.
const icCopy = "M10 8h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-8a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2zM16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"

// copiedFor is how long a copy button shows its check.
const copiedFor = 1500 * time.Millisecond

// branchChip is the composer's Copy branch action: a click copies it.
type branchChip struct {
	b      widget.Clickable
	copied time.Time // when a click copied it
}

// branchEvents copies the branch on a click.
func (c *Composer) branchEvents(gtx layout.Context, env Env) {
	if c.branch.b.Clicked(gtx) && env.Branch != "" && env.Copy != nil {
		env.Copy(env.Branch)
		c.branch.copied = gtx.Now
	}
}

// Copied reports whether a copy made at at still shows its check at now.
func Copied(at, now time.Time) bool { return !at.IsZero() && now.Sub(at) < copiedFor }

// branchFooterBtn is the Copy branch button at the right end of the model
// menu's footer, nothing outside a repo: a copy icon (or check for copiedFor
// after a click) and the branch name in muted monospace.
func (c *Composer) branchFooterBtn(gtx layout.Context, th *theme.Theme, env Env, footBg color.NRGBA) layout.Dimensions {
	if env.Branch == "" {
		return layout.Dimensions{}
	}
	copied := Copied(c.branch.copied, gtx.Now)
	iconCol := th.Muted
	if copied {
		iconCol = th.Readable(th.Primary, footBg)
		gtx.Execute(op.InvalidateCmd{At: c.branch.copied.Add(copiedFor)})
	}
	gtx.Constraints.Min = image.Point{}
	return kit.Clickable(gtx, &c.branch.b, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Copy branch " + env.Branch).Add(gtx.Ops)
		h, pad, gap := gtx.Dp(26), gtx.Dp(theme.SpaceS), gtx.Dp(6)
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(max(0, gtx.Constraints.Max.X-2*pad), h)}
		rd := row(g, gap, h,
			func(gtx layout.Context) layout.Dimensions {
				is := gtx.Dp(12)
				if copied {
					return sidebar.Icon(gtx, "check", is, iconCol)
				}
				return sidebar.IconPath(gtx, icCopy, is, iconCol)
			},
			func(gtx layout.Context) layout.Dimensions {
				return text(gtx, th, th.MonoFont, th.Sp(theme.Small), th.Muted, env.Branch)
			})
		call := m.Stop()
		size := image.Pt(min(gtx.Constraints.Max.X, rd.Size.X+2*pad), h)
		rect := image.Rectangle{Max: size}
		r := gtx.Dp(theme.RadiusControl)
		if gtx.Focused(&c.branch.b) {
			kit.FocusRing(gtx, th, rect, r)
		}
		switch {
		case c.branch.b.Pressed():
			paint.FillShape(gtx.Ops, th.Pressed, clip.UniformRRect(rect, r).Op(gtx.Ops))
		case c.branch.b.Hovered():
			paint.FillShape(gtx.Ops, th.HoverElevated, clip.UniformRRect(rect, r).Op(gtx.Ops))
		}
		o := op.Offset(image.Pt(pad, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		defer clip.Rect(rect).Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: size}
	})
}
