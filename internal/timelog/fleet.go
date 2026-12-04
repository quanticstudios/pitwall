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
}

type PresetOutcome struct {
	Preset         string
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
	return out, nil
}
