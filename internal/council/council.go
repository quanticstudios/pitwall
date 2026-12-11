// Package council runs a council's rounds on model.Council without I/O:
// the brief and round files the seats read, the lines parsed from their
// replies, and which step follows a seat's turn. The daemon starts the
// seats' panes and sends what each step asks for.
package council

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	gtext "github.com/yuin/goldmark/text"

	"github.com/quanticstudios/pitwall/internal/model"
)

// ReadOnlyFlags are the CLI flags that start agent in read-only mode for a
// council seat, or nil when pitwall has no read-only mode for that agent.
func ReadOnlyFlags(agent string) []string {
	base := strings.TrimSuffix(filepath.Base(agent), ".exe")
	switch base {
	case "claude":
		return []string{"--permission-mode", "plan"}
	case "codex":
		return []string{"-s", "read-only"}
	case "agy":
		return []string{"--mode", "plan"}
	}
	return nil
}

// Step is what the daemon does after a change to a council.
type Step int

const (
	Wait    Step = iota // nothing: a seat still writes, or the change did not count
	Rebut               // send every active seat RebuttalBrief; its round 2 turn has started
	Chair               // send the chair ChairBrief; its verdict turn has started
	Verdict             // the verdict is in: Council.Verdict is set, the phase is done
	Fail                // no seat is left; the phase is failed
)

func (s Step) String() string {
	return [...]string{"wait", "rebut", "chair", "verdict", "fail"}[s]
}

// TurnEnded records reply as the turn of the seat in pane that just ended
// at now, and says what follows. A turn of a seat that is not writing,
// such as a resting seat's, does not count.
func TurnEnded(c *model.Council, pane, reply string, now time.Time) Step {
	s := c.Seat(pane)
	if !c.Sitting() || s == nil || s.State != model.SeatWriting || len(s.Turns) == 0 {
		return Wait
	}
	t := &s.Turns[len(s.Turns)-1]
	t.Text, t.Ended, t.Position = strings.TrimSpace(reply), now, ParsePosition(reply)
	s.State = model.SeatDone
	switch c.Phase {
	case model.CouncilRebuttals:
		var others []string
		for _, o := range c.Seats {
			if o.Name != s.Name && len(o.Turns) > 0 {
				others = append(others, o.Name)
			}
		}
		t.RepliesTo = ParseRepliesTo(reply, others)
	case model.CouncilChairing:
		v := ParseVerdict(t.Text, s.Name, names(c.Seats, false))
		c.Verdict, c.Phase, c.Ended = &v, model.CouncilDone, now
		return Verdict
	}
	return advance(c, now)
}

// SeatGone fails the seat in pane, its pane exited or closed for reason,
// and says what follows. If the chair fails while writing the verdict,
// the council ends with no verdict instead of promoting another seat,
// keeping the completed rounds intact.
func SeatGone(c *model.Council, pane, reason string, now time.Time) Step {
	return SeatFailed(c, pane, model.FailUnknown, reason, now)
}

// SeatFailed fails the seat in pane with typed cause and display reason,
// and says what follows. If the chair fails while writing the verdict,
// the council ends with no verdict instead of promoting another seat,
// keeping the completed rounds intact.
func SeatFailed(c *model.Council, pane string, cause model.CouncilFailCause, reason string, now time.Time) Step {
	s := c.Seat(pane)
	if !c.Sitting() || s == nil || !s.Active() {
		return Wait
	}
	chairing := c.Phase == model.CouncilChairing && s.State == model.SeatWriting
	s.State, s.FailCause, s.Reason = model.SeatFailed, cause, reason
	c.Errors = append(c.Errors, s.Name+": "+reason)
	if chairing {
		c.Phase, c.Ended = model.CouncilFailed, now
		return Fail
	}
	return advance(c, now)
}

// advance moves c on once no seat writes.
func advance(c *model.Council, now time.Time) Step {
	active := 0
	for _, s := range c.Seats {
		if s.State == model.SeatWriting {
			return Wait
		}
		if s.Active() {
			active++
		}
	}
	switch {
	case active == 0:
		c.Phase, c.Ended = model.CouncilFailed, now
		return Fail
	case c.Phase == model.CouncilAnswers && c.Rounds >= 2 && active >= 2:
		c.Phase = model.CouncilRebuttals
		for i := range c.Seats {
			if c.Seats[i].Active() {
				c.Seats[i].State = model.SeatWriting
				c.Seats[i].Turns = append(c.Seats[i].Turns, model.CouncilTurn{Round: 2, Started: now})
			}
		}
		return Rebut
	}
	c.Phase = model.CouncilChairing
	i := slices.IndexFunc(c.Seats, func(s model.CouncilSeat) bool { return s.Name == c.Chair && s.Active() })
	if i < 0 {
		i = slices.IndexFunc(c.Seats, model.CouncilSeat.Active)
		c.Chair = c.Seats[i].Name
	}
	c.Seats[i].State = model.SeatWriting
	c.Seats[i].Turns = append(c.Seats[i].Turns, model.CouncilTurn{Round: c.Rounds + 1, Started: now})
	return Chair
}

