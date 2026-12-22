package errlog

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
)

func TestSignature(t *testing.T) {
	for _, tc := range []struct{ out, want string }{
		{"zsh: no matches found: --include=*.go", "zsh: no matches found: <glob>"},
		{"zsh:1: command not found: rg", "zsh: command not found: rg"},
		{"src/server.ts(12,5): error TS2304: Cannot find name 'Requst'.", "<path>(N,N): error TS2304: Cannot find name <str>."},
		{"internal/a/b.go:12:3: undefined: Foo", "<path>:N:N: undefined: Foo"},
		{"Error: Cannot find module 'express'\nRequire stack:\n- /home/u/repo/index.js", "Error: Cannot find module <str>"},
		{"ls: cannot access '/tmp/x': No such file or directory", "ls: cannot access <str>: No such file or directory"},
		{"cat: /home/u/repo/missing.txt: No such file or directory", "cat: <path>: No such file or directory"},
		{"grep: unrecognized option '--foo'\nUsage: grep [OPTION]... PATTERNS [FILE]...", "grep: unrecognized option <str>"},
		{"fatal: bad object 3f9c2e1ab4d5", "fatal: bad object <hex>"},
		{"line 1\nline 2\nexited after 30s", "exited after Ns"},
		{"bash: /usr/local/bin/tool: Permission denied", "bash: <path>: Permission denied"},
		{"", "failed with no output"},
		// ANSI escapes go before the line is chosen.
		{"\x1b[1;31m[bat error]\x1b[0m: 'x.go': No such file or directory (os error 2)", "[bat error]: <str>: No such file or directory (os error N)"},
		{"\x1b]0;title\x07\x1b[32mok\x1b[0m\n\x1b[31mError: boom\x1b[0m", "Error: boom"},
		{"\x1b[31mError: boom\x1b(B\x1b[m", "Error: boom"},
		{"\x1bP1;2|error metadata\x1b\\ready\nError: boom", "Error: boom"},
		{"\x1b_error metadata\x1b\\ready\nError: boom", "Error: boom"},
		// zoxide's doctor warning is skipped, whole or cut at the start.
		{zoxide + "\nhello\nexit status 3", "exit status N"},
		{"…lly ~/.zshrc).\n\nIf the issue persists, consider filing an issue at:\nhttps://github.com/ajeetdsouza/zoxide/issues\n\nDisable this message by setting _ZO_DOCTOR=0.\nreal last line", "real last line"},
		// A short real line that ends a noise line is kept.
		{"see (usually ~/.zshrc).\n).", ")."},
	} {
		if got := Signature(Event{Kind: Command, Output: tc.out}); got != tc.want {
			t.Errorf("Signature(%q) = %q, want %q", tc.out, got, tc.want)
		}
	}
	if got := Signature(Event{Kind: API}); got != "API error" {
		t.Errorf("empty api = %q", got)
	}
	if got := Signature(Event{Kind: Tool, Tool: "Edit"}); got != "Edit failed" {
		t.Errorf("empty tool = %q", got)
	}
	// A bare path or number, only shell noise, or no output: the tool and
	// exit code.
	for _, out := range []string{
		"/home/u/repo/a.go", "  42  ", zoxide, "",
		strings.ReplaceAll(zoxide, "~/.zshrc", "~/.bashrc"),
		strings.ReplaceAll(zoxide, " (usually ~/.zshrc)", ""),
		"…lly ~/.bashrc).\nDisable this message by setting _ZO_DOCTOR=0.",
		"…configuration file.\nDisable this message by setting _ZO_DOCTOR=0.",
	} {
		if got := Signature(Event{Kind: Command, Tool: "Bash", Output: out, Exit: 144}); got != "Bash failed with exit 144" {
			t.Errorf("Signature(%q, exit 144) = %q", out, got)
		}
	}
	if got := Signature(Event{Kind: Command, Output: "3f9c2e1ab4d5", Exit: 2}); got != "command failed with exit 2" {
		t.Errorf("bare hex, no tool = %q", got)
	}
	if got := Signature(Event{Kind: Command, Command: "/usr/bin/grep -q x f", Quiet: true, Exit: 1}); got != "No matches from grep" {
		t.Errorf("quiet = %q", got)
	}
	if got := Signature(Event{Kind: Command, Command: "sleep 99", Output: "Error: killed", Interrupted: true}); got != "Interrupted by you: sleep" {
		t.Errorf("interrupted = %q", got)
	}
}

