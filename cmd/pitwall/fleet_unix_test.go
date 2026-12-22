//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
)

func TestFleetCLI(t *testing.T) {
	startRealDaemon(t)
	cfg := config.Path()
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`[[agents.preset]]
name = "Quick"
agent = "sh"

[fleet]
enabled = true

[fleet.small]
preset = "Quick"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t)
	code, started, stderr := cliOutput("new", "--json", "-n", "lead", repo, "--", "/bin/sh", "-c", "sleep 30")
	if code != 0 {
		t.Fatalf("new: %d %s", code, stderr)
	}
	var lead runResult
	if err := json.Unmarshal([]byte(started), &lead); err != nil || lead.PaneID == "" {
		t.Fatalf("new --json: %v, %s", err, started)
	}
	run := func(input string, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := runFleet(args, strings.NewReader(input), &out, &stderr); code != 0 {
			t.Fatalf("fleet %q: %d %s", args, code, &stderr)
		}
		return out.String()
	}
	t.Setenv("PITWALL_PANE", lead.PaneID)
	run(`[{"ticket":"DEMO-1","title":"First task","stack":"fleet/cli","branch":"demo-1","base_branch":"main","lane":"small","driver":"Quick","mode":"stack-branch"}]`, "set")
	file := filepath.Join(t.TempDir(), "fleet.json")
	if err := os.WriteFile(file, []byte(`{"DEMO-2":{"title":"Second task","branch":"demo-2","base_branch":"demo-1","waits_for":["DEMO-1"],"wait_until":"ci"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	run("", "set", file, "--tab", "#1")
	run("", "choose", "#1")
	out := run("", "ls", "--json")
	var data struct {
		Owner string
		Plans map[string]struct {
			Tasks []struct {
				ID, Title, Stack, Branch, Onto, Lane, Driver string
				WaitsFor                                     []struct{ Task, Until string }
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &data); err != nil {
		t.Fatal(err)
	}
	tasks := data.Plans[data.Owner].Tasks
	if data.Owner == "" || len(tasks) != 2 || tasks[0].ID != "DEMO-1" || tasks[0].Title != "First task" ||
		tasks[0].Stack != "fleet/cli" || tasks[0].Branch != "demo-1" || tasks[0].Onto != "main" ||
		tasks[0].Lane != "small" || tasks[0].Driver != "Quick" || len(tasks[1].WaitsFor) != 1 ||
		tasks[1].WaitsFor[0].Task != "DEMO-1" || tasks[1].WaitsFor[0].Until != "ci" {
		t.Fatalf("ls --json: %s", out)
	}
	if out := run("", "ls"); !strings.Contains(out, "Scope: @"+data.Owner) || !strings.Contains(out, "Second task") {
		t.Fatalf("ls: %s", out)
	}
	run("", "cast", "engineer=neon", "designer=opus")
	if out := run("", "ls"); !strings.Contains(out, "Cast: designer=opus, engineer=neon") {
		t.Fatalf("ls after cast: %s", out)
	}
	run("", "cast", "--clear")
	if out := run("", "ls"); strings.Contains(out, "Cast:") {
		t.Fatalf("ls after cast --clear: %s", out)
	}
	t.Chdir(repo)
	for range 2 {
		if code, out, stderr := worktreeOutput("new", "demo-1", "--ticket", "DEMO-1"); code != 0 || out != "#2\n" {
			t.Fatalf("start or retry: %d %q %s", code, out, stderr)
		}
	}
	if code, _, stderr := cliOutput("kill", "#2"); code != 0 {
		t.Fatalf("kill worker: %d %s", code, stderr)
	}
	if code, out, stderr := worktreeOutput("new", "demo-1", "--ticket", "DEMO-1"); code != 1 || out != "" ||
		!strings.Contains(stderr, `fleet task "DEMO-1"'s tab is closed; run pitwall fleet fix DEMO-1 for a fix round on its branch, or remove the task to start it again`) {
		t.Fatalf("retry of a closed tab: %d %q %s", code, out, stderr)
	}
	run("", "choose", "all")
	run("", "clear")
	if out := run("", "ls"); !strings.Contains(out, "Scope: all\nNo fleet plans.") {
		t.Fatalf("cleared ls: %s", out)
	}
}
