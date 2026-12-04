package timelog

import (
	"cmp"
	"path/filepath"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
)

type FleetSummary struct {
	Since, ObservedFrom time.Time
	Partial             bool
	Presets             []PresetOutcome
	Agents              []AgentOutcome
}

type PresetOutcome struct {
	Preset         string
	FirstTryMerges int
	CIBounces      int
	Respawns       int
	FirstPRs       int
	MedianFirstPR  time.Duration
}

// AgentOutcome aggregates fleet outcomes for one named agent and model.
type AgentOutcome struct {
	Agent          string
	Model          string
	Runs           int
	Merges         int
	FirstTryMerges int
	CIBounces      int
	Respawns       int
	FirstPRs       int
	MedianFirstPR  time.Duration
}

// FleetOutcomes reads both rotations of the timing log. A 30-day window
// is partial when the oldest retained v3 line is newer than its cutoff.
func (l *Log) FleetOutcomes(repo string, now time.Time) (FleetSummary, error) {
	if l == nil {
		return FleetSummary{Since: now.Add(-30 * 24 * time.Hour), Partial: true}, nil
	}
	return ReadFleetOutcomes(l.path, repo, now)
}

// ReadFleetOutcomes is FleetOutcomes for the log at path, for a reader
// such as the settings page that does not write it.
func ReadFleetOutcomes(path, repo string, now time.Time) (FleetSummary, error) {
	out := FleetSummary{Since: now.Add(-30 * 24 * time.Hour), Partial: true}
	repo = filepath.Clean(repo)
	events, err := logs.ReadJSONL(path, func(e Event) bool {
		if e.V < 3 || e.T.IsZero() || e.T.After(now) {
			return false
		}
		if out.ObservedFrom.IsZero() || e.T.Before(out.ObservedFrom) {
			out.ObservedFrom = e.T
		}
		return e.Task != "" && e.Repo != "" && filepath.Clean(e.Repo) == repo && !e.T.Before(out.Since)
	})
	if err != nil {
		return out, err
	}
	out.Partial = out.ObservedFrom.IsZero() || out.ObservedFrom.After(out.Since)
	type row struct {
		PresetOutcome
		firstPR []time.Duration
	}
	rows := make(map[string]*row)
	heads := make(map[[2]string]bool)
	for _, e := range events {
		preset := e.Preset
		if e.Kind == Respawn {
			preset = e.PrevPreset
		}
		if preset == "" {
			continue
		}
		r := rows[preset]
		if r == nil {
			r = &row{PresetOutcome: PresetOutcome{Preset: preset}}
			rows[preset] = r
		}
		switch {
		case e.Kind == Merged && e.FirstTry:
			r.FirstTryMerges++
		case e.Kind == Checks && e.CI == "fail" && e.Head != "":
			k := [2]string{e.Tab, e.Head}
			if !heads[k] {
				r.CIBounces++
				heads[k] = true
			}
		case e.Kind == Respawn:
			r.Respawns++
		case e.Kind == PR && !e.Start.IsZero() && !e.T.Before(e.Start):
			r.firstPR = append(r.firstPR, e.T.Sub(e.Start))
		}
	}
	for _, r := range rows {
		slices.Sort(r.firstPR)
		n := len(r.firstPR)
		r.FirstPRs = n
		if n > 0 {
			a, b := r.firstPR[(n-1)/2], r.firstPR[n/2]
			r.MedianFirstPR = a + (b-a)/2
		}
		out.Presets = append(out.Presets, r.PresetOutcome)
	}
	slices.SortFunc(out.Presets, func(a, b PresetOutcome) int { return cmp.Compare(a.Preset, b.Preset) })
	out.Agents = AgentOutcomes(events, time.Time{}, time.Time{})
	return out, nil
}

