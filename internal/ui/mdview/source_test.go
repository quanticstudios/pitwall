package mdview

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/textfile"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestFileLink(t *testing.T) {
	for _, c := range []struct {
		link string
		want Place
		ok   bool
	}{
		{"main.go", Place{Path: "main.go"}, true},
		{"main.go:42", Place{Path: "main.go", Lines: Lines{42, 42}}, true},
		{"cmd/main.go:42:7", Place{Path: "cmd/main.go", Lines: Lines{42, 42}}, true},
		{"README:42", Place{Path: "README", Lines: Lines{42, 42}}, true},
		{"Makefile:7", Place{Path: "Makefile", Lines: Lines{7, 7}}, true},
		{"/srv/a.go#L42", Place{Path: "/srv/a.go", Lines: Lines{42, 42}}, true},
		{"~/a.go#L42-L60", Place{Path: "~/a.go", Lines: Lines{42, 60}}, true},
		{"a.go#L42C3-60", Place{Path: "a.go", Lines: Lines{42, 60}}, true},
		{"a.go#L60-L42", Place{Path: "a.go", Lines: Lines{60, 60}}, true},
		{"README.md#setup", Place{Path: "README.md", Frag: "setup"}, true},
		{"C#/a.cs:3", Place{Path: "C#/a.cs", Lines: Lines{3, 3}}, true},
		{"my%20notes.txt", Place{Path: "my notes.txt"}, true},
		{"a.go:99999999999999999999", Place{Path: "a.go"}, true},
		{"https://example.com/a.go#L4", Place{}, false},
		{"http://example.com:8080", Place{}, false},
		{"mailto:sam@example.com", Place{}, false},
		{"tel:5551234", Place{}, false},
		{"javascript:alert(1)", Place{}, false},
		{"#setup", Place{}, false},
		{"", Place{}, false},
	} {
		if got, ok := FileLink(c.link); got != c.want || ok != c.ok {
			t.Errorf("FileLink(%q) = %+v %v, want %+v %v", c.link, got, ok, c.want, c.ok)
		}
	}
	for _, p := range []Place{
		{Path: "/srv/my notes#1.go", Lines: Lines{4, 9}},
		{Path: "/srv/a.go", Lines: Lines{4, 4}},
		{Path: "/srv/a.md", Frag: "a-b"},
		{Path: "~/a.go"},
	} {
		if got, ok := FileLink(p.URL()); got != p || !ok {
			t.Errorf("%+v came back from %s as %+v %v", p, p.URL(), got, ok)
		}
	}
}

// openSource is a reader showing src as the file name, at p's lines.
func openSource(t *testing.T, name, src string, l Lines, h int) *reader {
	t.Helper()
	rd := newReader(t, "text\n", h)
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	rd.v.Show(f, Place{Path: p, Lines: l}, false)
	rd.frame()
	rd.frame()
	return rd
}

func goLines(n int) string {
	var b strings.Builder
	b.WriteString("package demo\n")
	for i := 2; i <= n; i++ {
		fmt.Fprintf(&b, "func f%d(x int) string { return \"%d\" } // line %d\n", i, i, i)
	}
	return b.String()
}

// at is the middle of cell col on line i, on the window.
func (rd *reader) at(i, col int) f32.Point {
	sv := &rd.v.sv
	numW := 600 - rd.gtx.Dp(14) - sv.width
	return f32.Pt(float32(numW+sv.px(col)-sv.x.x)+1, float32(45+sv.top+i*sv.lh-rd.v.scroll+sv.lh/2))
}

func (rd *reader) copied() string {
	rd.r.Queue(key.Event{Name: "C", Modifiers: key.ModShortcut, State: key.Press})
	rd.frame()
	_, b, _ := rd.r.WriteClipboard()
	return string(b)
}

