package guard

import (
	"encoding/json"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// SecretsEnv turns on only the secrets rule for the agents of a pane.
// why: a variable of its own, not a value of Env, which every pitwall reads
// as the full guard whatever it holds.
const SecretsEnv = "PITWALL_GUARD_SECRETS"

// SecretsPrefix starts SecretsReason. pi's extension and OpenCode's plugin
// look for it, so in a tab with only the secrets rule nothing else denies.
const SecretsPrefix = "pitwall secrets guard: "

// SecretsOn is EnvOn for SecretsEnv.
func SecretsOn(kv string) bool {
	k, v, ok := strings.Cut(kv, "=")
	return ok && v != "" && (k == SecretsEnv || runtime.GOOS == "windows" && strings.EqualFold(k, SecretsEnv))
}

// WithSecrets is vars with SecretsEnv on.
func WithSecrets(vars []string) []string {
	if slices.ContainsFunc(vars, SecretsOn) {
		return vars
	}
	return append(slices.Clip(vars), SecretsEnv+"=1")
}

// SecretsReason is what the agent reads when the secrets rule denies cmd.
func SecretsReason(cmd string) string {
	return SecretsPrefix + "`" + cmd + "` can print secrets into the transcript. " +
		"Instead, count processes with `pgrep -c -f PATTERN`, look at one with `ps -p PID -o pid,stat,etime`, " +
		"run a command without a variable with `env -u NAME cmd`, and check that a variable is set with `[ -n \"$NAME\" ] && echo set`."
}

// CheckSecrets returns the first simple command of a tool call's input that
// prints the environment or other processes' arguments, "" when none does.
// Unlike shellCommands it reads quotes and heredocs, since a commit message
// may well have a line that says env.
func CheckSecrets(toolInput json.RawMessage) string {
	script, argv := toolCommand(toolInput)
	if len(argv) > 0 {
		return leak([]command{{words: argv}}, 0)
	}
	return leak(parse(script), 0)
}

// maxDepth bounds nested scripts and substitutions.
const maxDepth = 32

func leak(cmds []command, depth int) string {
	for _, c := range cmds {
		if got := c.leak(depth); got != "" {
			return got
		}
	}
	return ""
}

var (
	assignment  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)
	procSecrets = regexp.MustCompile(`/proc/[^/\s]+/(task/[^/\s]+/)?(cmdline|environ)\b`)
	keywords    = []string{"if", "then", "elif", "else", "do", "while", "until", "!", "{"}
	argsColumns = []string{"args", "cmd", "command", "environ", "%a"}
	// wrappers run the command after their options; the value is the short
	// options that take an argument.
	wrappers = map[string]string{
		"builtin": "", "command": "", "doas": "uC", "exec": "a", "nice": "n", "nohup": "", "setsid": "",
		"stdbuf": "ioe", "sudo": "CDghpRrTtUu", "time": "fo", "timeout": "ks", "xargs": "adEILnPs",
	}
	longWithArg = []string{"--unset", "--chdir", "--argv0", "--user", "--group", "--signal", "--kill-after", "--adjustment", "--max-args", "--max-procs"}
	psLongArg   = []string{"--pid", "--ppid", "--quick-pid", "--user", "--User", "--group", "--Group", "--tty", "--sid", "--cols", "--columns", "--width", "--rows", "--lines", "--sort"}
)

// leak returns the part of c that prints secrets, "" for none.
func (c command) leak(depth int) string {
	if depth > maxDepth {
		return ""
	}
	if slices.ContainsFunc(c.reads, procSecrets.MatchString) {
		return c.String()
	}
	w := c.words
	for len(w) > 0 && (slices.Contains(keywords, w[0]) || assignment.MatchString(w[0])) {
		w = w[1:]
	}
	if len(w) == 0 {
		return ""
	}
	name, args := strings.TrimSuffix(w[0][strings.LastIndexByte(w[0], '/')+1:], ".exe"), w[1:]
	denied := false
	switch name {
	case "printenv":
		denied = !asksHelp(args)
	case "ps":
		denied = psShowsArgs(args)
	case "pgrep":
		denied = pgrepShowsArgs(args)
	case "env":
		rest := operands(args, "uCSPa")
		for len(rest) > 0 && assignment.MatchString(rest[0]) {
			rest = rest[1:]
		}
		if len(rest) > 0 {
			denied = command{words: rest, stdin: c.stdin}.leak(depth+1) != ""
		} else { // -S holds a command of its own
			denied = !asksHelp(args) && !slices.ContainsFunc(args, func(a string) bool {
				return strings.HasPrefix(a, "-S") || strings.HasPrefix(a, "--split-string")
			})
		}
	case "eval":
		return leak(parse(strings.Join(args, " ")), depth+1)
	case "sh", "bash", "zsh", "dash", "ksh":
		rest := operands(args, "oO")
		script := c.stdin
		if len(rest) > 0 {
			script = ""
			if slices.ContainsFunc(args[:len(args)-len(rest)], func(a string) bool {
				return strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "c")
			}) {
				script = rest[0]
			}
		}
		return leak(parse(script), depth+1)
	case "echo", "printf", "git": // they name a path, or print it
	default:
		withArg, ok := wrappers[name]
		if !ok {
			denied = readsProc(name, args)
			break
		}
		if name == "command" && len(args) > 0 && strings.EqualFold(args[0], "-v") {
			break // it only looks the program up
		}
		rest := operands(args, withArg)
		if name == "timeout" && len(rest) > 0 {
			rest = rest[1:]
		}
		denied = command{words: rest, stdin: c.stdin}.leak(depth+1) != ""
	}
	if !denied {
		return ""
	}
	return c.String()
}

