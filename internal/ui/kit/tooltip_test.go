package kit

import (
	"image"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestTooltipDelay: the tip shows only after the pointer rests
// TooltipDelay on the widget, and goes when it leaves or presses, while
// the widget under it still gets its click.
func TestTooltipDelay(t *testing.T) {
	var tip Tooltip
	var btn widget.Clickable
	var r input.Router
	var ops op.Ops
	t0 := time.Unix(1e9, 0)
	clicks := 0
	frame := func(at time.Duration) {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(400, 300)), Now: t0.Add(at)}
		clicks += len(clickedAll(gtx, &btn))
		tip.Layout(gtx, theme.Dark(), "Close tab", func(gtx layout.Context) layout.Dimensions {
			return Button(gtx, theme.Dark(), &btn, Secondary, Medium, "x")
		})
		r.Frame(&ops)
	}
	frame(0)
	r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(5, 5), Source: pointer.Mouse})
	frame(0)
	frame(TooltipDelay - time.Millisecond)
	if tip.shown {
		t.Fatal("the tip showed before the delay")
	}
	frame(TooltipDelay)
	if !tip.shown {
		t.Fatal("the tip did not show after the delay")
	}
	r.Queue(pointer.Event{Kind: pointer.Press, Position: f32.Pt(5, 5), Buttons: pointer.ButtonPrimary, Source: pointer.Mouse},
		pointer.Event{Kind: pointer.Release, Position: f32.Pt(5, 5), Source: pointer.Mouse})
	frame(TooltipDelay + time.Millisecond)
	frame(2 * TooltipDelay)
	if tip.shown {
		t.Fatal("the tip stayed after a press")
	}
	if clicks != 1 {
		t.Fatalf("the button under the tip clicked %d times, want 1", clicks)
	}
	r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(390, 290), Source: pointer.Mouse})
	frame(3 * TooltipDelay)
	if tip.in || tip.shown {
		t.Fatal("the tip stayed armed after the pointer left")
	}
}

func clickedAll(gtx layout.Context, c *widget.Clickable) []struct{} {
	var n []struct{}
	for c.Clicked(gtx) {
		n = append(n, struct{}{})
	}
	return n
}