// names are the seats' names, only the ones that answered with answered.
func names(seats []model.CouncilSeat, answered bool) []string {
	var out []string
	for _, s := range seats {
		if !answered || len(s.Turns) > 0 && s.Turns[0].Text != "" {
			out = append(out, s.Name)
		}
	}
	return out
}

// list is names as prose: "A", "A and B", "A, B and C".
func list(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// label matches a line that starts with a label such as "Position:",
// with markdown around it: "- **Position:** text", "## Agreed".
func label(line string) (name, rest string, ok bool) {
	l := strings.TrimLeft(line, " \t-*#>")
	name, rest, ok = strings.Cut(l, ":")
	if !ok {
		// "## Agreed" or "**Agreed**" with no colon.
		name = strings.TrimSpace(strings.Trim(l, "* "))
		return strings.ToLower(name), "", l != line && name != ""
	}
	name = strings.ToLower(strings.TrimSpace(strings.Trim(name, "* ")))
	return name, strings.TrimSpace(strings.TrimLeft(rest, "* ")), true
}

var md = goldmark.New(goldmark.WithExtensions(extension.GFM))

// LineKind is a line's role in a Markdown document.
type LineKind uint8

const (
	LineProse LineKind = iota
	LineFence          // opening or closing code fence delimiter
	LineCode           // inside a fenced or indented code block
)

// ClassifyLines parses src as GitHub-flavored Markdown (the same parser mdview
// uses) and returns one LineKind per "\n"-delimited line.
func ClassifyLines(src string) []LineKind {
	lines := strings.Split(src, "\n")
	kinds := make([]LineKind, len(lines))
	if src == "" {
		return kinds
	}
	starts := make([]int, len(lines))
	off := 0
	for i, ln := range lines {
		starts[i] = off
		off += len(ln) + 1
	}
	lineOf := func(pos int) int {
		i, found := slices.BinarySearch(starts, pos)
		if !found {
			i--
		}
		return max(0, min(i, len(lines)-1))
	}

	doc := md.Parser().Parse(gtext.NewReader([]byte(src)))
	emptyFences := 0
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch cb := n.(type) {
		case *ast.CodeBlock:
			segs := cb.Lines()
			for i := 0; i < segs.Len(); i++ {
				kinds[lineOf(segs.At(i).Start)] = LineCode
			}
		case *ast.FencedCodeBlock:
			segs := cb.Lines()
			openIdx, closeIdx := -1, -1
			if segs.Len() > 0 {
				first := lineOf(segs.At(0).Start)
				last := lineOf(segs.At(segs.Len() - 1).Start)
				for i := 0; i < segs.Len(); i++ {
					kinds[lineOf(segs.At(i).Start)] = LineCode
				}
				openIdx, closeIdx = first-1, last+1
			} else if cb.Info != nil {
				openIdx = lineOf(cb.Info.Segment.Start)
				closeIdx = openIdx + 1
			} else {
				emptyFences++
				return ast.WalkContinue, nil
			}
			var fch byte
			var fn int
			if openIdx >= 0 && openIdx < len(lines) {
				if ch, k, ok := fenceOpen(lines[openIdx]); ok {
					fch, fn = ch, k
					kinds[openIdx] = LineFence
				}
			}
			if closeIdx >= 0 && closeIdx < len(lines) && fch != 0 && fenceClose(lines[closeIdx], fch, fn) {
				kinds[closeIdx] = LineFence
			}
		}
		return ast.WalkContinue, nil
	})
	// Empty fences with no info string carry no segment offsets in goldmark.
	for i := 0; emptyFences > 0 && i < len(lines); i++ {
		if kinds[i] != LineProse {
			continue
		}
		ch, k, ok := fenceOpen(lines[i])
		if !ok {
			continue
		}
		kinds[i] = LineFence
		if i+1 < len(lines) && kinds[i+1] == LineProse && fenceClose(lines[i+1], ch, k) {
			kinds[i+1] = LineFence
			i++
		}
		emptyFences--
	}
	return kinds
}

// stripContainers removes leading indentation, blockquote markers, and list
// markers so fenceOpen/fenceClose match fences nested in lists or blockquotes.
func stripContainers(s string) string {
	for {
		s = strings.TrimLeft(s, " \t")
		if rest, ok := strings.CutPrefix(s, ">"); ok {
			s = rest
			continue
		}
		if len(s) >= 2 && (s[0] == '-' || s[0] == '*' || s[0] == '+') && (s[1] == ' ' || s[1] == '\t') {
			s = s[2:]
			continue
		}
		i := 0
		for i < len(s) && i < 9 && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && (s[i+1] == ' ' || s[i+1] == '\t') {
			s = s[i+2:]
			continue
		}
		return s
	}
}

