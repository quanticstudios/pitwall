package app

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// demoGo is the file the viewer tests and shots open.
const demoGo = `package mobile

import "image"

// maxPaste is the most bytes a pasted image may hold.
const maxPaste = 5 << 20

type composer struct {
	chips []chip
	sent  int // messages sent since the chat opened
}

// paste adds the image in b as a chip, scaled down when it is too large.
func (c *composer) paste(b []byte) error {
	img, err := decodeClip(b)
	if err != nil {
		return err
	}
	if len(b) > maxPaste {
		img = fitLongSide(img, 2048)
		if b, err = encodeJPEG(img, 85); err != nil {
			return err
		}
	}
	c.chips = append(c.chips, chip{img: img, data: b, name: "Pasted image"})
	return nil
}

func fitLongSide(m image.Image, side int) image.Image {
	long := max(m.Bounds().Dx(), m.Bounds().Dy())
	if long > side {
		return scaleImage(m, side)
	}
	return m
}
`

// chatWindow is a window on a chat in dir, scrolled up, with a draft and
// its side panel open.
func chatWindow(t *testing.T, dir string, th *theme.Theme, size image.Point) (u *ui, r *input.Router, frame func() *op.Ops) {
	t.Helper()
	b := ledgerShotBackend{NewFakeBackend(), ledgerBaseSnap(model.ProviderClaude, session.StateReady, false)}
	b.st.Workspaces = append(b.st.Workspaces, model.Workspace{ID: "wc", SessionID: "s1", Name: "chat", Label: "phone image paste", Path: dir, Chat: "c1", Branch: "fix/phone-image-size"})
	s1 := &b.st.Sessions[slices.IndexFunc(b.st.Sessions, func(s model.Session) bool { return s.ID == "s1" })]
	s1.Order = append(s1.Order, "wc")
	b.st.Chats = []model.Chat{{ID: "c1", WorkspaceID: "wc", Provider: model.ProviderClaude, State: session.StateReady, Title: "phone image paste"}}
	u = &ui{b: b, th: th, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
	u.reader.OpenFile, u.reader.OpenURL = u.readerFile, func(string) {}
	u.cfg.Font.UISize, u.cfg.Chat.Width, u.cfg.Chat.Layout = 13, config.ChatStandard, config.ChatColumn
	st := b.State()
	u.nav.sync(&st)
	u.nav.selectWorkspace(&st, "wc", "")
	r = new(input.Router)
	ops := new(op.Ops)
	now := time.Date(2026, 11, 21, 14, 4, 12, 0, time.UTC)
	frame = func() *op.Ops {
		now = now.Add(300 * time.Millisecond)
		ops.Reset()
		u.layout(gl.Context{Ops: ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(size), Now: now})
		r.Frame(ops)
		return ops
	}
	frame()
	u.composer(&st, "c1").SetText("keep this draft")
	for range 3 {
		frame()
	}
	t.Cleanup(u.reader.Close)
	return u, r, frame
}

// TestFileOverChat: a file link in a chat opens the file over it at its
// line, and Esc leaves the chat as it was: its scroll, draft and side
// panel.
func TestFileOverChat(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "composer.go"), []byte(demoGo), 0o600); err != nil {
		t.Fatal(err)
	}
	u, r, frame := chatWindow(t, dir, theme.Dark(), image.Pt(1400, 700))
	tr := u.transcripts["c1"]
	tr.ToggleFiles()
	for range 3 {
		frame()
	}
	end := tr.Position()
	r.Queue(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: f32.Pt(500, 300), Scroll: f32.Pt(0, -250)})
	for range 3 {
		frame()
	}
	before := tr.Position()
	if end == before || !tr.FilesOpen() {
		t.Fatalf("the chat did not scroll, or side panel %v", tr.FilesOpen())
	}

	tr.Open(mdview.FileURL(filepath.Join(dir, "composer.go")) + "#L14-L16")
	settleFile(t, u, gl.Context{Ops: new(op.Ops)})
	frame()
	if !u.reader.On() || u.reader.Path() != filepath.Join(dir, "composer.go") {
		t.Fatalf("reader %v at %q, notice %q", u.reader.On(), u.reader.Path(), u.notice)
	}
	frame()
	r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	for range 3 {
		frame()
	}
	if u.reader.On() {
		t.Fatal("Esc did not close the reader")
	}
	if after := tr.Position(); after != before {
		t.Errorf("the chat was at %+v, is at %+v", before, after)
	}
	st := u.b.State()
	if got := u.composer(&st, "c1").Text(); got != "keep this draft" || !tr.FilesOpen() {
		t.Errorf("draft %q, side panel %v", got, tr.FilesOpen())
	}
}

