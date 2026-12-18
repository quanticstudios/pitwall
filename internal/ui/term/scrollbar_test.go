package term

import (
	"image"
	"os"
	"path/filepath"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/vt"
)

func TestBarGeom(t *testing.T) {
	size := image.Pt(400, 302)
	// A track of 298 between 2px insets; 100 rows of 200 lines make the
	// thumb half of it: at the top 100 lines back, at the bottom 1 back.
	for _, tc := range []struct{ off, top int }{{100, 2}, {50, 76}, {1, 149}} {
		if _, th := barGeom(size, tc.off, 100, 100, 2, 6, 24); th != image.Rect(392, tc.top, 398, tc.top+149) {
			t.Errorf("off %d: thumb %v, want its top at %d", tc.off, th, tc.top)
		}
	}
	b := scrollBar{most: 100}
	b.track, b.thumb = barGeom(size, 40, 100, 100, 2, 6, 24)
	for _, off := range []int{0, 40, 99, 100} {
		_, th := barGeom(size, off, 100, 100, 2, 6, 24)
		if got := b.offsetAt(th.Min.Y); got != off {
			t.Errorf("offsetAt(thumb top for %d) = %d", off, got)
		}
	}
}

// TestScrollbarPointer drives the scrollbar through the router: a click on
// the track jumps there, a drag on the thumb moves by what it covers, the
// pill jumps to the live screen, and while the program owns the mouse none
// of it reaches the program.
func TestScrollbarPointer(t *testing.T) {
	p := newPane(t)
	g := grid("a", "b", "c", "d", "e")
	m := vt.Modes{Mouse: vt.MouseNormal}
	frame := func(evs ...pointer.Event) (int, string) {
		p.v.SetScroll(50, 100, 1000)
		in := ""
		for _, e := range evs {
			e.Source = pointer.Mouse
			in += p.frameModes(g, m, e)
		}
		in += p.frameModes(g, m)
		return p.v.ScrollDelta(), in
	}
	frame()
	b := p.v.bar
	if b.hit.Empty() || b.pill.Empty() {
		t.Fatalf("scrolled back: bar %v, pill %v", b.hit, b.pill)
	}
	x := float32(b.thumb.Min.X + 2)
	// The track's top: back to the oldest line.
	d, in := frame(
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: f32.Pt(x, float32(b.track.Min.Y))},
		pointer.Event{Kind: pointer.Release, Position: f32.Pt(x, float32(b.track.Min.Y))},
	)
	if d != 50 || in != "" {
		t.Errorf("click on the track's top: scrolled %d, program got %q", d, in)
	}
	// Grab the thumb mid-way and drag it down by its own height: toward live.
	y := float32(b.thumb.Min.Y + b.thumb.Dy()/2)
	d, in = frame(
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: f32.Pt(x, y)},
		pointer.Event{Kind: pointer.Move, Buttons: pointer.ButtonPrimary, Position: f32.Pt(x, y+float32(b.track.Dy()))},
		pointer.Event{Kind: pointer.Release, Position: f32.Pt(x, y+float32(b.track.Dy()))},
	)
	if d != -50 || in != "" {
		t.Errorf("drag the thumb to the bottom: scrolled %d, program got %q", d, in)
	}
	pill := f32.Pt(float32(b.pill.Min.X+4), float32(b.pill.Min.Y+4))
	d, in = frame(
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: pill},
		pointer.Event{Kind: pointer.Release, Position: pill},
	)
	if d != toBottom || in != "" {
		t.Errorf("pill: scrolled %d, program got %q", d, in)
	}
	// Elsewhere the program still gets its clicks.
	if _, in = frame(
		pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: p.at(0, 0)},
		pointer.Event{Kind: pointer.Release, Position: p.at(0, 0)},
	); in == "" {
		t.Error("a click on the text did not reach the program")
	}
	// At the live screen there is no bar to hit.
	p.v.SetScroll(0, 100, 1000)
	p.frameModes(g, m)
	if !p.v.bar.hit.Empty() || !p.v.bar.pill.Empty() {
		t.Error("the bar stays at the live screen")
	}
}

// TestScrollEnds: unbound, as in every preset, Shift+Home and Shift+End
// reach the program; bound, they scroll to the oldest line and the live
// screen, and the program gets nothing.
func TestScrollEnds(t *testing.T) {
	g := grid("x")
	p := newPane(t)
	for _, n := range []key.Name{key.NameHome, key.NameEnd} {
		if in := p.frame(g, key.Event{Name: n, Modifiers: key.ModShift, State: key.Press}); in == "" || p.v.ScrollDelta() != 0 {
			t.Errorf("unbound Shift+%s: scrolled, program got %q", n, in)
		}
	}
	s, _ := config.LoadFile(writeFile(t, "[keys]\nscroll_to_top = \"Shift+Home\"\nscroll_to_bottom = \"Shift+End\"\n"))
	p = newPane(t)
	p.v.Keys = s.Keys
	for _, tc := range []struct {
		name key.Name
		want int
	}{{key.NameHome, toTop}, {key.NameEnd, toBottom}} {
		in := p.frame(g, key.Event{Name: tc.name, Modifiers: key.ModShift, State: key.Press})
		if d := p.v.ScrollDelta(); d != tc.want || in != "" {
			t.Errorf("Shift+%s: scrolled %d, program got %q", tc.name, d, in)
		}
	}
}

// writeFile writes body to a config.toml in a temporary folder.
func writeFile(t *testing.T, body string) string {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestPillAllocs: a frame scrolled back allocates no more than one at the
// live screen; the pill builds its labels only when the count changes.
func TestPillAllocs(t *testing.T) {
	var v View
	th, g := testTheme(), grid("x")
	gtx := testContext(image.Pt(400, 300))
	allocs := func(off int) float64 {
		v.SetScroll(off, 100, 1000)
		return testing.AllocsPerRun(20, func() {
			gtx.Ops.Reset()
			v.Layout(gtx, th, g, vt.Modes{}, true)
		})
	}
	if live, back := allocs(0), allocs(40); back > live || v.bar.pill.Empty() {
		t.Errorf("allocs per frame: %v scrolled back, %v at the live screen; pill %v", back, live, v.bar.pill)
	}
}