func TestSourceLines(t *testing.T) {
	s := newSource("a.go", "\ufeffa\tb\r\n世界x\n\n// tail\n")
	if s.text != "a\tb\n世界x\n\n// tail\n" || len(s.lines) != 4 {
		t.Fatalf("text %q, lines %v", s.text, s.lines)
	}
	if got := s.col(0, 2); got != tabStop {
		t.Errorf("b is at column %d", got)
	}
	from, _ := s.line(1)
	if got := s.col(1, from+6); got != 4 {
		t.Errorf("x is at column %d after two wide runes", got)
	}
	if got := s.offset(1, 2.9); got != from+3 {
		t.Errorf("offset in the second wide rune = %d, want %d", got-from, 3)
	}
	if s.cols != 7 {
		t.Errorf("widest line %d", s.cols)
	}
	last := s.toks[len(s.toks)-1]
	if got := s.text[last.start:last.end]; got != "// tail" {
		t.Errorf("last token %q", got)
	}
	if h := newSource("a.txt", "İstanbul NEEDLE needle").find("Needle"); len(h) != 2 || h[0].lo != len("İstanbul ") {
		t.Errorf("hits %v", h)
	}
	if e := newSource("a.go", ""); len(e.lines) != 1 || e.cols != 0 {
		t.Errorf("empty: %v %d", e.lines, e.cols)
	}
}

// TestSourceMark: a link's line is on screen and marked, a range by all
// its lines, and one past the end says so.
func TestSourceMark(t *testing.T) {
	rd := openSource(t, "a.go", goLines(500), Lines{420, 424}, 400)
	sv := &rd.v.sv
	if y := sv.top + 419*sv.lh - rd.v.scroll; y < 0 || y > sv.rows/2 {
		t.Errorf("line 420 at %d of %d", y, sv.rows)
	}
	rd = openSource(t, "a.go", goLines(20), Lines{4000, 4000}, 400)
	if !strings.Contains(rd.v.note, "no line 4000") {
		t.Errorf("note %q", rd.v.note)
	}
}

// TestSourceKeys: the reader's own keys scroll it, Esc closes find and
// then the reader, Shift+arrows select and Ctrl+A takes all.
func TestSourceKeys(t *testing.T) {
	src := goLines(300)
	rd := openSource(t, "a.go", src, Lines{}, 400)
	press := func(n key.Name, m key.Modifiers) {
		rd.r.Queue(key.Event{Name: n, Modifiers: m, State: key.Press})
		rd.frame()
	}
	press(key.NameEnd, 0)
	if rd.v.scroll == 0 {
		t.Error("End did not scroll")
	}
	press(key.NameHome, 0)
	if rd.v.scroll != 0 {
		t.Errorf("Home left it at %d", rd.v.scroll)
	}
	press(key.NameDownArrow, key.ModShift)
	press(key.NameRightArrow, key.ModShift)
	if got := rd.copied(); got != "package demo\nf" {
		t.Errorf("Shift+arrows copied %q", got)
	}
	press("A", key.ModShortcut)
	if got := rd.copied(); got != src {
		t.Errorf("Ctrl+A copied %d of %d bytes", len(got), len(src))
	}
	press("F", key.ModShortcut)
	rd.typeText("LINE 250")
	rd.frame()
	rd.frame()
	if len(rd.v.find.hits) != 1 || rd.v.scroll < 200*rd.v.sv.lh {
		t.Errorf("find: %d hits, scroll %d", len(rd.v.find.hits), rd.v.scroll)
	}
	press(key.NameEscape, 0)
	if rd.v.find.on || !rd.v.On() {
		t.Error("the first Esc closes find alone")
	}
	press(key.NameEscape, 0)
	if rd.v.On() {
		t.Error("Esc did not close the reader")
	}
}

// TestSourceSelect: a drag copies the text it covered with its tabs, a
// double click a word, a triple click a line, and a drag past the bottom
// scrolls.
func TestSourceSelect(t *testing.T) {
	rd := openSource(t, "a.go", "func a() {\n\treturn one_two\n}\n"+goLines(100), Lines{}, 400)
	mouse := func(k pointer.Kind, p f32.Point, at time.Duration) {
		rd.r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p, Time: at})
	}
	mouse(pointer.Press, rd.at(0, 5), time.Second)
	mouse(pointer.Move, rd.at(1, 10), time.Second)
	mouse(pointer.Release, rd.at(1, 10), time.Second)
	rd.frame()
	if got := rd.copied(); got != "a() {\n\treturn" {
		t.Errorf("a drag copied %q", got)
	}
	click := func(at time.Duration) {
		mouse(pointer.Press, rd.at(1, 13), at)
		mouse(pointer.Release, rd.at(1, 13), at)
		rd.frame()
	}
	click(5 * time.Second)
	click(5*time.Second + 100*time.Millisecond)
	if got := rd.copied(); got != "one_two" {
		t.Errorf("a double click copied %q", got)
	}
	click(5*time.Second + 200*time.Millisecond)
	if got := rd.copied(); got != "\treturn one_two" {
		t.Errorf("a triple click copied %q", got)
	}
	mouse(pointer.Press, rd.at(0, 0), 9*time.Second)
	mouse(pointer.Move, f32.Pt(200, 700), 9*time.Second)
	for range 5 {
		rd.frame()
	}
	if rd.v.scroll == 0 {
		t.Error("a drag past the bottom did not scroll")
	}
}

