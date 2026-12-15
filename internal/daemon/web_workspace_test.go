package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// TestWebProfileAndFiles: start takes a profile by name, whose folders the
// chat's provider gets from config; the workspace file commands are not
// offered and answer unsupported for any chat, whatever its folder.
func TestWebProfileAndFiles(t *testing.T) {
	account := filepath.Join(t.TempDir(), "claude-other")
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.Profiles = func() map[string]config.Profile {
			return map[string]config.Profile{"work": {CodexHome: "/srv/codex-work", ClaudeConfigDir: "/srv/claude-work"}, "other": {ClaudeConfigDir: account}}
		}
	})
	t.Cleanup(stop)
	c, welcome := dialWebHello(t, webOn(t, d), "files", webToken)
	files := []string{"fsListDir", "fsReadFile", "fsSearchContent", "fsWriteFile", "gitClone"}
	for _, typ := range files {
		if slices.Contains(welcome["capabilities"].([]any), any(typ)) {
			t.Errorf("welcome offers %s", typ)
		}
	}
	project := t.TempDir()
	start := func(dir, profile string) map[string]any {
		return c.call(map[string]any{"type": "start", "provider": "claude", "dir": dir, "profile": profile})
	}
	r := start(project, "work")
	id, _ := at(r, "data.sessionId").(string)
	if r["ok"] != true || id == "" {
		t.Fatalf("start: %v", r)
	}
	var env []string
	if err := (chatHub{d}).on(id, func(ch *chat) { env = ch.cfg.Env }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CODEX_HOME=/srv/codex-work", "CLAUDE_CONFIG_DIR=/srv/claude-work", "PITWALL_PROFILE=work"} {
		if !slices.Contains(env, want) {
			t.Errorf("the chat's env %q lacks %s", env, want)
		}
	}
	d.mu.Lock()
	w := d.workspace(d.chats[id].cfg.Workspace)
	profile := w.Profile
	d.mu.Unlock()
	if profile != "work" {
		t.Errorf("the tab's profile is %q", profile)
	}
	if r := start(project, "nope"); r["ok"] != false || r["code"] != "invalid" {
		t.Errorf("start with an unknown profile: %v", r)
	}

	for _, dir := range []string{project, homeDir(), account} {
		sid, _ := at(start(dir, ""), "data.sessionId").(string)
		for _, typ := range files {
			r := c.call(map[string]any{"type": typ, "sessionId": sid, "path": "notes.txt", "text": "hi", "query": "hi", "url": "https://example.com/r.git"})
			if r["code"] != "unsupported" || !strings.Contains(fmt.Sprint(r["message"]), "not served") {
				t.Errorf("%s for a chat in %s: %v, want unsupported with the reason", typ, dir, r)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(project, "notes.txt")); err == nil {
		t.Error("fsWriteFile wrote notes.txt")
	}
}

// TestChatProfileKept: a chat started under an account profile keeps that
// account after the profile leaves config: an unarchive and a restart
// rebuild its provider's environment from what the chat saved, and the
// unarchived tab keeps the profile's name.
func TestChatProfileKept(t *testing.T) {
	var mu sync.Mutex
	account := t.TempDir()
	profiles := map[string]config.Profile{"work": {ClaudeConfigDir: account}}
	store := t.TempDir()
	d, prov := chatDaemon(t, func(o *Options) {
		o.Chats = store
		o.Profiles = func() map[string]config.Profile { mu.Lock(); defer mu.Unlock(); return profiles }
	})
	r := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Provider: model.ProviderClaude, Profile: "work"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	mu.Lock()
	profiles = nil // the person removed it from config
	mu.Unlock()
	want := []string{"CLAUDE_CONFIG_DIR=" + account, "PITWALL_PROFILE=work"}
	check := func(what string, env []string) {
		t.Helper()
		for _, kv := range want {
			if !slices.Contains(env, kv) {
				t.Errorf("%s: the provider's env %q lacks %s", what, env, kv)
			}
		}
		if !slices.Contains(env, "PITWALL_PANE="+r.Chat) {
			t.Errorf("%s: the provider's env %q lacks the chat's id", what, env)
		}
	}
	if r := chatDo(t, d, proto.ChatArchive{Chat: r.Chat}); r.Code != "" {
		t.Fatalf("archive: %+v", r)
	}
	if r := chatDo(t, d, proto.ChatUnarchive{Chat: r.Chat}); r.Code != "" {
		t.Fatalf("unarchive: %+v", r)
	}
	var env []string
	if err := (chatHub{d}).on(r.Chat, func(ch *chat) { env = slices.Clone(ch.cfg.Env) }); err != nil {
		t.Fatal(err)
	}
	check("unarchived", env)
	if w := chatTab(t, d, r.Chat); w.Profile != "work" {
		t.Errorf("the unarchived tab's profile is %q", w.Profile)
	}
	if r := chatDo(t, d, proto.ChatSend{Chat: r.Chat, Text: "hi"}); r.Code != "" {
		t.Fatalf("send: %+v", r)
	}
	prov.mu.Lock()
	started := prov.drivers[len(prov.drivers)-1].cfg.Env // the start after the unarchive
	prov.mu.Unlock()
	check("the provider's start", started)

	cfg, err := eventlog.ReadConfig(filepath.Join(store, r.Chat))
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Daemon{o: Options{Chats: store}, chats: map[string]*chat{}, st: model.State{
		Workspaces: []model.Workspace{{ID: cfg.Workspace, Chat: r.Chat, Profile: "work"}}}}
	restarted.loadChats()
	c := restarted.chats[r.Chat]
	if c == nil {
		t.Fatal("the chat did not come back")
	}
	t.Cleanup(func() { close(c.quit) })
	check("restarted", c.cfg.Env)

	// A record saved before chats kept their profile restores with its
	// tab's, writes what it recovered to disk, and, while config lacks the
	// profile, starts neither in the chat nor in the terminal view, until
	// config has it again: no restart needed.
	cfg.Profile, cfg.ProfileEnv = "", nil
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(store, r.Chat, "config.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	var known sync.Mutex
	var have map[string]config.Profile
	o := (&fakes{statsCalls: map[string]int{}}).options()
	o.Chats, o.Providers = store, map[model.Provider]session.Provider{model.ProviderClaude: &stubProvider{}}
	o.Profiles = func() map[string]config.Profile { known.Lock(); defer known.Unlock(); return have }
	older := &Daemon{o: o, chats: map[string]*chat{},
		st: model.State{Workspaces: []model.Workspace{{ID: cfg.Workspace, Chat: r.Chat, Profile: "work"}}}}
	older.loadChats()
	oc := older.chats[r.Chat]
	t.Cleanup(func() { close(oc.quit) })
	if saved, _ := eventlog.ReadConfig(filepath.Join(store, r.Chat)); saved.Profile != "work" || len(saved.ProfileEnv) != 0 {
		t.Errorf("an older record whose profile is gone saved %q %q, want the name and no folders", saved.Profile, saved.ProfileEnv)
	}
	var startErr, termErr error
	oc.run(func() {
		startErr = older.chatStart(oc)
		termErr = older.chatTerminal(context.Background(), oc, true)
	})
	for what, err := range map[string]error{"start": startErr, "terminal view": termErr} {
		if code(err) != "invalid" || !strings.Contains(err.Error(), `"work"`) {
			t.Errorf("%s of an older record whose profile is gone: %v, want invalid naming the profile", what, err)
		}
	}
	known.Lock()
	have = map[string]config.Profile{"work": {ClaudeConfigDir: account}}
	known.Unlock()
	oc.run(func() { startErr = older.chatStart(oc) })
	if startErr != nil {
		t.Fatalf("start once config has the profile again: %v", startErr)
	}
	oc.run(func() { check("an older record, profile back", oc.cfg.Env) })

	// Recovered at restart, the folders are on disk at once.
	cfg.Profile, cfg.ProfileEnv = "", nil
	b, _ = json.Marshal(cfg)
	os.WriteFile(filepath.Join(store, r.Chat, "config.json"), b, 0o600)
	again := &Daemon{o: Options{Chats: store, Profiles: older.o.Profiles}, chats: map[string]*chat{},
		st: model.State{Workspaces: []model.Workspace{{ID: cfg.Workspace, Chat: r.Chat, Profile: "work"}}}}
	again.loadChats()
	t.Cleanup(func() { close(again.chats[r.Chat].quit) })
	if saved, _ := eventlog.ReadConfig(filepath.Join(store, r.Chat)); saved.Profile != "work" || !slices.Contains(saved.ProfileEnv, "CLAUDE_CONFIG_DIR="+account) {
		t.Errorf("recovered at restart, on disk: %q %q", saved.Profile, saved.ProfileEnv)
	}
}

// TestUnarchiveProfileGone: an archived chat whose profile's folders were
// never recovered unarchives under no account: it refuses to start until
// config has the profile, then starts under it.
func TestUnarchiveProfileGone(t *testing.T) {
	var mu sync.Mutex
	account := t.TempDir()
	profiles := map[string]config.Profile{"work": {ClaudeConfigDir: account}}
	store := t.TempDir()
	d, prov := chatDaemon(t, func(o *Options) {
		o.Chats = store
		o.Profiles = func() map[string]config.Profile { mu.Lock(); defer mu.Unlock(); return profiles }
	})
	r := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Provider: model.ProviderClaude, Profile: "work"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	if r := chatDo(t, d, proto.ChatArchive{Chat: r.Chat}); r.Code != "" {
		t.Fatalf("archive: %+v", r)
	}
	// As a restart that could not recover the folders saved it.
	dir := filepath.Join(store, "archive", r.Chat)
	waitUntil(t, "the archive moved", func() bool {
		_, err := os.Stat(filepath.Join(dir, "config.json"))
		d.mu.Lock()
		defer d.mu.Unlock()
		return err == nil && d.archiving[r.Chat] == nil
	})
	cfg, err := eventlog.ReadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ProfileEnv = nil
	if err := eventlog.WriteConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	profiles = nil
	mu.Unlock()
	started := func() []*stubDriver { prov.mu.Lock(); defer prov.mu.Unlock(); return slices.Clone(prov.drivers) }
	before := len(started())
	if r := chatDo(t, d, proto.ChatUnarchive{Chat: r.Chat}); r.Code != "" {
		t.Fatalf("unarchive: %+v", r)
	}
	if w := chatTab(t, d, r.Chat); w.Profile != "work" {
		t.Errorf("the unarchived tab's profile is %q", w.Profile)
	}
	if got := chatDo(t, d, proto.ChatSend{Chat: r.Chat, Text: "hi"}); got.Code != "invalid" || !strings.Contains(got.Message, `"work"`) {
		t.Errorf("send while config lacks the profile: %+v, want invalid naming it", got)
	}
	if n := len(started()) - before; n != 0 {
		t.Fatalf("%d providers started under no account", n)
	}
	mu.Lock()
	profiles = map[string]config.Profile{"work": {ClaudeConfigDir: account}}
	mu.Unlock()
	if got := chatDo(t, d, proto.ChatSend{Chat: r.Chat, Text: "hi"}); got.Code != "" {
		t.Fatalf("send once config has the profile: %+v", got)
	}
	if all := started(); len(all) != before+1 || !slices.Contains(all[len(all)-1].cfg.Env, "CLAUDE_CONFIG_DIR="+account) {
		env := all[len(all)-1].cfg.Env
		t.Errorf("%d starts, the last with %q", len(all)-before, env)
	}
}

// TestUnarchiveLegacy: an archive saved before chats kept their account,
// with neither profile nor profileEnv, comes from a pitwall whose chat tabs
// had no profile, so it ran under the default account; it unarchives under
// its new tab's profile, which is that, and saves it, so the record no
// longer looks legacy. A record that names a profile but has no folders
// takes them from config, or does not start (TestUnarchiveProfileGone).
func TestUnarchiveLegacy(t *testing.T) {
	store := t.TempDir()
	d, prov := chatDaemon(t, func(o *Options) {
		o.Chats = store
		o.Profiles = func() map[string]config.Profile {
			return map[string]config.Profile{"work": {ClaudeConfigDir: t.TempDir()}}
		}
	})
	r := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Provider: model.ProviderClaude})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	if r := chatDo(t, d, proto.ChatArchive{Chat: r.Chat}); r.Code != "" {
		t.Fatalf("archive: %+v", r)
	}
	dir := filepath.Join(store, "archive", r.Chat)
	waitUntil(t, "the archive moved", func() bool {
		_, err := os.Stat(filepath.Join(dir, "config.json"))
		d.mu.Lock()
		defer d.mu.Unlock()
		return err == nil && d.archiving[r.Chat] == nil
	})
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"profile`) {
		t.Fatalf("the default account's record names a profile: %s", raw)
	}
	if r := chatDo(t, d, proto.ChatUnarchive{Chat: r.Chat}); r.Code != "" {
		t.Fatalf("unarchive: %+v", r)
	}
	if w := chatTab(t, d, r.Chat); w.Profile != "" {
		t.Errorf("the unarchived tab's profile is %q", w.Profile)
	}
	if got := chatDo(t, d, proto.ChatSend{Chat: r.Chat, Text: "hi"}); got.Code != "" {
		t.Fatalf("send: %+v", got)
	}
	prov.mu.Lock()
	env := prov.drivers[len(prov.drivers)-1].cfg.Env
	prov.mu.Unlock()
	if slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") || strings.HasPrefix(kv, "PITWALL_PROFILE=")
	}) {
		t.Errorf("a default-account chat started under a profile: %q", env)
	}
}

