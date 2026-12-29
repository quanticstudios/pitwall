package app

import (
	"bytes"
	"errors"
	"image"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// pageHosts is a Backend of several hosts, each pane id "<host>-p" its
// host's, that hands the window the pages in in.
type pageHosts struct {
	*FakeBackend
	in   []HostPage
	sent []proto.PageOpened
	port int
}

func (b *pageHosts) HostOf(id string) string       { h, _, _ := strings.Cut(id, "-"); return h }
func (b *pageHosts) SessionHost(string) string     { return "" }
func (b *pageHosts) Hosts() []sidebar.HostInfo     { return nil }
func (b *pageHosts) RemoteDevProxyPort() int       { return b.port }
func (b *pageHosts) AllowRemotePort(string, int)   {}
func (b *pageHosts) TakePages() (pages []HostPage) { pages, b.in = b.in, nil; return pages }
func (b *pageHosts) Send(m any) error {
	if a, ok := m.(proto.PageOpened); ok {
		b.sent = append(b.sent, a)
	}
	return nil
}

// pageUI is a window whose link opener records the pages it is given.
func pageUI(t *testing.T) (u *ui, b *pageHosts, opened *[]string) {
	t.Helper()
	b = &pageHosts{FakeBackend: NewFakeBackend()}
	u = &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, cfg: config.Settings{Path: filepath.Join(t.TempDir(), "config.toml")}}
	t.Cleanup(u.cfgWrite.flush)
	opened = new([]string)
	old := linkOpener
	linkOpener = func(url string) error { *opened = append(*opened, url); return nil }
	t.Cleanup(func() { linkOpener = old })
	return u, b, opened
}

// TestHostPageAsks holds a page from another host for the dialog, opens it
// on Allow alone, and follows a remembered answer without asking.
func TestHostPageAsks(t *testing.T) {
	u, b, opened := pageUI(t)
	now := time.Now()
	n := 0
	ask := func(host, url string) string {
		n++
		now = now.Add(time.Minute) // the rate has its own test
		id := string(rune('a' + n))
		b.in = append(b.in, HostPage{host, proto.OpenPage{Pane: host + "-p", ID: id, URL: url}})
		u.hostPages(&b.st, now)
		return id
	}
	expect := func(what string, want proto.PageOpened, pages ...string) {
		t.Helper()
		if len(b.sent) != 1 || b.sent[0].Opened != want.Opened || b.sent[0].ID != want.ID || b.sent[0].Pane != want.Pane || (b.sent[0].Why == "") != want.Opened {
			t.Fatalf("%s: answered %+v, want %+v", what, b.sent, want)
		}
		if !slices.Equal(*opened, pages) || u.modal.kind != modalNone {
			t.Fatalf("%s: opened %q, want %q; dialog %v", what, *opened, pages, u.modal.kind)
		}
		b.sent, *opened = nil, nil
	}
	waits := func(what string) {
		t.Helper()
		if u.modal.kind != modalOpenPage || len(*opened) != 0 || len(b.sent) != 0 {
			t.Fatalf("%s: dialog %v, opened %q, answered %+v", what, u.modal.kind, *opened, b.sent)
		}
	}
	answer := func(allow, remember bool) {
		u.modal.remember = remember
		u.answerPage(&b.st, allow, now)
	}

	id := ask("box", "https://example.com/1")
	waits("box's first page")
	answer(true, false)
	expect("Allow once", proto.PageOpened{Pane: "box-p", ID: id, Opened: true}, "https://example.com/1")

	id = ask("box", "https://example.com/2")
	waits("box after Allow once")
	u.modal.close() // Escape, or a click outside
	u.hostPages(&b.st, now)
	expect("closed", proto.PageOpened{Pane: "box-p", ID: id})

	id = ask("box", "https://example.com/3")
	waits("box after closing the dialog")
	answer(true, true)
	expect("Allow and remember", proto.PageOpened{Pane: "box-p", ID: id, Opened: true}, "https://example.com/3")
	id = ask("box", "https://example.com/4")
	expect("remembered allow", proto.PageOpened{Pane: "box-p", ID: id, Opened: true}, "https://example.com/4")

	id = ask("gpu", "https://example.com/5")
	waits("gpu's first page")
	answer(false, true)
	expect("Deny and remember", proto.PageOpened{Pane: "gpu-p", ID: id})
	id = ask("gpu", "https://example.com/6")
	expect("remembered deny", proto.PageOpened{Pane: "gpu-p", ID: id})

	// Behind another dialog the page waits; its command gone, it never shows.
	u.modal.open(modalAddProject, "")
	id = ask("web", "https://example.com/7")
	if u.modal.kind != modalAddProject {
		t.Fatal("a page replaced an open dialog")
	}
	u.modal.close()
	u.hostPages(&b.st, now)
	waits("web's page after the other dialog")
	b.in = []HostPage{{"box", proto.PageOpened{ID: id}}}
	u.hostPages(&b.st, now)
	waits("another host takes web's page back")
	b.in = []HostPage{{"web", proto.PageOpened{ID: id}}}
	u.hostPages(&b.st, now)
	if u.modal.kind != modalNone || len(b.sent) != 0 || len(*opened) != 0 {
		t.Fatalf("taken back: dialog %v, answered %+v, opened %q", u.modal.kind, b.sent, *opened)
	}

	ask("web", "https://example.com/8")
	waits("web's next page")
	b.in = []HostPage{{Host: "web"}}
	u.modal.ok.Click()
	var ops op.Ops
	u.layoutModal(gl.Context{Ops: &ops, Now: now, Constraints: gl.Exact(image.Pt(1000, 700))}, &b.st)
	if u.modal.kind != modalNone || len(b.sent) != 0 || len(*opened) != 0 {
		t.Fatalf("Allow after disconnect: dialog %v, answered %+v, opened %q", u.modal.kind, b.sent, *opened)
	}

	// The answers are in config.toml for the next window, and no URL is.
	u.cfgWrite.flush()
	if s, probs := config.LoadFile(u.cfg.Path); len(probs) != 0 || s.HostPages["box"] != "allow" || s.HostPages["gpu"] != "deny" {
		t.Fatalf("config.toml: %v %v", s.HostPages, probs)
	}
	if text, err := os.ReadFile(u.cfg.Path); err != nil || strings.Contains(string(text), "example.com") {
		t.Fatalf("config.toml: %q, %v", text, err)
	}
}

