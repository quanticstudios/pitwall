package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session/acp"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// TestAccounts: with accounts.write a client adds two accounts for one
// provider, each with a private folder of its own; signedIn follows the
// sign-in file's presence alone; removing one leaves its folder, and an
// account written by hand is not removed. Without the scope it only reads.
func TestAccounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the daemon's socket tests run on Unix")
	}
	cfg, base := t.TempDir(), filepath.Join(t.TempDir(), "accounts")
	t.Setenv("XDG_CONFIG_HOME", cfg)
	hand := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(config.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(), []byte("[profiles.hand]\ncodex_home = "+config.Quote(hand)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "web.json")
	_, err := web.Rotate(path)
	must(t, err)
	f, err := web.GrantScope(path, web.AccountsScope, true)
	must(t, err)
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.WebPath, o.Accounts = path, base
		o.Profiles = func() map[string]config.Profile { s, _ := config.Load(); return s.Profiles }
		o.AcpRegistry = func(context.Context) ([]acp.RegistryAgent, time.Time, error) {
			return []acp.RegistryAgent{{ID: "amp-acp", Name: "Amp", Installs: []acp.RegistryInstall{{Kind: "binary"}}}}, time.Unix(1, 0), nil
		}
	})
	t.Cleanup(stop)
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, Scopes: d.webScopes, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	addr := strings.TrimPrefix(hs.URL, "http://")
	plain := dialWeb(t, addr, "arke")
	w, welcome := dialWebToken(t, addr, f.Scopes[web.AccountsScope])
	for _, c := range []string{"listAccounts", "accounts.write", "addAccount", "removeAccount", "listAcpRegistry"} {
		if !slices.Contains(welcome["capabilities"].([]any), any(c)) {
			t.Errorf("welcome lacks %s", c)
		}
	}
	add := func(c *wsClient, name, provider string) map[string]any {
		return c.call(map[string]any{"type": "addAccount", "name": name, "provider": provider})
	}
	if r := add(plain, "work", "codex"); r["code"] != "refused" {
		t.Fatalf("addAccount without the scope: %v", r)
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatalf("the refused command made %s", base)
	}
	for _, name := range []string{"work", "home"} {
		if r := add(w, name, "codex"); r["ok"] != true {
			t.Fatalf("addAccount %s: %v", name, r)
		}
	}
	dir := filepath.Join(base, "work", "codex")
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("%s: %v %v", dir, fi, err)
	}
	for _, c := range []struct{ name, provider, code string }{
		{"work", "codex", "conflict"}, {"../up", "codex", "invalid"}, {"", "codex", "invalid"}, {"x", "gemini", "invalid"},
	} {
		if r := add(w, c.name, c.provider); r["code"] != c.code {
			t.Errorf("addAccount %q %s: %v, want %s", c.name, c.provider, r, c.code)
		}
	}

	list := func() map[string]any {
		t.Helper()
		out := map[string]any{}
		for _, a := range plain.call(map[string]any{"type": "listAccounts"})["data"].(map[string]any)["accounts"].([]any) {
			m := a.(map[string]any)
			out[m["name"].(string)] = m["signedIn"]
		}
		return out
	}
	const secret = "sk-not-a-real-key"
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(secret), 0o000); err != nil { // a read would fail
		t.Fatal(err)
	}
	if l := list(); l["work"] != "yes" || l["home"] != "no" || l["hand"] != "no" || len(l) != 3 {
		t.Fatalf("listAccounts: %v", l)
	}
	env, err := d.chatProfileEnv("work")
	if err != nil || !slices.Contains(env, "CODEX_HOME="+dir) {
		t.Fatalf("a chat under the account gets %v, %v", env, err)
	}
	if !slices.Contains(d.accountPaths(), base) {
		t.Error("the file commands do not refuse the accounts folder")
	}

	remove := func(name string) map[string]any {
		return w.call(map[string]any{"type": "removeAccount", "name": name, "provider": "codex"})
	}
	if r := remove("work"); r["ok"] != true {
		t.Fatalf("removeAccount: %v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "auth.json")); err != nil {
		t.Fatalf("the sign-in went with the account: %v", err)
	}
	if r := remove("work"); r["code"] != "not-found" {
		t.Errorf("a second removeAccount: %v", r)
	}
	if r := remove("hand"); r["code"] != "refused" {
		t.Errorf("removeAccount of one written by hand: %v", r)
	}
	if r := add(w, "work", "codex"); r["ok"] != true || r["data"].(map[string]any)["account"].(map[string]any)["signedIn"] != "yes" {
		t.Errorf("adding it again: %v", r)
	}

	// A link where the folder goes is not followed.
	if err := os.MkdirAll(filepath.Join(base, "evil"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hand, filepath.Join(base, "evil", "codex")); err != nil {
		t.Fatal(err)
	}
	if r := add(w, "evil", "codex"); r["ok"] == true {
		t.Errorf("addAccount through a link: %v", r)
	}
	if b, _ := os.ReadFile(config.Path()); strings.Contains(string(b), "evil") || strings.Contains(string(b), secret) {
		t.Errorf("config.toml: %s", b)
	}

	r := plain.call(map[string]any{"type": "listAcpRegistry"})
	if a := r["data"].(map[string]any)["acpAgents"].([]any); len(a) != 1 || a[0].(map[string]any)["id"] != "amp-acp" {
		t.Errorf("listAcpRegistry: %v", r)
	}
}
