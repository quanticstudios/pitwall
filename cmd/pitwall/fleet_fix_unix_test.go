//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
)

// TestFleetFixCLI: fleet fix against a real daemon and a stand-in agent
// that writes its prompt to a file. An open worker pitwall cannot see
// finish is refused without --force; after its tab closes the round opens
// the tab again and prints its number.
func TestFleetFixCLI(t *testing.T) {
	startRealDaemon(t)
	dir := t.TempDir()
	prompt := filepath.Join(dir, "prompt")
	agent := filepath.Join(dir, "claude")
	if err := os.WriteFile(agent, fmt.Appendf(nil, "#!/bin/sh\nfor last; do :; done\nprintf %%s \"$last\" > %s.new && mv %[1]s.new %[1]s\nexec sleep 60\n", prompt), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Path()
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, fmt.Appendf(nil, "[[agents.preset]]\nname = \"Quick\"\nagent = %q\n\n[fleet]\nenabled = true\n\n[fleet.small]\npreset = \"Quick\"\n", agent), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t)
	t.Chdir(repo)
	code, started, stderr := cliOutput("new", "--json", "-n", "lead", repo, "--", "/bin/sh", "-c", "sleep 60")
	var lead runResult
	if err := json.Unmarshal([]byte(started), &lead); code != 0 || err != nil {
		t.Fatalf("new: %d %s %v", code, stderr, err)
	}
	t.Setenv("PITWALL_PANE", lead.PaneID)
	fleet := func(input string, args ...string) (int, string, string) {
		var out, stderr bytes.Buffer
		code := runFleet(args, strings.NewReader(input), &out, &stderr)
		return code, out.String(), stderr.String()
	}
	if code, _, stderr := fleet(`[{"ticket":"DEMO-1","title":"Fix login"}]`, "set"); code != 0 {
		t.Fatal(stderr)
	}
	if code, _, stderr := worktreeOutput("new", "demo-1", "--lane", "small", "--ticket", "DEMO-1", "--", "Fix the login redirect."); code != 0 {
		t.Fatal(stderr)
	}
	waitPrompt := func(want ...string) {
		t.Helper()
		var got string
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(prompt)
			if got = string(b); strings.Contains(got, want[0]) {
				for _, w := range want {
					if !strings.Contains(got, w) {
						t.Fatalf("prompt lacks %q:\n%s", w, got)
					}
				}
				return
			}
		}
		t.Fatalf("no prompt with %q, last:\n%s", want[0], got)
	}
	waitPrompt("Fix the login redirect.")

	if code, out, stderr := fleet("The query string is lost.", "fix", "DEMO-1", "--review", "-"); code == 0 || out != "" || !strings.Contains(stderr, "--force") {
		t.Fatalf("an open worker of unknown state: %d %q %q", code, out, stderr)
	}
	if code, out, stderr := fleet("The query string is lost.", "fix", "#2", "--review", "-", "--force"); code != 0 || out != "#2\n" {
		t.Fatalf("open tab: %d %q %q", code, out, stderr)
	}
	waitPrompt("fix round 1", "Fix the login redirect.", "The query string is lost.")

	if code, _, stderr := cliOutput("kill", "-f", "#2"); code != 0 {
		t.Fatal(stderr)
	}
	review := filepath.Join(dir, "review.md")
	if err := os.WriteFile(review, []byte("Second review."), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := fleet("", "fix", "DEMO-1", "--review", review, "--rejected", "a cookie", "--rejected", "a global"); code != 0 || out != "#2\n" {
		t.Fatalf("closed tab: %d %q %q", code, out, stderr)
	}
	waitPrompt("fix round 2", "Fix the login redirect.", "Second review.", "- a cookie\n- a global\n")
	if code, _, stderr := fleet("r", "fix", "DEMO-9", "--review", "-"); code != 1 || !strings.Contains(stderr, "no worker") {
		t.Fatalf("unknown worker: %d %q", code, stderr)
	}
}