func TestGroups(t *testing.T) {
	t0 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	evs := []Event{
		{T: t0, Provider: "claude", Kind: Command, Command: "grep -rn a --include=*.go .", Output: "zsh: no matches found: --include=*.go"},
		{T: t0.Add(time.Minute), Provider: "codex", Kind: Command, Command: "cat /a/b", Output: "cat: /a/b: No such file or directory"},
		{T: t0.Add(2 * time.Minute), Provider: "codex", Kind: Command, Command: "grep x --include=*.ts", Output: "zsh: no matches found: --include=*.ts"},
		{T: t0.Add(3 * time.Minute), Provider: "claude", Kind: Command, Command: "grep y --include=*.md", Output: "zsh: no matches found: --include=*.md"},
	}
	gs := Groups(evs)
	if len(gs) != 2 {
		t.Fatalf("groups = %+v", gs)
	}
	g := gs[0]
	if g.Sig != "zsh: no matches found: <glob>" || g.Count != 3 || strings.Join(g.Providers, ",") != "claude,codex" ||
		!g.Last.Equal(t0.Add(3*time.Minute)) || g.Example.Command != "grep y --include=*.md" {
		t.Errorf("first group = %+v", g)
	}
	if gs[1].Count != 1 {
		t.Errorf("second group = %+v", gs[1])
	}
	big := []Group{{Sig: "a", Count: 5, Tokens: 10}, {Sig: "b", Count: 1, Tokens: 900}}
	if by := ByTokens(big); by[0].Sig != "b" || big[0].Sig != "a" {
		t.Errorf("ByTokens = %+v, input now %+v", by, big)
	}
	if r := Report(big, 15, "all time", "most frequent first"); !strings.Contains(r, "Costliest: 2 (900 tokens), 1 (10 tokens).") {
		t.Errorf("costliest line missing:\n%s", r)
	}
	r := Report(gs, 1, "the last 7 days", "most tokens first")
	for _, want := range []string{"4 errors", "most tokens first", "## 1. zsh: no matches found: <glob>", "×3, about ", "tokens, claude, codex", "grep y --include=*.md", "Likely fix: zsh expands"} {
		if !strings.Contains(r, want) {
			t.Errorf("report lacks %q:\n%s", want, r)
		}
	}
	if strings.Contains(r, "## 2.") {
		t.Errorf("report past n:\n%s", r)
	}
	if a := Ask(r); !strings.HasSuffix(a, r) || !strings.Contains(a, "Ask me before you edit any file outside this project") {
		t.Errorf("ask prompt:\n%s", a)
	}
}

// TestAddRedactsAndCuts: the token never reaches the file, and a long
// output keeps its end.
func TestAddRedactsAndCuts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.Repeat("x", 2000) + "\nError: denied for API_KEY=hunter2hunter2"
	l.Add(Event{T: time.Now(), Kind: Command, Command: "curl --token abcdefghijklmnop1234 " + strings.Repeat("a", 500), Output: out})
	l.Close(time.Second)
	evs, err := Read(path, time.Time{})
	if err != nil || len(evs) != 1 {
		t.Fatalf("read %v, %v", evs, err)
	}
	e := evs[0]
	if strings.Contains(e.Command, "abcdefghijklmnop1234") || strings.Contains(e.Output, "hunter2") {
		t.Errorf("secret kept: %+v", e)
	}
	if n := len([]rune(e.Command)); n != commandLen {
		t.Errorf("command %d runes", n)
	}
	if e.Size < 2500 || e.Tokens() != e.Size/4 {
		t.Errorf("size %d counts the cut text, not the whole", e.Size)
	}
	if n := len([]rune(e.Output)); n != outputLen || !strings.HasSuffix(e.Output, "Error: denied for API_KEY=[redacted]") {
		t.Errorf("output %d runes, ends %q", n, e.Output[len(e.Output)-40:])
	}
}

