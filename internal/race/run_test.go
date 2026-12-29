package race

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "score"), []byte("7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		check string
		want  float64
		fail  string // in the error; "" for a score
	}{
		{"echo 12; echo 3.5; echo done", 3.5, ""},
		{"printf 'p95 9 ms\\n  -1.5e3  '", -1500, ""}, // no newline at the end, spaces around
		{"printf '42\\r\\n'", 42, ""},
		{"cat score", 7, ""}, // runs in dir
		{"echo 5; echo 6 >&2", 5, ""},
		{"echo 5; echo NaN; echo Inf; echo 0x10; echo 1_0; echo '6 ms'", 5, ""},
		{"echo 5; head -c 100000 /dev/zero | tr '\\0' 9; echo", 5, ""}, // a line too long to be a score
		{"printf '7%5000s ms\\n' ''", 0, "no number"},                  // cut before its unit
		{"echo 5; sleep 20 &", 0, "was still running"},
		{"echo fast", 0, "no number"},
		{"echo 5; echo 'no such bench' >&2; exit 3", 0, "exit 3: no such bench"},
		{"echo 5; exit 4", 0, "exit 4"},
	} {
		got, err := Run(context.Background(), dir, tc.check, time.Minute)
		if tc.fail == "" && (err != nil || got != tc.want) || tc.fail != "" && (err == nil || !strings.Contains(err.Error(), tc.fail)) {
			t.Errorf("%s: %v, %v; want %v %q", tc.check, got, err, tc.want, tc.fail)
		}
	}
	start := time.Now()
	if _, err := Run(context.Background(), dir, "echo 5; sleep 60", 200*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out after 200ms") {
		t.Errorf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := Run(ctx, dir, "echo 5; sleep 60", time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the timeout and the cancel took %s", took)
	}
}

// The limit holds after the shell itself has exited, while a process it
// started still has the output open.
func TestRunLimitHoldsWhileOutputDrains(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	if n, err := Run(context.Background(), dir, "(sleep 0.4; echo x >late; echo 5) &", 100*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out after 100ms") {
		t.Errorf("got %v, %v", n, err)
	}
	time.Sleep(600 * time.Millisecond)
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Errorf("ran on past the limit: %v", left)
	}
}

// What a check leaves running is gone when Run returns, whether or not it
// holds the output open, so it can't disturb the next run.
func TestRunStopsLeftovers(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	if n, err := Run(context.Background(), dir, "(sleep 3; echo x >quiet) >/dev/null 2>&1 & echo 5", time.Minute); err != nil || n != 5 {
		t.Errorf("a quiet leftover: %v, %v", n, err)
	}
	if _, err := Run(context.Background(), dir, "(sleep 3; echo x >failed) >/dev/null 2>&1 & exit 3", time.Minute); err == nil {
		t.Error("exit 3 passed")
	}
	if _, err := Run(context.Background(), dir, "(sleep 3; echo x >loud) & echo 5", time.Minute); err == nil || !strings.Contains(err.Error(), "was still running") {
		t.Errorf("a leftover that holds the output: %v", err)
	}
	time.Sleep(3500 * time.Millisecond)
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Errorf("still ran after Run returned: %v", left)
	}
}

func TestNames(t *testing.T) {
	for _, tc := range []struct {
		check, file string
		want        bool
	}{
		{"sh bench/run.sh", "bench/run.sh", true},
		{"./bench/run.sh --fast", "bench/run.sh", true},
		{"cd bench && ./run.sh", "bench/run.sh", true},
		{"cd web && node ../tools/score.js", "tools/score.js", true},
		{`python "bench/my file.py"`, "bench/my file.py", true},
		{"INPUT=data.json make bench", "data.json", true},
		{`sh "$PWD/bench/run.sh"`, "bench/run.sh", true},
		{`sh "$PWD"/bench/run.sh`, "bench/run.sh", true},
		{"sh ${PWD}/bench/run.sh", "bench/run.sh", true},
		{`sh "$(git rev-parse --show-toplevel)/bench/run.sh"`, "bench/run.sh", true},
		{`sh "$(dirname "$(pwd)/x")"/bench/run.sh`, "bench/run.sh", true},
		{"sh `pwd`/bench/run.sh", "bench/run.sh", true},
		{"sh bench//run.sh", "bench/run.sh", true},
		{"sh .//bench/./run.sh", "bench/run.sh", true},
		{"D=bench; sh $D/run.sh", "bench/run.sh", true},
		{"sh $PWD/bench/run.sh", "other/run.sh", false},
		{"sh /opt/bench/run.sh", "bench/run.sh", false}, // no branch holds it
		{"sh bench/run.sh", "other/run.sh", false},
		{"sh bench/run.sh.old", "bench/run.sh", false},
		{"go test -bench . ./internal/vt", "internal/vt/parser.go", false},
		{"make bench", "Makefile", false},
	} {
		if got := Names(tc.check, tc.file); got != tc.want {
			t.Errorf("Names(%q, %q) = %v", tc.check, tc.file, got)
		}
	}
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	r := Race{Name: "fast", Root: "/repo/a", Check: "sh bench.sh", Lower: true, Runs: 5, Base: "abc",
		Branches: []Branch{{Name: "fast-1", Direction: "cache"}}, Started: time.Now().UTC().Truncate(time.Second)}
	other := Race{Name: "fast", Root: "/repo/b", Check: "true"}
	for _, r := range []Race{r, other} {
		if err := r.Save(dir); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Load(dir, "/repo/a", "fast")
	if err != nil || got.Check != r.Check || !got.Lower || got.Branches[0] != r.Branches[0] || !got.Started.Equal(r.Started) {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if _, err := Load(dir, "/repo/a", "slow"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing race: %v", err)
	}
	if list, err := List(dir, "/repo/a"); err != nil || len(list) != 1 || list[0].Check != r.Check {
		t.Errorf("List = %+v, %v", list, err)
	}
	if list, err := List(t.TempDir(), "/repo/a"); err != nil || len(list) != 0 {
		t.Errorf("List with no races = %+v, %v", list, err)
	}
}
