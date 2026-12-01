package panel

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
)

// ScreenTone tints one line of a worker's screen peek.
type ScreenTone uint8

const (
	TonePlain ScreenTone = iota
	ToneMuted
	ToneBlue
	ToneGreen
	ToneYellow
	ToneRed
)

// ScreenLine is one line from a worker pane's live terminal screen.
type ScreenLine struct {
	Text string
	Tone ScreenTone
}

// FormButton is one button on a button-only waiting pitwall form.
type FormButton struct {
	ID     string
	Label  string
	Cancel bool
}

// Worker is one child worker tab shown as a lane in the Crew tab. It embeds
// model.Worker (ID, Name, Group, Chip, Since, Host) from State.WorkRail and
// adds the lane history, PR, queue and screen peek needed by Crew.
type Worker struct {
	model.Worker
	PaneID      string
	ChatID      string // non-empty when the worker runs a managed chat (no PTY pane)
	State       model.LaneState
	Activity    *model.Activity
	PR          *model.PR
	Queued      int
	History     []model.WorkerEvent
	Screen      []ScreenLine // last 6 lines, filled for opened lanes and needs-you lanes
	StartedAt   time.Time
	FormID      string       // waiting pitwall form ID, "" when none
	FormTitle   string       // waiting pitwall form title
	FormButtons []FormButton // direct buttons when the form has no input/choice fields
}

// Input is everything one frame of the panel shows, for the focused pane.
type Input struct {
	Pane     *model.Pane     // the focused pane, nil when there is none
	Activity *model.Activity // the pane's activity, nil when idle
	Feed     *flow.Feed      // nil until the agent's session file has been read
	Workers  []Worker        // child worker tabs of the focused tab, in creation order
	Branch   model.BranchStats
	// Base and Files are gitstat.Files for the pane's live directory; Git
	// is false until a call succeeded there.
	Base  string
	Files []gitstat.FileStat
	Git   bool
	// Ports is the tab's port block; Changes shows its first port, and
	// Listening the ones of it that accept a connection.
	Ports     model.PortBlock
	Listening []int
	DevURL    string
	Now       time.Time
	// ShowCost shows what the agent's tokens cost at list prices.
	ShowCost bool
	// CanAnswer and CanPress report whether the connected daemon supports
	// proto.Answer and proto.Press; when false, those buttons stay disabled.
	CanAnswer bool
	CanPress  bool
	// WaitGit and WaitFeed are set while git, or the session file, has
	// been asked and not answered yet: the views show a loading line
	// instead of their empty state.
	WaitGit, WaitFeed bool
}

// View is one of the panel's views. Crew and Changes are top-level tabs;
// Timeline opens from the header's overflow menu.
type View string

const (
	ViewCrew     View = "crew"
	ViewChanges  View = "changes"
	ViewTimeline View = "timeline"
)

// agent is the pane's coding agent, "" for a shell or no pane.
func (in *Input) agent() model.Provider {
	var p model.Provider
	switch {
	case in.Pane != nil && in.Pane.Provider != "":
		p = in.Pane.Provider
	case in.Activity != nil:
		p = in.Activity.Provider
	case in.Feed != nil:
		p = in.Feed.Provider
	}
	if model.IsAgent(p) {
		return p
	}
	return ""
}

