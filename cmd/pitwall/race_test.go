package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/race"
)

func raceOutput(ctx context.Context, args ...string) (string, string, error) {
	var out, stderr bytes.Buffer
	err := raceCommand(ctx, args, &out, &stderr)
	return out.String(), stderr.String(), err
}

// commitFiles commits files, name to content, in the worktree at dir.
func commitFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "work"}} {
		args = append([]string{"-C", dir, "-c", "user.name=CLI Test", "-c", "user.email=cli@example.invalid", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
}

// raceRepo is a repo with a recorded race "fast" on check and a worktree
// per branch, as race start leaves them, with the files each committed.
func raceRepo(t *testing.T, check string, base map[string]string, branches ...map[string]string) (repo string, trees []string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	repo = gitRepo(t)
	t.Chdir(repo)
	// Windows' git would check the scripts out with CRLF, which sh can't run.
	if out, err := exec.Command("git", "-C", repo, "config", "core.autocrlf", "false").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	commitFiles(t, repo, base)
	ctx := context.Background()
	sha, err := gitstat.Commit(ctx, repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	r := race.Race{Name: "fast", Root: repo, Check: check, Lower: true, Runs: race.MinRuns, Base: sha, Started: time.Now()}
	for i, files := range branches {
		name := raceBranch("fast", i)
		out, err := exec.Command("git", "-C", repo, "worktree", "add", "-b", name, filepath.Join(repo, ".worktrees", name), sha).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		trees = append(trees, filepath.Join(repo, ".worktrees", name))
		if files != nil {
			commitFiles(t, trees[i], files)
		}
		r.Branches = append(r.Branches, race.Branch{Name: name, Direction: "way"})
	}
	if err := r.Save(config.StateDir()); err != nil {
		t.Fatal(err)
	}
	return repo, trees
}

// noBaseTree checks that the base's worktree is gone, folder and record.
func noBaseTree(t *testing.T, repo string, trees int) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(repo, ".worktrees", "race-base-*")); len(left) > 0 {
		t.Errorf("the base's worktree is still there: %q", left)
	}
	if list, err := gitstat.ListWorktrees(context.Background(), repo); err != nil || len(list) != trees+1 {
		t.Errorf("worktrees: %+v, %v", list, err)
	}
}

// Runs interleave, the best branch wins, and a branch that changed the
// file the check names is flagged.
func TestRaceScore(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("RACE_LOG", log)
	repo, _ := raceRepo(t, `sh bench.sh`,
		map[string]string{"score": "100\n", "bench.sh": "basename \"$PWD\" >>\"$RACE_LOG\"\ncat score\n"},
		map[string]string{"score": "90\n"}, map[string]string{"score": "50\n", "bench.sh": "basename \"$PWD\" >>\"$RACE_LOG\"\necho 50\n"}, nil)
	out, stderr, err := raceOutput(context.Background(), "score", "fast")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	rows := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 1 && rows[f[0]] == "" { // a note on a branch comes after its row
			rows[f[0]] = strings.Join(f[1:], " ")
		}
	}
	for name, want := range map[string]string{"base": "100 0", "fast-1": "90 0 -10.0% behind", "fast-2": "50 0 -50.0% winner", "fast-3": "100 0 +0.0% no clear gain"} {
		if rows[name] != want && !strings.HasPrefix(rows[name], want+" ") {
			t.Errorf("%s: %q, want %q", name, rows[name], want)
		}
	}
	if !strings.Contains(out, "fast-3 has no commits yet") || strings.Contains(out, "fast-1 has no commits") {
		t.Errorf("no note for the branch without work alone:\n%s", out)
	}
	if !strings.Contains(out, "fast-2 changed bench.sh") || !strings.Contains(out, "git diff ") || !strings.Contains(out, "push the branch and open the pull request yourself") {
		t.Errorf("no flag or command to look at the winner:\n%s", out)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	order := strings.Fields(string(data))
	for i, name := range order {
		if strings.HasPrefix(name, "race-base-") {
			order[i] = "base"
		}
	}
	round := []string{"base", "fast-1", "fast-2", "fast-3"}
	if !slices.Equal(order, slices.Repeat(round, race.MinRuns)) {
		t.Errorf("order %q", order)
	}
	noBaseTree(t, repo, 3)

	out, _, err = raceOutput(context.Background(), "score", "fast", "--runs", "6", "--json")
	var res raceResult
	if err != nil || json.Unmarshal([]byte(out), &res) != nil {
		t.Fatalf("--json: %v %s", err, out)
	}
	if b := res.Branches[1]; res.Winner != "fast-2" || res.Better != "lower" || len(res.Base.Scores) != 6 || b.Verdict != race.Winner ||
		*b.Median != 50 || *b.ChangePercent != -50 || !slices.Equal(b.ChangedCheck, []string{"bench.sh"}) || res.Look == "" {
		t.Errorf("--json: %s", out)
	}
	if out, _, err := raceOutput(context.Background(), "ls"); err != nil || !strings.Contains(out, "fast") || !strings.Contains(out, "sh bench.sh") {
		t.Errorf("ls: %v %s", err, out)
	}
}

// A branch that fails, hangs, prints no number or lost its worktree is out
// with the reason, and no winner is a normal result.
func TestRaceDisqualified(t *testing.T) {
	sh := func(s string) map[string]string { return map[string]string{"work.sh": s + "\n"} }
	repo, trees := raceRepo(t, `sh ./work.sh`, sh("echo 10"),
		sh("echo 1; echo broke >&2; exit 3"), sh("echo 1; sleep 60"), sh("echo quick"), sh("echo 1"))
	if err := gitstat.RemoveWorktree(context.Background(), repo, trees[3], false, true); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := raceOutput(context.Background(), "score", "fast", "--timeout", "5s")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	for _, want := range []string{"fast-1: exit 3: broke", "fast-2: timed out after 5s", "fast-3: no number", "fast-4: no worktree has this branch", "No winner"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	noBaseTree(t, repo, 3)
}

func TestRaceScoreRefuses(t *testing.T) {
	repo, trees := raceRepo(t, `cat score`, map[string]string{"notes": "x\n"}, map[string]string{"score": "1\n"}, map[string]string{"score": "1\n"})
	if _, _, err := raceOutput(context.Background(), "score", "fast"); err == nil || !strings.Contains(err.Error(), "the base failed") {
		t.Errorf("base without a score: %v", err)
	}
	noBaseTree(t, repo, 2)
	if err := os.WriteFile(filepath.Join(trees[1], "draft"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := raceOutput(context.Background(), "score", "fast"); err == nil || !strings.Contains(err.Error(), "fast-2") || !strings.Contains(err.Error(), "draft") || strings.Contains(stderr, "run 1") {
		t.Errorf("uncommitted changes: %v, %s", err, stderr)
	} else if !strings.Contains(err.Error(), "the check itself may have written them") {
		t.Errorf("no word on the check's own files: %v", err)
	}
	if _, _, err := raceOutput(context.Background(), "score", "slow"); err == nil || !strings.Contains(err.Error(), "no race") {
		t.Errorf("unknown race: %v", err)
	}
}

// Ctrl+C while the base runs still removes its worktree.
func TestRaceInterrupted(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	t.Setenv("RACE_STARTED", started)
	repo, _ := raceRepo(t, `touch "$RACE_STARTED"; sleep 60`, map[string]string{"f": "x"}, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			if _, err := os.Stat(started); err == nil {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	if _, _, err := raceOutput(ctx, "score", "fast"); err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("interrupted: %v", err)
	}
	noBaseTree(t, repo, 2)
}

// A base that can't be checked out leaves nothing behind, and its cleanup
// never reaches the repository's own worktree. In a bare layout that one is
// a linked worktree, which git worktree remove --force would delete.
func TestRaceBaseCleanup(t *testing.T) {
	src := gitRepo(t)
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bare, root := filepath.Join(top, "repo.git"), filepath.Join(top, "main")
	for _, args := range [][]string{{"clone", "--bare", src, bare}, {"-C", bare, "worktree", "add", root, "main"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	_, remove, err := baseTree(context.Background(), root, strings.Repeat("1", 40))
	if err == nil {
		t.Fatal("a commit that is not there was checked out")
	}
	if err := remove(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		t.Errorf("the repository's worktree is gone: %v", err)
	}
	if left, _ := os.ReadDir(filepath.Join(root, ".worktrees")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

// A worker that edits a file while its branch is scored is out. A file the
// check itself writes, in the base's worktree too, is no edit.
func TestRaceEditedWhileScored(t *testing.T) {
	repo, trees := raceRepo(t, `echo x >made; cat score; if [ -f edit ]; then echo 1 >score; fi`,
		map[string]string{"score": "100\n"}, map[string]string{"edit": "", "score": "90\n"}, map[string]string{"score": "50\n"})
	out, stderr, err := raceOutput(context.Background(), "score", "fast")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(out, "fast-1: score changed while it was scored") || !strings.Contains(out, "Winner: fast-2") {
		t.Errorf("edited while scored:\n%s", out)
	}
	noBaseTree(t, repo, len(trees))
}

// A commit made while the branch is scored disqualifies it: its runs
// measured two versions.
func TestRaceCommitWhileScored(t *testing.T) {
	commit := "git -c user.name=t -c user.email=t@example.invalid -c commit.gpgsign=false commit -q --allow-empty -m more"
	repo, trees := raceRepo(t, `cat score; if [ -f moves ]; then `+commit+`; fi`,
		map[string]string{"score": "100\n"}, map[string]string{"moves": "", "score": "10\n"}, map[string]string{"score": "50\n"})
	out, stderr, err := raceOutput(context.Background(), "score", "fast")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(out, "fast-1: it got a new commit while it was scored") || !strings.Contains(out, "Winner: fast-2") {
		t.Errorf("committed while scored:\n%s", out)
	}
	noBaseTree(t, repo, len(trees))
}

// A worktree folder deleted by hand, which git still lists, puts that
// branch out and no other.
func TestRaceDeletedFolder(t *testing.T) {
	_, trees := raceRepo(t, `cat score`, map[string]string{"score": "100\n"}, map[string]string{"score": "10\n"}, map[string]string{"score": "50\n"})
	if err := os.RemoveAll(trees[0]); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := raceOutput(context.Background(), "score", "fast")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(out, "fast-1: its worktree folder is gone") || !strings.Contains(out, "Winner: fast-2") {
		t.Errorf("deleted folder:\n%s", out)
	}
}

// Two scores never run at once on a machine.
func TestRaceScoreLock(t *testing.T) {
	repo, trees := raceRepo(t, `cat score`, map[string]string{"score": "1\n"}, nil, nil)
	lock, err := os.OpenFile(filepath.Join(config.StateDir(), "races", "score.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := tryLock(lock); err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if _, stderr, err := raceOutput(context.Background(), "score", "fast"); err == nil || !strings.Contains(err.Error(), "another race is being scored") || stderr != "" {
		t.Errorf("scored beside another score: %v %s", err, stderr)
	}
	noBaseTree(t, repo, len(trees))
	lock.Close()
	if _, _, err := raceOutput(context.Background(), "score", "fast"); err != nil {
		t.Errorf("once the other ended: %v", err)
	}
}

func TestRaceUsage(t *testing.T) {
	repo := gitRepo(t)
	t.Chdir(repo)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for args, want := range map[string]string{
		"":                              "usage:",
		"frob":                          "unknown command",
		"start x --lower -- a b c":      "--check",
		"start x --check true -- a b c": "--lower or --higher",
		"start x --check true --lower --higher -- a b c":           "--lower or --higher",
		"start x --check true --lower -- a b":                      "two to four directions",
		"start x --check true --lower -- a b c d e f":              "two to four directions",
		"start x --check true --lower --runs 0 -- a b c":           "--runs",
		"start x --check true --lower --as qa --preset P -- a b c": "one of --as and --preset",
		"start x --check true --lower --from nope -- a b c":        "nope",
		"start -- a b c": "usage:",
		"score":          "usage:",
		"ls x":           "usage:",
	} {
		if _, _, err := raceOutput(context.Background(), strings.Fields(args)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", args, err, want)
		}
	}
	if out, _, err := raceOutput(context.Background(), "ls"); err != nil || !strings.Contains(out, "No races") {
		t.Errorf("ls: %q %v", out, err)
	}
}
