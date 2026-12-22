package guard

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCheckSecrets(t *testing.T) {
	for _, c := range []struct {
		cmd  any
		want string // "" allows it
	}{
		{"env", "env"},
		{"/usr/bin/env", "/usr/bin/env"},
		{`\env`, "env"},
		{"env > /tmp/x", "env"},
		{"env 2>&1 >/dev/null", "env"},
		{"env -0", "env -0"},
		{"env -u TOKEN", "env -u TOKEN"},
		{"env -uTOKEN --unset OTHER A=b", "env -uTOKEN --unset OTHER A=b"},
		{"env | grep TOKEN", "env"},
		{"cd x && env", "env"},
		{"true\nenv\n", "env"},
		{"FOO='a b' env", "FOO=a b env"},
		{"printenv", "printenv"},
		{"printenv TOKEN", "printenv TOKEN"},
		{"env A=b printenv A", "env A=b printenv A"},
		{"sudo -u root env", "sudo -u root env"},
		{"timeout -k 1 5 ps aux", "timeout -k 1 5 ps aux"},
		{"if env; then ps; fi", "if env"},
		{"(env)", "env"},
		{"{ env; }", "{ env"},
		{"x=$(env | grep TOKEN)", "env"},
		{`echo "it is $(printenv TOKEN)"`, "printenv TOKEN"},
		{"git commit -m \"ban `env`\"", "env"}, // the shell runs it
		{"diff <(env) b", "env"},
		{"a=(x $(env))", "env"},
		{"a=(x); env", "env"},
		{`sh -c "env"`, "env"},
		{`bash -lc 'cd x && ps aux'`, "ps aux"},
		{`bash -euo pipefail -c 'ps -ef'`, "ps -ef"},
		{"pgrep x | xargs -n 1 ps -fp", "xargs -n 1 ps -fp"},
		{`eval "env"`, "env"},
		{"bash <<'EOF'\nprintenv A\nEOF", "printenv A"},
		{"bash <<< env", "env"},
		{"echo $((1<<2))\nenv", "env"},
		{[]string{"bash", "-lc", "cd x; env"}, "env"},
		{[]string{"env"}, "env"},

		{"ps aux", "ps aux"},
		{"ps aux | grep x", "ps aux"},
		{"ps -aux", "ps -aux"},
		{"ps auxww", "ps auxww"},
		{"ps ax", "ps ax"},
		{"ps e", "ps e"},
		{"ps -p 1 e", "ps -p 1 e"},
		{"ps 123", "ps 123"},
		{"ps -ef", "ps -ef"},
		{"/bin/ps -f -p 1", "/bin/ps -f -p 1"},
		{"ps -eF", "ps -eF"},
		{"ps -o pid,args", "ps -o pid,args"},
		{"ps -eo pid,cmd", "ps -eo pid,cmd"},
		{"ps -eopid,command=", "ps -eopid,command="},
		{"ps axo 'pid args:50'", "ps axo pid args:50"},
		{"ps -p 1 --format=args", "ps -p 1 --format=args"},
		{"ps --format command", "ps --format command"},
		{"ps -O stat", "ps -O stat"}, // -O always ends in the command column

		{"pgrep -a x", "pgrep -a x"},
		{"pgrep -af x", "pgrep -af x"},
		{"pgrep x --list-full", "pgrep x --list-full"},
		{"pgrep -l -f x", "pgrep -l -f x"},
		{"pgrep -fl x", "pgrep -fl x"},
		{"pgrep --full -l x", "pgrep --full -l x"},

		{"cat /proc/self/environ", "cat /proc/self/environ"},
		{"cat /proc/*/cmdline", "cat /proc/*/cmdline"},
		{`strings "/proc/$PID/environ"`, "strings /proc/$PID/environ"},
		{"tr '\\0' '\\n' < /proc/1/environ", `tr \0 \n`},
		{"x=$(</proc/self/environ)", "/proc/self/environ"},
		{"for p in /proc/[0-9]*/cmdline; do cat $p; done", "for p in /proc/[0-9]*/cmdline"},
		{"grep TOKEN /proc/1/environ", "grep TOKEN /proc/1/environ"},
		{"dd if=/proc/1/task/1/environ", "dd if=/proc/1/task/1/environ"},
		{`python3 -c "print(open('/proc/self/environ').read())"`, `python3 -c print(open('/proc/self/environ').read())`},

		{"env -u X cmd", ""},
		{"env -uX -u Y go test ./...", ""},
		{"env A=b cmd", ""},
		{"env -i cmd", ""},
		{"env -i A=b -- cmd", ""},
		{"env -S 'node --x' f.js", ""},
		{"env --help", ""},
		{"command -v env", ""},
		{"which env printenv", ""},
		{"ps", ""},
		{"ps -A", ""},
		{"ps -p 5 -o pid,stat,etime", ""},
		{"ps -o pid= -o comm= -p 5", ""},
		{"ps -u me -C node", ""},
		{"ps axo pid,comm", ""},
		{"ps ax -o pid,comm", ""},
		{"ps --pid 5 --no-headers", ""},
		{"ps -p $(pgrep x) -ww -o pid,stat", ""},
		{"pgrep -c -f x", ""},
		{"pgrep -x x", ""},
		{"pgrep -f x", ""},
		{"pgrep -l x", ""},
		{"pgrep -u alf x", ""},
		{"pgrep -c -f -- -a", ""},
		{"cat /proc/cmdline /proc/self/status", ""},

		// Text that only names them.
		{`git commit -m "ban env"`, ""},
		{"git commit -m \"ban\n\nenv\nps aux; env\"", ""},
		{"git commit -m \"$(cat <<'EOF'\nban\nenv\nprintenv X\nEOF\n)\"", ""},
		{"cat > notes.md <<EOF\nenv\ncat /proc/self/environ\nEOF\ngo test", ""},
		{"git commit -m 'never read /proc/self/environ'", ""},
		{`pitwall send '#3' -- "never run ps aux; or cat /proc/1/environ"`, ""},
		{"grep env file", ""},
		{"E=(env -u A\n\t-u B); $E go test", ""}, // an array, run later
		{"grep -rn '/proc/self/environ' docs", ""},
		{"echo env; echo ps aux", ""},
		{"ls # env", ""},
		{"git push", ""}, // the full guard's
		{[]string{"git", "commit", "-m", "ban; env"}, ""},
	} {
		if got := CheckSecrets(input(t, c.cmd)); got != c.want {
			t.Errorf("%q: CheckSecrets = %q, want %q", c.cmd, got, c.want)
		}
	}
	for _, raw := range []string{`{}`, `{"command":1}`, `not json`, `{"file_path":"env"}`, `{"command":"'\"$(` + "`" + `"}`} {
		if got := CheckSecrets(json.RawMessage(raw)); got != "" {
			t.Errorf("%s: CheckSecrets = %q", raw, got)
		}
	}
	if got := CheckSecrets(json.RawMessage(`{"cmd":"env"}`)); got != "env" {
		t.Errorf("cmd key: CheckSecrets = %q", got)
	}
	CheckSecrets(input(t, strings.Repeat("$(", 1<<20))) // returns
}

// TestSecretsReason: the denial says what to run instead.
func TestSecretsReason(t *testing.T) {
	r := SecretsReason("ps aux")
	for _, want := range []string{SecretsPrefix, "`ps aux`", "pgrep -c -f", "env -u NAME cmd", `[ -n "$NAME" ]`} {
		if !strings.Contains(r, want) {
			t.Errorf("reason %q lacks %q", r, want)
		}
	}
}

// TestSecretsEnv: neither variable turns the other's rules on.
func TestSecretsEnv(t *testing.T) {
	vars := WithSecrets([]string{"A=1"})
	if len(vars) != 2 || !SecretsOn(vars[1]) || EnvOn(vars[1]) || SecretsOn(Env+"=1") || SecretsOn(SecretsEnv+"=") {
		t.Errorf("vars %q", vars)
	}
	if again := WithSecrets(vars); len(again) != 2 {
		t.Errorf("added twice: %q", again)
	}
}