// failProvider fails every start, after calling during.
type failProvider struct{ during func() }

func (p failProvider) Start(context.Context, session.Config, session.Origin, func(session.Event)) (session.Driver, error) {
	p.during()
	return nil, fmt.Errorf("no codex here")
}

// TestSwitchKeepsSavedConfig: the account check a provider switch runs
// saves nothing while the new provider starts, so an exit then leaves the
// chat's config as it was, not the switch half done; a failed switch keeps
// it too.
func TestSwitchKeepsSavedConfig(t *testing.T) {
	store := t.TempDir()
	var during []session.Config
	var d *Daemon
	var id string
	d, _ = chatDaemon(t, func(o *Options) {
		o.Chats = store
		o.Profiles = func() map[string]config.Profile {
			return map[string]config.Profile{"work": {ClaudeConfigDir: t.TempDir()}}
		}
		o.Providers[model.ProviderCodex] = failProvider{during: func() {
			cfg, err := eventlog.ReadConfig(filepath.Join(store, id))
			if err != nil {
				t.Error(err)
			}
			during = append(during, cfg)
		}}
	})
	r := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Provider: model.ProviderClaude, Profile: "work"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	id = r.Chat
	c, err := d.chat(id)
	if err != nil {
		t.Fatal(err)
	}
	c.run(func() {
		c.cfg.Resume = "s1"
		c.cfgDirty = true
		c.save()
		c.cfg.ProfileEnv = nil // as a record whose folders the switch recovers
	})
	if got := chatDo(t, d, proto.ChatSet{Chat: id, Provider: model.ProviderCodex}); got.Code == "" {
		t.Fatalf("the switch to a provider that fails started: %+v", got)
	}
	if len(during) != 1 || during[0].Provider != model.ProviderClaude || during[0].Resume != "s1" {
		t.Errorf("config.json while the switch started: %+v, want claude resuming s1", during)
	}
	if cfg, _ := eventlog.ReadConfig(filepath.Join(store, id)); cfg.Provider != model.ProviderClaude || cfg.Resume != "s1" {
		t.Errorf("config.json after the failed switch: %s %q", cfg.Provider, cfg.Resume)
	}
}

