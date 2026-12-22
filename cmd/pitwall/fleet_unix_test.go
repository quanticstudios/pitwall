//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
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

// TestFleetLsOverlaps: fleet ls names two workers whose branches conflict,
// in text and --json, with no plan and no pull request, and the shared file
// that merges cleanly apart from the one that does not.
func TestFleetLsOverlaps(t *testing.T) {
	startRealDaemon(t)
	repo := gitRepo(t)
	git := func(args ...string) {
		t.Helper()
		args = append([]string{"-C", repo, "-c", "user.name=CLI Test", "-c", "user.email=cli@example.invalid", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	commit := func(proto, notes string) {
		t.Helper()
		for name, text := range map[string]string{"proto.txt": proto, "notes.txt": notes} {
			if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		git("add", "proto.txt", "notes.txt")
		git("commit", "--quiet", "-m", "work")
	}
	commit("level 1\n", "1\n2\n3\n4\n5\n")
	git("switch", "--quiet", "-c", "demo-1")
	commit("level 2\n", "one\n2\n3\n4\n5\n")
	git("switch", "--quiet", "-c", "demo-2", "main")
	commit("level 3\n", "1\n2\n3\n4\nfive\n")
	git("switch", "--quiet", "main")

	code, started, stderr := cliOutput("new", "--json", "-n", "lead", repo, "--", "/bin/sh", "-c", "sleep 60")
	if code != 0 {
		t.Fatalf("new: %d %s", code, stderr)
	}
	var lead runResult
	if err := json.Unmarshal([]byte(started), &lead); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PITWALL_PANE", lead.PaneID)
	t.Chdir(repo)
	ls := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := runFleet(append([]string{"ls"}, args...), strings.NewReader(""), &out, &stderr); code != 0 {
			t.Fatalf("fleet ls: %d %s", code, &stderr)
		}
		return out.String()
	}
	if out := ls("--json"); !strings.Contains(out, `"overlaps":[]`) {
		t.Fatalf("ls --json without workers: %s", out)
	}
	for _, b := range []string{"demo-1", "demo-2"} {
		if code, _, stderr := worktreeOutput("new", b, "--branch", b, "--ticket", strings.ToUpper(b), "--", "/bin/sh", "-c", "sleep 60"); code != 0 {
			t.Fatalf("worktree new %s: %d %s", b, code, stderr)
		}
	}
	// A new worktree waits for the next stats refresh; a new tab asks for one.
	if code, _, stderr := cliOutput("new", "-n", "refresh", repo, "--", "/bin/sh", "-c", "sleep 60"); code != 0 {
		t.Fatalf("new: %d %s", code, stderr)
	}
	var data struct{ Overlaps []fleet.Overlap }
	for end := time.Now().Add(time.Minute); len(data.Overlaps) == 0; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no overlap: %s", ls("--json"))
		}
		if err := json.Unmarshal([]byte(ls("--json")), &data); err != nil {
			t.Fatal(err)
		}
	}
	o := data.Overlaps[0]
	if len(data.Overlaps) != 1 || o.Owner == "" || o.Workers[0].Ticket != "DEMO-1" || o.Workers[1].Branch != "demo-2" ||
		!slices.Equal(o.Files, []string{"proto.txt", "notes.txt"}) || !slices.Equal(o.Conflicts, []string{"proto.txt"}) {
		t.Fatalf("overlaps %+v", data.Overlaps)
	}
	text := strings.Join(strings.Fields(ls()), " ")
	want := fmt.Sprintf("Overlaps: ORCHESTRATOR WORKER WORKER CONFLICTS ALSO SHARED @%s DEMO-1 @%s DEMO-2 @%s proto.txt notes.txt", o.Owner, o.Workers[0].Tab, o.Workers[1].Tab)
	if !strings.Contains(text, want) {
		t.Fatalf("ls: %s\nwant %s", text, want)
	}
}