// AgentOutcomes aggregates events that name an agent by (agent, model) within
// [from, to]. A zero from or to leaves that bound open.
func AgentOutcomes(events []Event, from, to time.Time) []AgentOutcome {
	type key struct{ agent, model string }
	type runKey struct {
		agent, model, task string
		attempt, synthetic int
	}
	type row struct {
		AgentOutcome
		firstPR []time.Duration
	}
	rows := make(map[key]*row)
	runs := make(map[runKey]bool)
	merged := make(map[runKey]bool)
	firstTryMerged := make(map[runKey]bool)
	heads := make(map[[4]string]bool)

	get := func(agent, mdl string) *row {
		k := key{agent, mdl}
		r := rows[k]
		if r == nil {
			r = &row{AgentOutcome: AgentOutcome{Agent: agent, Model: mdl}}
			rows[k] = r
		}
		return r
	}
	noteRun := func(r *row, rk runKey) {
		if !runs[rk] {
			runs[rk] = true
			r.Runs++
		}
	}

	for idx, e := range events {
		if e.AgentName == "" {
			continue
		}
		if !from.IsZero() && e.T.Before(from) {
			continue
		}
		if !to.IsZero() && e.T.After(to) {
			continue
		}
		task := cmp.Or(e.Task, e.Tab)
		if e.Kind == Respawn {
			if prevMdl := cmp.Or(e.PrevModel, e.PrevPreset); prevMdl != "" {
				pr := get(e.AgentName, prevMdl)
				pr.Respawns++
				var prevRK runKey
				if task != "" {
					prevAttempt := 0
					if e.Attempt > 1 {
						prevAttempt = e.Attempt - 1
					}
					prevRK = runKey{agent: e.AgentName, model: prevMdl, task: task, attempt: prevAttempt}
				} else {
					prevRK = runKey{agent: e.AgentName, model: prevMdl, synthetic: -(idx + 1)}
				}
				noteRun(pr, prevRK)
			}
			if newMdl := cmp.Or(e.ModelName, e.Preset, e.Provider); newMdl != "" {
				nr := get(e.AgentName, newMdl)
				var newRK runKey
				if task != "" {
					newRK = runKey{agent: e.AgentName, model: newMdl, task: task, attempt: max(1, e.Attempt)}
				} else {
					newRK = runKey{agent: e.AgentName, model: newMdl, synthetic: idx + 1}
				}
				noteRun(nr, newRK)
			}
			continue
		}
		mdl := cmp.Or(e.ModelName, e.Preset, e.Provider, "unknown")
		r := get(e.AgentName, mdl)
		var rk runKey
		if task != "" {
			rk = runKey{agent: e.AgentName, model: mdl, task: task, attempt: max(1, e.Attempt)}
		} else {
			rk = runKey{agent: e.AgentName, model: mdl, synthetic: idx + 1}
		}
		noteRun(r, rk)
		switch {
		case e.Kind == Merged:
			if !merged[rk] {
				merged[rk] = true
				r.Merges++
			}
			if e.FirstTry && !firstTryMerged[rk] {
				firstTryMerged[rk] = true
				r.FirstTryMerges++
			}
		case e.Kind == Checks && e.CI == "fail" && e.Head != "":
			hk := [4]string{e.AgentName, mdl, cmp.Or(e.Tab, e.Task), e.Head}
			if !heads[hk] {
				heads[hk] = true
				r.CIBounces++
			}
		case e.Kind == PR && !e.Start.IsZero() && !e.T.Before(e.Start):
			r.firstPR = append(r.firstPR, e.T.Sub(e.Start))
		}
	}

	out := make([]AgentOutcome, 0, len(rows))
	for _, r := range rows {
		slices.Sort(r.firstPR)
		n := len(r.firstPR)
		r.FirstPRs = n
		if n > 0 {
			a, b := r.firstPR[(n-1)/2], r.firstPR[n/2]
			r.MedianFirstPR = a + (b-a)/2
		}
		out = append(out, r.AgentOutcome)
	}
	slices.SortFunc(out, func(a, b AgentOutcome) int {
		return cmp.Or(cmp.Compare(a.Agent, b.Agent), cmp.Compare(a.Model, b.Model))
	})
	return out
}