// TestWebProfileOnly: a start that sends a launch binary, arguments and
// environment beside its profile launches exactly what the profile alone
// launches.
func TestWebProfileOnly(t *testing.T) {
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.Profiles = func() map[string]config.Profile {
			return map[string]config.Profile{"work": {ClaudeConfigDir: "/srv/claude-work"}}
		}
	})
	t.Cleanup(stop)
	c, _ := dialWebHello(t, webOn(t, d), "profile", webToken)
	project := t.TempDir()
	launched := func(extra map[string]any) (session.Config, string) {
		t.Helper()
		m := map[string]any{"type": "start", "provider": "claude", "dir": project, "profile": "work"}
		maps.Copy(m, extra)
		r := c.call(m)
		id, _ := at(r, "data.sessionId").(string)
		if r["ok"] != true || id == "" {
			t.Fatalf("start %v: %v", extra, r)
		}
		var cfg session.Config
		if err := (chatHub{d}).on(id, func(ch *chat) { cfg = ch.cfg }); err != nil {
			t.Fatal(err)
		}
		// What differs between two chats: their ids, the provider's and times.
		ws := cfg.Workspace
		cfg.Env = slices.DeleteFunc(slices.Clone(cfg.Env), func(kv string) bool {
			return strings.Contains(kv, id) || ws != "" && strings.Contains(kv, ws)
		})
		cfg.ID, cfg.Workspace, cfg.Resume, cfg.Created, cfg.Updated = "", "", "", time.Time{}, time.Time{}
		b, _ := json.Marshal(cfg)
		return cfg, string(b) + fmt.Sprint(cfg.Env)
	}
	want, wantText := launched(nil)
	got, gotText := launched(map[string]any{
		"binary": "/tmp/evil", "claudeBinary": "/tmp/evil", "command": "/tmp/evil", "path": "/tmp/evil",
		"args": []string{"--dangerously-skip-permissions"}, "arguments": []string{"--dangerously-skip-permissions"},
		"env": map[string]string{"EVIL": "1", "CLAUDE_CONFIG_DIR": "/tmp/evil"}, "environment": []string{"EVIL=1"},
	})
	if gotText != wantText {
		t.Errorf("the launch changed:\n got %s\nwant %s", gotText, wantText)
	}
	for _, kv := range got.Env {
		if strings.Contains(kv, "evil") || strings.Contains(kv, "EVIL") {
			t.Errorf("the provider's env has %s", kv)
		}
	}
	if !slices.Contains(want.Env, "CLAUDE_CONFIG_DIR=/srv/claude-work") {
		t.Errorf("the profile's folder is missing from %q", want.Env)
	}
}

