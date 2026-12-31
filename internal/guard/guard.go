// Package guard denies the shell commands an agent in a guarded tab must
// leave to the human: pushes, merges, applies and deletes. It is a seatbelt,
// not a sandbox: it reads the command an agent asks to run, and a command
// that hides git push from a plain reading gets through.
package guard

import (
	"cmp"
	"encoding/json"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// Env turns the guard on for the agents of a pane: pitwall sets it to 1 in a
// guarded tab, and the hooks check commands while it is set.
const Env = "PITWALL_GUARD"

// EnvOn reports whether one environment entry enables the guard. Windows
// environment names are case-insensitive; every nonempty value enables it.
func EnvOn(kv string) bool {
	k, v, ok := strings.Cut(kv, "=")
	return ok && v != "" && (k == Env || runtime.GOOS == "windows" && strings.EqualFold(k, Env))
}

// Adapted from forge (MIT): internal/pipeline/permissions.go

// Deny is the built-in list. Config adds to it and never removes from it.
var Deny = []string{
	// why: no `git * push *`, it would deny `git stash push`.
	"git push *", "git -C * push *", "git -c * push *", "git --* push *",
	"gh pr merge *", "gh pr create *", "gh * pr merge *", "gh * pr create *",
	// why: the `<bin> * <sub> *` forms catch global flags (`tofu -chdir=d apply`, `kubectl --context c delete`, `gh -R o/r pr merge`).
	"tofu apply *", "tofu destroy *", "tofu * apply *", "tofu * destroy *",
	"terraform apply *", "terraform destroy *", "terraform * apply *", "terraform * destroy *",
	"just *apply *", "just *destroy *",
	"kubectl apply *", "kubectl delete *", "kubectl * apply *", "kubectl * delete *",
	"helm install *", "helm upgrade *", "helm uninstall *",
	"helm * install *", "helm * upgrade *", "helm * uninstall *",
}

// Adapted from forge (MIT): internal/pipeline/guard.go

// Match reports whether value matches pattern: `*` is any run, `?` one
// character, the whole value must match, and a trailing " *" also matches
// the bare command.
func Match(pattern, value string) bool {
	var re strings.Builder
	for _, c := range pattern {
		switch c {
		case '*':
			re.WriteString(".*")
		case '?':
			re.WriteString(".")
		default:
			re.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	expr := re.String()
	if bare, ok := strings.CutSuffix(expr, " .*"); ok {
		expr = "(?:" + expr + "|" + bare + ")"
	}
	return regexp.MustCompile("^(?s:" + expr + ")$").MatchString(value)
}

// Check returns the first simple command of a tool call's input that Deny
// or extra denies, "" when it denies none.
func Check(extra []string, toolInput json.RawMessage) string {
	for _, cmd := range slices.Concat(shellCommands(toolInput), envCommands(toolInput)) {
		if DangerousRm(cmd) {
			return cmd
		}
		for _, list := range [][]string{Deny, extra} {
			for _, p := range list {
				if Match(p, cmd) {
					return cmd
				}
			}
		}
	}
	return ""
}

var dangerousRm = regexp.MustCompile(`(^|[;&|(\s])rm\s+[^\n;|&]*-[^\s]*[rR][^\s]*\s+(/(\*|\s|$)|~(/|\s|$)|\$HOME(/|\s|$)|\$\{HOME\}(/|\s|$)|\.\.(\s|$))`)

// DangerousRm reports recognizable recursive removal of root, home or a parent directory.
func DangerousRm(command string) bool { return dangerousRm.MatchString(command) }

// Reason is what the agent reads when the guard denies cmd.
func Reason(cmd string) string {
	return "pitwall guard: `" + cmd + "` is for the human; stop and ask."
}

var (
	segmentSep = regexp.MustCompile(`&&|\|\||[;|&\n]`)
	envAssign  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=\S*$`)
)

// shellCommands splits a tool call's command into simple commands: one per
// `&&`, `||`, `;`, `|`, `&` or newline, leading VAR=val dropped, spaces
// collapsed. A `sh -c <script>` argv is replaced by its script.
// ponytail: no shell parser, so `$(git push)`, `eval`, `sh -c '...'` in a string, or a script file slip through (envCommands adds what env runs); a seatbelt, not a sandbox.
func shellCommands(toolInput json.RawMessage) []string {
	script, argv := toolCommand(toolInput)
	if len(argv) > 0 {
		script = cmp.Or(argvScript(argv), strings.Join(argv, " "))
	}
	var out []string
	for _, seg := range segmentSep.Split(script, -1) {
		f := strings.Fields(seg)
		for len(f) > 0 && envAssign.MatchString(f[0]) {
			f = f[1:]
		}
		if len(f) > 0 {
			out = append(out, strings.Join(f, " "))
		}
	}
	return out
}

// argvScript is the script of a `sh -c <script>` argv, "" for another argv.
func argvScript(argv []string) string {
	if n := len(argv); n >= 3 && strings.HasPrefix(argv[n-2], "-") && strings.Contains(argv[n-2], "c") {
		return argv[n-1]
	}
	return ""
}

// envCommands is the commands a tool call runs through env or pitwall
// request, without those, their options and assignments: `env -u X git push`
// is a git push.
func envCommands(toolInput json.RawMessage) (out []string) {
	script, argv := toolCommand(toolInput)
	cmds := parse(cmp.Or(script, argvScript(argv)))
	if len(cmds) == 0 {
		cmds = []command{{words: argv}}
	}
	for _, c := range cmds {
		name, args := c.program()
		wrapped := false
		for ; name == "env" || name == "pitwall" && len(requestRuns(args)) > 0; name, args = c.program() {
			wrapped = true
			if name == "env" {
				c.words = envRuns(args)
			} else {
				c.words = requestRuns(args)
			}
		}
		if !wrapped {
			continue
		}
		out = append(out, strings.Join(c.words, " "))
	}
	return out
}

// toolCommand is the shell command in a tool call's input, a script or an
// argv; both are empty for another tool.
func toolCommand(toolInput json.RawMessage) (script string, argv []string) {
	var in map[string]json.RawMessage
	if json.Unmarshal(toolInput, &in) != nil {
		return "", nil
	}
	raw, ok := in["command"]
	if !ok {
		raw = in["cmd"]
	}
	if json.Unmarshal(raw, &script) != nil && json.Unmarshal(raw, &argv) != nil {
		return "", nil
	}
	return script, argv
}