// HasCrew reports whether in has any Crew lanes to draw (child workers,
// active subagents, or recent finished subagents) without building or sorting
// the full lane list.
func (in *Input) HasCrew() bool {
	if len(in.Workers) > 0 {
		return true
	}
	if in.Feed == nil || len(in.Feed.Subagents) == 0 {
		return false
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	for i := range in.Feed.Subagents {
		if keep, _ := subagentWindow(in.Feed, i, &in.Feed.Subagents[i], now); keep {
			return true
		}
	}
	return false
}

type tab struct {
	view  View
	label string
	count string
	live  bool // a pulsing dot before the count
}

// tabsForCrew lists the top-level tabs in order: Crew first whenever crew has
// drawable lanes, followed by Changes. Timeline sits in the header's overflow
// menu instead of the tab bar.
func tabsForCrew(in *Input, crew []crewItem) []tab {
	var out []tab
	if n := len(crew); n > 0 {
		t := tab{view: ViewCrew, label: "Crew", count: fmt.Sprint(n)}
		t.live = slices.ContainsFunc(crew, func(it crewItem) bool {
			return it.state == model.LaneWorking || it.state == model.LaneCI || it.state == model.LaneNeedsYou
		})
		out = append(out, t)
	}
	ch := tab{view: ViewChanges, label: "Changes"}
	if in.Git {
		ch.count = fmt.Sprint(len(in.Files))
	}
	out = append(out, ch)
	return out
}

// planCounts is how many steps are done, of how many.
func planCounts(plan []flow.Step) (done, total int) {
	for _, s := range plan {
		if s.State == flow.StepDone {
			done++
		}
	}
	return done, len(plan)
}

// planHeaderText formats the panel header's compact plan line ("Plan 3 of 5"),
// returning "" when there is no plan.
func planHeaderText(plan []flow.Step) (summary, active string) {
	if len(plan) == 0 {
		return "", ""
	}
	done, total := planCounts(plan)
	for _, s := range plan {
		if s.State == flow.StepActive {
			active = s.Text
			break
		}
	}
	return fmt.Sprintf("Plan %d of %d", done, total), active
}

// event is one line of the timeline.
type event struct {
	at   time.Time
	text string
	bad  bool // a failed call
}

// maxEvents keeps the timeline of a long session to its newest lines.
const maxEvents = 400

// timeline merges the feed's prompts, calls, subagent starts and ends,
// finished turns, and a pending approval's suggestion, oldest first.
// Calls in a row to the same tool fold into one line.
func timeline(in *Input) []event {
	var out []event
	if f := in.Feed; f != nil {
		for _, t := range f.Turns {
			out = append(out, event{at: t.Start, text: "You: " + t.Prompt})
			out = append(out, foldCalls(t.Calls)...)
			if !t.End.IsZero() {
				out = append(out, event{at: t.End, text: "Finished in " + duration(t.End.Sub(t.Start))})
			}
		}
		for _, s := range f.Subagents {
			who := s.Type
			if who == "" {
				who = "subagent"
			}
			out = append(out, event{at: s.Start, text: "Spawned " + who + ": " + s.Name})
			switch {
			case s.Running():
			case s.Failed:
				out = append(out, event{at: s.End, text: s.Name + " failed after " + duration(s.End.Sub(s.Start)), bad: true})
			default:
				out = append(out, event{at: s.End, text: s.Name + " finished in " + duration(s.End.Sub(s.Start))})
			}
		}
	}
	if a := in.Activity; a != nil && a.State == model.StatePendingApproval {
		out = append(out, event{at: a.UpdatedAt, text: "Approval for " + firstLine(a.Detail)})
	}
	slices.SortStableFunc(out, func(a, b event) int { return a.at.Compare(b.at) })
	if len(out) > maxEvents {
		out = out[len(out)-maxEvents:]
	}
	return out
}

// foldCalls turns calls into timeline lines: a run of calls to one tool
// that all succeeded is "Read a.go, b.go and 4 more"; a failed or running
// call stays on its own line.
func foldCalls(calls []flow.Call) []event {
	var out []event
	for i := 0; i < len(calls); {
		c := calls[i]
		j := i + 1
		for j < len(calls) && calls[j].Tool == c.Tool && !calls[j].Failed && !c.Failed && !calls[j].Running && !c.Running {
			j++
		}
		e := event{at: c.Time, bad: c.Failed}
		switch n := j - i; {
		case n == 1:
			e.text = strings.TrimSpace(c.Tool + " " + c.Arg)
			if c.Failed {
				e.text += " failed"
			}
		case n == 2:
			e.text = c.Tool + " " + short(c.Arg) + ", " + short(calls[i+1].Arg)
		default:
			e.text = fmt.Sprintf("%s %s, %s and %d more", c.Tool, short(c.Arg), short(calls[i+1].Arg), n-2)
		}
		out = append(out, e)
		i = j
	}
	return out
}

// short is a path argument's base name, any other argument as it is.
func short(arg string) string {
	if strings.Contains(arg, "/") && !strings.Contains(arg, " ") {
		return path.Base(arg)
	}
	return arg
}

// duration is "12s", "3m 13s" or "1h 04m".
func duration(d time.Duration) string {
	s := max(0, int(d/time.Second))
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh %02dm", s/3600, s/60%60)
}

// clock is a call's time from its subagent's start, "1:30".
func clock(d time.Duration) string {
	s := max(0, int(d/time.Second))
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// splitPath is a file's directory with its slash, and its name.
func splitPath(p string) (dir, name string) {
	i := strings.LastIndexByte(p, '/')
	return p[:i+1], p[i+1:]
}