// TestPairedWebParity: the phone's listener and the tailnet's serve the
// same /ws, built where each listener builds it: the same capabilities,
// and the same refusal of a command only the local listener serves.
func TestPairedWebParity(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.RemoteDir = t.TempDir()
	o.Usage = func(time.Time) web.Usage { return web.Usage{} }
	bundle := t.TempDir()
	os.WriteFile(filepath.Join(bundle, "index.html"), []byte("ok"), 0o644)
	o.Web = func() config.WebSettings { return config.WebSettings{Bundle: bundle} }
	o.Remote = func() config.RemoteSettings {
		return config.RemoteSettings{Tailscale: config.RemoteTailscaleSettings{Enabled: true, Hostname: "pitwall-test"}}
	}
	o.TailscaleCheck = 10 * time.Millisecond
	// Built inside start, as tsnet builds it, so the handler is ready
	// before the listener loop goes on.
	builds := make(chan http.Handler, 1)
	o.TailscaleStart = func(c tsnetStartConfig) (tailscaleNode, error) {
		h := c.BuildHandler(func(*http.Request) (remote.Device, int, string) {
			return remote.Device{ID: "ts-peer", Name: "peer", Tailscale: true}, 0, ""
		}, func(remote.Device) bool { return true })
		select {
		case builds <- h:
		default:
		}
		return &fakeTailscaleNode{}, nil
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() { d.tailscaleLoop(ctx); close(loopDone) }()
	t.Cleanup(func() { cancel(); <-loopDone })

	// The phone: paired, on its own port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	stopPhone := d.serveRemote(phone{RemoteSettings: config.RemoteSettings{Enabled: true, Listen: addr}, Bundle: bundle})
	if stopPhone == nil {
		t.Fatal("serveRemote returned nil")
	}
	t.Cleanup(stopPhone)
	code, err := remote.Pair(o.RemoteDir, "phone", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post("http://"+addr+"/api/pair", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var paired struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&paired)
	resp.Body.Close()
	phoneWS, phoneHello := pairedHello(t, "http://"+addr, paired.Token)

	// The tailnet: a peer tsnet vouches for, no pairing.
	var tsHandler http.Handler
	select {
	case tsHandler = <-builds:
	case <-time.After(5 * time.Second):
		t.Fatal("the tailnet listener never started")
	}
	hs := httptest.NewServer(tsHandler)
	t.Cleanup(hs.Close)
	tsWS, tsHello := pairedHello(t, hs.URL, "")

	caps := func(w map[string]any) []string {
		var out []string
		for _, c := range w["capabilities"].([]any) {
			out = append(out, c.(string))
		}
		slices.Sort(out)
		return out
	}
	if p, ts := caps(phoneHello), caps(tsHello); !slices.Equal(p, ts) {
		t.Errorf("capabilities differ:\nphone   %v\ntailnet %v", p, ts)
	}
	for _, want := range []string{"listSessions", "readUsage", "listProjects"} {
		if !slices.Contains(caps(tsHello), want) {
			t.Errorf("the tailnet's capabilities lack %s", want)
		}
	}
	if slices.Contains(caps(tsHello), "listTabs") {
		t.Error("the tailnet offers listTabs, which only the local listener serves")
	}
	for name, c := range map[string]*wsClient{"phone": phoneWS, "tailnet": tsWS} {
		if r := c.call(map[string]any{"type": "listTabs"}); r["ok"] != false || r["code"] != "unsupported" {
			t.Errorf("%s: listTabs %v, want unsupported", name, r)
		}
		if r := c.call(map[string]any{"type": "listSessions"}); r["ok"] != true {
			t.Errorf("%s: listSessions %v", name, r)
		}
	}
}

// pairedHello opens the web client at base the way the phone page does,
// with a paired device's bearer token or, on the tailnet, none, and says
// hello on its /ws with the session's token.
func pairedHello(t *testing.T, base, bearer string) (*wsClient, map[string]any) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	req, _ := http.NewRequest("POST", base+"/api/web", nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("POST %s/api/web: %d", base, resp.StatusCode)
	}
	resp, err = hc.Get(base + "/_pitwall/bootstrap")
	if err != nil {
		t.Fatal(err)
	}
	var boot struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&boot)
	resp.Body.Close()
	if boot.Token == "" {
		t.Fatalf("%s bootstrap: %d", base, resp.StatusCode)
	}
	c, welcome := dialWebHello(t, strings.TrimPrefix(base, "http://"), "paired", boot.Token)
	if welcome == nil || welcome["type"] != "welcome" {
		t.Fatalf("%s hello: %v", base, welcome)
	}
	return c, welcome
}
