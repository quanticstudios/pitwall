package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// Codex's /status and agy's /usage or /quota, typed in the window's chat
// or the phone's, show the agent's limits in its own words as a chip and
// a card, and type nothing into the pane: Codex's of the pane's profile,
// with its named limits, and agy's quota groups.
func TestPaneChatUsage(t *testing.T) {
	d, f, call := remoteDaemon(t)
	d.mu.Lock()
	d.st.Panes[0].Provider = model.ProviderAntigravity
	d.st.Activities[d.activityIndex("a")].Provider = model.ProviderAntigravity
	d.mu.Unlock()
	d.o.Limits = func() []flow.Limit {
		return []flow.Limit{
			{Provider: model.ProviderClaude, Windows: []flow.Window{{Minutes: 300, Used: 50}}},
			{Provider: model.ProviderCodex, Profile: "work", Windows: []flow.Window{{Minutes: 300, Used: 80}}},
			{Provider: model.ProviderCodex, Windows: []flow.Window{{Minutes: 10080, Used: 1}}},
			{Provider: model.ProviderCodex, ID: "codex_spark", Name: "GPT-Spark", Windows: []flow.Window{{Minutes: 300, Used: 3}}},
		}
	}
	codexCard := "Weekly limit: 99% left\nGPT-Spark 5h limit: 97% left"
	agyCard := "Gemini Models\nFive Hour Limit Remaining: 98.28%"

	// agy's limits come from `agy usage`, which a test does not run.
	paneRead(t, d, "a", session.Snapshot{}, 0)
	d.mu.Lock()
	pc := d.paneChats["a"]
	d.mu.Unlock()
	pc.usage = func() []flow.Limit {
		return []flow.Limit{{Provider: model.ProviderAntigravity, Name: "Gemini Models", Windows: []flow.Window{{Minutes: 300, Used: 1.72}}}}
	}

	last := func(id string) (cmd, out session.Item) {
		t.Helper()
		snap, _ := paneRead(t, d, id, session.Snapshot{}, 0)
		n := len(snap.Content)
		if n < 2 {
			t.Fatalf("%s: items %+v", id, snap.Content)
		}
		return snap.Content[n-2], snap.Content[n-1]
	}
	// The phone: the same card, as the user's command and a reply of its
	// lines, sent to a pane with no card yet, and nothing queued for it.
	if code, body := call("POST", "/api/send", `{"pane":"b","text":"/status"}`); code != 200 {
		t.Fatalf("phone send: %d %s", code, body)
	}
	es, _, ok := d.phoneChatEntries("b")
	if n := len(es); !ok || n < 2 || es[n-2].Kind != flow.EntryUser || es[n-2].Text != "/status" ||
		es[n-1].Kind != flow.EntryAssistant || es[n-1].Text != "Weekly limit: 99% left\n\nGPT-Spark 5h limit: 97% left" {
		t.Fatalf("phone entries %+v", es)
	}
	d.mu.Lock()
	queued := d.mail.queue["b"]
	d.mu.Unlock()
	if len(queued) != 0 {
		t.Fatalf("phone send queued %+v", queued)
	}

	for _, c := range []struct{ pane, cmd, want string }{{"b", "/status", codexCard}, {"a", "/quota", agyCard}, {"a", " /usage ", agyCard}} {
		time.Sleep(2 * time.Millisecond) // why: a card's id is its millisecond
		r, _ := d.chatRequest(context.Background(), proto.ChatSend{Chat: c.pane, Text: c.cmd})
		if res := r.(proto.ChatResult); res.Code != "" {
			t.Fatalf("%s %q: %+v", c.pane, c.cmd, res)
		}
		cmd, out := last(c.pane)
		if cmd.Phase != session.PhaseCommand || cmd.Text != strings.TrimSpace(c.cmd) || out.Phase != session.PhaseOutput || out.Text != c.want {
			t.Fatalf("%s %q: chip %+v card %+v", c.pane, c.cmd, cmd, out)
		}
	}

	for i := range 2 {
		f.pane(i).mu.Lock()
		in := string(f.pane(i).input)
		f.pane(i).mu.Unlock()
		if strings.Contains(in, "/") {
			t.Fatalf("pane %d got %q typed", i, in)
		}
	}
}

