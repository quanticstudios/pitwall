package daemon

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

const testPage = "https://example.com/device?code=ABCD-1234"

// pageWindow is a window that shows pane, on another machine when remote.
func pageWindow(t *testing.T, sock, pane string, remote bool) *testClient {
	t.Helper()
	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	if remote {
		c.send(proto.PageWindow{})
	}
	if pane != "" {
		c.send(proto.View{Panes: []string{pane}})
	}
	c.settle()
	return c
}

// settle waits until the daemon handled everything c sent, and returns the
// pages it asked c for meanwhile.
func (c *testClient) settle() (pages []proto.OpenPage) {
	c.t.Helper()
	c.send(proto.Favicon{Dir: "/none"}) // answered to c alone, unlike a state
	c.waitFor("settle", func(m any) bool {
		if p, ok := m.(proto.OpenPage); ok {
			pages = append(pages, p)
		}
		_, ok := m.(proto.FaviconResult)
		return ok
	})
	return pages
}

func (c *testClient) page() proto.OpenPage {
	c.t.Helper()
	return c.waitFor("page", func(m any) bool { _, ok := m.(proto.OpenPage); return ok }).(proto.OpenPage)
}

func (c *testClient) pageAnswer() proto.PageOpened {
	c.t.Helper()
	return c.waitFor("answer", func(m any) bool { _, ok := m.(proto.PageOpened); return ok }).(proto.PageOpened)
}

// noPage checks that c was asked for no page so far.
func (c *testClient) noPage(who string) {
	c.t.Helper()
	if p := c.settle(); len(p) != 0 {
		c.t.Fatalf("%s was asked for %+v", who, p)
	}
}

func pageDaemon(t *testing.T) (sock, pane string) {
	t.Helper()
	sock, stop := run(t, &fakes{statsCalls: map[string]int{}})
	t.Cleanup(stop)
	st := dial(t, sock, "gui").waitState("first session", func(s model.State) bool { return len(s.Panes) == 1 })
	return sock, st.Panes[0].ID
}

// A page goes to a window on another machine that draws the pane, and its
// answer to the command. Nobody else is asked.
func TestOpenPageRemoteWindow(t *testing.T) {
	sock, pane := pageDaemon(t)
	elsewhere := pageWindow(t, sock, "", true)
	far := pageWindow(t, sock, pane, true)
	cli := dial(t, sock, "cli")
	for _, want := range []proto.PageOpened{{Opened: true}, {Why: "denied"}} {
		cli.send(proto.OpenPage{Pane: pane, URL: testPage})
		p := far.page()
		if p.Pane != pane || p.URL != testPage || p.ID == "" {
			t.Fatalf("the window got %+v", p)
		}
		elsewhere.send(proto.PageOpened{Pane: pane, ID: p.ID, Opened: !want.Opened}) // not its page to answer
		elsewhere.noPage("a window that does not draw the pane")
		want.Pane, want.ID = pane, p.ID
		far.send(want)
		if got := cli.pageAnswer(); got != want {
			t.Fatalf("answer %+v, want %+v", got, want)
		}
	}
}

// With no window on another machine drawing the pane, the command opens
// the page itself. An older window never says it takes pages.
func TestOpenPageHere(t *testing.T) {
	sock, pane := pageDaemon(t)
	cli := dial(t, sock, "cli")
	here := func(what string) {
		t.Helper()
		cli.send(proto.OpenPage{Pane: pane, URL: testPage})
		if got := cli.pageAnswer(); !got.Here || got.Opened {
			t.Fatalf("%s: answer %+v", what, got)
		}
	}
	here("no window draws the pane")
	pageWindow(t, sock, "", true)
	here("a window on another machine shows another tab")
	old := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.OpenPageLevel - 1, Kind: "gui"})
	old.send(proto.View{Panes: []string{pane}})
	old.settle()
	here("an older window")
	pageWindow(t, sock, pane, false)
	here("a local window")

	cli.send(proto.OpenPage{Pane: pane, URL: "file:///etc/passwd"})
	waitErr(t, cli, "http")
	old.noPage("an older window")
}

// Of several windows that draw the pane, the one used last gets the page:
// the one last focused on it, or typed into.
func TestOpenPageLastUsedWindow(t *testing.T) {
	sock, pane := pageDaemon(t)
	a, b := pageWindow(t, sock, pane, true), pageWindow(t, sock, pane, true)
	local := pageWindow(t, sock, pane, false)
	cli := dial(t, sock, "cli")
	goes := func(what string, to *testClient) {
		t.Helper()
		cli.send(proto.OpenPage{Pane: pane, URL: testPage})
		if to != nil {
			p := to.page()
			to.send(proto.PageOpened{Pane: pane, ID: p.ID, Opened: true})
		}
		if got := cli.pageAnswer(); got.Here != (to == nil) {
			t.Fatalf("%s: answer %+v", what, got)
		}
		for _, c := range []*testClient{a, b, local} {
			if c != to {
				c.noPage(what)
			}
		}
	}
	use := func(c *testClient, m any) { t.Helper(); c.send(m); c.settle() }
	use(b, proto.SeePane{Pane: pane})
	use(a, proto.SeePane{Pane: pane})
	goes("a focused last", a)
	use(b, proto.Input{Pane: pane, Data: []byte("x")})
	goes("b typed into last", b)
	use(a, proto.SeePane{})
	goes("a lost its focus", b)
	use(local, proto.SeePane{Pane: pane})
	goes("the local window used last", nil)
}

