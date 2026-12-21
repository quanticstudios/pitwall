package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/quanticstudios/pitwall/internal/pinned"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// filesDaemon is trustDaemon with a home folder of its own, config
// profiles from *profiles, and a web client with the git.write scope.
func filesDaemon(t *testing.T, profiles *map[string]config.Profile, mu *sync.Mutex, setup ...func(o *Options, home *string)) (*Daemon, *testClient, *wsClient, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the fs commands are served on Linux only")
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	for _, f := range setup {
		f(&Options{}, &home)
	}
	t.Setenv("HOME", home)
	d, sock, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		for _, f := range setup {
			f(o, new(string)) // each setup runs twice: here for Options, above for the home folder
		}
		o.Chats = t.TempDir()
		o.RepoRoot, o.Branch = gitstat.RepoRoot, gitBranch
		o.Profiles = func() map[string]config.Profile {
			mu.Lock()
			defer mu.Unlock()
			return *profiles
		}
	})
	t.Cleanup(stop)
	gui := dial(t, sock, "gui")
	gui.waitState("first session", func(s model.State) bool { return len(s.Workspaces) == 1 })
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	c, welcome := dialWebToken(t, strings.TrimPrefix(hs.URL, "http://"), gitWriteToken)
	for _, typ := range []string{"fsListDir", "fsReadFile", "fsSearchContent", "fsWriteFile"} {
		if !slices.Contains(welcome["capabilities"].([]any), any(typ)) {
			t.Fatalf("welcome lacks %s", typ)
		}
	}
	return d, gui, c, home
}

func fsCall(c *wsClient, typ, chat, path string, extra ...any) map[string]any {
	m := map[string]any{"type": typ, "sessionId": chat, "path": path}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i].(string)] = extra[i+1]
	}
	return c.call(m)
}

// TestWebFSCommands: in a chat whose folder is a trusted repo top, list,
// read, search and write work; a web start elsewhere gives no trust.
func TestWebFSCommands(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]config.Profile{}
	d, gui, c, _ := filesDaemon(t, &profiles, &mu)
	repo := realRepo(t)
	os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("find the needle\n"), 0o600)
	localTab(t, gui, d, repo)
	chat := startIn(t, c, map[string]any{"dir": repo})

	if r := fsCall(c, "fsListDir", chat, "."); r["ok"] != true || !strings.Contains(fmt.Sprint(at(r, "data.entries")), "notes.txt") || at(r, "data.truncated") != false {
		t.Fatalf("fsListDir: %v", r)
	}
	if r := fsCall(c, "fsReadFile", chat, "notes.txt"); at(r, "data.text") != "find the needle\n" {
		t.Fatalf("fsReadFile: %v", r)
	}
	if r := fsCall(c, "fsSearchContent", chat, "", "query", "needle"); r["ok"] != true || !strings.Contains(fmt.Sprint(at(r, "data.matches")), "notes.txt") || at(r, "data.untrackedSearched") != true {
		t.Fatalf("fsSearchContent: %v", r)
	}
	if r := fsCall(c, "fsWriteFile", chat, "out/new.txt", "text", "written"); r["ok"] != true {
		t.Fatalf("fsWriteFile: %v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "out", "new.txt")); string(b) != "written" {
		t.Fatalf("new.txt = %q", b)
	}
	if r := fsCall(c, "fsReadFile", chat, ".git/config"); r["code"] != "refused" {
		t.Fatalf("fsReadFile(.git/config): %v", r)
	}

	// TestWebStartGivesNoTrust: a web start in another repo.
	other := realRepo(t)
	os.WriteFile(filepath.Join(other, "secret.txt"), []byte("needle"), 0o600)
	stranger := startIn(t, c, map[string]any{"dir": other})
	for _, typ := range []string{"fsListDir", "fsReadFile", "fsSearchContent", "fsWriteFile"} {
		if r := fsCall(c, typ, stranger, "secret.txt", "query", "needle", "text", "x"); r["code"] != "refused" || !strings.Contains(fmt.Sprint(r["message"]), "not trusted") {
			t.Errorf("%s in a web tab: %v, want refused", typ, r)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(other, "secret.txt")); string(b) != "needle" {
		t.Error("a write landed in the untrusted repo")
	}
}

// TestWebFSWriteNeedsScope: fsWriteFile needs git.write, and without it
// is neither offered nor run.
func TestWebFSWriteNeedsScope(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]config.Profile{}
	d, gui, _, _ := filesDaemon(t, &profiles, &mu)
	repo := realRepo(t)
	localTab(t, gui, d, repo)
	plain, welcome := dialWebToken(t, webOn(t, d), webToken)
	if slices.Contains(welcome["capabilities"].([]any), any("fsWriteFile")) {
		t.Fatal("welcome offers fsWriteFile without git.write")
	}
	if !slices.Contains(welcome["capabilities"].([]any), any("fsReadFile")) {
		t.Fatal("welcome lacks fsReadFile")
	}
	chat := startIn(t, plain, map[string]any{"dir": repo})
	if r := fsCall(plain, "fsWriteFile", chat, "x.txt", "text", "x"); r["code"] != "refused" || !strings.Contains(fmt.Sprint(r["message"]), "git.write") {
		t.Fatalf("fsWriteFile without the scope: %v", r)
	}
	if _, err := os.Stat(filepath.Join(repo, "x.txt")); err == nil {
		t.Fatal("it wrote")
	}
}

