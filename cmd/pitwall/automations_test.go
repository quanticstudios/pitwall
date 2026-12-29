package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/store"
)

func TestAutomationsCLI(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(), []byte("[[automations]]\nname='check'\nrepo='"+t.TempDir()+"'\nagent='codex'\nprompt='review'\nevent='tab_done'\n[sidebar]\nwidth='wide'"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"automations", "ls"}, {"automations", "trigger", "check", "--dry-run"}} {
		var out, errOut bytes.Buffer
		if err := sessionCommand(args, nil, &out, &errOut); err != nil || !strings.Contains(out.String(), "check\t") || strings.Contains(out.String(), "warning") || !strings.Contains(errOut.String(), "warning: ") {
			t.Fatalf("%v: %v %.80s %.80s", args, err, out.String(), errOut.String())
		}
	}
	// A syntax error drops the whole file, so it must not list nothing and succeed.
	if err := os.WriteFile(config.Path(), []byte("[[automations]\nname='check'"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"automations", "ls"}, {"automations", "trigger", "check", "--dry-run"}} {
		var out bytes.Buffer
		if err := sessionCommand(args, nil, &out, &out); err == nil || !strings.Contains(err.Error(), "check config") {
			t.Fatalf("%v: got %v", args, err)
		}
	}
}

// ls shows each check's last run; a dry run shows the check and runs nothing.
func TestAutomationsCheckCLI(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	repo := t.TempDir()
	row := func(name, more string) string {
		return "[[automations]]\nname='" + name + "'\nrepo='" + repo + "'\nagent='codex'\nprompt='review {{check}}'\nevent='tab_done'\n" + more
	}
	data := row("plain", "") + row("fresh", "check='echo x >ran'\n") + row("ran", "check='make todo'\ncheck_timeout='2m'\n")
	if err := os.MkdirAll(config.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	saved, err := json.Marshal(map[string]daemon.AutomationCheck{"ran": {At: at, Result: "failed: exit 2: no rule\tx"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteAtomic(daemon.AutomationChecksPath(), saved); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) []string {
		t.Helper()
		var out, errOut bytes.Buffer
		if err := sessionCommand(append([]string{"automations"}, args...), nil, &out, &errOut); err != nil || errOut.Len() != 0 {
			t.Fatalf("%v: %v %s", args, err, errOut.String())
		}
		return strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	}
	want := []string{"guarded=true", "\tlast_check=never", "\tlast_check=" + at.Local().Format(time.RFC3339) + "\t\"failed: exit 2: no rule\\tx\""}
	lines := run("ls")
	if len(lines) != len(want) {
		t.Fatalf("%q", lines)
	}
	for i, w := range want {
		if !strings.HasSuffix(lines[i], w) {
			t.Errorf("line %q, want end %q", lines[i], w)
		}
	}
	if got := run("trigger", "ran", "--dry-run"); len(got) != 1 || !strings.HasSuffix(got[0], "\tcheck=\"make todo\"\tcheck_timeout=2m0s") {
		t.Errorf("dry run %q", got)
	}
	run("trigger", "fresh", "--dry-run")
	if _, err := os.Stat(filepath.Join(repo, "ran")); err == nil {
		t.Error("the dry run ran the check")
	}
}