// A command that goes away takes its page back, a window that goes away
// leaves the page to the command, and a window has one page at a time.
func TestOpenPageGone(t *testing.T) {
	sock, pane := pageDaemon(t)
	far := pageWindow(t, sock, pane, true)
	cli := dial(t, sock, "cli")
	cli.send(proto.OpenPage{Pane: pane, URL: testPage})
	p := far.page()
	second := dial(t, sock, "cli")
	second.send(proto.OpenPage{Pane: pane, URL: testPage})
	if got := second.pageAnswer(); got.Here || got.Opened || got.Why == "" {
		t.Fatalf("a second page while one waits: %+v", got)
	}
	cli.conn.Close()
	if got := far.pageAnswer(); got.ID != p.ID {
		t.Fatalf("taken back: %+v, want page %s", got, p.ID)
	}
	second.send(proto.OpenPage{Pane: pane, URL: testPage})
	far.page()
	far.conn.Close()
	if got := second.pageAnswer(); !got.Here {
		t.Fatalf("after its window went: %+v", got)
	}
}

// A page's URL can hold a login code: it reaches no log and no state, the
// saved one or a client's.
func TestOpenPageStaysOutOfLogsAndState(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	f := &fakes{statsCalls: map[string]int{}}
	d, sock, stop := runDaemon(t, f, func(*Options) {})
	stopped := false
	defer func() {
		log.SetOutput(os.Stderr)
		if !stopped {
			stop()
		}
	}()
	st := dial(t, sock, "gui").waitState("first session", func(s model.State) bool { return len(s.Panes) == 1 })
	pane := st.Panes[0].ID
	far := pageWindow(t, sock, pane, true)
	cli := dial(t, sock, "cli")
	cli.send(proto.OpenPage{Pane: pane, URL: testPage})
	far.page()
	bad := dial(t, sock, "cli")
	bad.send(proto.OpenPage{Pane: pane, URL: "ftp://ABCD-1234"})
	waitErr(t, bad, "http")
	bad.send(proto.OpenPage{Pane: pane, URL: "https://example.com/%zzABCD-1234"})
	waitErr(t, bad, "URL")
	d.mu.Lock()
	held, err := json.Marshal([]model.State{d.st, d.snapshot()})
	d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	far.conn.Close()
	cli.pageAnswer()
	stop() // saves
	stopped = true
	log.SetOutput(os.Stderr)
	f.mu.Lock()
	saved, err := json.Marshal(f.saved)
	f.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"log": logged.String(), "state": string(held), "saved state": string(saved)} {
		if text == "" || strings.Contains(text, "ABCD-1234") {
			t.Errorf("%s: %.300s", what, text)
		}
	}
}

// Panes get Options.Browser as BROWSER, unless the daemon's environment
// has one, even an empty one; a preset's own wins.
func TestPaneBrowser(t *testing.T) {
	const ours = "/state/pitwall-browser.js"
	env := func(cmdEnv ...string) []string {
		t.Helper()
		f := &fakes{statsCalls: map[string]int{}}
		d, sock, stop := runDaemon(t, f, func(o *Options) { o.Browser = ours })
		defer stop()
		dial(t, sock, "gui").waitState("first session", func(s model.State) bool { return len(s.Panes) == 1 })
		d.mu.Lock()
		err := d.start("p2", nil, t.TempDir(), model.PortBlock{}, cmdEnv)
		d.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.DeleteFunc(slices.Clone(f.panes[len(f.panes)-1].cfg.Env), func(kv string) bool { return !strings.HasPrefix(kv, "BROWSER=") })
	}
	if v, ok := os.LookupEnv("BROWSER"); ok {
		os.Unsetenv("BROWSER")
		defer os.Setenv("BROWSER", v)
	}
	if got := env(); !slices.Equal(got, []string{"BROWSER=" + ours}) {
		t.Fatalf("none set: %q", got)
	}
	if got := env("BROWSER=firefox"); got[len(got)-1] != "BROWSER=firefox" { // the last one counts
		t.Fatalf("a preset's: %q", got)
	}
	for _, users := range []string{"firefox", ""} {
		t.Setenv("BROWSER", users)
		if got := env(); len(got) != 0 {
			t.Fatalf("the user's %q: %q", users, got)
		}
	}
}
