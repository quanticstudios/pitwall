package term

import (
	"image"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/vt"
)

// TestPathAt: the path under the pointer is a link with its line, without
// the punctuation around it; words that only look like one are not.
func TestPathAt(t *testing.T) {
	for _, c := range []struct{ line, at, want string }{
		{"./main.go:42:7: undefined: x", "main", "./main.go:42:7"},
		{"panic at internal/ui/app.go:9.", "app", "internal/ui/app.go:9"},
		{"(see cmd/main.go)", "main", "cmd/main.go"},
		{"[main.go:3]", "main", "main.go:3"},
		{"/srv/README", "README", "/srv/README"},
		{"/srv/custom", "custom", "/srv/custom"},
		{"README:42", "READ", "README:42"},
		{"go.mod", "mod", "go.mod"},
		{"app.log", "log", "app.log"},
		{"open notes.txt", "notes", "notes.txt"},
		{"/srv/README:42", "README", "/srv/README:42"},
		{"README.md#L42", "READ", "README.md#L42"},
		{"README.md#L42-L60", "60", "README.md#L42-L60"},
		{"open main.go", "main", "main.go"},
		{"edit app/[id]/page.tsx now", "id", "app/[id]/page.tsx"},
		{"at /srv/a.go#L42-L60,", "a.go", "/srv/a.go#L42-L60"},
		{"--- a/x.go", "x.go", "a/x.go"},
		{`C:\app\main.go:3`, "main", `C:\app\main.go:3`},
		{"~/notes/todo.txt", "todo", "~/notes/todo.txt"},
		{"README.md:4", "READ", "README.md:4"}, // the markdown link, as before
		{"file=conf/app.toml", "app", "conf/app.toml"},
		{"origin/main", "main", ""},
		{"and/or", "or", ""},
		{"go 1.27.4", "27", ""},
		{"example.com", "com", ""},
		{"fmt.Println(x)", "Print", ""},
		{"https://example.com/a.go", "a.go", "https://example.com/a.go"},
		{"ssh://example.com/a.go", "a.go", ""},
	} {
		v := &View{Links: true}
		x := strings.Index(c.line, c.at)
		l, ok := v.linkAt(grid(c.line), image.Pt(x, 0))
		if l.url != c.want || ok != (c.want != "") {
			t.Errorf("%q at %q: %q, want %q", c.line, c.at, l.url, c.want)
		}
		if l.path && c.line[l.x0:l.x1] != c.want {
			t.Errorf("%q: cells %d-%d", c.line, l.x0, l.x1)
		}
	}
	if l, ok := (&View{}).linkAt(grid("a main.go"), image.Pt(0, 0)); ok {
		t.Errorf("the word before the path: %+v", l)
	}
}

// TestPathWrapped: a path the terminal wrapped is one link on both rows.
func TestPathWrapped(t *testing.T) {
	g := grid("error in internal/", "ui/app.go:12 here ")
	g.Wrapped = []bool{true, false}
	for _, p := range []image.Point{{X: 12, Y: 0}, {X: 4, Y: 1}} {
		l, ok := (&View{Links: true}).linkAt(g, p)
		if !ok || l.url != "internal/ui/app.go:12" || l.at != image.Pt(9, 0) || l.last != 1 {
			t.Errorf("at %v: %+v %v", p, l, ok)
		}
		if want := [2][2]int{{9, 18}, {0, 12}}[p.Y]; l.x0 != want[0] || l.x1 != want[1] {
			t.Errorf("at %v: cells %d-%d, want %v", p, l.x0, l.x1, want)
		}
	}
}

// TestPathHover: with Ctrl held a path takes the hand pointer and its row
// is drawn anew, a click opens it, and [terminal] links off leaves it text.
func TestPathHover(t *testing.T) {
	var r input.Router
	v := &View{Links: true}
	th := testTheme()
	g := grid("at cmd/main.go:7 x", "plain")
	frame := func(evs ...event.Event) {
		r.Queue(evs...)
		gtx := testContext(image.Pt(400, 300))
		gtx.Source = r.Source()
		v.Layout(gtx, th, g, vt.Modes{}, true)
		r.Frame(gtx.Ops)
	}
	frame()
	frame()
	pad := float32(testContext(image.Pt(1, 1)).Dp(padding))
	at := f32.Pt(pad+float32(5*v.cell.X)+1, pad+1)
	frame(pointer.Event{Kind: pointer.Move, Position: at})
	if v.hoverOn {
		t.Fatal("hover without Ctrl")
	}
	rest := len(v.prev)
	frame(pointer.Event{Kind: pointer.Move, Position: at, Modifiers: key.ModCtrl})
	if !v.hoverOn || r.Cursor() != pointer.CursorPointer || len(v.prev) != rest || len(v.hovLinks) != 0 && v.hovLinks[0].x0 != 3 {
		t.Fatalf("Ctrl hover: %v %+v %v", v.hoverOn, v.hover, r.Cursor())
	}
	press := pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Position: at, Modifiers: key.ModCtrl}
	frame(press)
	if got := v.OpenLink(); got != "cmd/main.go:7" {
		t.Errorf("Ctrl+click opened %q", got)
	}
	frame(pointer.Event{Kind: pointer.Release, Position: at})
	v.Links = false
	frame(press)
	if got := v.OpenLink(); got != "" {
		t.Errorf("links off opened %q", got)
	}
}