// TestAddHugeOutput: a 1 MB output counts in full toward Size, and only its
// tail is kept.
func TestAddHugeOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	out := "HEAD " + strings.Repeat("é ", 1<<19) + "Error: tests failed"
	l.Add(Event{T: time.Now(), Kind: Command, Command: "go test ./...", Output: out})
	l.Close(time.Second)
	evs, err := Read(path, time.Time{})
	if err != nil || len(evs) != 1 {
		t.Fatalf("read %v, %v", evs, err)
	}
	e := evs[0]
	if want := len("go test ./...") + len([]rune(out)); e.Size != want {
		t.Errorf("size %d, want %d", e.Size, want)
	}
	if n := len([]rune(e.Output)); n != outputLen || !strings.HasSuffix(e.Output, " Error: tests failed") || strings.Contains(e.Output, "HEAD") {
		t.Errorf("output %d runes, ends %q", n, string([]rune(e.Output)[n-30:]))
	}
}

// TestTrimTwice: Add trims an event the daemon already trimmed, which must
// keep the size, the cut and the redaction it had.
func TestTrimTwice(t *testing.T) {
	e := Trim(Event{Command: strings.Repeat("make ", 200) + "TOKEN=abcdefghijklmnopqrstuvwxyz0123456789",
		Output: strings.Repeat("é é\n", 1<<11) + "TOKEN=abcdefghijklmnopqrstuvwxyz0123456789\nError: tests failed"})
	if twice := Trim(e); twice != e {
		t.Errorf("trimmed twice:\n%+v\nonce:\n%+v", twice, e)
	}
	if e.Size < 1<<13 || len([]rune(e.Output)) != outputLen || strings.Contains(e.Output, "abcdefghij") || !strings.Contains(e.Output, "TOKEN="+logs.Redacted) {
		t.Errorf("trimmed once: size %d, %d runes", e.Size, len([]rune(e.Output)))
	}
}

// TestAddCutSecret: a secret or header line that straddles the edge of
// what Add redacts is dropped whole, even when redaction then shrinks the
// rest below the kept length.
func TestAddCutSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	key := "ghp_" + strings.Repeat("A", 200)
	// keys is n runes of whole keys that redact to a tenth of their size.
	keys := func(n int) string {
		s := strings.Repeat(" "+key, n/(len(key)+1))
		return strings.Repeat(" ", n-len(s)) + s
	}
	end := " Error: push rejected"
	// Past the 4800-rune edge only the key's last 30 runes remain, too
	// short to match, and the whole keys after them redact to under 600.
	cut := key[len(key)-30:] + " " + keys(8*outputLen-31-len(end)) + end
	l.Add(Event{T: time.Now(), Kind: Command, Command: "git push", Output: strings.Repeat("x", 100) + key[:len(key)-30] + cut})
	// The edge falls in a header line, after its name.
	line := "kie: sess a b c\n"
	l.Add(Event{T: time.Now(), Kind: Command, Command: "curl", Output: strings.Repeat("y\n", 3000) + "Coo" + line + keys(8*outputLen-len(line)-len(end)) + end})
	l.Add(Event{T: time.Now(), Kind: Command, Command: "curl -H 'Cookie: session=" + strings.Repeat("s", 2*commandLen) + " more'", Output: "x"})
	l.Add(Event{T: time.Now(), Kind: Command, Command: "echo", Output: strings.Repeat("z", 9000)})
	// The edge falls in a private key's body.
	body := strings.Repeat("MIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n", 200) + "-----END PRIVATE KEY-----\n" + end
	l.Add(Event{T: time.Now(), Kind: Command, Command: "cat k", Output: "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("MIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n", 100) + body[len(body)-8*outputLen:]})
	l.Close(time.Second)
	evs, err := Read(path, time.Time{})
	if err != nil || len(evs) != 5 {
		t.Fatalf("read %v, %v", evs, err)
	}
	for _, e := range evs[:2] {
		if strings.Contains(e.Output, "AAAAAAAAAA") || strings.Contains(e.Output, "sess") || !strings.HasSuffix(e.Output, end) || !strings.Contains(e.Output, "[redacted]") {
			t.Errorf("cut secret kept: %q", e.Output)
		}
	}
	if e := evs[2]; strings.Contains(e.Command, "sss") || e.Command != "curl -H 'Cookie:" {
		t.Errorf("command cut mid-word: %q", e.Command)
	}
	if e := evs[3]; e.Output != "" || e.Size != 9004 {
		t.Errorf("one word past the edge: %+v", e)
	}
	if e := evs[4]; e.Output != strings.TrimSpace(end) {
		t.Errorf("a cut key block kept: %q", e.Output)
	}
}

func TestDays(t *testing.T) {
	loc := time.FixedZone("x", 2*3600)
	from := time.Date(2026, 10, 1, 9, 0, 0, 0, loc)
	to := from.AddDate(0, 0, 2)
	evs := []Event{
		{T: from.Add(-time.Hour), Kind: Command, Size: 400},                // before the window
		{T: from.Add(time.Hour), Kind: Command, Size: 400},                 // Oct 1
		{T: time.Date(2026, 10, 1, 23, 30, 0, 0, time.UTC), Kind: API},     // Oct 2 in loc
		{T: time.Date(2026, 10, 2, 12, 0, 0, 0, loc), Kind: Tool, Size: 8}, // Oct 2
	}
	ds := Days(evs, from, to, loc)
	if len(ds) != 3 || !ds[0].Date.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, loc)) {
		t.Fatalf("days = %+v", ds)
	}
	if ds[0].Count != 1 || ds[0].Kinds[Command] != 1 || ds[0].Tokens != 100 {
		t.Errorf("Oct 1 = %+v", ds[0])
	}
	if ds[1].Count != 2 || ds[1].Kinds[API] != 1 || ds[1].Kinds[Tool] != 1 || ds[1].Tokens != 2 {
		t.Errorf("Oct 2 = %+v", ds[1])
	}
	if ds[2].Count != 0 {
		t.Errorf("Oct 3 = %+v", ds[2])
	}
}