func TestSourceDenseMatches(t *testing.T) {
	rd := openSource(t, "a.txt", strings.Repeat("x", maxHits), Lines{}, 400)
	rd.v.find.on = true
	rd.v.find.ed.SetText("x")
	rd.frame()
	if got := len(rd.v.find.hits); got != maxHits {
		t.Fatalf("got %d matches, want %d", got, maxHits)
	}
	rd.v.find.step(true)
	rd.frame()
	if rd.v.sv.x.x == 0 {
		t.Fatal("the last match stayed off screen")
	}
}

// TestSourceWide: a line wider than the window scrolls sideways, by key
// and to a match, and the numbers stay.
func TestSourceWide(t *testing.T) {
	rd := openSource(t, "a.txt", strings.Repeat("x", 3000)+"needle\nshort\n", Lines{}, 400)
	rd.r.Queue(key.Event{Name: key.NameRightArrow, State: key.Press})
	rd.frame()
	if rd.v.sv.x.x != 40 {
		t.Errorf("Right scrolled to %d", rd.v.sv.x.x)
	}
	rd.v.find.on = true
	rd.v.find.ed.SetText("needle")
	rd.frame()
	sv := &rd.v.sv
	if at := sv.px(3000); at < sv.x.x || at > sv.x.x+sv.width {
		t.Errorf("the match at %d is not in %d..%d", at, sv.x.x, sv.x.x+sv.width)
	}
}

// settle draws frames until the file on its way has come.
func (rd *reader) settle() {
	rd.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		rd.v.mu.Lock()
		done := !rd.v.loading
		rd.v.mu.Unlock()
		if done {
			rd.frame()
			rd.frame()
			return
		}
	}
	rd.t.Fatal("the file did not come")
}

// TestSourceToggle: markdown goes to its numbered lines and back, a file
// opened from its link has Back to where it was, and local file links
// go to OpenFile so the desktop can handle binary and oversized files.
func TestSourceToggle(t *testing.T) {
	rd := newReader(t, "# Top\n\n"+longTail(), 400)
	var asked []Place
	rd.v.OpenFile = func(p Place) { asked = append(asked, p) }
	rd.v.scroll = 100
	rd.frame()
	md := rd.v.Path()
	rd.v.fetch(entry{path: md, source: true}, "")
	rd.settle()
	if rd.v.sv.src == nil || !strings.HasPrefix(rd.v.sv.src.text, "# Top\n") || rd.v.HasBack() {
		t.Fatalf("source %v, back %v", rd.v.sv.src, rd.v.HasBack())
	}
	rd.v.fetch(entry{path: md, scroll: 100}, "")
	rd.settle()
	if rd.v.source || rd.v.scroll != 100 {
		t.Errorf("back on the page: source %v scroll %d", rd.v.source, rd.v.scroll)
	}

	dir := filepath.Dir(md)
	rd.v.follow("main.go:12")
	rd.v.follow("other.md#L3-L5")
	rd.v.follow("guide.md#setup")
	want := []Place{
		{Path: filepath.Join(dir, "main.go"), Lines: Lines{12, 12}},
		{Path: filepath.Join(dir, "other.md"), Lines: Lines{3, 5}},
		{Path: filepath.Join(dir, "guide.md"), Frag: "setup"},
	}
	if !slices.Equal(asked, want) {
		t.Errorf("asked for %+v, want %+v", asked, want)
	}

	goFile := filepath.Join(dir, "main.go")
	if err := os.WriteFile(goFile, []byte(goLines(200)), 0o600); err != nil {
		t.Fatal(err)
	}
	rd.v.OpenAt(Place{Path: goFile, Lines: Lines{150, 150}}, true)
	rd.settle()
	at := rd.v.scroll
	if at == 0 || !rd.v.HasBack() {
		t.Fatalf("main.go at %d, back %v", at, rd.v.HasBack())
	}
	rd.v.scroll = at - 60
	rd.frame()
	rd.v.Back()
	rd.settle()
	if rd.v.Path() != md || rd.v.scroll != 100 {
		t.Errorf("Back: %s at %d", rd.v.Path(), rd.v.scroll)
	}
	rd.v.Forward()
	rd.settle()
	if rd.v.Path() != goFile || rd.v.scroll != at-60 || rd.v.mark.From != 150 {
		t.Errorf("Forward: %s at %d, want %d, mark %v", rd.v.Path(), rd.v.scroll, at-60, rd.v.mark)
	}
}