// A usage command another agent has, or one with no limits read, is no
// card: it goes to the pane as before.
func TestPaneChatUsageElse(t *testing.T) {
	some := []flow.Limit{{Windows: []flow.Window{{Minutes: 300, Used: 1}}}}
	for _, c := range []struct {
		prov   model.Provider
		cmd    string
		limits []flow.Limit
	}{{model.ProviderCodex, "/usage", some}, {model.ProviderCodex, "/cost", some}, {model.ProviderAntigravity, "/status", some},
		{model.ProviderCodex, "/status", nil}, {model.ProviderAntigravity, "/usage", nil}} {
		pc := &paneChat{id: "a", path: filepath.Join(t.TempDir(), "none.jsonl"), prov: c.prov, snap: session.Snapshot{SessionID: "a"}}
		pc.tr = pc.transcript()
		pc.usage = func() []flow.Limit { return c.limits }
		if pc.dialog(paneLive{p: &fakePane{}}, c.cmd) || len(pc.snap.Content) != 0 {
			t.Errorf("%s %s with %d limits: a card %+v", c.prov, c.cmd, len(c.limits), pc.snap.Content)
		}
	}
	if !dialogCommand(proto.ChatSend{Text: "/quota"}) {
		t.Error("/quota is no dialog command")
	}
}

// A pane's Codex home names its account: ~/.codex the default, a
// profile's own its limits, and a Codex home or an agy HOME that is not
// one pitwall reads limits for shows no card, so the command reaches the
// agent. With no HOME, PITWALL_PROFILE does, an empty one the default.
func TestPaneChatUsageAccount(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	d, _, _ := remoteDaemon(t)
	home, _ := os.UserHomeDir()
	d.o.Limits = func() []flow.Limit {
		return []flow.Limit{
			{Provider: model.ProviderCodex, Windows: []flow.Window{{Minutes: 300, Used: 10}}},
			{Provider: model.ProviderCodex, Profile: "work", Windows: []flow.Window{{Minutes: 300, Used: 80}}},
		}
	}
	other := filepath.Join(t.TempDir(), "other")
	work := filepath.Join(t.TempDir(), "work")
	d.o.Profiles = func() map[string]config.Profile { return map[string]config.Profile{"work": {CodexHome: work}} }
	d.mu.Lock()
	d.st.Workspaces[0].Profile = "work"
	d.mu.Unlock()
	for _, c := range []struct {
		pane model.Pane
		want []float64 // the Used of each limit, nil for no reader
	}{
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w", Env: []string{"PITWALL_PROFILE=work", "CODEX_HOME=" + work}}, []float64{80}},
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w", Env: []string{"CODEX_HOME=" + work}}, []float64{80}}, // a profile with a Codex home, no PITWALL_PROFILE
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w", Env: []string{"PITWALL_PROFILE=work", "CODEX_HOME=" + filepath.Join(home, ".codex")}}, []float64{10}},
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w"}, []float64{10}}, // the daemon's Codex home, under a tab of profile work
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w", Env: []string{"CODEX_HOME=" + other}}, nil},
		{model.Pane{Provider: model.ProviderAntigravity, WorkspaceID: "w", Env: []string{"HOME=" + other}}, nil},
		{model.Pane{Provider: model.ProviderClaude, WorkspaceID: "w"}, nil},
	} {
		d.mu.Lock()
		read := d.usageLimits(c.pane, d.paneProfile(c.pane))
		d.mu.Unlock()
		if (read == nil) != (c.want == nil) {
			t.Fatalf("%s %q: reader %v", c.pane.Provider, c.pane.Env, read != nil)
		}
		if read == nil {
			continue
		}
		var got []float64
		for _, l := range read() {
			got = append(got, l.Windows[0].Used)
		}
		if !slices.Equal(got, c.want) {
			t.Fatalf("%s %q: %v, want %v", c.pane.Provider, c.pane.Env, got, c.want)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.paneProfile(model.Pane{WorkspaceID: "w", Env: []string{"PITWALL_PROFILE="}}); p != "" {
		t.Errorf("an empty PITWALL_PROFILE is profile %q, want the default", p)
	}
	if p := d.paneProfile(model.Pane{WorkspaceID: "w"}); p != "work" {
		t.Errorf("no PITWALL_PROFILE is profile %q, want the tab's", p)
	}
}

// fakeAgy puts an agy running script on PATH, and once the test ends
// waits for a read of d's still running, which ctx's end stops.
func fakeAgy(t *testing.T, d *Daemon, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake agy is a shell script")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		for !d.routing.agy.Due(time.Now(), true) {
			time.Sleep(10 * time.Millisecond)
		}
	})
}

