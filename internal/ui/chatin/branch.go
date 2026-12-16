package chatin

import (
	"image"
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

// branchRow is the Copy branch row inside the model menu, nothing outside a
// repo: the branch icon (or check for copiedFor after a click), "Copy branch",
// and the branch name right-aligned in muted monospace.
func (c *Composer) branchRow(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	if env.Branch == "" {
		return layout.Dimensions{}
	}
	icon, iconCol := "git-branch", th.Muted
	if Copied(c.branch.copied, gtx.Now) {
		icon = "check"
		iconCol = th.Readable(th.Primary, th.SurfaceElevated)
		gtx.Execute(op.InvalidateCmd{At: c.branch.copied.Add(copiedFor)})
	}
	return kit.Clickable(gtx, &c.branch.b, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Copy branch " + env.Branch).Add(gtx.Ops)
		h, pad := gtx.Dp(28), gtx.Dp(theme.SpaceS)
		w := gtx.Constraints.Max.X
		rect := image.Rectangle{Max: image.Pt(w, h)}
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
		lm := op.Record(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Constraints{Max: image.Pt(max(0, w-2*pad), h)}
		ld := row(lg, gtx.Dp(theme.SpaceS), h,
			func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, icon, gtx.Dp(14), iconCol) },
			func(gtx layout.Context) layout.Dimensions {
				return text(gtx, th, th.UIFont, th.Sp(theme.Body), th.Fg, "Copy branch")
			})
		lcall := lm.Stop()
		o := op.Offset(image.Pt(pad, 0)).Push(gtx.Ops)
		lcall.Add(gtx.Ops)
		o.Pop()
		if rem := w - 2*pad - ld.Size.X - gtx.Dp(theme.SpaceS); rem > 0 {
			rm := op.Record(gtx.Ops)
			rg := gtx
			rg.Constraints = layout.Constraints{Max: image.Pt(rem, h)}
			rd := text(rg, th, th.MonoFont, th.Sp(theme.Small), th.Muted, env.Branch)
			rcall := rm.Stop()
			o := op.Offset(image.Pt(w-pad-rd.Size.X, (h-rd.Size.Y)/2)).Push(gtx.Ops)
			rcall.Add(gtx.Ops)
			o.Pop()
		}
		defer clip.Rect(rect).Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: rect.Max}
	})
}
