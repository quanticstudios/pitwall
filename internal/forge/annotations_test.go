package forge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestParseLog finds file:line diagnostics in the log lines Go, tsc,
// ESLint and pytest print in CI, and nothing in lines that only look close.
func TestParseLog(t *testing.T) {
	fail := func(file string, line int, msg string) Annotation {
		return Annotation{Check: "ci", File: file, Line: line, EndLine: line, Level: "failure", Message: msg}
	}
	warn := func(file string, line int, msg string) Annotation {
		a := fail(file, line, msg)
		a.Level = "warning"
		return a
	}
	tests := []struct {
		name string
		log  string
		want []Annotation
	}{
		{"go build", "# example.com/widgets/internal/store\n./internal/store/store.go:41:2: undefined: saveAll\n",
			[]Annotation{fail("internal/store/store.go", 41, "undefined: saveAll")}},
		{"go vet", "internal/ui/app/review.go:120:3: printf: fmt.Sprintf call has arguments but no formatting directives",
			[]Annotation{fail("internal/ui/app/review.go", 120, "printf: fmt.Sprintf call has arguments but no formatting directives")}},
		{"go test", "--- FAIL: TestSave (0.00s)\n    store_test.go:57: Save() = 3, want 4\nFAIL\nFAIL\texample.com/widgets/internal/store\t0.012s",
			[]Annotation{fail("store_test.go", 57, "Save() = 3, want 4")}},
		{"go panic stack is not a diagnostic", "panic: boom\ngoroutine 7 [running]:\nexample.com/widgets.run()\n\t/home/runner/work/widgets/widgets/run.go:12 +0x1d", nil},
		{"runner workspace prefix", "/home/runner/work/widgets/widgets/cmd/main.go:9:1: syntax error: unexpected }",
			[]Annotation{fail("cmd/main.go", 9, "syntax error: unexpected }")}},
		{"windows runner path", `D:\a\widgets\widgets\cmd\main.go:9:1: syntax error: unexpected }`,
			[]Annotation{fail("cmd/main.go", 9, "syntax error: unexpected }")}},
		{"tsc", "src/cart.ts(12,5): error TS2322: Type 'string' is not assignable to type 'number'.",
			[]Annotation{fail("src/cart.ts", 12, "error TS2322: Type 'string' is not assignable to type 'number'.")}},
		{"tsc pretty", "src/cart.tsx:3:7 - error TS2304: Cannot find name 'Cart'.",
			[]Annotation{fail("src/cart.tsx", 3, "error TS2304: Cannot find name 'Cart'.")}},
		{"actions error prefix", "##[error]src/cart.ts(12,5): error TS2322: Type 'string' is not assignable to type 'number'.",
			[]Annotation{fail("src/cart.ts", 12, "error TS2322: Type 'string' is not assignable to type 'number'.")}},
		{"eslint stylish", "\n/home/runner/work/widgets/widgets/web/src/app.ts\n   7:9   error    'unused' is assigned a value but never used  no-unused-vars\n  12:1   warning  Unexpected console statement                 no-console\n\n✖ 2 problems (1 error, 1 warning)\n",
			[]Annotation{
				fail("web/src/app.ts", 7, "'unused' is assigned a value but never used (no-unused-vars)"),
				warn("web/src/app.ts", 12, "Unexpected console statement (no-console)"),
			}},
		{"eslint unix", "web/src/app.ts:7:9: 'unused' is assigned a value but never used. [Error/no-unused-vars]",
			[]Annotation{fail("web/src/app.ts", 7, "'unused' is assigned a value but never used. [Error/no-unused-vars]")}},
		{"pytest", "E       assert 25 == 30\nE        +  where 25 = total([10, 15])\n\ntests/test_cart.py:18: AssertionError\nFAILED tests/test_cart.py::test_checkout - assert 25 == 30",
			[]Annotation{fail("tests/test_cart.py", 18, "AssertionError: assert 25 == 30")}},
		{"pytest frame is not the failure", "tests/test_cart.py:12: in test_checkout\n    helper()\nsrc/cart.py:40: ValueError",
			[]Annotation{fail("src/cart.py", 40, "ValueError")}},
		{"warning level", "src/cart.ts(2,1): warning TS6133: 'x' is declared but its value is never read.",
			[]Annotation{warn("src/cart.ts", 2, "warning TS6133: 'x' is declared but its value is never read.")}},
		{"duplicates once", "a.go:1:1: bad\na.go:1:1: bad\n", []Annotation{fail("a.go", 1, "bad")}},
		{"noise", "Run go test ./...\nok  \texample.com/widgets\t0.2s\nhttps://example.com:443/x.go\nversion: 1.2.3\n12:30:01 build done", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseLog("ci", tc.log); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseLog =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

// TestParseLogCap keeps at most maxPerCheck diagnostics of one check.
func TestParseLogCap(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 3*maxPerCheck; i++ {
		fmt.Fprintf(&b, "a.go:%d:1: bad\n", i)
	}
	if n := len(ParseLog("ci", b.String())); n != maxPerCheck {
		t.Fatalf("kept %d, want %d", n, maxPerCheck)
	}
}

// TestAnnotations runs a fake gh: one failed job's check-run annotations
// come from the API without the run's own ".github" note, a job with only
// that note falls back to its log, and a check outside Actions has none.
func TestAnnotations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake gh is a shell script")
	}
	bin, td := t.TempDir(), must(filepath.Abs("testdata"))
	script := `#!/bin/sh
case "$*" in
"pr checks --json name,bucket,link") cat '` + td + `/checks.json'; exit 1 ;;
"api repos/{owner}/{repo}/check-runs/2002/annotations?per_page=100") cat '` + td + `/annotations-2002.json' ;;
"api repos/{owner}/{repo}/check-runs/2010/annotations?per_page=100") cat '` + td + `/annotations-2010.json' ;;
"run view --job 2010 --log-failed") cat '` + td + `/e2e.log' ;;
*) echo "unexpected $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := Annotations(context.Background(), t.TempDir())
	want := []Annotation{
		{Check: "test (ubuntu-latest)", File: "internal/store/store.go", Line: 41, EndLine: 41, Level: "failure", Message: "undefined: saveAll"},
		{Check: "test (ubuntu-latest)", File: "web/src/app.ts", Line: 7, EndLine: 9, Level: "warning", Message: "lint: 'unused' is assigned a value but never used."},
		{Check: "e2e", File: "tests/test_cart.py", Line: 18, EndLine: 18, Level: "failure", Message: "AssertionError: assert 25 == 30"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Annotations =\n%+v, %v\nwant\n%+v", got, err, want)
	}
}

// TestAnnotationsNothing: with no pull request, or no gh at all, there is
// nothing to show and no error worth a notice.
func TestAnnotationsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake gh is a shell script")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'no pull requests found for branch \"main\"' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if got, err := Annotations(context.Background(), t.TempDir()); got != nil || err != nil {
		t.Errorf("no PR: %+v, %v", got, err)
	}
	t.Setenv("PATH", t.TempDir())
	if got, err := Annotations(context.Background(), t.TempDir()); got != nil || !errors.Is(err, ErrNoGH) {
		t.Errorf("no gh: %+v, %v", got, err)
	}
}

// TestAnnotationsPrompt scopes the note to each file and line, with the
// check that reported it.
func TestAnnotationsPrompt(t *testing.T) {
	got := AnnotationsPrompt(12, []Annotation{
		{Check: "test", File: "internal/store/store.go", Line: 41, EndLine: 41, Level: "failure", Message: "undefined: saveAll"},
		{Check: "lint", File: "web/src/app.ts", Line: 7, EndLine: 9, Level: "warning", Message: "'unused' is never used.\nsecond line"},
	})
	want := "CI reported these problems on pull request #12:\n" +
		"- internal/store/store.go:41 (test, failure): undefined: saveAll\n" +
		"- web/src/app.ts:7-9 (lint, warning): 'unused' is never used.\n  second line\n" +
		"\nFix these and push."
	if got != want {
		t.Errorf("AnnotationsPrompt =\n%s\nwant\n%s", got, want)
	}
	if AnnotationsPrompt(12, nil) != "" {
		t.Error("a prompt with nothing to fix")
	}
}

// TestAnnotationCache asks GitHub once per head while the answer is fresh,
// again for a new head or once it is stale, and keeps errors as well so a
// missing gh is not asked every frame.
func TestAnnotationCache(t *testing.T) {
	calls := 0
	now := time.Unix(1000, 0)
	c := &AnnotationCache{
		Fetch: func(ctx context.Context, dir string) ([]Annotation, error) {
			calls++
			if dir == "nogh" {
				return nil, ErrNoGH
			}
			if dir == "down" {
				return nil, errors.New("dial tcp: i/o timeout")
			}
			return []Annotation{{File: dir, Line: calls}}, nil
		},
		now: func() time.Time { return now },
	}
	ctx := context.Background()
	a, _ := c.Get(ctx, "repo", "h1")
	b, _ := c.Get(ctx, "repo", "h1")
	if calls != 1 || a[0].Line != 1 || b[0].Line != 1 {
		t.Fatalf("same head: calls %d, %v %v", calls, a, b)
	}
	if a, _ = c.Get(ctx, "repo", "h2"); calls != 2 || a[0].Line != 2 {
		t.Fatalf("new head: calls %d, %v", calls, a)
	}
	now = now.Add(AnnotationTTL + time.Second)
	if a, _ = c.Get(ctx, "repo", "h2"); calls != 3 || a[0].Line != 3 {
		t.Fatalf("stale: calls %d, %v", calls, a)
	}
	_, err1 := c.Get(ctx, "nogh", "h")
	_, err2 := c.Get(ctx, "nogh", "h")
	if calls != 4 || !errors.Is(err1, ErrNoGH) || !errors.Is(err2, ErrNoGH) {
		t.Fatalf("errors: calls %d, %v %v", calls, err1, err2)
	}
	// Another error, such as the network's, is not kept: the next Get asks again.
	_, err1 = c.Get(ctx, "down", "h")
	_, err2 = c.Get(ctx, "down", "h")
	if calls != 6 || err1 == nil || err2 == nil {
		t.Fatalf("a passing error: calls %d, %v %v", calls, err1, err2)
	}
}