// serveAgy serves d on a socket with pane a running agy, and dials it as
// the window.
func serveAgy(t *testing.T, d *Daemon) *testClient {
	t.Helper()
	d.mu.Lock()
	d.st.Panes[0].Provider = model.ProviderAntigravity
	d.st.Activities[d.activityIndex("a")].Provider = model.ProviderAntigravity
	d.mu.Unlock()
	dir, err := os.MkdirTemp("", "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel) // why: runs before fakeAgy's wait, and stops its agy
	go d.Serve(ctx, ln)
	return dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: t.TempDir()})
}

// An agy usage command whose read is slow holds up neither the client's
// other messages nor input to other panes.
func TestPaneChatUsageOffLoop(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	fakeAgy(t, d, "exec sleep 5")
	gui := serveAgy(t, d)
	gui.send(proto.ChatSend{Chat: "a", Text: "/usage"})
	gui.send(proto.Input{Pane: "c", Data: []byte("x")})
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		f.pane(2).mu.Lock()
		in := string(f.pane(2).input)
		f.pane(2).mu.Unlock()
		if strings.Contains(in, "x") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("input to another pane waited on agy usage")
		}
	}
}

// With no limits read yet, agy's /usage goes to agy in its place among
// the chat's messages, at once, while the read runs in the background.
func TestPaneChatUsageAgyOrder(t *testing.T) {
	d, _, _ := remoteDaemon(t)
	fakeAgy(t, d, "exec sleep 5")
	gui := serveAgy(t, d)
	start := time.Now()
	gui.send(proto.ChatSend{Chat: "a", Text: "/usage"})
	gui.send(proto.ChatSend{Chat: "a", Text: "hello"})
	var texts []string
	for deadline := time.Now().Add(3 * time.Second); len(texts) < 2; time.Sleep(10 * time.Millisecond) {
		d.mu.Lock()
		texts = texts[:0]
		for _, l := range d.mail.queue["a"] {
			texts = append(texts, l.text)
		}
		d.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("queued %q", texts)
		}
	}
	if !slices.Equal(texts, []string{"/usage", "hello"}) {
		t.Fatalf("agy gets %q", texts)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the sends waited %v on agy usage", time.Since(start))
	}
}

// agy's card comes from its last read at once, while a slow agy usage
// refreshes it.
func TestPaneChatUsageAgyCached(t *testing.T) {
	fixture, err := filepath.Abs("../session/antigravity/testdata/usage-1.6.1.json")
	if err != nil {
		t.Fatal(err)
	}
	d, _, _ := remoteDaemon(t)
	ctx, cancel := context.WithCancel(context.Background())
	fakeAgy(t, d, "cat '"+fixture+"'")
	t.Cleanup(cancel) // why: runs before fakeAgy's wait, and stops the slow agy
	d.mu.Lock()
	d.served = ctx
	read := d.usageLimits(model.Pane{Provider: model.ProviderAntigravity}, "")
	d.mu.Unlock()
	if l := read(); len(l) != 0 {
		t.Fatalf("a cold read waited for agy: %d limits", len(l))
	}
	for deadline := time.Now().Add(3 * time.Second); len(d.routing.agy.Cached()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no limits from the fake agy")
		}
	}
	for !d.routing.agy.Due(time.Now(), true) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.WriteFile(filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "agy"), []byte("#!/bin/sh\nexec sleep 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if l := read(); len(l) == 0 || time.Since(start) > time.Second {
		t.Fatalf("%d limits after %v", len(l), time.Since(start))
	}
}