// TestHostPageRefused opens nothing for a URL that is no web page, a pane
// of another host, or a second page while one waits, whatever the host is
// allowed.
func TestHostPageRefused(t *testing.T) {
	u, b, opened := pageUI(t)
	u.cfg.HostPages = map[string]string{"box": "allow"}
	now := time.Now()
	for _, p := range []proto.OpenPage{
		{Pane: "box-p", URL: "file:///etc/passwd"},
		{Pane: "box-p", URL: "javascript:alert(1)"},
		{Pane: "box-p", URL: "-incognito"},
		{Pane: "box-p", URL: "https://example.com/\x1b[2J"},
		{Pane: "box-p", URL: "https://example.com/" + strings.Repeat("a", proto.MaxPageURL)},
		{Pane: "gpu-p", URL: "http://localhost:3000"},
	} {
		now = now.Add(time.Minute)
		b.in = []HostPage{{"box", p}}
		u.hostPages(&b.st, now)
		if len(b.sent) != 1 || b.sent[0].Opened || b.sent[0].Why == "" || len(*opened) != 0 || u.modal.kind != modalNone {
			t.Fatalf("%.60q: answered %+v, opened %q, dialog %v", p.URL, b.sent, *opened, u.modal.kind)
		}
		b.sent = nil
	}
	now = now.Add(time.Minute)
	b.in = []HostPage{{"gpu", proto.OpenPage{Pane: "gpu-p", ID: "1", URL: "https://example.com/1"}}, {"web", proto.OpenPage{Pane: "web-p", ID: "2", URL: "https://example.com/2"}}}
	u.hostPages(&b.st, now)
	if u.modal.kind != modalOpenPage || u.page.msg.ID != "1" || len(b.sent) != 1 || b.sent[0].ID != "2" || b.sent[0].Opened {
		t.Fatalf("two at once: dialog %v for %q, answered %+v", u.modal.kind, u.page.msg.ID, b.sent)
	}
}

// TestHostPageRate opens one page of a host each pageEvery, counted from
// the answer when the dialog asked, so a program cannot bring the dialog
// back as fast as it is closed. Other hosts have their own count.
func TestHostPageRate(t *testing.T) {
	u, b, opened := pageUI(t)
	u.cfg.HostPages = map[string]string{"box": "allow", "gpu": "allow"}
	now := time.Now()
	ask := func(host string, at time.Time) bool {
		b.sent = nil
		b.in = []HostPage{{host, proto.OpenPage{Pane: host + "-p", ID: "1", URL: "https://example.com"}}}
		u.hostPages(&b.st, at)
		return len(b.sent) == 1 && b.sent[0].Opened
	}
	for i := range 100 { // ten a second
		ask("box", now.Add(time.Duration(i)*100*time.Millisecond))
	}
	if got, most := len(*opened), int(10*time.Second/pageEvery)+1; got > most || got < 2 {
		t.Fatalf("%d pages in 10 s, want at most %d", got, most)
	}
	if !ask("gpu", now) {
		t.Fatal("box's pages held gpu's back")
	}
	now = now.Add(time.Hour)
	ask("web", now)
	now = now.Add(time.Minute) // the dialog stood open
	u.answerPage(&b.st, false, now)
	ask("web", now.Add(pageEvery/2))
	if u.modal.kind != modalNone || len(b.sent) != 1 || b.sent[0].Opened {
		t.Fatalf("asked again at once: dialog %v, answered %+v", u.modal.kind, b.sent)
	}
	if ask("web", now.Add(pageEvery)); u.modal.kind != modalOpenPage {
		t.Fatal("no dialog after the wait")
	}
	now = now.Add(time.Minute)
	b.in = []HostPage{{"web", proto.PageOpened{Pane: "web-p", ID: "1"}}}
	u.hostPages(&b.st, now)
	ask("web", now.Add(pageEvery/2))
	if u.modal.kind != modalNone || len(b.sent) != 1 || b.sent[0].Opened {
		t.Fatalf("asked again after withdrawal: dialog %v, answered %+v", u.modal.kind, b.sent)
	}
}

