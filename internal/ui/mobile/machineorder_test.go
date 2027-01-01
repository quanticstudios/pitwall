package mobile

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/phone"
)

// TestMachinesDragReorders: a touch on a row's grip drags the machine, not
// the list, to another place, and the order is saved and shown.
func TestMachinesDragReorders(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalMachinesScrollApp(Theme(), now)
	a.dir, a.w, a.ui = t.TempDir(), new(app.Window), make(chan func(), 16)
	for i := range a.fleet.Machines {
		m := &a.fleet.Machines[i]
		m.Token = "tok" // one without a token is not loaded back
		a.links[m.ID].conn = new(phone.Conn)
	}
	order := func(ms []phone.Machine) string {
		var ids []string
		for _, m := range ms {
			ids = append(ids, m.ID)
		}
		return strings.Join(ids, " ")
	}
	var r input.Router
	runShellFrame(a, &r, now)
	grip := func(name string) f32.Point {
		t.Helper()
		for _, n := range r.AppendSemantics(nil) {
			if n.Desc.Label == "Drag to reorder "+name {
				b := n.Desc.Bounds
				if b.Dx() < int(minTap) || b.Dy() < int(minTap) {
					t.Errorf("the grip of %s is %v, under %vdp", name, b.Size(), minTap)
				}
				return f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
			}
		}
		t.Fatalf("no grip for %s", name)
		return f32.Point{}
	}
	// touch presses at p and moves dy in steps, then ends with kind.
	touch := func(p f32.Point, dy float32, kind pointer.Kind) {
		ev := func(k pointer.Kind, y float32) {
			r.Queue(pointer.Event{Kind: k, Source: pointer.Touch, PointerID: 1, Position: f32.Pt(p.X, p.Y+y)})
			runShellFrame(a, &r, now)
		}
		ev(pointer.Press, 0)
		for i := range 10 {
			ev(pointer.Move, dy*float32(i+1)/10)
		}
		ev(kind, dy)
	}

	h := float32(a.mach.rowH)
	touch(grip("desktop"), 2*h, pointer.Release)
	const want = "b l d m g w ci"
	if got := order(a.fleet.Machines); got != want {
		t.Fatalf("order after the drag = %q, want %q", got, want)
	}
	if saved, err := phone.LoadMachines(a.dir); err != nil || order(saved) != want {
		t.Fatalf("saved %q, err %v, want %q", order(saved), err, want)
	}
	if p := a.mach.list.Position; p.First != 0 || p.Offset != 0 {
		t.Errorf("the drag scrolled the list to %+v", p)
	}
	if a.mach.expanded != "" {
		t.Errorf("the drag opened %q", a.mach.expanded)
	}

	// Past the end stops at the end; a canceled drag changes nothing.
	touch(grip("box"), 40*h, pointer.Release)
	const last = "l d m g w ci b"
	if got := order(a.fleet.Machines); got != last {
		t.Fatalf("order after a long drag = %q, want %q", got, last)
	}
	touch(grip("laptop"), 2*h, pointer.Cancel)
	if got := order(a.fleet.Machines); got != last || a.mach.drag != "" {
		t.Fatalf("a canceled drag left %q, held %q", got, a.mach.drag)
	}

	touch(grip("laptop"), h, pointer.Release) // the grip still works after it
	if got := order(a.fleet.Machines); got != "d l m g w ci b" {
		t.Fatalf("order after a drag that followed a cancel = %q", got)
	}

	// An open row hides the grips.
	a.mach.rows["d"].Click()
	runShellFrame(a, &r, now)
	for _, n := range r.AppendSemantics(nil) {
		if strings.HasPrefix(n.Desc.Label, "Drag to reorder") && n.Desc.Bounds != (image.Rectangle{}) {
			t.Fatalf("an open row kept %q", n.Desc.Label)
		}
	}
}
