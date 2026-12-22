package fleet

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/config"
)

// TestClaimHelper is one process of TestClaimConcurrentProcesses.
func TestClaimHelper(t *testing.T) {
	repo := os.Getenv("PITWALL_TEST_CLAIM_REPO")
	if repo == "" {
		t.Skip("runs only as a child process")
	}
	for range 5 {
		c, err := SharedOf(repo).Claim("level", "", 155)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("claimed %d\n", c.Number)
	}
}

func TestClaimConcurrentProcesses(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PITWALL_TEST_CLAIM_REPO", t.TempDir())
	const procs, each = 12, 5
	outs := make([]string, procs)
	var wg sync.WaitGroup
	for i := range procs {
		wg.Go(func() {
			out, err := exec.Command(os.Args[0], "-test.run=^TestClaimHelper$", "-test.v").CombinedOutput()
			if err != nil {
				t.Errorf("process %d: %v\n%s", i, err, out)
			}
			outs[i] = string(out)
		})
	}
	wg.Wait()
	var got []int
	for line := range strings.Lines(strings.Join(outs, "\n")) {
		if s, ok := strings.CutPrefix(strings.TrimSpace(line), "claimed "); ok {
			n, err := strconv.Atoi(s)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, n)
		}
	}
	slices.Sort(got)
	if len(got) != procs*each || got[0] != 155 || got[len(got)-1] != 155+procs*each-1 || len(slices.Compact(slices.Clone(got))) != len(got) {
		t.Fatalf("claimed %v, want 155 to %d once each", got, 155+procs*each-1)
	}
}

func TestClaimRules(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := SharedOf(t.TempDir())
	for i, tc := range []struct {
		name, ticket string
		from, want   int
	}{
		{"level", "DEMO-1", 155, 155},
		{"level", "DEMO-2", 0, 156},
		{"level", "DEMO-1", 0, 155},   // the same ticket gets its number back
		{"level", "DEMO-1", 155, 155}, // also when it repeats --from
		{"level", "", 155, 157},       // --from below the counter changes nothing
		{"level", "", 0, 158},         // without a ticket, every call is a new claim
		{"level", "DEMO-3", 170, 170}, // main moved on
		{"level", "DEMO-4", 0, 171},   // and the counter stays there
		{"port", "DEMO-1", 0, 1},      // counters are separate
	} {
		c, err := s.Claim(tc.name, tc.ticket, tc.from)
		if err != nil || c.Number != tc.want || c.Name != tc.name || c.Ticket != tc.ticket || c.Date == "" {
			t.Fatalf("claim %d %+v: %+v, %v", i, tc, c, err)
		}
	}

	if err := s.Release("level", 170); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Claim("level", "DEMO-5", 0); err != nil || c.Number != 170 {
		t.Fatalf("after a release: %+v, %v, want 170", c, err)
	}
	// 156 is free again but main is past it.
	if err := s.Release("level", 156); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Claim("level", "DEMO-6", 0); err != nil || c.Number != 172 {
		t.Fatalf("a number below --from came back: %+v, %v", c, err)
	}
	if err := s.Release("level", 999); err == nil || !strings.Contains(err.Error(), "level 999 is not claimed") {
		t.Fatalf("release of an unclaimed number: %v", err)
	}
	for _, name := range []string{"", "two words", "-x", "a\x1b", strings.Repeat("a", 65)} {
		if _, err := s.Claim(name, "", 0); err == nil {
			t.Errorf("claim name %q accepted", name)
		}
	}
	if _, err := s.Claim("level", "", -1); err == nil {
		t.Error("a negative --from accepted")
	}
	all, err := s.Claims()
	if err != nil || len(all) != 7 || all[0].Name != "level" || all[0].Number != 155 || all[6].Name != "port" {
		t.Fatalf("claims = %+v, %v", all, err)
	}
}

