package kit

import (
	"image"
	"image/color"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestButtonStates presses and releases a button: the press moves the
// label 1dp down and the release clicks; a disabled button takes neither.
func TestButtonStates(t *testing.T) {
	th := theme.Dark()
	for _, k := range []Kind{Primary, Secondary, Ghost, Danger, Primary.Disabled(), Danger.When(false)} {
		var c widget.Clickable
		var r input.Router
		var ops op.Ops
		var last look
		clicked := false
		frame := func() {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2},
				Constraints: layout.Exact(image.Pt(400, 100)), Now: time.Now()}
			clicked = clicked || c.Clicked(gtx)
			last = lookOf(gtx, th, &c, k)
			Button(gtx, th, &c, k, Medium, "Install")
			r.Frame(&ops)
		}
		live := k&off == 0
		p := f32.Pt(10, 10)
		frame()
		r.Queue(pointer.Event{Kind: pointer.Move, Position: p, Source: pointer.Mouse})
		frame()
		r.Queue(pointer.Event{Kind: pointer.Press, Position: p, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse})
		frame()
		frame()
		if want := map[bool]int{true: 2, false: 0}[live]; last.dy != want {
			t.Errorf("kind %d pressed: label offset %d, want %d", k, last.dy, want)
		}
		r.Queue(pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse})
		frame()
		frame()
		if clicked != live {
			t.Errorf("kind %d: clicked %v, want %v", k, clicked, live)
		}
		if last.dy != 0 {
			t.Errorf("kind %d released: label offset %d", k, last.dy)
		}
	}
}

func TestButtonColors(t *testing.T) {
	th := theme.Dark()
	var c widget.Clickable
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	if l := lookOf(gtx, th, &c, Danger); l.fg != th.OnDanger || l.fill != th.Red {
		t.Errorf("danger: %+v", l)
	}
	if l := lookOf(gtx, th, &c, Ghost); l.ring.A != 0 || l.fg != th.Muted {
		t.Errorf("ghost at rest: %+v", l)
	}
	if l := lookOf(gtx, th, &c, Primary.Disabled()); l.live {
		t.Error("a disabled button is live")
	}
}

// TestButtonSemantics: a button, enabled or not, reads to a screen reader
// as a Button with its label, and an icon button with its tip.
func TestButtonSemantics(t *testing.T) {
	th := theme.Dark()
	for _, k := range []Kind{Primary, Secondary.Disabled()} {
		var c, ic widget.Clickable
		var r input.Router
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(400, 100))}
		Button(gtx, th, &c, k, Medium, "Install")
		op.Offset(image.Pt(0, 50)).Add(gtx.Ops)
		IconButtonTip(gtx, th, &ic, k, Medium, "Close", func(layout.Context, color.NRGBA, int) {})
		r.Frame(&ops)
		found := map[string]bool{}
		for _, n := range r.AppendSemantics(nil) {
			if n.Desc.Class == semantic.Button {
				found[n.Desc.Label] = true
				if n.Desc.Disabled == (k&off == 0) {
					t.Errorf("kind %d %q: disabled %v", k, n.Desc.Label, n.Desc.Disabled)
				}
			}
		}
		if !found["Install"] || !found["Close"] {
			t.Errorf("kind %d: buttons read %v, want Install and Close", k, found)
		}
	}
}

// TestButtonHoverEases: a hovered button's fill eases to the hover color
// over anim.Hover instead of jumping to it.
func TestButtonHoverEases(t *testing.T) {
	th := theme.Dark()
	var c widget.Clickable
	t0 := time.Unix(1e9, 0)
	gtx := layout.Context{Ops: new(op.Ops), Now: t0}
	rest := lookOf(gtx, th, &c, Secondary)
	eased(gtx, &c, rest)
	hot := rest
	hot.fill = th.Hover
	gtx.Now = t0.Add(time.Millisecond)
	if start := eased(gtx, &c, hot); start.fill != rest.fill {
		t.Fatalf("the hover's first frame jumped to %v", start.fill)
	}
	gtx.Now = gtx.Now.Add(anim.Hover / 4)
	if mid := eased(gtx, &c, hot); mid.fill == hot.fill || mid.fill == rest.fill {
		t.Fatalf("a quarter into the hover the fill is %v; want between %v and %v", mid.fill, rest.fill, hot.fill)
	}
	gtx.Now = t0.Add(time.Second)
	if end := eased(gtx, &c, hot); end.fill != hot.fill {
		t.Fatalf("after the hover the fill is %v, want %v", end.fill, hot.fill)
	}
}
