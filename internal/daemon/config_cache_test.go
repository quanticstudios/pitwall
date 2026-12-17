package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
)

// TestRemoteWebSettings: Defaults' Remote and Web follow config.toml as it
// changes, and a caller changing its allow list does not change the next
// caller's.
func TestRemoteWebSettings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	write := func(body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(config.Path()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config.Path(), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// why: an absolute path on every OS; "/srv/one" has no drive on Windows, so config drops it.
	one, two := filepath.Join(t.TempDir(), "one"), filepath.Join(t.TempDir(), "a-longer-two")
	write("[remote]\nenabled = true\n[remote.tailscale]\nallow_users = [\"a@example.com\"]\n[web]\nbundle = '" + one + "'\n")
	o := Defaults()
	r := o.Remote()
	if !r.Enabled || !slices.Equal(r.Tailscale.AllowUsers, []string{"a@example.com"}) || o.Web().Bundle != one {
		t.Fatalf("Remote %+v, Web %+v", r, o.Web())
	}
	r.Tailscale.AllowUsers[0] = "changed"
	if got := o.Remote().Tailscale.AllowUsers; !slices.Equal(got, []string{"a@example.com"}) {
		t.Fatalf("a caller's change leaked into the next: %v", got)
	}
	write("[remote]\nenabled = false\n[web]\nbundle = '" + two + "'\n")
	if o.Remote().Enabled || o.Web().Bundle != two {
		t.Fatalf("after the edit: Remote %+v, Web %+v", o.Remote(), o.Web())
	}
}

// TestClaudeAutoContinueFollowsFile: the cached answer changes as soon as
// settings.json does, and a removed file goes back to Claude's default.
func TestClaudeAutoContinueFollowsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeClaudeContinueFixture(t, path, "off")
	if claudeAutoContinueFile(path) {
		t.Fatal("off read as on")
	}
	if claudeAutoContinueFile(path) {
		t.Fatal("off read as on the second time")
	}
	writeClaudeContinueFixture(t, path, "on")
	if !claudeAutoContinueFile(path) {
		t.Fatal("kept off after the file turned it on")
	}
	writeClaudeContinueFixture(t, path, "off")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !claudeAutoContinueFile(path) {
		t.Fatal("kept off after the file went")
	}
}

// TestClaudeBridgesFollowFiles: a scan sees a session file added, changed
// and removed since the last scan.
func TestClaudeBridgesFollowFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, sid, bridge string) {
		t.Helper()
		body := `{"sessionId":"` + sid + `","startedAt":1,"bridgeSessionId":` + bridge + `}`
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("1.json", "a", "null")
	if got := claudeBridges(dir); len(got) != 1 || got["a"] {
		t.Fatalf("first scan %v", got)
	}
	write("1.json", "a", `"bridge-1"`)
	write("2.json", "b", "null")
	if got := claudeBridges(dir); len(got) != 2 || !got["a"] || got["b"] {
		t.Fatalf("after a change and a new file %v", got)
	}
	got := claudeBridges(dir)
	got["c"] = true // a caller's change stays its own
	if err := os.Remove(filepath.Join(dir, "1.json")); err != nil {
		t.Fatal(err)
	}
	if got := claudeBridges(dir); len(got) != 1 || got["b"] || got["c"] {
		t.Fatalf("after a removal %v", got)
	}
}