// A counter pitwall cannot read is an error, and the file stays as it is.
func TestClaimsCorrupt(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := SharedOf(t.TempDir())
	if _, err := s.Claim("level", "", 155); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, "claims.json")
	for _, bad := range []string{
		"", "{", "null", "{}", "[]", `{"level":null}`, `{"level":{}}`,
		`{"level":{"from":155,"claims":[{"number":155},{"number":155}]}}`,
		`{"level":{"from":155,"claims":[{"number":0}]}}`,
	} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		_, claimErr := s.Claim("level", "", 155)
		_, lsErr := s.Claims()
		for _, err := range []error{claimErr, lsErr, s.Release("level", 155)} {
			if err == nil || !strings.Contains(err.Error(), path) {
				t.Errorf("%q: error %v, want one that names the file", bad, err)
			}
		}
		if now, _ := os.ReadFile(path); string(now) != bad {
			t.Errorf("%q was rewritten as %q", bad, now)
		}
	}
}

func TestNotes(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := SharedOf(t.TempDir())
	if notes, err := s.Notes(); err != nil || len(notes) != 0 || s.NotesBlock() != "" {
		t.Fatalf("no notes: %v, %v, %q", notes, err, s.NotesBlock())
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatalf("reading no notes made %s: %v", s.dir, err)
	}
	n, err := s.AddNote(" TestFlaky fails\nunder load\x1b\x00;\trerun it alone ")
	if err != nil || n.Number != 1 || n.Text != "TestFlaky fails under load; rerun it alone" || n.Date == "" {
		t.Fatalf("add: %+v, %v", n, err)
	}
	if n.Time.Location() != time.UTC || time.Since(n.Time) > time.Minute || n.Date != n.Time.Local().Format(time.DateOnly) {
		t.Errorf("note time %v, date %s", n.Time, n.Date)
	}
	// A file from before notes had a time.
	old := SharedOf(t.TempDir())
	if err := os.MkdirAll(old.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := old.write(notesFile, []map[string]any{{"number": 3, "date": "2026-01-02", "text": "old"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := old.AddNote("new"); err != nil {
		t.Fatal(err)
	}
	if notes, err := old.Notes(); err != nil || len(notes) != 2 || notes[0].Date != "2026-01-02" || !notes[0].Time.IsZero() || notes[1].Number != 4 || notes[1].Time.IsZero() {
		t.Errorf("notes of an old file: %+v, %v", notes, err)
	}
	if b, _ := os.ReadFile(filepath.Join(old.dir, notesFile)); strings.Count(string(b), `"time"`) != 1 {
		t.Errorf("the old note got a time: %s", b)
	}
	for _, bad := range []string{"", " \n\x1b ", strings.Repeat("é", 301)} {
		if _, err := s.AddNote(bad); err == nil {
			t.Errorf("note %q accepted", bad)
		}
	}
	for i := 2; i <= maxNotes; i++ {
		if n, err := s.AddNote(strings.Repeat("é", 300)); err != nil || n.Number != i {
			t.Fatalf("note %d: %+v, %v", i, n, err)
		}
	}
	if _, err := s.AddNote("one more"); err == nil || !strings.Contains(err.Error(), "40 notes") || !strings.Contains(err.Error(), "notes rm") {
		t.Fatalf("over the cap: %v", err)
	}
	// Removing one keeps the other numbers, so two rm in a row hit what ls showed.
	for _, number := range []int{2, 3} {
		if err := s.RemoveNote(number); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveNote(2); err == nil {
		t.Error("removed note 2 twice")
	}
	notes, err := s.Notes()
	if err != nil || len(notes) != maxNotes-2 || notes[0].Number != 1 || notes[1].Number != 4 {
		t.Fatalf("notes after rm: %+v, %v", notes, err)
	}
	block := s.NotesBlock()
	if !strings.HasPrefix(block, notesIntro) || !strings.Contains(block, "\n- "+n.Date+": TestFlaky fails under load; rerun it alone\n") || !strings.HasSuffix(block, "\n\n") || !utf8.ValidString(block) {
		t.Fatalf("block = %q", block)
	}
	if err := s.ClearNotes(); err != nil {
		t.Fatal(err)
	}
	if notes, err := s.Notes(); err != nil || len(notes) != 0 || s.NotesBlock() != "" {
		t.Fatalf("after clear: %v, %v", notes, err)
	}
}

// Concurrent adds all land, and a corrupt file is an error for the
// commands and no notes for a prompt.
func TestNotesConcurrentAndCorrupt(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := SharedOf(t.TempDir())
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if _, err := s.AddNote(fmt.Sprintf("note %d", i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	notes, err := s.Notes()
	if err != nil || len(notes) != 20 || notes[19].Number != 20 {
		t.Fatalf("%d notes, %v", len(notes), err)
	}
	path := filepath.Join(s.dir, "notes.json")
	if err := os.WriteFile(path, []byte("[{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddNote("x"); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("corrupt notes: %v", err)
	}
	if got := s.NotesBlock(); got != "" {
		t.Fatalf("block from a corrupt file: %q", got)
	}
}

// Every spelling of a repository's common directory is one repository.
func TestSharedOfSymlink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	if SharedOf(dir) != SharedOf(link) || SharedOf(dir) == SharedOf(t.TempDir()) {
		t.Fatal("the key does not follow the directory")
	}
}

// A sandboxed worker has no write access to the state folder.
func TestNotesReadOnlyFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs folder permissions that hold")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := SharedOf(t.TempDir())
	if _, err := s.AddNote("a quirk"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim("level", "", 155); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.dir, "lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(s.dir, 0o700) })
	if notes, err := s.Notes(); err != nil || len(notes) != 1 {
		t.Errorf("notes: %v, %v", notes, err)
	}
	if claims, err := s.Claims(); err != nil || len(claims) != 1 {
		t.Errorf("claims: %v, %v", claims, err)
	}
	if _, err := s.Claim("level", "", 0); err == nil {
		t.Error("claimed a number it could not save")
	}
}

// A process that holds the lock delays no reader for long. Where reads take
// the lock, as on Windows, they give up and a prompt goes without notes.
func TestNotesHeldLock(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := SharedOf(t.TempDir())
	if _, err := s.AddNote("a quirk"); err != nil {
		t.Fatal(err)
	}
	prev := lockReads
	t.Cleanup(func() { lockReads = prev })
	for _, lockReads = range []bool{prev, true} {
		if err := s.locked(func() error {
			start := time.Now()
			got := s.NotesBlock()
			if took := time.Since(start); took > readWait+3*time.Second {
				t.Errorf("lockReads %v: the read took %s", lockReads, took)
			}
			if (got == "") != lockReads {
				t.Errorf("lockReads %v: block %q", lockReads, got)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if s.NotesBlock() == "" {
			t.Errorf("lockReads %v: no notes once the lock is free", lockReads)
		}
	}
}

func TestWithNotes(t *testing.T) {
	empty, contract := filepath.Join(t.TempDir(), "empty"), filepath.Join(t.TempDir(), "contract")
	for path, text := range map[string]string{empty: "\n", contract: "CONTRACT"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const n = "NOTES\n\n"
	for _, tc := range []struct{ contract, notes, brief, want string }{
		{"", "", "/tdd  fix login ", "/tdd  fix login "},
		{"", n, "fix login", n + "fix login"},
		{"", n, "/tdd fix login", "/tdd " + n + "fix login"},
		{empty, n, "/tdd fix login", "/tdd " + n + "fix login"},
		{"", n, "/ux-ui:pro-design\nfix login", "/ux-ui:pro-design " + n + "fix login"},
		{"", n, "/tdd /code-review fix login", "/tdd /code-review " + n + "fix login"}, // agy expands both
		{"", n, "/tdd", "/tdd NOTES"},
		{"", n, "/etc/hosts is wrong", n + "/etc/hosts is wrong"},
		{contract, n, "/tdd fix login", n + "/tdd fix login"}, // no longer first anyway
	} {
		got, err := WithNotes(config.FleetSettings{Contract: tc.contract}, tc.notes, tc.brief)
		if err != nil || got != tc.want {
			t.Errorf("contract %q, brief %q: %q, %v, want %q", filepath.Base(tc.contract), tc.brief, got, err, tc.want)
		}
	}
}

func TestWithoutNotes(t *testing.T) {
	const notes = notesIntro + "\n- 2026-12-01: one\n- 2026-12-02: two\n\n"
	for in, want := range map[string]string{
		"fix login":                        "fix login",
		notes + "- fix login\n- test":      "- fix login\n- test",
		"/tdd " + notes + "fix login":      "/tdd fix login",
		"/tdd " + strings.TrimSpace(notes): "/tdd ",
		NotesPointer + "fix login":         "fix login",
	} {
		if got := WithoutNotes(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