// TestSourceFetch: a file of another machine comes through Fetch, and why
// it did not come shows in its place.
func TestSourceFetch(t *testing.T) {
	rd := newReader(t, "text\n", 400)
	rd.v.Fetch = func(_ context.Context, p string) ([]byte, error) {
		switch p {
		case "~/app/a.go":
			return []byte("package a\n"), nil
		case "~/app/a.bin", "~/app/a.md":
			return []byte("\x00\x01"), nil
		}
		return nil, errors.New("no such file or directory")
	}
	rd.v.Host = "box"
	rd.v.OpenAt(Place{Path: "~/app/a.go"}, false)
	rd.settle()
	if rd.v.sv.src == nil || rd.v.sv.src.text != "package a\n" {
		t.Fatalf("source %+v, failed %q", rd.v.sv.src, rd.v.failed)
	}
	for p, want := range map[string]string{"~/app/a.md": textfile.ErrBinary.Error(), "~/app/a.bin": textfile.ErrBinary.Error(), "~/app/gone.go": "no such file"} {
		rd.v.OpenAt(Place{Path: p}, false)
		rd.settle()
		if !strings.Contains(rd.v.failed, want) {
			t.Errorf("%s: %q, want %q", p, rd.v.failed, want)
		}
	}
}

func TestSourceReload(t *testing.T) {
	rd := openSource(t, "a.go", goLines(300), Lines{200, 200}, 400)
	at := rd.v.scroll
	if err := os.WriteFile(rd.v.Path(), []byte("package other\n"+goLines(400)), 0o600); err != nil {
		t.Fatal(err)
	}
	if !rd.v.reload(context.Background(), rd.v.Path()) {
		t.Fatal("did not reload")
	}
	rd.frame()
	if !strings.HasPrefix(rd.v.sv.src.text, "package other") || rd.v.scroll != at {
		t.Errorf("after a save: %.20q at %d, want %d", rd.v.sv.src.text, rd.v.scroll, at)
	}
}

// BenchmarkSource draws a 20,000-line file, a new place in it each frame.
func BenchmarkSource(b *testing.B) {
	src := goLines(20000)
	b.Run("load", func(b *testing.B) {
		for b.Loop() {
			newSource("a.go", src)
		}
	})
	b.Run("frame", func(b *testing.B) {
		p := filepath.Join(b.TempDir(), "a.go")
		rd := &reader{v: &View{}, th: theme.Dark()}
		rd.gtx = layout.Context{Ops: &rd.ops, Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1920, 1200)), Source: rd.r.Source()}
		rd.v.Show(File{path: p, src: newSource(p, src)}, Place{Path: p}, false)
		defer rd.v.Close()
		rd.frame()
		b.ReportAllocs()
		for b.Loop() {
			rd.v.scroll = (rd.v.scroll + 997) % (19000 * rd.v.sv.lh)
			rd.frame()
		}
	})
	b.Run("find", func(b *testing.B) {
		s := newSource("a.go", src)
		for b.Loop() {
			s.find("e")
		}
	})
}

func TestRemoteFilePaths(t *testing.T) {
	for _, c := range []struct{ dir, link, want string }{
		{"/srv/app", "src/main.go", "/srv/app/src/main.go"},
		{"/srv/app", "file:///etc/my%20notes.md", "/etc/my notes.md"},
		{"/srv/app", "~/notes.md", "~/notes.md"},
		{`C:\repo\src`, "../main.go", "C:/repo/main.go"},
		{"/srv/app", `D:\src\main.go`, "D:/src/main.go"},
		{"/srv/app", "file:///D:/src/main.go", "D:/src/main.go"},
	} {
		p, ok := FileLink(c.link)
		if got := p.From(c.dir, false).Path; !ok || got != c.want || !RemoteRooted(got) {
			t.Errorf("%q from %q = %q, want %q", c.link, c.dir, got, c.want)
		}
	}
}