// TestFSAccountFolders: account folders are refused by ID, however they
// are reached: the default folder linked into the repo, a profile folder
// inside it, a profile edited then removed while a chat keeps its folder,
// the folder deleted and made again, the chat archived, and a profile
// folder that is the repo top itself.
func TestFSAccountFolders(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]config.Profile{}
	setProfiles := func(p map[string]config.Profile) { mu.Lock(); profiles = p; mu.Unlock() }
	d, gui, c, home := filesDaemon(t, &profiles, &mu)
	repo := realRepo(t)
	for _, f := range []string{"dotclaude/settings.json", "acct/auth.json", "ok.txt"} {
		os.MkdirAll(filepath.Join(repo, filepath.Dir(f)), 0o700)
		os.WriteFile(filepath.Join(repo, f), []byte("x"), 0o600)
	}
	localTab(t, gui, d, repo)
	chat := startIn(t, c, map[string]any{"dir": repo})
	readable := func(p string) bool {
		t.Helper()
		r := fsCall(c, "fsReadFile", chat, p)
		if r["ok"] != true && r["code"] != "refused" {
			t.Fatalf("fsReadFile(%s): %v", p, r)
		}
		return r["ok"] == true
	}

	// TestFSAccountFolderSymlinked: ~/.claude is a link into the repo.
	if err := os.Symlink(filepath.Join(repo, "dotclaude"), filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	if readable("dotclaude/settings.json") || !readable("ok.txt") {
		t.Fatal("the linked default account folder was served, or ok.txt was not")
	}
	if r := fsCall(c, "fsSearchContent", chat, "dotclaude", "query", "x"); r["code"] != "refused" {
		t.Fatalf("search in the account folder: %v", r)
	}

	// TestFSAccountInsideRepo, then TestFSAccountMovedOrRemoved: a chat
	// started under the profile keeps the folder after config drops it.
	acct := filepath.Join(repo, "acct")
	if !readable("acct/auth.json") {
		t.Fatal("acct refused before any profile names it")
	}
	setProfiles(map[string]config.Profile{"work": {ClaudeConfigDir: acct}})
	if readable("acct/auth.json") {
		t.Fatal("a profile's folder inside the repo was served")
	}
	// TestFSAccountMovedAside: moved away while the guard resolves it and
	// back before the walk, the folder keeps its ID, so its last ID holds.
	if err := os.Rename(acct, acct+".aside"); err != nil {
		t.Fatal(err)
	}
	g, err := d.fsGuard()
	if err := os.Rename(acct+".aside", acct); err != nil {
		t.Fatal(err)
	}
	if err != nil || !slices.Contains(g.Accounts, idOfPath(t, acct)) {
		t.Fatalf("guard while acct was away: %v, %v", g.Accounts, err)
	}
	// TestFSAccountRetargeted: moved away between its resolve and its open,
	// the folder's last ID still protects it.
	accountCheck = func(p string) {
		if p == acct {
			os.Rename(acct, acct+".aside")
		}
	}
	g, err = d.fsGuard()
	accountCheck = nil
	if err := os.Rename(acct+".aside", acct); err != nil {
		t.Fatal(err)
	}
	if err != nil || !slices.Contains(g.Accounts, idOfPath(t, acct)) {
		t.Fatalf("guard while acct moved during its check: %v, %v", g.Accounts, err)
	}
	// TestFSAccountMovedDuringOpen: moved between the open's check and its
	// handle, the open answers conflict; the folder's last ID still holds.
	openAccount = func(abs string) (*os.Root, pinned.ID, error) {
		return nil, pinned.ID{}, chatError{"conflict", abs + " changed while pitwall opened it"}
	}
	g, err = d.fsGuard()
	openAccount = pinned.Open
	if err != nil || !slices.Contains(g.Accounts, idOfPath(t, acct)) {
		t.Fatalf("guard while acct moved during its open: %v, %v", g.Accounts, err)
	}
	kept := startIn(t, c, map[string]any{"dir": repo, "profile": "work"})
	setProfiles(map[string]config.Profile{"work": {ClaudeConfigDir: filepath.Join(home, "elsewhere")}})
	if readable("acct/auth.json") {
		t.Fatal("the folder was served once the profile moved, though a chat keeps it")
	}
	setProfiles(map[string]config.Profile{})
	if readable("acct/auth.json") {
		t.Fatal("the folder was served once the profile was removed, though a chat keeps it")
	}

	// TestFSAccountFolderRecreated.
	os.RemoveAll(acct)
	os.MkdirAll(acct, 0o700)
	os.WriteFile(filepath.Join(acct, "auth.json"), []byte("new"), 0o600)
	if readable("acct/auth.json") {
		t.Fatal("the recreated account folder was served")
	}

	// TestFSAccountArchiveWindow: archived, the chat still protects it.
	if err := gui.request(proto.ChatArchive{Chat: kept}); err != "" {
		t.Fatal(err)
	}
	if readable("acct/auth.json") {
		t.Fatal("served after the chat that had it was archived")
	}

	// TestFSAccountIsRepoTop.
	setProfiles(map[string]config.Profile{"top": {CodexHome: repo}})
	if r := fsCall(c, "fsListDir", chat, "."); r["code"] != "refused" || !strings.Contains(fmt.Sprint(r["message"]), "account folder") {
		t.Fatalf("a repo top that is an account folder: %v", r)
	}
}

