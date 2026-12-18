package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Annotation is one CI diagnostic on a file's lines: the check that
// reported it, the file from the repository's root (or as the tool printed
// it), its lines, its level (failure, warning or notice) and its message.
type Annotation struct {
	Check, File   string
	Line, EndLine int
	Level         string
	Message       string
}

// maxPerCheck is the most diagnostics kept from one check.
const maxPerCheck = 50

// logLines is how much of a failed job's log the fallback parser reads,
// from its end.
const logLines = 2000

// Annotations is the file:line diagnostics of the failed checks of the
// pull request of the branch at dir: each GitHub Actions job's check-run
// annotations, or when it has none on a file, what ParseLog finds in its
// failed steps' log. It is nil with no pull request, and ErrNoGH without
// gh. A check gh cannot read is left out.
func Annotations(ctx context.Context, dir string) ([]Annotation, error) {
	out, err := ghRaw(ctx, dir, "pr", "checks", "--json", "name,bucket,link")
	checks, perr := parseChecks(out)
	if perr != nil {
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "no pull requests found") {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return nil, perr
	}
	var all []Annotation
	for _, c := range checks[:min(len(checks), MaxListed)] {
		job := jobID(c.URL)
		if job == "" {
			continue
		}
		jctx, cancel := context.WithTimeout(ctx, time.Minute)
		anns := checkAnnotations(jctx, dir, c.Name, job)
		if len(anns) == 0 {
			if log, err := ghTail(jctx, dir, logLines, "run", "view", "--job", job, "--log-failed"); err == nil {
				anns = ParseLog(c.Name, log)
			}
		}
		cancel()
		all = append(all, anns...)
	}
	return all, ctx.Err()
}

// checkAnnotations is check run id's annotations on a file, nil when gh
// cannot read them. The ".github" note Actions adds for a failed step is
// about the run, not a file, and is left out.
func checkAnnotations(ctx context.Context, dir, check, id string) []Annotation {
	out, err := ghRaw(ctx, dir, "api", "repos/{owner}/{repo}/check-runs/"+id+"/annotations?per_page=100")
	if err != nil {
		return nil
	}
	var raw []struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
		Level     string `json:"annotation_level"`
		Title     string `json:"title"`
		Message   string `json:"message"`
	}
	if json.Unmarshal(out, &raw) != nil {
		return nil
	}
	var anns []Annotation
	for _, r := range raw {
		if r.Path == "" || r.Path == ".github" || r.StartLine <= 0 || len(anns) == maxPerCheck {
			continue
		}
		msg := strings.TrimSpace(r.Message)
		if t := strings.TrimSpace(r.Title); t != "" && t != msg {
			msg = t + ": " + msg
		}
		anns = append(anns, Annotation{Check: check, File: r.Path, Line: r.StartLine,
			EndLine: max(r.EndLine, r.StartLine), Level: r.Level, Message: msg})
	}
	return anns
}

var (
	// exts are the files the parser trusts a location in.
	exts = `(?:go|[cm]?tsx?|[cm]?jsx?|py|vue|svelte)`
	// file.go:12:5: msg, x_test.go:42: msg, a.ts:3:7 - error TS1: msg,
	// tests/t.py:9: AssertionError
	colonLoc = regexp.MustCompile(`^\s*([^\s:()"']+\.` + exts + `):(\d+)(?::\d+)?(?::|\s+-)\s*(.+)$`)
	// a.ts(12,5): error TS2322: msg
	parenLoc = regexp.MustCompile(`^\s*([^\s:()"']+\.` + exts + `)\((\d+),\d+\):\s*(.+)$`)
	// ESLint's stylish format: the file alone, then "  12:5  error  msg  rule".
	eslintFile = regexp.MustCompile(`^([^\s:()"']+\.` + exts + `)$`)
	eslintRow  = regexp.MustCompile(`^\s+(\d+):\d+\s+(error|warning)\s+(.+?)(?:\s{2,}(\S+))?$`)
	// The checkout GitHub's Linux, macOS and Windows runners build in.
	workspace = regexp.MustCompile(`^(?:/home/runner/work|/Users/runner/work|[A-Za-z]:\\a)[/\\][^/\\]+[/\\][^/\\]+[/\\]`)
)

