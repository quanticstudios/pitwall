package guard

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func TestEnvOn(t *testing.T) {
	for _, tc := range []struct {
		entry string
		want  bool
	}{
		{"PITWALL_GUARD=1", true},
		{"PITWALL_GUARD=0", true},
		{"PITWALL_GUARD=yes", true},
		{"PITWALL_GUARD=", false},
		{"PITWALL_GUARD", false},
		{"OTHER=1", false},
		{"pitwall_guard=1", runtime.GOOS == "windows"},
	} {
		if got := EnvOn(tc.entry); got != tc.want {
			t.Errorf("EnvOn(%q) = %v, want %v", tc.entry, got, tc.want)
		}
	}
}

func input(t *testing.T, cmd any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCheck(t *testing.T) {
	for _, c := range []struct {
		cmd   any
		extra []string
		want  string
	}{
		{cmd: "git push", want: "git push"},
		{cmd: "git push origin main --force", want: "git push origin main --force"},
		{cmd: "git -C ../repo push", want: "git -C ../repo push"},
		{cmd: "gh pr merge 3 --squash", want: "gh pr merge 3 --squash"},
		{cmd: "gh -R o/r pr merge 3", want: "gh -R o/r pr merge 3"},
		{cmd: "terraform -chdir=infra apply", want: "terraform -chdir=infra apply"},
		{cmd: "kubectl --context prod delete pod x", want: "kubectl --context prod delete pod x"},
		{cmd: "go test ./... && git push origin x", want: "git push origin x"},
		{cmd: "git status; kubectl  delete pod x", want: "kubectl delete pod x"},
		{cmd: "FOO=1 BAR=2 tofu apply", want: "tofu apply"},
		{cmd: "echo hi | gh pr merge 3", want: "gh pr merge 3"},
		{cmd: "make build\ngit push", want: "git push"},
		{cmd: "true || git push", want: "git push"},
		{cmd: "sleep 1 & git push", want: "git push"},
		// Codex can send an argv; `bash -lc <script>` is judged by its script.
		{cmd: []string{"bash", "-lc", "cd wt && git push"}, want: "git push"},
		{cmd: []string{"git", "push"}, want: "git push"},
		{cmd: []string{"bash", "-lc", "rm -rf /"}, want: "rm -rf /"},
		{cmd: "rm -r dist", want: ""},

		{cmd: "git stash push -m wip", want: ""},
		{cmd: "git fetch && git rebase origin/main", want: ""},
		{cmd: "gh pr view 3", want: ""},
		{cmd: "terraform plan", want: ""},
		{cmd: "echo git push", want: ""},

		// Additions deny more; they never lift the built-in list.
		{cmd: "npm publish --tag next", extra: []string{"npm publish *"}, want: "npm publish --tag next"},
		{cmd: "git push", extra: []string{"npm publish *"}, want: "git push"},

		// Known bypasses, documented in docs/usage.md: no shell parser.
		{cmd: "echo $(git push)", want: ""},
		{cmd: "eval 'git push'", want: ""},
		{cmd: "sh -c 'git push'", want: ""},
		{cmd: "./push.sh", want: ""},
	} {
		if got := Check(c.extra, input(t, c.cmd)); got != c.want {
			t.Errorf("%q extra %q: Check = %q, want %q", c.cmd, c.extra, got, c.want)
		}
	}
	for _, raw := range []string{`{}`, `{"command":1}`, `not json`, `{"file_path":"x"}`} {
		if got := Check(nil, json.RawMessage(raw)); got != "" {
			t.Errorf("%s: Check = %q", raw, got)
		}
	}
	if got := Check(nil, json.RawMessage(`{"cmd":"git push"}`)); got != "git push" {
		t.Errorf("cmd key: Check = %q", got)
	}
}

// TestCheckEnv: env in front of a command changes nothing for Deny and for
// the additions, and denies no command that runs without it.
func TestCheckEnv(t *testing.T) {
	extra := []string{"npm publish *"}
	deny := []string{
		"git push", "git push origin HEAD", "git -C ../repo push", "git -c a=b push", "git --no-pager push",
		"gh pr merge 3", "gh pr create --fill", "gh -R o/r pr merge 3", "gh -R o/r pr create",
		"tofu apply", "tofu destroy", "tofu -chdir=d apply", "terraform apply", "terraform -chdir=d destroy",
		"just apply", "just db-destroy", "kubectl apply -f x", "kubectl --context c delete pod x",
		"helm install a b", "helm -n x upgrade a b", "npm publish",
	}
	allow := []string{"git stash push", "git fetch", "gh pr view 3", "tofu plan", "echo git push", "go test ./..."}
	for _, env := range []string{
		"", "env ", "/usr/bin/env ", "env -u X ", "env -uX -u Y ", "env --unset X --unset=Y ", "env -i ", "env - ", "env -iu X ",
		"env -- ", "env A=b ", "env A='b c' D=e ", "env -u X -- A=b ", "env -i env -u X ", "Z=1 env -u X ", "cd wt && env -u X ",
	} {
		for _, cmd := range deny {
			if got := Check(extra, input(t, env+cmd)); got != cmd {
				t.Errorf("%q: Check = %q, want %q", env+cmd, got, cmd)
			}
		}
		for _, cmd := range allow {
			if got := Check(extra, input(t, env+cmd)); got != "" {
				t.Errorf("%q: Check = %q", env+cmd, got)
			}
		}
	}
	for _, c := range []struct {
		cmd  any
		want string
	}{
		{[]string{"env", "-u", "X", "git", "push"}, "git push"},
		{[]string{"bash", "-lc", "cd wt; env -u X git push"}, "git push"},
		{"env -u X", ""},
		{`git commit -m "run env -u X git push"`, ""},
		{"git commit -m 'why\n\nenv -u X git push'", ""},
	} {
		if got := Check(nil, input(t, c.cmd)); got != c.want {
			t.Errorf("%q: Check = %q, want %q", c.cmd, got, c.want)
		}
	}
}

// TestCheckRequest: the command pitwall request gives a secret to is
// checked as if it ran alone.
func TestCheckRequest(t *testing.T) {
	for _, c := range []struct{ cmd, want string }{
		{"pitwall request secret K --title 'a key' -- git push origin", "git push origin"},
		{"cd x && K=1 /usr/bin/pitwall request secret K --title k -- env -u X git push", "git push"},
		{"env pitwall request secret K --title k -- gh pr merge 3", "gh pr merge 3"},
		{"pitwall request secret K --title k -- ./deploy", ""},
		{"pitwall request link --title 'git push'", ""},
		{"pitwall ls -- git push", ""},
	} {
		if got := Check(nil, input(t, c.cmd)); got != c.want {
			t.Errorf("%q: Check = %q, want %q", c.cmd, got, c.want)
		}
	}
	if got := CheckSecrets(input(t, "pitwall request secret K --title k -- printenv")); got == "" {
		t.Error("printenv under pitwall request passes the secrets rule")
	}
	if got := CheckSecrets(input(t, "pitwall request secret K --title k -- ./deploy")); got != "" {
		t.Errorf("a plain command: %q", got)
	}
}

// TestCheckEnvLong: a long run of env is checked once, not once per env.
func TestCheckEnvLong(t *testing.T) {
	if got := Check(nil, input(t, strings.Repeat("env ", 1<<16)+"git push")); got != "git push" {
		t.Errorf("Check = %.40q", got)
	}
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		pattern, value string
		want           bool
	}{
		{"git push *", "git push", true},
		{"git push *", "git push origin", true},
		{"git push *", "git pushx", false},
		{"git ?ush", "git push", true},
		{"rm -rf (x)", "rm -rf (x)", true},
		{"rm -rf (x)", "rm -rf x", false},
	} {
		if got := Match(c.pattern, c.value); got != c.want {
			t.Errorf("Match(%q, %q) = %v", c.pattern, c.value, got)
		}
	}
}