func fenceOpen(line string) (byte, int, bool) {
	s := stripContainers(line)
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return 0, 0, false
	}
	ch := s[0]
	k := 0
	for k < len(s) && s[k] == ch {
		k++
	}
	if k < 3 || (ch == '`' && strings.ContainsRune(s[k:], '`')) {
		return 0, 0, false
	}
	return ch, k, true
}

func fenceClose(line string, ch byte, n int) bool {
	s := stripContainers(line)
	k := 0
	for k < len(s) && s[k] == ch {
		k++
	}
	return k >= n && strings.TrimSpace(s[k:]) == ""
}

// ParsePosition is the text of reply's last "Position:" line outside code
// blocks, "" for none.
func ParsePosition(reply string) string {
	var pos string
	lines := strings.Split(reply, "\n")
	kinds := ClassifyLines(reply)
	for i, line := range lines {
		if kinds[i] != LineProse {
			continue
		}
		if name, rest, ok := label(line); ok && name == "position" {
			pos = strings.Trim(rest, "* ")
		}
	}
	return pos
}

// ParseRepliesTo is the seats of others that reply's "Replying to:" line
// outside code blocks names, all of others when it names none.
func ParseRepliesTo(reply string, others []string) []string {
	lines := strings.Split(reply, "\n")
	kinds := ClassifyLines(reply)
	for i, line := range lines {
		if kinds[i] != LineProse {
			continue
		}
		name, rest, ok := label(line)
		if !ok || name != "replying to" {
			continue
		}
		var out []string
		for _, o := range others {
			if regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(o) + `\b`).MatchString(rest) {
				out = append(out, o)
			}
		}
		if len(out) > 0 {
			return out
		}
		break
	}
	return others
}

// bullet is line's text after a list marker, ok false when it is no item.
func bullet(line string) (string, bool) {
	l := strings.TrimSpace(line)
	for _, m := range []string{"- ", "* ", "+ "} {
		if rest, ok := strings.CutPrefix(l, m); ok {
			return strings.TrimSpace(rest), true
		}
	}
	if i := strings.IndexAny(l, ".)"); i > 0 && i <= 3 && strings.Trim(l[:i], "0123456789") == "" && strings.HasPrefix(l[i+1:], " ") {
		return strings.TrimSpace(l[i+1:]), true
	}
	return "", false
}

// vote reads a split's item, "Astra: for, cheap to add", against seats.
func vote(item string, seats []string) (model.CouncilVote, bool) {
	who, rest, ok := strings.Cut(item, ":")
	who = strings.Trim(strings.TrimSpace(who), "*_ ")
	rest = strings.TrimLeft(rest, "*_ ")
	i := slices.IndexFunc(seats, func(s string) bool { return strings.EqualFold(s, who) })
	if !ok || i < 0 {
		return model.CouncilVote{}, false
	}
	v := model.CouncilVote{Seat: seats[i]}
	low := strings.ToLower(rest)
	switch {
	case strings.HasPrefix(low, "for"):
		v.For, rest = true, rest[len("for"):]
	case strings.HasPrefix(low, "against"):
		rest = rest[len("against"):]
	default:
		return model.CouncilVote{}, false
	}
	v.Reason = strings.TrimSpace(strings.TrimLeft(rest, ".,;:-–— *_"))
	return v, true
}

// ParseVerdict reads the chair's reply in the form ChairBrief asks for:
// "Agreed:" items, "Split: point" with one "Seat: for|against. reason"
// item per seat, and "Next:" one line. seats are the council's names.
func ParseVerdict(raw, chair string, seats []string) model.CouncilVerdict {
	v := model.CouncilVerdict{Chair: chair, Raw: raw}
	section := ""
	for line := range strings.SplitSeq(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if item, ok := bullet(line); ok {
			switch section {
			case "agreed":
				v.Agreed = append(v.Agreed, item)
				continue
			case "split":
				if vt, ok := vote(item, seats); ok {
					sp := &v.Splits[len(v.Splits)-1]
					sp.Votes = append(sp.Votes, vt)
				}
				continue
			}
		}
		name, rest, ok := label(line)
		switch {
		case ok && (name == "agreed" || name == "agreed points" || name == "agreed on"):
			section = "agreed"
		case ok && (name == "split" || strings.HasPrefix(name, "split on")):
			section = "split"
			v.Splits = append(v.Splits, model.CouncilSplit{Point: rest})
		case ok && (name == "next" || name == "next step"):
			section = "next"
			v.Next = rest
		case section == "next" && v.Next == "":
			v.Next = strings.TrimSpace(line)
		default:
			if section == "split" && len(v.Splits) > 0 && v.Splits[len(v.Splits)-1].Point == "" {
				v.Splits[len(v.Splits)-1].Point = strings.TrimSpace(line)
				continue
			}
			section = ""
		}
	}
	v.Parsed = len(v.Agreed) > 0 || v.Next != ""
	return v
}
