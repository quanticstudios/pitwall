//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/race"
)

// start opens a worker per direction from one commit with its brief, and
// when one cannot start it says so and keeps the others.
func TestRaceStart(t *testing.T) {
	startRealDaemon(t)
	cfg := config.Path()
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(cfg), "contract.md"), []byte("Follow the contract.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(`[[agents.preset]]
name = "Quick"
agent = "sh"
args = ["-c", "printf %s \"$0\" >brief.tmp; mv brief.tmp brief; sleep 30"]

[fleet]
contract = "`+filepath.Join(filepath.Dir(cfg), "contract.md")+`"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t)
	t.Chdir(repo)
	commitFiles(t, repo, map[string]string{"f": "x"})
	ctx := context.Background()
	side, err := gitstat.Commit(ctx, repo, "side")
	if err != nil {
		t.Fatal(err)
	}
	// A folder in the way fails the second start alone.
	if err := os.MkdirAll(filepath.Join(repo, ".worktrees", "fast-2", "full"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := raceOutput(ctx, "start", "Fast", "--check", "sh bench.sh", "--higher", "--runs", "7", "--from", "side", "--preset", "Quick",
		"--", "Make the parser fast.", "Cache it.", "Rewrite it.", "Skip it.")
	if err == nil || !strings.Contains(err.Error(), "started: fast-1, fast-3") || !strings.Contains(stderr, "fast-2") {
		t.Fatalf("start: %v\n%s\n%s", err, out, stderr)
	}
	if !strings.Contains(out, "#1 fast-1") || !strings.Contains(out, "#2 fast-3") {
		t.Errorf("start printed %q", out)
	}
	r, err := race.Load(config.StateDir(), repo, "fast")
	if err != nil || r.Check != "sh bench.sh" || r.Lower || r.Runs != 7 || r.Base != side || len(r.Branches) != 2 || r.Branches[1] != (race.Branch{Name: "fast-3", Direction: "Skip it."}) {
		t.Fatalf("recorded %+v, %v", r, err)
	}
	for _, b := range r.Branches {
		tree := filepath.Join(repo, ".worktrees", b.Name)
		if head, err := gitstat.Commit(ctx, repo, b.Name); err != nil || head != side {
			t.Errorf("%s starts from %s, %v; want %s", b.Name, head, err, side)
		}
		var brief []byte
		for deadline := time.Now().Add(10 * time.Second); brief == nil && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			brief, _ = os.ReadFile(filepath.Join(tree, "brief"))
		}
		for _, want := range []string{"Follow the contract.", "Make the parser fast.", b.Direction, "sh bench.sh", "higher is better", "Don't edit the check", "READY TO SCORE"} {
			if !strings.Contains(string(brief), want) {
				t.Errorf("%s: no %q in the brief:\n%s", b.Name, want, brief)
			}
		}
		if strings.Contains(string(brief), "Rewrite it.") {
			t.Errorf("%s has another worker's direction:\n%s", b.Name, brief)
		}
	}
	// A second race of that name would mix with the first one's branches.
	if _, _, err := raceOutput(ctx, "start", "fast", "--check", "true", "--lower", "--", "a", "b", "c"); err == nil || !strings.Contains(err.Error(), "fast-1 exists") {
		t.Errorf("second start: %v", err)
	}
}

// race score 2>&1 | head: writing to the closed pipe raises SIGPIPE, and
// the base's worktree is still removed.
func TestRaceClosedPipe(t *testing.T) {
	repo, trees := raceRepo(t, `cat score`, map[string]string{"score": "1\n"}, nil, nil)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	defer w.Close()
	cmd := exec.Command(os.Args[0], "race", "score", "fast")
	cmd.Env = append(os.Environ(), "PITWALL_TEST_MAIN=1")
	cmd.Stdout, cmd.Stderr = w, w
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Errorf("race score into a closed pipe: %v, want exit 1", err)
	}
	noBaseTree(t, repo, len(trees))
}
