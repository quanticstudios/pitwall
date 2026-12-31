package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestProfileDirs: adding and removing an account's folder touches only its
// own table, and the last folder takes the profile with it.
func TestProfileDirs(t *testing.T) {
	const src = "# mine\n[profiles.home]\nlabel = \"Home\" # keep\nclaude_config_dir = \"~/.claude-home\"\n\n[theme]\nname = \"aide-dark\"\n"
	dir := t.TempDir()
	path, codex, claude := filepath.Join(dir, "config.toml"), filepath.Join(dir, "codex"), filepath.Join(dir, "claude")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	do := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	do(AddProfileDir(path, "work", "codex_home", codex, `W "1"`, "#60a5fa"))
	do(AddProfileDir(path, "work", "claude_config_dir", claude, "", ""))
	s, probs := LoadFile(path)
	if want := (Profile{Label: `W "1"`, Color: "#60a5fa", ClaudeConfigDir: claude, CodexHome: codex}); s.Profiles["work"] != want || len(probs) > 0 {
		t.Fatalf("added %+v %v", s.Profiles["work"], probs)
	}
	do(RemoveProfileDir(path, "work", "codex_home"))
	if s, _ := LoadFile(path); s.Profiles["work"].ClaudeConfigDir == "" || s.Profiles["work"].CodexHome != "" || s.Profiles["work"].Label == "" {
		t.Fatalf("one folder left: %+v", s.Profiles["work"])
	}
	do(RemoveProfileDir(path, "work", "claude_config_dir"))
	if b, _ := os.ReadFile(path); string(b) != src+"\n" {
		t.Fatalf("after both are gone:\n%s", b)
	}
	for name, want := range map[string]bool{"work": true, "a-b_2": true, "": false, "..": false, "a/b": false, "a.b": false, "-x": false, "a b": false} {
		if ProfileName(name) != want {
			t.Errorf("ProfileName(%q) = %v", name, !want)
		}
	}
}
