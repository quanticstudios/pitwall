package mobile

import (
	"path"
	"strconv"
	"strings"
	"time"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
)

// fleetRowKind is what one row of the Fleet screen's list draws.
type fleetRowKind uint8

const (
	fleetHead  fleetRowKind = iota // a section title: Needs you, or a repo and its base
	fleetStack                     // a stack: its name, its PR and where it lands
	fleetWork                      // a worker or a queued task
)

// fleetRow is one row of the Fleet screen's list.
type fleetRow struct {
	kind    fleetRowKind
	machine string
	title   string // a head's or a stack's name
	sub     string // a base, PR target, or pinned worker context
	lane    *graph.Lane
	ring    *graph.Ring // a stack's PR, nil for none
	pinned  bool        // a needs-you worker on top
}

// fleetSteps are the stage stepper's steps, StageClaimed to StageMerged.
var fleetSteps = [...]string{"Claimed", "Working", "Pushed", "PR", "CI", "Merged"}

// stepMark is how the stepper marks a lane's current step, apart from color.
type stepMark uint8

const (
	stepOn     stepMark = iota // a filled dot
	stepNeeds                  // a ring: it waits on you
	stepFailed                 // a cross: red checks or an agent error
)

// fleetStep is the stepper's current step for l, 0 (Claimed) to 5
// (Merged), and its mark; -1 for a queued lane, which has no step yet.
func fleetStep(l *graph.Lane) (int, stepMark) {
	if l.Queued || l.Stage == graph.StageQueued {
		return -1, stepOn
	}
	cur := min(int(l.Stage)-1, len(fleetSteps)-1)
	switch l.Attention {
	case graph.AttentionNeedsYou:
		return cur, stepNeeds
	case graph.AttentionFailed:
		return cur, stepFailed
	}
	return cur, stepOn
}

// fleetState is the word the row prints by its stepper, so a needs-you or
// failed lane reads without its color.
func fleetState(l *graph.Lane) string {
	switch {
	case l.Queued:
		return "Queued"
	case l.Attention == graph.AttentionNeedsYou:
		return "Needs you"
	case l.Attention == graph.AttentionFailed && l.Stage >= graph.StagePR && l.Ring != nil && l.Ring.CI == model.CheckFail:
		return "CI failed"
	case l.Attention == graph.AttentionFailed:
		return "Failed"
	}
	return fleetSteps[max(0, int(l.Stage)-1)]
}

// fleetElapsed is how long l has run at now. The snapshot carries its
// start, so a running lane's time moves on between events; a done or
// merged one keeps the time to its last phase change.
func fleetElapsed(l *graph.Lane, now time.Time) time.Duration {
	if l.Queued || l.Start.IsZero() {
		return 0
	}
	if l.State == model.LaneDone || l.State == model.LaneMerged || l.Stage == graph.StageMerged {
		return l.Elapsed
	}
	return max(0, now.Sub(l.Start))
}

// fleetMeter is the timebox meter's text, "38/30m", and whether the lane
// is past its timebox; "" for a queued lane.
func fleetMeter(l *graph.Lane, now time.Time) (string, bool) {
	if l.Queued || l.Start.IsZero() {
		return "", false
	}
	e := fleetElapsed(l, now)
	s := strconv.Itoa(int(e.Minutes()))
	if l.Timebox <= 0 {
		return s + "m", false
	}
	return s + "/" + strconv.Itoa(int(l.Timebox.Minutes())) + "m", e > l.Timebox
}

// fleetWaits says what a queued lane waits for: "Waits for ENG-3533 to
// merge".
func fleetWaits(l *graph.Lane) string {
	if len(l.WaitsFor) == 0 {
		return "Waits to start"
	}
	var parts []string
	for _, w := range l.WaitsFor {
		name := w.Ticket
		if name == "" {
			name = path.Base(w.Task)
		}
		switch w.Until {
		case model.WaitPR:
			name += " to open its PR"
		case model.WaitCI:
			name += " to pass CI"
		default:
			name += " to merge"
		}
		parts = append(parts, name)
	}
	return "Waits for " + strings.Join(parts, ", ")
}

// ringText is a stack's PR as its header says it: "#652 · CI running".
func ringText(r *graph.Ring) string {
	if r == nil {
		return ""
	}
	if r.Planned() {
		return "PR planned"
	}
	s := "#" + strconv.Itoa(r.PR)
	switch {
	case r.State == model.PRMerged:
		return s + " · merged"
	case r.State == model.PRClosed:
		return s + " · closed"
	case r.CI == model.CheckFail:
		return s + " · CI failed"
	case r.CI == model.CheckPending:
		return s + " · CI running"
	case r.CI == model.CheckPass:
		return s + " · checks green"
	}
	return s + " · open"
}

