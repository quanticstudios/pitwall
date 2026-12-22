package agent

import "testing"

// TestFoundNothing: a command that exits 1 because its last part is a
// search or a test that found nothing names it, and a failure does not.
func TestFoundNothing(t *testing.T) {
	for _, tc := range []struct{ cmd, out, want string }{
		{"grep -q x f", "", "grep"},
		{"git status --short; echo ---; rtk grep -rn 'a;b && c' .", "M a.go\n---", "grep"},
		{"cd /r && cat a.txt && rg foo", "text", "rg"},
		{"ps -eo pid,comm | grep -i vite", "", "grep"},
		{"go test ./... 2>&1 | grep FAIL", "", "grep"},
		{"echo a\n/usr/bin/pgrep -f 'x|y' # is it up?", "a", "pgrep"},
		{"cat > f <<'EOF'\nit's a; \"line\nEOF\ngrep nope f", "", "grep"},
		{"for f in a b; do echo $f; grep -n x \"$f\"; done", "a\nb", "grep"},
		{"find . -name x | while read -r f; do test -f \"$f.bak\"; done 2>/dev/null", "", "test"},
		{"[ -f go.mod ] && echo yes", "", "["},
		{"ls; [[ -d .git ]]", "a", "[["},
		{"which cwebp magick", "cwebp not found", "which"},
		{"command -v magick", "", "command -v"},
		{"timeout 5 git grep foo", "", "git grep"},
		{"git merge-base --is-ancestor a b && echo in", "", "git merge-base"},
		{"diff a b", "1c1\n< a\n---\n> b", "diff"},
		{"X=$(grep a b | head -1); LC_ALL=C grep \"$X\" f", "", "grep"},
		{"false || grep x f", "", "grep"},
		{"ls -d /r/*.tmp", "(eval):1: no matches found: /r/*.tmp", "ls"},

		// Real failures.
		{"go test ./...", "--- FAIL: TestX\nFAIL", ""},
		{"npm test", "1 failing", ""},
		{"go test ./... && grep ok out", "FAIL", ""},
		{"grep x f && go vet ./...", "f:x\nvet: bad", ""},
		{"grep x f; go build ./...", "a.go:1: undefined: x", ""},
		{"[ -f x ] && make", "make: *** Error 1", ""},
		{"set -o pipefail; go test ./... | grep FAIL", "FAIL", ""},
		{"set -e; make lint; grep x f", "lint failed", ""},
		{"make || exit 1; grep x f", "failed", ""},
		{"go test ./... > out; [ $? -eq 0 ]", "", ""},
		{"go test ./...; rc=$?; tail out; test $rc -eq 0", "FAIL", ""},
		{"test -z \"$(gofmt -l .)\"", "", ""},
		{"! grep TODO a.go", "TODO", ""},
		{"grep -rn x --include=*.go .", "zsh: no matches found: --include=*.go", ""},
		{"cd nope && grep x f", "(eval):cd:1: no such file or directory: nope", ""},
		{"foo; grep x f", "zsh:1: command not found: foo", ""},
		{"python3 -c 'import x; grep'", "ModuleNotFoundError", ""},
		{"echo 'then grep x'; ./run-grep", "bad", ""},
		{"if a; then make; else grep x f; fi", "", ""},
		{"grep 'unclosed", "", ""},
		{"", "", ""},
	} {
		if got := foundNothing(tc.cmd, tc.out); got != tc.want {
			t.Errorf("foundNothing(%q, %q) = %q, want %q", tc.cmd, tc.out, got, tc.want)
		}
	}
}
