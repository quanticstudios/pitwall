package agent

import (
	"cmp"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// foundNothing names the search or test that made a shell command exit 1
// by finding nothing, such as "grep", and is "" when anything else did or
// may have: that exit is a failure. output is what the command printed.
//
// Only the command's last part sets its exit code, so what ran before a
// ";" or a pipe does not count, unless the command says it should (set -e,
// pipefail, exit) or a test run there failed or may have.
func foundNothing(command, output string) string {
	parts, ok := shellParts(command)
	if !ok {
		return ""
	}
	end := len(parts)
	for end > 0 && loopEnd(parts, end-1) {
		end--
	}
	found, looksForFailure := "", false
	for i := end - 1; i >= 0; i-- {
		p := parts[i]
		if i == end-1 || p.op != "|" { // a pipe's last command alone sets its exit
			switch name := probeName(p.words); {
			case name == "ls" && lsError.MatchString(output):
				return ""
			case name != "":
				found = cmp.Or(found, name)
				looksForFailure = looksForFailure || failWord.MatchString(strings.Join(p.words, " "))
			case !quietPart(p):
				return ""
			}
		}
		if i > 0 && parts[i-1].op == ";" {
			break // what ran before did not decide the exit
		}
	}
	if found == "" || testRun.MatchString(command) && !looksForFailure {
		return ""
	}
	others := slices.ContainsFunc(parts, func(p shellPart) bool { return probeName(p.words) == "" && !quietPart(p) })
	if others && failedRun.MatchString(output) {
		return ""
	}
	for line := range strings.Lines(output) {
		// why: ls whose glob matched nothing did look, and the shell says so for it.
		_, glob, noMatch := strings.Cut(strings.TrimSpace(line), "no matches found: ")
		if noMatch && found == "ls" && slices.Contains(parts[end-1].words, glob) {
			continue
		}
		if partFailedLine.MatchString(line) {
			return ""
		}
	}
	return found
}

var (
	// lsError is ls's own message: BSD's exits 1 for a path that is not there.
	lsError = regexp.MustCompile(`(?m)^(?:\S*/)?ls: `)
	// failWord is in a search that finds nothing when a test run passed.
	failWord = regexp.MustCompile(`(?i)fail|\berror\b`)
	// failedRun is a line of a test run or a build that failed.
	failedRun = regexp.MustCompile(`(?m)^\s*(?:--- FAIL|FAIL(?:ED)?\b|test result: FAILED|g?make(?:\[\d+\])?: \*\*\*|[1-9]\d* failing\b|[#ℹ] fail [1-9])|\b[1-9]\d* failed\b`)
	// testRun is a command, also one in a substitution, that runs tests.
	// shortcut: known runners only, and failedRun sees a script's failed tests; add a runner when the log shows one.
	testRun = regexp.MustCompile(`(?m)(?:^|[;&|({\x60])\s*` +
		`(?:(?:\w+=\S*|do|then|if|!|time|rtk|proxy|(?:env|timeout|nice|nohup|sudo|mise (?:x|exec))(?:\s+[^\s;&|]+){0,4}|npx|bunx|uvx|(?:uv|poetry) run|(?:npm|pnpm|yarn) exec|python[\d.]* -m)\s+)*(?:\S*/)?` +
		`(?:go(?: -C \S+)? test|gotestsum|(?:npm|pnpm|yarn|bun|deno)(?: -\S+(?: [^\s;&|]+)?)*(?: run)? t(?:est\S*)?|jest|vitest|mocha|ava|playwright test|node --test|pytest|py\.test|unittest|tox|nox|` +
		`cargo (?:test|nextest)|(?:make|just|task|mise run) (?:test|check)\S*|(?:mvn|mvnw|gradle|gradlew|dotnet|swift|mix|rake|zig build) test|rspec|phpunit|ctest|bats)(?:[\s;&|)\x60]|$)`)
)

// quietTools do not exit 1 without a message, so beside a probe in an &&
// or || chain they are not what failed; partFailedLine has their messages.
var quietTools = []string{"cd", "echo", "printf", "true", ":", "export", "sleep", "cat", "head", "tail", "wc", "sort", "uniq", "cut", "tr"}

// partFailedLine is a line that says part of a command failed: the
// shell's own errors, and those of quietTools.
var partFailedLine = regexp.MustCompile(`^(?:(?:\S*/)?(?:zsh|bash|sh|dash|fish|\(eval\))(?::| \d+:| line )|(?:cd|cat|head|tail|wc|sort|uniq|cut|tr|printf): )`)

// quietPart reports whether p is one of quietTools.
func quietPart(p shellPart) bool {
	return len(p.words) > 0 && slices.Contains(quietTools, p.words[0])
}

// loopEnd reports whether part i only closes a loop, block or if, whose
// exit is that of the command before it.
func loopEnd(parts []shellPart, i int) bool {
	w := parts[i].words
	if len(w) == 0 || i == 0 || parts[i-1].op != ";" || !slices.Contains([]string{"done", "}", "fi"}, w[0]) {
		return false
	}
	return !slices.ContainsFunc(w[1:], func(s string) bool {
		return !strings.ContainsAny(s, "<>") && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, `"`)
	})
}