// TestChatTargets: what a link in a chat opens, by what is at its path.
func TestChatTargets(t *testing.T) {
	defer func(f func(string) error) { hintOpen = f }(hintOpen)
	dir := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	main := write("main 100%.go", "package main\n")
	bin := write("a.bin", "\x00\x01")
	big := write("big.md", "x")
	if err := os.Truncate(big, 11<<20); err != nil {
		t.Fatal(err)
	}
	var opened []string
	hintOpen = func(s string) error { opened = append(opened, s); return nil }
	b := &hostFiles{paneHosts: paneHosts{NewFakeBackend()}, files: map[string]string{"/srv/app/main.go": "package main\n"}}
	u := &ui{b: b}
	defer u.reader.Close()
	u.nav.workspace = "w"
	st := model.State{Panes: []model.Pane{{ID: "p", WorkspaceID: "w", Cwd: dir}, {ID: "q", WorkspaceID: "far", Cwd: "/srv/app"}}}
	gtx := gl.Context{Ops: new(op.Ops), Constraints: gl.Exact(image.Pt(800, 600))}
	open := func(chat, dir, target string) {
		t.Helper()
		u.reader.Close()
		u.notice, opened = "", nil
		u.openChatTarget(&st, chat, dir, target)
		settleFile(t, u, gtx)
	}

	open("p", dir, main) // a tool row's path, as it is on disk
	if !u.reader.On() || u.reader.Path() != main || opened != nil {
		t.Errorf("text: reader %v at %q, notice %q", u.reader.On(), u.reader.Path(), u.notice)
	}
	binaryMD := write("binary.md", "\x00")
	for _, p := range []string{bin, binaryMD, big, dir} {
		open("p", dir, p)
		if u.reader.On() || !slices.Equal(opened, []string{fileURL(p)}) || !strings.HasPrefix(u.notice, "Opened "+filepath.Base(p)) {
			t.Errorf("%s: reader %v, desktop %q, notice %q", filepath.Base(p), u.reader.On(), opened, u.notice)
		}
	}
	page := write("guide.md", "# Guide")
	for _, p := range []string{binaryMD, big} {
		open("p", dir, page)
		u.readerFile(mustPlace(t, p))
		settleFile(t, u, gtx)
		if !u.reader.On() || u.reader.Path() != page || u.reader.HasBack() || !slices.Equal(opened, []string{fileURL(p)}) {
			t.Errorf("link to %q: reader %q, back %v, desktop %q", p, u.reader.Path(), u.reader.HasBack(), opened)
		}
	}
	open("p", dir, "gone.go:3")
	if u.reader.On() || opened != nil || !strings.HasPrefix(u.notice, "Cannot open gone.go: ") || !u.noticeErr {
		t.Errorf("missing: reader %v, desktop %q, notice %q", u.reader.On(), opened, u.notice)
	}
	open("p", "", "gone.go")
	if !strings.Contains(u.notice, "folder is unknown") {
		t.Errorf("no folder: notice %q", u.notice)
	}

	// Another machine's: read there, and never opened by this desktop.
	open("q", "/srv/app", "main.go:1")
	if !u.reader.On() || u.reader.Host != "box" || !slices.Equal(b.asked(), []string{"far:/srv/app/main.go"}) || opened != nil {
		t.Errorf("remote: reader %v on %q, asked %q, desktop %q", u.reader.On(), u.reader.Host, b.asked(), opened)
	}

	// The reader of a file that came after the user went to another tab.
	u.reader.Close()
	u.openChatTarget(&st, "p", dir, main)
	u.nav.workspace = "other"
	settleFile(t, u, gtx)
	if u.reader.On() {
		t.Error("the file opened over another tab")
	}
	u.nav.workspace = "w"

	u.cfg.OpenPath = []string{"bat"}
	open("p", dir, main)
	want := proto.OpenPopup{WorkspaceID: "w", Cmd: []string{"bat"}, Dir: dir, Path: main}
	if got := sentOf[proto.OpenPopup](b.FakeBackend); u.reader.On() || len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("open_path: reader %v, popups %+v", u.reader.On(), got)
	}
	for i, link := range []string{"cmd/x.go:4", "README.md", "README.md#L42"} {
		if !u.openReader(&st, "p", link, image.Rectangle{}) {
			t.Errorf("open_path: %q is not a file", link)
		}
		if got := sentOf[proto.OpenPopup](b.FakeBackend); u.fileLink != nil || len(got) != i+2 || got[i+1].Path != mustPlace(t, link).Path {
			t.Errorf("open_path from a pane: %q, popups %+v", link, got)
		}
	}
}