func TestTop(t *testing.T) {
	gs := []Group{{Sig: "a", Count: 5, Tokens: 50}, {Sig: "b", Count: 3, Tokens: 30}, {Sig: "c", Count: 2, Tokens: 20}, {Sig: "d", Count: 1, Tokens: 10}}
	top, rest := Top(gs, 2)
	if len(top) != 2 || top[1].Sig != "b" || rest.Sig != "" || rest.Count != 3 || rest.Tokens != 30 {
		t.Errorf("Top(2) = %+v, %+v", top, rest)
	}
	if top, rest := Top(gs, 9); len(top) != 4 || rest.Count != 0 {
		t.Errorf("Top(9) = %+v, %+v", top, rest)
	}
}

func TestReadLegacyError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	line := `{"v":1,"t":"2026-11-01T12:00:00Z","pane":"closed-pane","kind":"command","command":"go test ./...","output":"exit status 1"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	evs, err := Read(path, time.Time{})
	if err != nil || len(evs) != 1 {
		t.Fatalf("read: %+v, %v", evs, err)
	}
	if e := evs[0]; e.Pane != "closed-pane" || e.Tab != "" || e.Name != "" || e.Branch != "" || e.Command != "go test ./..." {
		t.Errorf("legacy event %+v", e)
	}
}

// zoxide is the warning zoxide's doctor prints when a shell starts.
const zoxide = `zoxide: detected a possible configuration issue.
Please ensure that zoxide is initialized right at the end of your shell configuration file (usually ~/.zshrc).

If the issue persists, consider filing an issue at:
https://github.com/ajeetdsouza/zoxide/issues