// ParseLog is the file:line diagnostics Go, tsc, ESLint and pytest print in
// log, a failed job's output, as check's: at most maxPerCheck of them, each
// once. pytest's location line takes the first "E" line above it.
func ParseLog(check, log string) []Annotation {
	var anns []Annotation
	seen := map[string]bool{}
	add := func(file, line, level, msg string) {
		n, _ := strconv.Atoi(line)
		file = strings.TrimPrefix(strings.ReplaceAll(file, `\`, "/"), "./")
		key := file + ":" + line + ":" + msg
		if n <= 0 || seen[key] || len(anns) == maxPerCheck {
			return
		}
		seen[key] = true
		anns = append(anns, Annotation{Check: check, File: file, Line: n, EndLine: n, Level: level, Message: msg})
	}
	eslint, pyE := "", ""
	for _, l := range strings.Split(log, "\n") {
		l = strings.TrimPrefix(strings.TrimPrefix(strings.TrimRight(l, "\r"), "##[error]"), "##[warning]")
		if m := eslintRow.FindStringSubmatch(l); m != nil && eslint != "" {
			msg := m[3]
			if m[4] != "" {
				msg += " (" + m[4] + ")"
			}
			add(eslint, m[1], map[string]string{"error": "failure", "warning": "warning"}[m[2]], msg)
			continue
		}
		eslint = ""
		l = workspace.ReplaceAllString(strings.TrimLeft(l, " \t"), "")
		if m := eslintFile.FindStringSubmatch(l); m != nil {
			eslint = m[1]
			continue
		}
		if e, ok := strings.CutPrefix(l, "E "); ok && pyE == "" {
			pyE = strings.TrimSpace(e)
			continue
		}
		m := parenLoc.FindStringSubmatch(l)
		if m == nil {
			m = colonLoc.FindStringSubmatch(l)
		}
		if m == nil {
			continue
		}
		msg := strings.TrimSpace(m[3])
		if strings.HasSuffix(m[1], ".py") {
			if strings.HasPrefix(msg, "in ") { // a traceback frame, not the failure
				continue
			}
			if pyE != "" {
				msg += ": " + pyE
			}
			pyE = ""
		}
		level := "failure"
		if strings.HasPrefix(strings.ToLower(msg), "warning") {
			level = "warning"
		}
		add(m[1], m[2], level, msg)
	}
	return anns
}

// AnnotationsPrompt is the message that asks an agent to fix anns, CI's
// diagnostics on pull request number, each by file and line with the check
// that reported it, capped at MaxPrompt. It is "" with nothing to fix.
func AnnotationsPrompt(number int, anns []Annotation) string {
	if len(anns) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CI reported these problems on pull request #%d:\n", number)
	for _, a := range anns {
		loc := a.File + ":" + strconv.Itoa(a.Line)
		if a.EndLine > a.Line {
			loc += "-" + strconv.Itoa(a.EndLine)
		}
		fmt.Fprintf(&b, "- %s (%s, %s): %s\n", loc, a.Check, a.Level,
			strings.ReplaceAll(strings.TrimSpace(a.Message), "\n", "\n  "))
	}
	return capped(b.String())
}

// AnnotationTTL is how long AnnotationCache trusts an answer: checks still
// running on the same head can fail meanwhile.
const AnnotationTTL = time.Minute

// AnnotationCache keeps Annotations by folder and head commit for
// AnnotationTTL, ErrNoGH as well, so the Review view asks GitHub once per
// head and a missing gh is not asked again every frame. Another error,
// such as the network's, is not kept, so the next Get tries again. The zero value is
// ready; it is safe for concurrent use.
type AnnotationCache struct {
	Fetch func(context.Context, string) ([]Annotation, error) // Annotations when nil

	mu  sync.Mutex
	m   map[string]annotationEntry
	now func() time.Time // time.Now when nil; tests set it
}

type annotationEntry struct {
	anns []Annotation
	err  error
	at   time.Time
}

// Get is the annotations of dir's pull request at head, from the cache
// while fresh. It runs gh otherwise, so call it off the UI goroutine.
func (c *AnnotationCache) Get(ctx context.Context, dir, head string) ([]Annotation, error) {
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	key := dir + "\x00" + head
	c.mu.Lock()
	e, ok := c.m[key]
	c.mu.Unlock()
	if ok && now().Sub(e.at) < AnnotationTTL {
		return e.anns, e.err
	}
	fetch := c.Fetch
	if fetch == nil {
		fetch = Annotations
	}
	anns, err := fetch(ctx, dir)
	if ctx.Err() != nil || err != nil && !errors.Is(err, ErrNoGH) { // says nothing about the head
		return anns, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]annotationEntry{}
	}
	for k, old := range c.m { // drop what went stale, so the map stays small
		if now().Sub(old.at) >= AnnotationTTL {
			delete(c.m, k)
		}
	}
	c.m[key] = annotationEntry{anns, err, now()}
	return anns, err
}
