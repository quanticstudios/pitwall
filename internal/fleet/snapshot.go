package fleet

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
)

// SessionRef identifies the session a fleet snapshot belongs to.
type SessionRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Snapshot is the read-only fleet data shared by the network transports.
type Snapshot struct {
	Session *SessionRef                `json:"session"`
	Owner   string                     `json:"owner"`
	Plans   map[string]model.FleetPlan `json:"plans"`
	Graph   Graph                      `json:"graph"`
}

const (
	maxLaneHistory = 50   // state changes of one lane in a snapshot
	maxSignOffText = 1000 // characters of a sign-off's summary or error
)

// SnapshotOf projects the plans and lane facts for a session at the current
// time. Clients use the start time to advance elapsed time for a running lane.
func SnapshotOf(st model.State, session string) Snapshot {
	return SnapshotOfAt(st, session, time.Now())
}

// SnapshotOfAt projects the plans and lane facts for a session, evaluating
// SilentAfter against now while keeping Elapsed and StateFor stable across
// polls so transport diffing only fires when a lane's state changes.
func SnapshotOfAt(st model.State, session string, now time.Time) Snapshot {
	return SnapshotOfAtSettings(st, session, now, config.Settings{})
}

// SnapshotOfAtSettings is SnapshotOfAt with configured presets and lanes so
// queued tasks resolve their driver metadata from settings.
func SnapshotOfAtSettings(st model.State, session string, now time.Time, settings config.Settings) Snapshot {
	out := Snapshot{Plans: make(map[string]model.FleetPlan)}
	s := st.Session(session)
	if s == nil {
		return out
	}
	out.Session = &SessionRef{ID: s.ID, Name: s.Name}
	view := st.View(session)
	view.Closed = slices.DeleteFunc(slices.Clone(view.Closed), func(c model.ClosedTab) bool {
		return c.Tab.SessionID != session || c.Tab.Monitor
	})
	add := func(w model.Workspace) {
		if p, ok := st.Fleet[w.ID]; ok && !w.Monitor {
			out.Plans[w.ID] = p
		}
	}
	for _, w := range view.Workspaces {
		add(w)
	}
	for _, c := range view.Closed {
		add(c.Tab)
	}
	if view.Workspace(s.FleetOwner) != nil {
		out.Owner = s.FleetOwner
	}
	view.Fleet = out.Plans
	out.Graph = Build(Input{State: view, Settings: settings})
	for _, l := range out.Graph.Lanes() {
		applySilence(l, now)
		if w := view.Workspace(l.Workspace); w != nil {
			l.CISent, l.CISentAt = w.Lane.CISent, w.Lane.CISentAt
			l.SignOff = signOff(w.Lane)
			h := view.WorkerHistory[w.ID]
			l.HistoryCut = len(h) > maxLaneHistory
			l.History = h[max(0, len(h)-maxLaneHistory):]
		}
	}
	for owner, plan := range out.Plans {
		plan.Stacks = slices.Clone(plan.Stacks)
		for i := range plan.Stacks {
			plan.Stacks[i].Pull = nil // the graph carries observed checks and PR state
		}
		out.Plans[owner] = plan
	}
	// The phone's tab list exposes repo names, so keep the absolute paths off the wire.
	rings := make(map[*Ring]bool)
	for i := range out.Graph.Repos {
		r := &out.Graph.Repos[i]
		if r.Root != "" {
			sum := sha256.Sum256([]byte(r.Root))
			r.Root = fmt.Sprintf("%x/%s", sum[:8], filepath.Base(r.Root))
		}
		for _, g := range r.Groups {
			cutRingCycle(g.Ring, rings)
			for _, l := range g.Lanes {
				cutRingCycle(l.Ring, rings)
			}
		}
	}
	return out
}

// signOff is l's design that waits for the user, nil for none or once it was
// given. The worker wrote its text and file names, so they are redacted.
func signOff(l model.Lane) *SignOff {
	so := l.SignOff
	if so == nil || l.PendingAdvance != nil {
		return nil
	}
	out := &SignOff{Next: so.NextAgent, Spec: logs.Redact(so.Spec), Files: []string{}, FilesCut: so.MoreImages, OpenedAt: so.OpenedAt}
	out.Summary, out.SummaryCut = cutText(so.Summary)
	out.Error, _ = cutText(so.Error)
	for _, f := range so.Images {
		out.Files = append(out.Files, logs.Redact(f))
	}
	return out
}

// cutText is s redacted, then cut to maxSignOffText characters.
func cutText(s string) (text string, cut bool) {
	r := []rune(logs.Redact(s))
	if len(r) <= maxSignOffText {
		return string(r), false
	}
	return string(r[:maxSignOffText]), true
}

// Forge bases can form a cycle. JSON needs a finite chain.
func cutRingCycle(r *Ring, seen map[*Ring]bool) {
	if r == nil || seen[r] {
		return
	}
	seen[r] = false
	if done, found := seen[r.Under]; found && !done {
		r.Under = nil
	}
	cutRingCycle(r.Under, seen)
	seen[r] = true
}