// TestReaderLinks: a link in the reader's file to code opens it with Back
// to the page, on the machine the page came from.
func TestReaderLinks(t *testing.T) {
	b := &hostFiles{paneHosts: paneHosts{NewFakeBackend()}, files: map[string]string{"/srv/app/main.go": "package main\n", "/srv/app/README.md": "# Hi\n"}}
	u := &ui{b: b}
	defer u.reader.Close()
	u.nav.workspace = "w"
	st := model.State{Panes: []model.Pane{{ID: "far", WorkspaceID: "x", Cwd: "/srv/app"}}}
	gtx := gl.Context{Ops: new(op.Ops), Constraints: gl.Exact(image.Pt(800, 600))}
	u.openReader(&st, "far", "README.md", image.Rectangle{})
	settleFile(t, u, gtx)
	u.readerFile(mustPlace(t, "/srv/app/main.go#L1"))
	settleFile(t, u, gtx)
	if u.reader.Path() != "/srv/app/main.go" || !u.reader.HasBack() || u.reader.Host != "box" {
		t.Fatalf("at %q, back %v, on %q", u.reader.Path(), u.reader.HasBack(), u.reader.Host)
	}
	u.reader.Back()
	if u.reader.Path() != "/srv/app/README.md" {
		t.Errorf("Back: at %q", u.reader.Path())
	}
}

func mustPlace(t *testing.T, link string) mdview.Place {
	t.Helper()
	p, ok := mdview.FileLink(link)
	if !ok {
		t.Fatalf("%q is no file", link)
	}
	return p
}

// TestFileShots renders the viewer over a chat into $PITWALL_RENDER_DIR,
// dark and light: the notice for a missing file, a file of this machine at a
// marked range, the find bar, and a file of another machine.
func TestFileShots(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "composer.go"), []byte(demoGo), 0o600); err != nil {
		t.Fatal(err)
	}
	size := image.Pt(1400, 860)
	for name, th := range map[string]*theme.Theme{"dark": theme.Dark(), "light": light} {
		u, r, frame := chatWindow(t, repo, th, size)
		shot := func(what string) {
			t.Helper()
			for range 3 {
				frame()
			}
			win, err := headless.NewWindow(size.X, size.Y)
			if err != nil {
				t.Skip("no headless GPU:", err)
			}
			defer win.Release()
			if err := win.Frame(frame()); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rectangle{Max: size})
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(dir, "file-viewer-"+what+"-"+name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
		}
		shot("chat")
		u.transcripts["c1"].Open(mdview.FileURL(filepath.Join(repo, "gone.go")) + "#L4")
		for end := time.Now().Add(5 * time.Second); u.fileLink != nil && time.Now().Before(end); time.Sleep(time.Millisecond) {
			frame()
		}
		shot("missing")
		u.transcripts["c1"].Open(mdview.FileURL(filepath.Join(repo, "composer.go")) + "#L14-L18")
		settleFile(t, u, gl.Context{Ops: new(op.Ops)})
		shot("line")
		r.Queue(key.Event{Name: "F", Modifiers: key.ModShortcut, State: key.Press})
		frame()
		r.Queue(key.EditEvent{Text: "img"})
		shot("find")
		u.reader.Close()
		u.reader.Host, u.reader.Fetch = "box", func(context.Context, string) ([]byte, error) { return []byte(demoGo), nil }
		u.reader.OpenAt(mustPlace(t, "/srv/app/mobile/composer.go:22"), false)
		u.readerWS = u.nav.workspace
		time.Sleep(200 * time.Millisecond)
		shot("remote")
	}
}
