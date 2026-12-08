// Package council runs a council's rounds on model.Council without I/O:
// the brief and round files the seats read, the lines parsed from their
// replies, and which step follows a seat's turn. The daemon starts the
// seats' panes and sends what each step asks for.
package council

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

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
// and says what follows.
func SeatGone(c *model.Council, pane, reason string, now time.Time) Step {
	s := c.Seat(pane)
	if !c.Sitting() || s == nil || !s.Active() {
		return Wait
	}
	chairing := c.Phase == model.CouncilChairing && s.State == model.SeatWriting
	s.State, s.Reason = model.SeatFailed, reason
	c.Errors = append(c.Errors, s.Name+": "+reason)
	if chairing {
		c.Phase = model.CouncilRebuttals // let advance pick the next chair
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

// ParsePosition is the text of reply's last "Position:" line, "" for none.
func ParsePosition(reply string) string {
	lines := strings.Split(reply, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if name, rest, ok := label(lines[i]); ok && name == "position" {
			return strings.Trim(rest, "* ")
		}
	}
	return ""
}

// ParseRepliesTo is the seats of others that reply's "Replying to:" line
// names, all of others when it names none.
func ParseRepliesTo(reply string, others []string) []string {
	for line := range strings.SplitSeq(reply, "\n") {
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

// VerdictNote is the line above the verdict in the message to the tab's
// agent.
func VerdictNote(c model.Council, v model.CouncilVerdict) string {
	var seats []string
	for _, s := range c.Seats {
		if s.State != model.SeatSatOut {
			seats = append(seats, s.Name)
		}
	}
	head := fmt.Sprintf("The council (%s) gave this verdict.", list(seats))
	if v.Parsed {
		head = fmt.Sprintf("The council (%s) agreed on %s and split on %d.", list(seats), plural(len(v.Agreed), "point"), len(v.Splits))
	}
	return head + " Check each point against the code before you change anything, and say which you drop and why."
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