// TestFSHomeRefused: a trusted tab whose repo top is the home folder, or
// holds it, is refused. The daemon records the home folder at its start,
// so HOME changed later does not move it.
func TestFSHomeRefused(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]config.Profile{}
	repo := realRepo(t)
	home := filepath.Join(repo, "home")
	os.Mkdir(home, 0o700)
	d, gui, c, _ := filesDaemon(t, &profiles, &mu, func(_ *Options, h *string) { *h = home })
	t.Setenv("HOME", t.TempDir())
	localTab(t, gui, d, repo)
	chat := startIn(t, c, map[string]any{"dir": repo})
	if r := fsCall(c, "fsListDir", chat, "."); r["code"] != "refused" || !strings.Contains(fmt.Sprint(r["message"]), "home folder") {
		t.Fatalf("a repo top that holds the home folder: %v", r)
	}
}

// TestFSPolicyWebAndPhone: one table through /ws's fsReadFile and the
// phone's GET /api/file over HTTP: an untrusted tab, an account folder,
// a hard link, a .git alias, a reserved name and a swapped tab folder get
// the same verdict, code and reason from both (TestPhoneFileUsesGate).
func TestFSPolicyWebAndPhone(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]config.Profile{}
	remoteDir := t.TempDir()
	d, gui, c, _ := filesDaemon(t, &profiles, &mu, func(o *Options, _ *string) { o.RemoteDir = remoteDir })
	repo := realRepo(t)
	for _, f := range []string{"ok.md", "acct/a.md", ".git/x.md", "nul.md"} {
		os.MkdirAll(filepath.Join(repo, filepath.Dir(f)), 0o700)
		os.WriteFile(filepath.Join(repo, f), []byte("# x"), 0o600)
	}
	outside := filepath.Join(t.TempDir(), "key.md")
	os.WriteFile(outside, []byte("secret"), 0o600)
	os.Link(outside, filepath.Join(repo, "hard.md"))
	mu.Lock()
	profiles = map[string]config.Profile{"p": {CodexHome: filepath.Join(repo, "acct")}}
	mu.Unlock()
	localTab(t, gui, d, repo)
	sid := startIn(t, c, map[string]any{"dir": repo})
	other := realRepo(t)
	os.WriteFile(filepath.Join(other, "ok.md"), []byte("# other"), 0o600)
	stranger := startIn(t, c, map[string]any{"dir": other})
	var strangerTab, sidTab string
	(chatHub{d}).on(stranger, func(ch *chat) { strangerTab = ch.cfg.Workspace })
	(chatHub{d}).on(sid, func(ch *chat) { sidTab = ch.cfg.Workspace })
	code, err := remote.Pair(remoteDir, "pixel", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h := d.remoteServer().Handler()
	token := ""
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, strings.NewReader(""))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		} else {
			r = httptest.NewRequest("POST", path, strings.NewReader(`{"code":"`+code+`"}`))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	pr := get("/api/pair")
	var paired struct{ Token string }
	if json.Unmarshal(pr.Body.Bytes(), &paired); paired.Token == "" {
		t.Fatalf("pair: %d %s", pr.Code, pr.Body)
	}
	token = paired.Token
	both := func(sess, tab, p string) (web, ph map[string]any) {
		t.Helper()
		web = fsCall(c, "fsReadFile", sess, p)
		w := get("/api/file?" + url.Values{"tab": {tab}, "path": {p}}.Encode())
		ph = map[string]any{"ok": w.Code == 200, "status": w.Code, "code": w.Header().Get("X-Pitwall-Code"), "message": strings.TrimSpace(w.Body.String())}
		return web, ph
	}
	for _, x := range []struct{ name, sess, tab, path string }{
		{"untrusted tab", stranger, strangerTab, "ok.md"},
		{"account folder", sid, sidTab, "acct/a.md"},
		{"hard link", sid, sidTab, "hard.md"},
		{".git alias", sid, sidTab, ".GIT/x.md"},
		{"reserved name", sid, sidTab, "nul.md"},
	} {
		web, ph := both(x.sess, x.tab, x.path)
		if web["ok"] != false || ph["ok"] != false || web["code"] != ph["code"] || web["message"] != ph["message"] {
			t.Errorf("%s: /ws %v, phone %v; want the same refusal and code", x.name, web, ph)
		}
	}
	if web, ph := both(sid, sidTab, "ok.md"); web["ok"] != true || ph["ok"] != true {
		t.Fatalf("ok.md: /ws %v, phone %v", web, ph)
	}
	// The tab folder swapped for another repo after it was trusted.
	os.Rename(repo, repo+".away")
	t.Cleanup(func() { os.RemoveAll(repo + ".away") })
	os.Rename(other, repo)
	web, ph := both(sid, sidTab, "ok.md")
	if web["code"] != "refused" || ph["code"] != "refused" || ph["status"] != 403 || web["message"] != ph["message"] {
		t.Errorf("swapped folder: /ws %v, phone %v; want the same refusal", web, ph)
	}
}

