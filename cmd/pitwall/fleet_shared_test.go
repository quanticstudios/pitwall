package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

func fleetOutput(args ...string) (int, string, string) {
	var out, stderr bytes.Buffer
	code := runFleet(args, strings.NewReader(""), &out, &stderr)
	return code, out.String(), stderr.String()
}

func TestFleetNotesAndClaimCLI(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PITWALL_PANE", "")
	repo := gitRepo(t)
	tree := filepath.Join(repo, ".worktrees", "side")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", tree, "side").CombinedOutput(); err != nil {
		t.Fatalf("worktree: %v %s", err, out)
	}
	run := func(dir string, args ...string) string {
		t.Helper()
		t.Chdir(dir)
		code, out, stderr := fleetOutput(args...)
		if code != 0 {
			t.Fatalf("fleet %q: %d %s", args, code, stderr)
		}
		return out
	}
	if out := run(repo, "notes"); out != "No fleet notes.\n" {
		t.Errorf("notes: %q", out)
	}
	if out := run(repo, "notes", "--json"); out != "[]\n" {
		t.Errorf("notes --json: %q", out)
	}
	run(repo, "notes", "add", "TestSlow is flaky under load")
	run(tree, "notes", "add", "--", "-race needs cgo")
	var notes []fleet.Note
	if err := json.Unmarshal([]byte(run(tree, "notes", "ls", "--json")), &notes); err != nil || len(notes) != 2 || notes[1].Text != "-race needs cgo" || notes[0].Date == "" {
		t.Fatalf("notes ls --json: %+v, %v", notes, err)
	}
	if out := run(repo, "notes", "ls"); !strings.Contains(out, "1  ") || !strings.Contains(out, "TestSlow is flaky under load") {
		t.Errorf("notes ls: %q", out)
	}
	run(repo, "notes", "rm", "1")
	if out := run(repo, "notes"); strings.Contains(out, "TestSlow") || !strings.Contains(out, "2  ") {
		t.Errorf("after rm: %q", out)
	}
	run(repo, "notes", "clear")
	if out := run(tree, "notes"); out != "No fleet notes.\n" {
		t.Errorf("after clear: %q", out)
	}

	if out := run(repo, "claim", "ls", "--json"); out != "[]\n" {
		t.Errorf("claim ls --json: %q", out)
	}
	if out := run(repo, "claim", "level", "--from", "155", "--ticket", "DEMO-1"); out != "155\n" {
		t.Errorf("claim: %q", out)
	}
	if out := run(tree, "claim", "level"); out != "156\n" {
		t.Errorf("claim from a worktree: %q", out)
	}
	var claim fleet.Claim
	if err := json.Unmarshal([]byte(run(tree, "claim", "level", "--ticket", "DEMO-1", "--json")), &claim); err != nil || claim.Number != 155 || claim.Name != "level" {
		t.Errorf("claim --json: %+v, %v", claim, err)
	}
	if out := run(repo, "claim", "ls"); !strings.Contains(out, "level  155") || !strings.Contains(out, "DEMO-1") {
		t.Errorf("claim ls: %q", out)
	}
	run(repo, "claim", "release", "level", "155")
	if out := run(repo, "claim", "level"); out != "155\n" {
		t.Errorf("after release: %q", out)
	}

	for _, tc := range []struct{ args, want string }{
		{"notes add", "usage:"},
		{"notes add two words", "usage:"},
		{"notes rm", "usage:"},
		{"notes rm x", "not a note number"},
		{"notes rm 9", "no note 9"},
		{"notes clear all", "usage:"},
		{"notes ls extra", "usage:"},
		{"notes nope", "usage:"},
		{"claim", "usage:"},
		{"claim a b", "usage:"},
		{"claim level --from 0", "--from must be"},
		{"claim ls --from 3", "flag provided"},
		{"claim release level", "usage:"},
		{"claim release level x", "not a number"},
		{"claim release level 9", "not claimed"},
	} {
		if code, _, stderr := fleetOutput(strings.Fields(tc.args)...); code == 0 || !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: %d %q, want %q", tc.args, code, stderr, tc.want)
		}
	}
	if code, out, _ := fleetOutput("claim", "--help"); code != 0 || !strings.Contains(out, "pitwall fleet claim release") {
		t.Errorf("claim --help: %d %q", code, out)
	}
	t.Chdir(t.TempDir())
	if code, _, stderr := fleetOutput("notes"); code == 0 || !strings.Contains(stderr, "not in a git repository") {
		t.Errorf("outside a repository: %d %q", code, stderr)
	}
}

// Workers read notes and claim numbers; only the user and the orchestrator
// change notes.
func TestFleetNotesSingleWriter(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Chdir(gitRepo(t))
	state := model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Workspaces: []model.Workspace{
			{ID: "lead", SessionID: "s"},
			{ID: "worker", SessionID: "s", Parent: "lead"},
			{ID: "chat", SessionID: "s", Parent: "gone", Chat: "chatpane"},
		},
		Panes: []model.Pane{{ID: "pl", WorkspaceID: "lead"}, {ID: "pw", WorkspaceID: "worker"}},
	}
	for _, tc := range []struct {
		pane    string
		refused bool
	}{{"pl", false}, {"pw", true}, {"chatpane", true}, {"popup", false}} {
		t.Setenv("PITWALL_PANE", tc.pane)
		for _, args := range [][]string{{"notes", "add", "a quirk"}, {"notes", "rm", "1"}, {"notes", "clear"}} {
			fakeCLI(t, cliExchange{state: state})
			t.Setenv("PITWALL_PANE", tc.pane)
			code, _, stderr := fleetOutput(args...)
			if refused := code != 0 && strings.Contains(stderr, "report it in your final message; the orchestrator adds it"); refused != tc.refused || !refused && code != 0 {
				t.Errorf("pane %s, %q: %d %s", tc.pane, args, code, stderr)
			}
		}
	}
	// No daemon is asked for these.
	t.Setenv("PITWALL_PANE", "pw")
	t.Setenv("PITWALL_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
	for _, args := range [][]string{{"notes"}, {"claim", "level"}, {"claim", "ls"}, {"claim", "release", "level", "1"}} {
		if code := runFleet(args, nil, io.Discard, io.Discard); code != 0 {
			t.Errorf("worker's %q: %d", args, code)
		}
	}
	if code, _, _ := fleetOutput("notes", "add", "x"); code == 0 {
		t.Error("a pane wrote a note without a daemon to say whose it is")
	}
}
