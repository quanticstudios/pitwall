package fleet

import (
	"slices"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Overlap is two workers of one orchestrator whose branches change some of
// the same files, from the conflict radar.
type Overlap struct {
	Owner   string           `json:"owner"` // the orchestrator's tab id
	Workers [2]OverlapWorker `json:"workers"`
	// Files are the files both change, committed or not, the Conflicts
	// first. Conflicts are the ones that merging the two branches' commits
	// would leave in conflict.
	Files     []string `json:"files"`
	Conflicts []string `json:"conflicts"`
}

// OverlapWorker names one of an Overlap's workers.
type OverlapWorker struct {
	Tab    string `json:"tab"`
	Name   string `json:"name"`
	Ticket string `json:"ticket"`
	Branch string `json:"branch"`
}

// Overlaps lists, in tab order, the pairs of open workers of one
// orchestrator that State.Overlaps has. A worker's orchestrator is the tab
// whose plan holds its task, else, as in Build, the tab that started it
// unless it is detached.
func Overlaps(st model.State) []Overlap {
	owner := func(w model.Workspace) string {
		if o, _, ok := st.FleetTaskOf(w.ID); ok {
			return o
		}
		if w.Detached {
			return ""
		}
		return w.Parent
	}
	side := func(w model.Workspace) OverlapWorker {
		return OverlapWorker{Tab: w.ID, Name: name(w), Ticket: st.Ticket(w), Branch: w.Branch}
	}
	out := []Overlap{}
	for i, a := range st.Workspaces {
		if len(st.Overlaps[a.ID]) == 0 {
			continue
		}
		o := owner(a)
		if o == "" {
			continue
		}
		for _, b := range st.Workspaces[i+1:] {
			j := slices.IndexFunc(st.Overlaps[a.ID], func(v model.Overlap) bool { return v.WorkspaceID == b.ID })
			if j < 0 || owner(b) != o {
				continue
			}
			v := st.Overlaps[a.ID][j]
			out = append(out, Overlap{Owner: o, Workers: [2]OverlapWorker{side(a), side(b)}, Files: v.Files, Conflicts: v.Files[:v.Conflicts]})
		}
	}
	return out
}