Disable this message by setting _ZO_DOCTOR=0.`

func TestShellFailureSignatures(t *testing.T) {
	for _, tc := range []struct {
		cmd, output string
		exit        int
		want        string
	}{
		{"rtk proxy rg pattern docs", "", 1, "No matches from rg"},
		{"pgrep -x worker", "", 1, "No matches from pgrep"},
		{"rg pattern dir; false", "", 1, "Exit 1 with no output: rg"},
		{"rg pattern dir", "rg: could not read dir", 1, "rg: could not read dir"},
		{"pkill -f worker; echo reached", "", 144, "Exit 144 after pkill with full command matching"},
		{"pkill -f worker", "worker refused shutdown", 144, "worker refused shutdown"},
		{"python inspect.py", "line one\nModuleNotFoundError: No module named 'PIL'\nline last", 1, "ModuleNotFoundError: No module named 'PIL'"},
		{"python inspect.py", "ModuleNotFoundError: No module named 'numpy'", 1, "ModuleNotFoundError: No module named 'numpy'"},
	} {
		e := Event{Kind: Command, Tool: "Bash", Command: tc.cmd, Output: tc.output, Exit: tc.exit}
		if got := Signature(e); got != tc.want {
			t.Errorf("Signature(%q, %d, %q) = %q, want %q", tc.cmd, tc.exit, tc.output, got, tc.want)
		}
	}
}

// TestRefusalGroups: refusals group by hook and reason, not by command,
// and keep the start of the reason, where it says what is wrong.
func TestRefusalGroups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	add := func(s int, hook, cmd, reason string) {
		l.Add(Event{T: t0.Add(time.Duration(s) * time.Second), Kind: Refusal, Tool: "Bash", Hook: hook, Command: cmd, Output: reason, Call: cmd})
	}
	skill := "Blocked: the git:commit skill has not been invoked this session.\n" + strings.Repeat("Load it, then retry. ", 60)
	add(3, "skill-gate", "git commit -m one", skill)
	add(1, "skill-gate", "git commit -m two", skill)
	add(2, "skill-gate", "gh api -H 'Authorization: Bearer abcdefghijklmnop1234' x", "Blocked: use `gh pr` for 'x'.")
	add(4, "other.py", "git commit -m three", skill)
	add(5, "", "x", "issue-guard:\n\n- 2 criteria are unchecked")
	add(6, "", "y", "issue-guard:\n\n- 3 criteria are unchecked")
	add(7, "", "z", "")
	add(9, "gate.exe", "a", `C:\Users\u\repo\a.go is generated`)
	add(10, "gate.exe", "b", `C:\Users\u\repo\b.go is generated`)
	add(8, "leaky", "w", "Blocked: the call has TOKEN=hunter2hunter2 in it")
	// A line from before refusals and probes had fields of their own.
	l.Add(Event{T: t0, Kind: Command, Command: "grep x f", Exit: 1, Quiet: true})
	l.Close(time.Second)
	evs, err := Read(path, time.Time{})
	if err != nil || len(evs) != 11 {
		t.Fatalf("read %v, %v", evs, err)
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].T.Before(evs[i-1].T) {
			t.Fatalf("not oldest first: %v", evs)
		}
	}
	got := map[string]int{}
	for _, g := range Groups(evs) {
		got[g.Sig] = g.Count
		if LikelyFix(g) != "" {
			t.Errorf("%q has a likely fix", g.Sig)
		}
	}
	want := map[string]int{
		"Refused by a hook: skill-gate: Blocked: the git:commit skill has not been invoked this session.": 2,
		"Refused by a hook: other.py: Blocked: the git:commit skill has not been invoked this session.":   1,
		"Refused by a hook: skill-gate: Blocked: use <str> for <str>.":                                    1,
		"Refused by a hook: issue-guard: - N criteria are unchecked":                                      2,
		"Refused by a hook: gate.exe: <path> is generated":                                                2,
		"Refused by a hook: no reason given":                                                              1,
		"Refused by a hook: leaky: Blocked: the call has TOKEN=[redacted] in it":                          1,
		"No matches from grep": 1,
	}
	if !maps.Equal(got, want) {
		t.Errorf("groups %v\nwant %v", got, want)
	}
	if r := evs[1].Output; len([]rune(r)) > outputLen || !strings.HasPrefix(r, "Blocked: the git:commit skill") {
		t.Errorf("reason does not keep its start: %q", r)
	}
	for _, e := range evs {
		if strings.Contains(e.Command, "abcdefghijklmnop1234") || strings.Contains(e.Output, "hunter2") {
			t.Errorf("secret kept: %+v", e)
		}
		if Trim(e) != e {
			t.Errorf("trimming twice changed %+v", e)
		}
	}
	if r := Report(Groups(evs), 15, "all time", "most frequent first"); !strings.Contains(r, "the hook's reason:\n```\nBlocked: the git:commit skill") {
		t.Errorf("report lacks the reason:\n%s", r)
	}
}

// TestProbeSignature: a command whose last part found nothing groups by
// that part, whatever ran before it.
func TestProbeSignature(t *testing.T) {
	for probe, want := range map[string]string{
		"grep": "No matches from grep", "git grep": "No matches from git grep", "[": "Exit 1 from a check with [", "which": "Exit 1 from a check with which",
		"git diff": "Exit 1 from a check with git diff", "lsof": "No matches from lsof",
	} {
		if got := Signature(Event{Kind: Command, Command: "make; x", Output: "error: earlier", Exit: 1, Quiet: true, Probe: probe}); got != want {
			t.Errorf("Signature(probe %s) = %q, want %q", probe, got, want)
		}
	}
	// One that is no probe still groups by its program.
	if got := Signature(Event{Kind: Command, Tool: "Bash", Command: "make -s lint", Exit: 1}); got != "Exit 1 with no output: make" {
		t.Errorf("silent failure %q", got)
	}
}
