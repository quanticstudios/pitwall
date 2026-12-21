package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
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