// probeName names the search or test that words runs, "" for any other
// command. A test of an exit status or of a value says more than "found
// nothing", so only a file test or -n is one.
func probeName(words []string) string {
	if len(words) == 0 {
		return ""
	}
	arg := ""
	if len(words) > 1 {
		arg = words[1]
	}
	switch name := filepath.Base(words[0]); name {
	case "grep", "egrep", "fgrep", "zgrep", "rg", "ag", "ack", "pgrep", "pkill", "ls", "which", "diff", "cmp", "lsof", "pidof":
		return name
	case "test", "[", "[[":
		if len(arg) == 2 && arg[0] == '-' && arg != "-z" && !strings.Contains(strings.Join(words, " "), "$?") {
			return name
		}
	case "command":
		if arg == "-v" || arg == "-V" {
			return "command -v"
		}
	case "git":
		w := words[1:]
		for len(w) > 2 && (w[0] == "-C" || w[0] == "-c") {
			w = w[2:]
		}
		if len(w) == 0 {
			return ""
		}
		switch w[0] {
		case "grep", "check-ignore", "merge-base":
			return "git " + w[0]
		case "diff", "diff-index", "diff-files", "show-ref", "rev-parse":
			if slices.Contains(w, "--quiet") || slices.Contains(w, "-q") {
				return "git " + w[0]
			}
		case "config":
			if slices.Contains(w, "--get") {
				return "git config"
			}
		}
	}
	return ""
}

// shellPart is one simple command of a command line: its words, as
// written, without assignments and wrappers, and the operator after it:
// "&&", "||", "|", or ";" for a newline, a & and the end too.
type shellPart struct {
	words []string
	op    string
}

var (
	assignment = regexp.MustCompile(`^[A-Za-z_]\w*\+?=`)
	heredoc    = regexp.MustCompile(`^<<-?[ \t]*(?:'([^'\n]+)'|"([^"\n]+)"|\\?([\w.-]+))`)
	number     = regexp.MustCompile(`^[\d.]+[smh]?$`)
)