func asksHelp(args []string) bool {
	return slices.Contains(args, "--help") || slices.Contains(args, "--version")
}

// operands is args after the leading options; withArg is the short options
// that take an argument.
func operands(args []string, withArg string) []string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		a := args[0]
		args = args[1:]
		if a == "--" {
			break
		}
		takesNext := slices.Contains(longWithArg, a)
		if !strings.HasPrefix(a, "--") {
			i := strings.IndexAny(a, withArg)
			takesNext = i >= 0 && i == len(a)-1
		}
		if takesNext && len(args) > 0 {
			args = args[1:]
		}
	}
	return args
}

// psShowsArgs reports whether ps with args prints arguments or environments.
// An option without a dash, or a bare pid, is BSD syntax, whose own format
// has the arguments; an explicit format shows them only by column.
func psShowsArgs(args []string) bool {
	bsd, formatted, shows := false, false, false
	format := func(f string) {
		formatted = true
		for _, col := range strings.FieldsFunc(f, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			if i := strings.IndexAny(col, "=:"); i >= 0 { // args=TITLE, args:50
				col = col[:i]
			}
			shows = shows || slices.Contains(argsColumns, col)
		}
	}
	for i := 0; i < len(args); i++ {
		// next is the rest of the word, or the next one: an option's argument.
		next := func(rest string) string {
			if rest == "" && i+1 < len(args) {
				i++
				rest = args[i]
			}
			return rest
		}
		a := args[i]
		if strings.HasPrefix(a, "--") {
			name, value, inline := strings.Cut(a, "=")
			switch {
			case name == "--format" && inline:
				format(value)
			case name == "--format":
				format(next(""))
			case !inline && slices.Contains(psLongArg, name):
				next("")
			}
			continue
		}
		flags, dash := strings.CutPrefix(a, "-")
		withArg, always := "pqtU", "eEO"
		if dash {
			withArg, always = "pqtUuCgGsn", "fFExO"
			if strings.HasPrefix(flags, "aux") { // ps reads it as aux
				return true
			}
		}
		bsd = bsd || !dash
	letters:
		for j, r := range flags {
			switch {
			case strings.ContainsRune(always, r):
				return true
			case r == 'o':
				format(next(flags[j+1:]))
				break letters
			case strings.ContainsRune(withArg, r):
				next(flags[j+1:])
				break letters
			}
		}
	}
	return shows || bsd && !formatted
}

// pgrepShowsArgs reports whether pgrep with args lists whole command lines.
func pgrepShowsArgs(args []string) bool {
	list, full := false, false
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		a := args[i]
		switch {
		case a == "--list-full":
			return true
		case a == "--list-name":
			list = true
		case a == "--full":
			full = true
		case strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--"):
			for j, r := range a[1:] {
				if strings.ContainsRune("dFgGOPrstuU", r) {
					if j == len(a)-2 {
						i++ // its argument is the next word
					}
					break
				}
				if r == 'a' {
					return true
				}
				list, full = list || r == 'l', full || r == 'f'
			}
		}
	}
	return list && full
}

// readsProc reports whether program name gets a /proc path that holds
// arguments or an environment. Text with spaces is a message, except in an
// interpreter's inline script, and grep's first operand is its pattern.
func readsProc(name string, args []string) bool {
	switch name {
	case "grep", "egrep", "fgrep", "rg":
		if i := slices.IndexFunc(args, func(a string) bool { return !strings.HasPrefix(a, "-") }); i >= 0 {
			args = args[i+1:]
		}
	}
	script := strings.HasPrefix(name, "python") || slices.Contains([]string{"node", "perl", "ruby"}, name)
	return slices.ContainsFunc(args, func(a string) bool {
		return procSecrets.MatchString(a) && (script || !strings.ContainsAny(a, " \t\n"))
	})
}

// command is one simple command: its words without quotes, the files it
// reads with <, and its heredoc or here-string.
type command struct {
	words, reads []string
	stdin        string
}

func (c command) String() string {
	if len(c.words) == 0 {
		return strings.Join(c.reads, " ")
	}
	return strings.Join(c.words, " ")
}