// repoName is a repo's name off the wire, whose root is "hash/name".
func repoName(root string) string {
	if root == "" {
		return "No repository"
	}
	return path.Base(root)
}

// fleetRows lays the machines' fleets out as the Fleet screen's list: the
// workers that wait on you pinned on top, then each repo with its stacks
// and their lanes, queued tasks inside their stack. A pinned worker is not
// listed again in its stack. With many machines a repo's head names its
// machine.
func fleetRows(ms []phone.Machine, snaps map[string][]graph.Snapshot) []fleetRow {
	var pinned, rest []fleetRow
	for _, m := range ms {
		for _, s := range snaps[m.ID] {
			for _, r := range s.Graph.Repos {
				head := fleetRow{kind: fleetHead, machine: m.ID, title: repoName(r.Root), sub: "into " + r.Base}
				if len(ms) > 1 {
					head.title += " · " + m.Name
				}
				var body []fleetRow
				for _, g := range r.Groups {
					stack := fleetRow{kind: fleetStack, machine: m.ID, title: g.Name, ring: g.Ring}
					if g.Ring != nil {
						if branch := g.Ring.Branch; branch != "" && branch != g.Name {
							stack.title += " · " + branch
						}
						stack.sub = ringText(g.Ring)
						if g.Ring.Under != nil {
							stack.sub += " · stacked on " + ringText(g.Ring.Under)
						}
					}
					var lanes []fleetRow
					for _, l := range g.Lanes {
						row := fleetRow{kind: fleetWork, machine: m.ID, lane: l, title: g.Name}
						if !l.Queued && l.Attention == graph.AttentionNeedsYou {
							row.pinned = true
							row.sub = m.Name + " · " + stack.title
							pinned = append(pinned, row)
							continue
						}
						lanes = append(lanes, row)
					}
					if len(lanes) > 0 {
						body = append(body, stack)
						body = append(body, lanes...)
					}
				}
				if len(body) > 0 {
					rest = append(rest, head)
					rest = append(rest, body...)
				}
			}
		}
	}
	if len(pinned) == 0 {
		return rest
	}
	head := fleetRow{kind: fleetHead, title: "Needs you", sub: strconv.Itoa(len(pinned))}
	return append(append([]fleetRow{head}, pinned...), rest...)
}

// fleetCount is the fleets' workers, queued tasks, the workers that wait
// on you and the failed ones, for the Fleet bar.
type fleetCount struct{ workers, queued, needs, failed int }

func countFleet(ms []phone.Machine, snaps map[string][]graph.Snapshot) fleetCount {
	var n fleetCount
	for _, m := range ms {
		for _, s := range snaps[m.ID] {
			for _, l := range s.Graph.Lanes() {
				switch {
				case l.Queued:
					n.queued++
					continue
				case l.Attention == graph.AttentionNeedsYou:
					n.needs++
				case l.Attention == graph.AttentionFailed:
					n.failed++
				}
				n.workers++
			}
		}
	}
	return n
}

// findLane is the lane with State id id in the machines' fleets, its
// machine, and its repo's base.
func findLane(snaps map[string][]graph.Snapshot, id string) (machine string, l *graph.Lane, base string) {
	for m, ss := range snaps {
		for _, s := range ss {
			for _, r := range s.Graph.Repos {
				for _, g := range r.Groups {
					for _, l := range g.Lanes {
						if l.ID == id {
							return m, l, r.Base
						}
					}
				}
			}
		}
	}
	return "", nil, ""
}

// localID is a State id with its machine's prefix taken off, as that
// machine knows it.
func localID(machine, id string) string {
	return strings.TrimPrefix(id, machine+"/")
}

// fleetMessageText is one message line: "14:32 orchestrator → you · ask".
func fleetMessageText(m model.FleetMessage, self string) (head, excerpt string) {
	who := func(a model.FleetActor) string {
		switch {
		case a.Kind == model.FleetYou:
			return "you"
		case a.Kind == model.FleetPitwall:
			return "pitwall"
		case a.Workspace != "" && a.Workspace == self:
			return "this worker"
		case a.Kind == model.FleetOrchestrator:
			return "orchestrator"
		}
		return "a tab"
	}
	head = m.At.Local().Format("15:04") + " " + who(m.From) + " → " + who(m.To) + " · " + string(m.Kind)
	return head, m.Excerpt
}
