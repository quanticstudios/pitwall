// Package errlog keeps errors.jsonl in the state directory: one JSON line
// per command, tool call or turn of an agent that failed, and per call a
// hook refused, so Settings can show which repeat. A line holds text, the command and the tail of
// its output, with secrets redacted first.
package errlog

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/quanticstudios/pitwall/internal/logs"
)

// Version is the schema version every line carries as "v".
const Version = 1

// MaxSize is the size at which the log moves to <name>.1.
const MaxSize = 10 << 20

// Kinds of error.
const (
	Command = "command" // a shell command failed
	Tool    = "tool"    // another tool call failed, such as Edit or Read
	API     = "api"     // the API ended the turn
	Refusal = "refusal" // a hook refused a tool call, which never ran
)

// How much text a line keeps: the start of the command, and the end of
// the output, where errors are, or the start of a refusal's reason.
const (
	commandLen = 300
	outputLen  = 600
)

// Event is one line.
type Event struct {
	V        int       `json:"v"`
	T        time.Time `json:"t"`
	Pane     string    `json:"pane,omitempty"`
	Tab      string    `json:"tab,omitempty"`
	Name     string    `json:"name,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	Provider string    `json:"provider,omitempty"`
	Kind     string    `json:"kind"`
	Tool     string    `json:"tool,omitempty"`
	Command  string    `json:"command,omitempty"`
	Output   string    `json:"output,omitempty"` // a refusal's is the hook's reason
	Exit     int       `json:"exit,omitempty"`
	Cwd      string    `json:"cwd,omitempty"`
	// Quiet marks a command that exited 1 because its last part, Probe,
	// found nothing, and in older lines, which have no Probe, one that
	// exited 1 with no output; Interrupted marks one the user stopped.
	// Both are kept, in groups of their own.
	Quiet       bool   `json:"quiet,omitempty"`
	Probe       string `json:"probe,omitempty"` // such as "grep"
	Interrupted bool   `json:"interrupted,omitempty"`
	// Hook is the program that refused the call, "" when the agent does
	// not name it, and Call the agent's id for the call, which keeps a
	// refusal from being logged twice.
	Hook string `json:"hook,omitempty"`
	Call string `json:"call,omitempty"`
	// Size is the runes of the command and the whole output before the
	// cut: about what the failure cost the agent in tokens, see Tokens.
	Size int   `json:"size,omitempty"`
	Ms   int64 `json:"ms,omitempty"` // how long the call ran, when the agent says
	// Turn is when the pane's running turn started, the start of its line
	// in timing.jsonl; zero outside a turn.
	Turn time.Time `json:"turn,omitzero"`
}

// Tokens is about how many tokens e's command and output took.
// ponytail: four runes a token, an average for English and code; a
// tokenizer per model would be exact.
func (e Event) Tokens() int { return e.Size / 4 }

// Log appends events to the file without blocking the caller. A nil Log
// drops them.
type Log struct {
	w    *logs.Writer
	path string
}

// Open opens path for appending, 0600 in a 0700 directory.
func Open(path string) (*Log, error) {
	r, err := logs.OpenRotating(path, MaxSize)
	if err != nil {
		return nil, err
	}
	return &Log{w: logs.NewWriter("errlog ", r, r), path: path}, nil
}

// Path is the file l appends to; "" for a nil Log.
func (l *Log) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Add queues e as Trim leaves it.
func (l *Log) Add(e Event) {
	if l == nil {
		return
	}
	e = Trim(e)
	e.V, e.T = Version, e.T.UTC().Truncate(time.Millisecond)
	if !e.Turn.IsZero() {
		e.Turn = e.Turn.UTC().Truncate(time.Millisecond)
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	l.w.Write(append(b, '\n'))
}

// Trim is e as Add stores it: Size set, the command and output redacted,
// then cut to commandLen and the last outputLen runes. Trimming twice
// changes nothing.
func Trim(e Event) Event {
	if e.Size == 0 {
		e.Size = utf8.RuneCountInString(e.Command) + utf8.RuneCountInString(e.Output)
	}
	// why: the caller holds the daemon's lock, and a build's output can run
	// to megabytes, so Redact sees only a few times what the line keeps.
	// A secret cut at that edge would no longer match its pattern, so the
	// cut text loses its partial line, or partial word when it is one line.
	cmd, out := []rune(e.Command), []rune(e.Output)
	e.Command = keepStart(cmd, commandLen)
	if e.Kind == Refusal {
		e.Output = keepStart(out, outputLen)
		return e
	}
	if len(out) > 8*outputLen {
		o := string(out[len(out)-8*outputLen:])
		i := strings.IndexByte(o, '\n')
		if i < 0 {
			i = strings.IndexFunc(o, unicode.IsSpace)
		}
		if i < 0 {
			i = len(o)
		}
		// A key block cut after its BEGIN line goes through its END line.
		if end, begin := strings.Index(o, "-----END"), strings.Index(o, "-----BEGIN"); end >= 0 && (begin < 0 || end < begin) {
			n := strings.IndexByte(o[end:], '\n')
			if n < 0 {
				n = len(o) - end
			}
			i = max(i, end+n)
		}
		out = []rune(o[i:])
	}
	out = []rune(strings.TrimSpace(logs.Redact(string(out))))
	if len(out) > outputLen {
		e.Output = "…" + string(out[len(out)-outputLen+1:])
	} else {
		e.Output = string(out)
	}
	return e
}

// keepStart is the first n runes of text, redacted; see Trim.
func keepStart(text []rune, n int) string {
	if len(text) > 2*n {
		c := string(text[:2*n])
		i := strings.LastIndexByte(c, '\n')
		if i < 0 {
			i = max(0, strings.LastIndexFunc(c, unicode.IsSpace)) // none: nothing is left
		}
		text = []rune(c[:i])
	}
	text = []rune(strings.TrimSpace(logs.Redact(string(text))))
	if len(text) > n {
		return string(text[:n-1]) + "…"
	}
	return string(text)
}

// Close writes what is queued, waiting at most timeout.
func (l *Log) Close(timeout time.Duration) {
	if l != nil {
		l.w.Close(timeout)
	}
}

// Read returns the events at or after since from path.1 and path, oldest
// first: a refusal is written after it happened, so the lines are not in
// order.
func Read(path string, since time.Time) ([]Event, error) {
	evs, err := logs.ReadJSONL(path, func(e Event) bool { return e.V != 0 && !e.T.Before(since) })
	slices.SortStableFunc(evs, func(a, b Event) int { return a.T.Compare(b.T) })
	return evs, err
}

// Group is the events of one signature.
type Group struct {
	Sig       string
	Count     int
	Tokens    int      // the sum of the events' Tokens
	Providers []string // sorted
	Last      time.Time
	Example   Event // the most recent
}

// Groups puts evs together by Signature, the most frequent first; see
// ByTokens for the costliest.
func Groups(evs []Event) []Group {
	at := map[string]int{}
	var out []Group
	for _, e := range evs {
		sig := Signature(e)
		i, ok := at[sig]
		if !ok {
			i = len(out)
			at[sig] = i
			out = append(out, Group{Sig: sig})
		}
		g := &out[i]
		g.Count++
		g.Tokens += e.Tokens()
		if e.Provider != "" && !slices.Contains(g.Providers, e.Provider) {
			g.Providers = append(g.Providers, e.Provider)
			slices.Sort(g.Providers)
		}
		if !e.T.Before(g.Last) {
			g.Last, g.Example = e.T, e
		}
	}
	slices.SortStableFunc(out, func(a, b Group) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return b.Last.Compare(a.Last)
	})
	return out
}

// ByTokens is gs, a copy, the most tokens first.
func ByTokens(gs []Group) []Group {
	out := slices.Clone(gs)
	slices.SortStableFunc(out, func(a, b Group) int { return cmp.Or(b.Tokens-a.Tokens, b.Count-a.Count) })
	return out
}

// Top is gs's first n groups, and the rest as one group with no Sig.
func Top(gs []Group, n int) ([]Group, Group) {
	n = min(n, len(gs))
	var rest Group
	for _, g := range gs[n:] {
		rest.Count += g.Count
		rest.Tokens += g.Tokens
	}
	return gs[:n], rest
}

// Day is the errors on Date, local time: how many of each kind and their
// tokens.
type Day struct {
	Date   time.Time
	Kinds  map[string]int
	Count  int
	Tokens int
}

// Days counts evs by the day they happened in loc, one Day for every day
// from from to to, empty ones too.
func Days(evs []Event, from, to time.Time, loc *time.Location) []Day {
	f := from.In(loc)
	day0 := time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, loc)
	var out []Day
	at := map[time.Time]int{}
	for d := day0; !d.After(to); d = d.AddDate(0, 0, 1) {
		at[d] = len(out)
		out = append(out, Day{Date: d, Kinds: map[string]int{}})
	}
	for _, e := range evs {
		t := e.T.In(loc)
		i, ok := at[time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)]
		if !ok || e.T.Before(from) || e.T.After(to) {
			continue
		}
		out[i].Kinds[e.Kind]++
		out[i].Count++
		out[i].Tokens += e.Tokens()
	}
	return out
}

// errorWords mark the line of an output that says what went wrong.
var errorWords = []string{"error", "not found", "does not exist", "no such", "no matches", "permission denied", "unknown", "invalid", "unrecognized", "cannot", "failed", "fatal", "zsh:", "bash:"}

// Placeholders, applied in order: quoted text first, as it may hold the
// rest; a glob before a path, as /x/* is both. A path, absolute or with a
// slash in it, starts the line or follows a space, =, : or bracket; that
// character is kept. A number next to a letter, as in TS2304, is part of a
// code and stays. A shell's line number goes: zsh:1: is zsh:.
var (
	quoted = regexp.MustCompile(`"[^"]*"|'[^']*'|` + "`[^`]*`")
	glob   = regexp.MustCompile(`\S*\*\S*`)
	path   = regexp.MustCompile(`(^|[\s=:(\[])(?:(?:~?/|[A-Za-z]:[\\/])[^\s:,;()\]]+|[\w.@+-]+(?:/[\w.@+-]+)+)`)
	hex    = regexp.MustCompile(`\b(?:0x)?[0-9a-fA-F]{7,}\b`)
	digits = regexp.MustCompile(`(^|[^A-Za-z\d])\d+`)
	shell  = regexp.MustCompile(`^(\w+):N:`)
	// bare is a line that is only data, such as one file of a listing.
	bare = regexp.MustCompile(`^(?:<path>|<hex>|N)$`)
	// Only single commands qualify as probes. A compound command may fail
	// after a successful search.
	probe        = regexp.MustCompile(`^(?:(?:rtk(?:[ \t]+proxy)?|command)[ \t]+)*/?(?:[\w.+-]+/)*(rg|grep|pgrep)[ \t]+[^|&;()<>\x60$\r\n\\]+$`)
	pkillFull    = regexp.MustCompile(`^(?:rtk(?:[ \t]+proxy)?[ \t]+)?/?(?:[\w.+-]+/)*pkill[ \t]+(?:-[A-Za-z]+[ \t]+)*(?:-[A-Za-z]*f[A-Za-z]*|--full)(?:[ \t]|$)`)
	pythonImport = regexp.MustCompile(`^ModuleNotFoundError: No module named '([\w.]+)'$`)
)

// shellNoise is lines a shell prints at start, not the command: zoxide's
// doctor warning. A first line the cut started mid-way ("…" then the end
// of one of these) is skipped too.
var shellNoise = []string{
	"zoxide: detected a possible configuration issue.",
	"Please ensure that zoxide is initialized right at the end of your shell configuration file (usually ~/.zshrc).",
	"Please ensure that zoxide is initialized right at the end of your shell configuration file (usually ~/.bashrc).",
	"Please ensure that zoxide is initialized right at the end of your shell configuration file.",
	"If the issue persists, consider filing an issue at:",
	"https://github.com/ajeetdsouza/zoxide/issues",
	"Disable this message by setting _ZO_DOCTOR=0.",
}

// sigLen caps a signature.
const sigLen = 160

// Signature is what makes two errors the same: the first line of the
// output with an error word in it, or else its last line, with quoted
// text, globs, paths, hex ids and numbers made placeholders. ANSI escapes
// and shell start noise are dropped first; a line left as a bare path or
// number gives way to the tool and exit code. A refusal's is its hook and
// the first line of the reason.
func Signature(e Event) string {
	if e.Interrupted {
		return "Interrupted by you: " + head(e)
	}
	if e.Kind == Refusal {
		return refusalSig(e)
	}
	switch e.Probe {
	case "":
	case "grep", "egrep", "fgrep", "zgrep", "rg", "ag", "ack", "git grep", "pgrep", "pkill", "pidof", "lsof":
		return "No matches from " + e.Probe
	default:
		return "Exit 1 from a check with " + e.Probe
	}
	if e.Kind == Command && strings.TrimSpace(e.Output) == "" {
		switch e.Exit {
		case 1:
			if m := probe.FindStringSubmatch(strings.TrimSpace(e.Command)); m != nil {
				return "No matches from " + m[1]
			}
		case 144:
			if pkillFull.MatchString(strings.TrimSpace(e.Command)) {
				return "Exit 144 after pkill with full command matching"
			}
		}
	}
	if e.Quiet || e.Kind == Command && e.Exit == 1 && strings.TrimSpace(e.Output) == "" {
		return "Exit 1 with no output: " + head(e)
	}
	line := ""
	for l := range strings.Lines(ansi.Strip(e.Output)) {
		l = strings.TrimSpace(l)
		if l == "" || noise(l) {
			continue
		}
		low := strings.ToLower(l)
		if slices.ContainsFunc(errorWords, func(w string) bool { return strings.Contains(low, w) }) {
			line = l
			break
		}
		line = l
	}
	line = strings.TrimPrefix(line, "…")
	if pythonImport.MatchString(line) {
		return line
	}
	line = mask(line)
	if line != "" && !bare.MatchString(line) {
		return line
	}
	switch {
	case e.Kind == API:
		return "API error"
	case e.Exit != 0:
		return fmt.Sprintf("%s failed with exit %d", cmp.Or(e.Tool, "command"), e.Exit)
	case e.Tool != "":
		return e.Tool + " failed"
	}
	return "failed with no output"
}

// refusalSig is a refusal's signature. A first line that is only a name,
// as "guard:" above a list of what is wrong, takes the next one too.
func refusalSig(e Event) string {
	line := ""
	for l := range strings.Lines(ansi.Strip(e.Output)) {
		line = strings.TrimSpace(line + " " + strings.TrimSpace(l))
		if line != "" && (strings.Contains(line, " ") || !strings.HasSuffix(line, ":")) {
			break
		}
	}
	line = cmp.Or(mask(line), "no reason given")
	if e.Hook != "" && !strings.HasPrefix(line, e.Hook) {
		line = e.Hook + ": " + line
	}
	return "Refused by a hook: " + line
}

// mask makes line's quoted text, globs, paths, hex ids and numbers
// placeholders, and caps it.
func mask(line string) string {
	line = quoted.ReplaceAllString(line, "<str>")
	line = glob.ReplaceAllString(line, "<glob>")
	line = path.ReplaceAllString(line, "$1<path>")
	line = hex.ReplaceAllStringFunc(line, func(m string) string {
		if strings.ContainsAny(m, "0123456789") && strings.ContainsAny(strings.ToLower(m), "abcdef") {
			return "<hex>"
		}
		return m // a word such as "defaced", or a number
	})
	line = digits.ReplaceAllString(line, "${1}N")
	line = shell.ReplaceAllString(line, "$1:")
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > sigLen {
		line = string(r[:sigLen-1]) + "…"
	}
	return line
}

// noise is whether l, trimmed, is a line of shellNoise.
func noise(l string) bool {
	cut, ok := strings.CutPrefix(l, "…")
	return slices.ContainsFunc(shellNoise, func(n string) bool { return n == l || ok && cut != "" && strings.HasSuffix(n, cut) })
}

// head is the program e ran, such as "grep", or its tool.
func head(e Event) string {
	if f := strings.Fields(e.Command); e.Kind == Command && len(f) > 0 {
		return filepath.Base(f[0])
	}
	return cmp.Or(e.Tool, "a call")
}

// Report is the first n groups as Markdown, to paste into an agent and
// ask it to fix the causes. span names the window, such as "the last 7
// days", and order how gs are sorted, such as "most frequent first".
func Report(gs []Group, n int, span, order string) string {
	total, toks := 0, 0
	for _, g := range gs {
		total, toks = total+g.Count, toks+g.Tokens
	}
	gs = gs[:min(n, len(gs))]
	var b strings.Builder
	fmt.Fprintf(&b, "# Agent errors, %s\n\n", span)
	fmt.Fprintf(&b, "My coding agents hit these %d errors, about %s tokens of commands and output, grouped by cause, %s. "+
		"Each one is a wasted step. Find why each happens and fix it in my setup: CLAUDE.md or AGENTS.md, shell config, or a missing tool. "+
		"\"Exit 1 with no output\" and \"Interrupted by you\" groups may not be bugs; check whether the agent should run something else. "+
		"\"Refused by a hook\" groups are calls my own hooks stopped: have the agent do what the hook asks for first, or change the hook.\n", total, short(toks), order)
	if len(gs) > 1 {
		var top []string
		for _, g := range ByTokens(gs)[:min(3, len(gs))] {
			top = append(top, fmt.Sprintf("%d (%s tokens)", slices.IndexFunc(gs, func(x Group) bool { return x.Sig == g.Sig })+1, short(g.Tokens)))
		}
		fmt.Fprintf(&b, "\nCostliest: %s.\n", strings.Join(top, ", "))
	}
	for i, g := range gs {
		e := g.Example
		fmt.Fprintf(&b, "\n## %d. %s\n\n×%d, about %s tokens, %s, last %s\n", i+1, g.Sig, g.Count, short(g.Tokens), strings.Join(g.Providers, ", "), g.Last.Local().Format("2006-01-02 15:04"))
		if e.Cwd != "" {
			fmt.Fprintf(&b, "cwd: %s\n", e.Cwd)
		}
		if f := LikelyFix(g); f != "" {
			fmt.Fprintf(&b, "Likely fix: %s\n", f)
		}
		if e.Command != "" {
			label := "command"
			if e.Kind == Tool || e.Kind == Refusal {
				label = cmp.Or(e.Tool, label)
			}
			fmt.Fprintf(&b, "\n%s:\n```\n%s\n```\n", label, e.Command)
		}
		if e.Output != "" {
			label := "output"
			if e.Kind == Refusal {
				label = "the hook's reason"
			}
			fmt.Fprintf(&b, "\n%s:\n```\n%s\n```\n", label, e.Output)
		}
	}
	return b.String()
}

// Ask is the prompt that hands report to an agent to fix the causes.
func Ask(report string) string {
	return `Find and fix the causes of my coding agents' errors.

The report below comes from pitwall. Work through it:

1. Group the errors by cause. Several groups may share one.
2. For each cause, propose the smallest fix: a line in the agent's instruction file (CLAUDE.md or AGENTS.md, global or in a project), a change to my shell config, a tool to install, a script in the project, or leave it be.
3. Estimate the tokens each fix would save, from the counts and tokens in the report.
4. Show each change as a diff. Ask me before you edit any file outside this project, global instruction files included.

` + report
}

// short is n tokens for a person: 840, 3.1k, 2.4M.
func short(n int) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}