// shellParts splits a command line. ok is false when it cannot tell which
// command sets the exit code: a quote that does not close, or a command
// that can end the line early or choose between branches.
// shortcut: no full parser, case, functions and subshells read as "cannot tell"; use one if those turn up in the log.
func shellParts(s string) (parts []shellPart, ok bool) {
	var words, ends []string // ends: the heredocs that start after this line
	start := -1              // the current word's start
	word := func(i int) {
		if start >= 0 {
			words = append(words, s[start:i])
			start = -1
		}
	}
	part := func(i int, op string) {
		word(i)
		if len(words) > 0 {
			parts = append(parts, shellPart{unwrap(words), op})
			words = nil
		} else if op != ";" && len(parts) > 0 {
			parts[len(parts)-1].op = "?" // such as ") &&"
		}
	}
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '\\':
			if start < 0 {
				start = i
			}
			if i+1 < len(s) && s[i+1] == '\n' && start == i {
				start = -1
			}
			i += 2
			continue
		case c == '\'' || c == '"' || c == '`' || c == '$' && i+1 < len(s) && (s[i+1] == '(' || s[i+1] == '{') || (c == '<' || c == '>') && i+1 < len(s) && s[i+1] == '(':
			if start < 0 {
				start = i
			}
			n := quotedLen(s[i:])
			if n == 0 {
				return nil, false
			}
			i += n
			continue
		case c == '<' && strings.HasPrefix(s[i:], "<<") && !strings.HasPrefix(s[i:], "<<<"):
			m := heredoc.FindStringSubmatch(s[i:])
			if m == nil {
				return nil, false
			}
			word(i)
			ends = append(ends, firstNonEmpty(m[1], m[2], m[3]))
			i += len(m[0])
			continue
		case c == '#' && start < 0:
			if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(s)
			}
			continue
		case c == ' ' || c == '\t' || c == '\r':
			word(i)
		case c == '\n':
			// A line that ends in an operator goes on.
			if start >= 0 || len(words) > 0 {
				part(i, ";")
			}
			for _, end := range ends {
				for {
					i++
					line, _, more := strings.Cut(s[min(i, len(s)):], "\n")
					i += len(line)
					if strings.TrimLeft(line, "\t") == end {
						break
					}
					if !more {
						return nil, false
					}
				}
			}
			ends = nil
			if i >= len(s) {
				continue
			}
		case c == '&' && (i > 0 && s[i-1] == '>' || i+1 < len(s) && s[i+1] == '>'): // a redirect
			if start < 0 {
				start = i
			}
		case c == '&' || c == '|':
			op, n := ";", 1
			switch {
			case strings.HasPrefix(s[i:], "&&"), strings.HasPrefix(s[i:], "||"):
				op, n = s[i:i+2], 2
			case strings.HasPrefix(s[i:], "|&"):
				op, n = "|", 2
			case c == '|':
				op = "|"
			}
			part(i, op)
			i += n
			continue
		case c == ';':
			part(i, ";")
		case c == '(' || c == ')':
			return nil, false
		default:
			if start < 0 {
				start = i
			}
		}
		i++
	}
	part(len(s), ";")
	for _, p := range parts {
		switch {
		case len(p.words) == 0:
		case slices.Contains([]string{"exit", "return", "exec", "eval", "source", ".", "else", "elif", "case", "function", "!"}, p.words[0]):
			return nil, false
		case p.words[0] == "set" && slices.ContainsFunc(p.words[1:], func(w string) bool {
			return w == "pipefail" || w == "errexit" || strings.HasPrefix(w, "-") && strings.Contains(w, "e")
		}), p.words[0] == "setopt":
			return nil, false
		}
	}
	return parts, len(parts) > 0
}

// unwrap drops what a simple command starts with before its program.
func unwrap(w []string) []string {
	for len(w) > 0 {
		switch x := w[0]; {
		case assignment.MatchString(x), slices.Contains([]string{"do", "then", "{", "time", "sudo", "env", "nice", "nohup", "noglob"}, x),
			x == "command" && len(w) > 1 && !strings.HasPrefix(w[1], "-"):
			w = w[1:]
		case x == "rtk" && len(w) > 1:
			if w = w[1:]; w[0] == "proxy" {
				w = w[1:]
			}
		case x == "timeout" && len(w) > 2 && number.MatchString(w[1]):
			w = w[2:]
		default:
			return w
		}
	}
	return w
}

// quotedLen is the length of the quote, substitution or expansion s
// starts with, through its end; 0 when it does not end.
func quotedLen(s string) int {
	var end byte
	i := 1
	switch s[0] {
	case '\'':
		if n := strings.IndexByte(s[1:], '\''); n >= 0 {
			return n + 2
		}
		return 0
	case '"', '`':
		end = s[0]
	default: // $( ${ <( >(
		end, i = ')', 2
		if s[1] == '{' {
			end = '}'
		}
	}
	for i < len(s) {
		switch c := s[i]; {
		case c == end:
			return i + 1
		case c == '\\':
			i += 2
		case c == '$' && i+1 < len(s) && (s[i+1] == '(' || s[i+1] == '{'),
			end != '"' && (c == '"' || c == '\'' && end != '}'),
			c == '`' && end != '`':
			n := quotedLen(s[i:])
			if n == 0 {
				return 0
			}
			i += n
		case c == '(' && end == ')':
			n := quotedLen("$" + s[i:])
			if n == 0 {
				return 0
			}
			i += n - 1
		default:
			i++
		}
	}
	return 0
}