// parse splits a script into simple commands, those in $(...), `...` and
// (...) included.
// shortcut: no expansion, functions or [[ ]], so aliases, variables that
// hold a command and script files slip through; a seatbelt, not a sandbox.
func parse(script string) []command {
	p := parser{s: script}
	p.commands(0, false)
	return p.out
}

type parser struct {
	s     string
	i     int
	depth int
	out   []command
}

// commands reads commands up to the closing end, or to the end of the
// script when end is 0. The words of an array, name=(...), are no command.
func (p *parser) commands(end byte, array bool) {
	if p.depth++; p.depth > maxDepth {
		p.i = len(p.s)
	}
	defer func() { p.depth-- }()
	var (
		c        command
		word     strings.Builder
		inWord   bool
		redirect string   // the operator the next word belongs to
		heredocs []string // delimiters whose bodies start after this line
		line     = len(p.out)
	)
	endWord := func() {
		if !inWord {
			return
		}
		switch w := word.String(); redirect {
		case "":
			c.words = append(c.words, w)
		case "<":
			c.reads = append(c.reads, w)
		case "<<":
			heredocs = append(heredocs, w)
		case "<<<":
			c.stdin = w
		}
		word.Reset()
		inWord, redirect = false, ""
	}
	endCommand := func() {
		endWord()
		if len(c.words)+len(c.reads) > 0 && !array {
			p.out = append(p.out, c)
		}
		c, redirect = command{}, ""
	}
	// substitution reads $(...) or `...`, whose open is n bytes long.
	substitution := func(n int, close byte) {
		p.i += n
		p.commands(close, false)
		word.WriteString("$()")
		inWord = true
	}
	defer endCommand()
	for p.i < len(p.s) {
		b, rest := p.s[p.i], p.s[p.i:]
		switch {
		case strings.HasPrefix(rest, "\\\n"):
			p.i += 2
		case b == '\\' && len(rest) > 1:
			word.WriteByte(rest[1])
			inWord = true
			p.i += 2
		case b == '\'':
			text, _, _ := strings.Cut(rest[1:], "'")
			word.WriteString(text)
			inWord = true
			p.i += len(text) + 2
		case b == '"':
			inWord = true
			for p.i++; p.i < len(p.s) && p.s[p.i] != '"'; {
				in := p.s[p.i:]
				switch {
				case strings.HasPrefix(in, "$("):
					substitution(2, ')')
				case in[0] == '`':
					substitution(1, '`')
				case in[0] == '\\' && len(in) > 1 && strings.IndexByte("\"\\$`\n", in[1]) >= 0:
					if in[1] != '\n' {
						word.WriteByte(in[1])
					}
					p.i += 2
				default:
					word.WriteByte(in[0])
					p.i++
				}
			}
			p.i++
		case strings.HasPrefix(rest, "$("):
			substitution(2, ')')
		case b == end: // ) or `
			p.i++
			return
		case b == '`':
			substitution(1, '`')
		case b == '#' && !inWord:
			if n := strings.IndexByte(rest, '\n'); n >= 0 {
				p.i += n
			} else {
				p.i = len(p.s)
			}
		case strings.HasPrefix(rest, "<("), strings.HasPrefix(rest, ">("):
			substitution(2, ')')
		case b == '<', b == '>', strings.HasPrefix(rest, "&>"):
			if strings.Trim(word.String(), "0123456789") == "" { // 2>file
				word.Reset()
				inWord = false
			}
			endWord()
			for _, op := range []string{"<<<", "<<-", "<<", "<>", "<&", "<", "&>>", "&>", ">>", ">|", ">&", ">"} {
				if strings.HasPrefix(rest, op) {
					redirect = strings.TrimSuffix(op, "-")
					p.i += len(op)
					break
				}
			}
		case b == '(' && strings.HasSuffix(word.String(), "="):
			p.i++
			p.commands(')', true)
		case b == '(':
			endCommand()
			p.i++
			p.commands(')', false)
		case strings.IndexByte(";|&)", b) >= 0:
			endCommand()
			p.i++
		case b == '\n':
			endCommand()
			p.i++
			for _, delim := range heredocs {
				body := p.heredoc(delim)
				for i := line; i < len(p.out); i++ {
					p.out[i].stdin += body
				}
			}
			heredocs, line = nil, len(p.out)
		case b == ' ', b == '\t', b == '\r':
			endWord()
			p.i++
		default:
			word.WriteByte(b)
			inWord = true
			p.i++
		}
	}
}

// heredoc reads the body up to the line delim. Without that line nothing is
// read: the << was a shift in $((1<<2)).
func (p *parser) heredoc(delim string) string {
	for at := p.i; at < len(p.s); {
		text, _, _ := strings.Cut(p.s[at:], "\n")
		next := min(at+len(text)+1, len(p.s))
		if strings.TrimLeft(strings.TrimSuffix(text, "\r"), "\t") == delim {
			body := p.s[p.i:at]
			p.i = next
			return body
		}
		at = next
	}
	return ""
}