func idOfPath(t *testing.T, p string) pinned.ID {
	t.Helper()
	r, id, err := pinned.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	return id
}

// heldClose is a provider whose drivers' Close waits for release, and
// says on closing that it began.
type heldClose struct {
	session.Provider
	closing, release chan struct{}
}

func (h heldClose) Start(ctx context.Context, cfg session.Config, from session.Origin, emit func(session.Event)) (session.Driver, error) {
	d, err := h.Provider.Start(ctx, cfg, from, emit)
	return heldDriver{d, h}, err
}

type heldDriver struct {
	session.Driver
	h heldClose
}

func (d heldDriver) Close(ctx context.Context) error {
	select {
	case d.h.closing <- struct{}{}:
	default:
	}
	<-d.h.release
	return d.Driver.Close(ctx)
}

// TestShutdownWaitsForArchive: Serve returns only once a chat archived a
// moment before has its folder in the archive, so nothing writes the chats
// folder after the daemon stops (the linux-fs job's "directory not empty").
func TestShutdownWaitsForArchive(t *testing.T) {
	held := heldClose{fake.New(fake.Options{}), make(chan struct{}, 1), make(chan struct{})}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(held.release) }) })
	chats := t.TempDir()
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: held}
		o.Chats = chats
	})
	r := chatDo(t, d, proto.ChatNew{Dir: t.TempDir()})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	if s := chatDo(t, d, proto.ChatSend{Chat: r.Chat, Text: "hi"}); s.Code != "" {
		t.Fatalf("send: %+v", s) // the provider starts at the first turn
	}
	if a := chatDo(t, d, proto.ChatArchive{Chat: r.Chat}); a.Code != "" {
		t.Fatalf("archive: %+v", a)
	}
	select {
	case <-held.closing:
	case <-time.After(10 * time.Second):
		t.Fatal("the provider's close never began")
	}
	time.AfterFunc(200*time.Millisecond, func() { once.Do(func() { close(held.release) }) })
	stop()
	if _, err := os.Stat(filepath.Join(chats, "archive", r.Chat)); err != nil {
		t.Fatalf("the daemon stopped before the archive: %v", err)
	}
}