// TestHostPageLocalhost opens a localhost page of another host through the
// dev proxy, as a clicked link.
func TestHostPageLocalhost(t *testing.T) {
	u, b, opened := pageUI(t)
	b.port = 7777
	u.cfg.HostPages = map[string]string{"box": "allow"}
	b.in = []HostPage{{"box", proto.OpenPage{Pane: "box-p", ID: "1", URL: "http://localhost:5173/a?b=c"}}}
	u.hostPages(&b.st, time.Now())
	want := u.prepareRemoteURL(&b.st, "", "box-p", "http://localhost:5173/a?b=c")
	if !slices.Equal(*opened, []string{want}) || !strings.Contains(want, ":7777/a?b=c") || strings.Contains(want, "5173/") {
		t.Fatalf("opened %q, a click opens %q", *opened, want)
	}
}

// TestHostPageStandalone names the --host window's host.
func TestHostPageStandalone(t *testing.T) {
	u, b, opened := pageUI(t)
	defer func(h string) { Host = h }(Host)
	Host = "dev"
	b.in = []HostPage{{"", proto.OpenPage{Pane: "dev-p", ID: "1", URL: "https://example.com"}}}
	u.hostPages(&b.st, time.Now())
	if u.modal.kind != modalOpenPage || u.page.host != "dev" || len(*opened) != 0 {
		t.Fatalf("dialog %v for %q, opened %q", u.modal.kind, u.page.host, *opened)
	}
}

// TestHostPageFailureNotLogged answers a page this machine's opener could
// not take, and keeps its URL out of the log.
func TestHostPageFailureNotLogged(t *testing.T) {
	u, b, _ := pageUI(t)
	linkOpener = func(url string) error { return errors.New("cannot open " + url) }
	u.cfg.HostPages = map[string]string{"box": "allow"}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	b.in = []HostPage{{"box", proto.OpenPage{Pane: "box-p", ID: "1", URL: "https://example.com/?code=AB-12"}}}
	u.hostPages(&b.st, time.Now())
	if len(b.sent) != 1 || b.sent[0].Opened || strings.Contains(b.sent[0].Why, "AB-12") || logged.Len() == 0 || strings.Contains(logged.String(), "AB-12") {
		t.Fatalf("answered %+v, logged %q", b.sent, &logged)
	}
}

// TestShownURL spells out what could make a URL look like another one.
func TestShownURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.com/a?b=c&d=%20#e": "https://example.com/a?b=c&d=%20#e",
		"https://example.com/\u202egpj.exe": `https://example.com/\u202egpj.exe`,
		"https://ex\u0430mple.com/\u200b":   `https://ex\u0430mple.com/\u200b`,
		"https://example.com/\x1b\n":        `https://example.com/\x1b\n`,
	} {
		if got := shownURL(in); got != want {
			t.Errorf("%q shows as %q, want %q", in, got, want)
		}
	}
}

// TestPageDialogKeys draws the dialog in a window: Enter, which the user
// may be typing into a pane as it opens, answers nothing, and Escape denies.
func TestPageDialogKeys(t *testing.T) {
	u, b, opened := pageUI(t)
	var r input.Router
	now := time.Now()
	frame := func() {
		now = now.Add(time.Second)
		var ops op.Ops
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1000, 700)), Now: now}
		u.layoutModal(gtx, &b.st)
		if u.hostPages(&b.st, now) {
			gtx.Execute(op.InvalidateCmd{})
		}
		r.Frame(&ops)
	}
	b.in = []HostPage{{"box", proto.OpenPage{Pane: "box-p", ID: "1", URL: "https://example.com/" + strings.Repeat("long/", 700)}}}
	for range 3 {
		frame()
	}
	if u.modal.kind != modalOpenPage {
		t.Fatalf("dialog %v", u.modal.kind)
	}
	for _, name := range []key.Name{key.NameReturn, key.NameEnter, key.NameSpace} {
		r.Queue(key.Event{Name: name, State: key.Press}, key.Event{Name: name, State: key.Release})
		frame()
		if u.modal.kind != modalOpenPage || len(b.sent) != 0 || len(*opened) != 0 {
			t.Fatalf("%q: dialog %v, answered %+v, opened %q", name, u.modal.kind, b.sent, *opened)
		}
	}
	r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	frame()
	if u.modal.kind != modalNone || len(b.sent) != 1 || b.sent[0].Opened || len(*opened) != 0 {
		t.Fatalf("Escape: dialog %v, answered %+v, opened %q", u.modal.kind, b.sent, *opened)
	}
}