// TestFSAccountArchiveWindow: a chat whose profile config dropped keeps
// its account folder refused between its archive and its provider's
// close, and after.
func TestFSAccountArchiveWindow(t *testing.T) {
	var mu sync.Mutex
	held := heldClose{fake.New(fake.Options{}), make(chan struct{}, 1), make(chan struct{})}
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(held.release) }) })
	profiles := map[string]config.Profile{}
	d, gui, c, _ := filesDaemon(t, &profiles, &mu, func(o *Options, _ *string) {
		o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: held}
	})
	repo := realRepo(t)
	acct := filepath.Join(repo, "acct")
	os.MkdirAll(acct, 0o700)
	os.WriteFile(filepath.Join(acct, "auth.json"), []byte("x"), 0o600)
	localTab(t, gui, d, repo)
	reader := startIn(t, c, map[string]any{"dir": repo})
	mu.Lock()
	profiles = map[string]config.Profile{"work": {ClaudeConfigDir: acct}}
	mu.Unlock()
	kept := startIn(t, c, map[string]any{"dir": repo, "profile": "work"})
	if r := c.call(map[string]any{"type": "send", "sessionId": kept, "text": "hi"}); r["ok"] != true {
		t.Fatalf("send: %v", r) // the provider starts at the first turn
	}
	mu.Lock()
	profiles = map[string]config.Profile{}
	mu.Unlock()
	refused := func(when string) {
		t.Helper()
		if r := fsCall(c, "fsReadFile", reader, "acct/auth.json"); r["code"] != "refused" {
			t.Fatalf("%s: %v, want refused", when, r)
		}
	}
	refused("before the archive")
	archived := make(chan string, 1)
	go func() { archived <- gui.request(proto.ChatArchive{Chat: kept}) }()
	select {
	case <-held.closing:
	case <-time.After(10 * time.Second):
		t.Fatal("the provider's close never began")
	}
	refused("between the archive and the provider's close")
	once.Do(func() { close(held.release) })
	if err := <-archived; err != "" {
		t.Fatal(err)
	}
	refused("after the archive")
}

// TestFSAccountSetRace, under -race: requests while config's profiles
// change, a provider switch notes a folder and fails, and the account
// folder is renamed back and forth. The folder is never served, by either
// name, and nothing races.
func TestFSAccountSetRace(t *testing.T) {
	var mu sync.Mutex
	profiles := map[string]config.Profile{}
	d, gui, c, home := filesDaemon(t, &profiles, &mu)
	repo := realRepo(t)
	acct := filepath.Join(repo, "acct")
	os.MkdirAll(acct, 0o700)
	os.WriteFile(filepath.Join(acct, "auth.json"), []byte("x"), 0o600)
	localTab(t, gui, d, repo)
	reader := startIn(t, c, map[string]any{"dir": repo})
	d.noteAccount("kept", []string{"CLAUDE_CONFIG_DIR=" + acct})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			mu.Lock()
			profiles = map[string]config.Profile{"work": {ClaudeConfigDir: []string{acct, filepath.Join(home, "other")}[i%2]}}
			mu.Unlock()
			d.noteAccount("switch", []string{"CODEX_HOME=" + filepath.Join(home, "never-made")}) // a switch that failed to start
		}
	})
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			os.Rename(acct, acct+".aside")
			os.Rename(acct+".aside", acct)
		}
	})
	refusals := 0
	for i := range 100 {
		p := []string{"acct/auth.json", "acct.aside/auth.json"}[i%2]
		r := fsCall(c, "fsReadFile", reader, p)
		if r["code"] == "refused" {
			refusals++
		}
		if r["ok"] == true {
			t.Errorf("%s served while the account folder moved", p)
		}
		if r["code"] != "refused" && r["code"] != "not-found" && r["code"] != "conflict" {
			t.Errorf("%s: %v", p, r)
		}
	}
	close(stop)
	wg.Wait()
	if refusals == 0 {
		t.Fatal("no request reached the account folder")
	}
}
