package sidebar

import (
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// paneBusy reports whether pane p's agent works or waits on the user.
func paneBusy(st *model.State, p model.Pane) bool {
	i := slices.IndexFunc(st.Activities, func(a model.Activity) bool { return a.PaneID == p.ID })
	if i < 0 {
		return false
	}
	switch st.Activities[i].State {
	case model.StateWorking, model.StateConnecting, model.StatePendingApproval, model.StateAwaitingInput, model.StatePlanReady:
		return true
	}
	return false
}

// RecapPane is the Claude Code pane of tab ws that Restart from recap
// restarts, its first live one, "" for none; busy reports that its agent
// works or waits on the user, when the restart waits.
func RecapPane(st *model.State, ws string) (pane string, busy bool) {
	for _, p := range st.Panes {
		if p.WorkspaceID == ws && !p.Exited && p.Provider == model.ProviderClaude {
			return p.ID, paneBusy(st, p)
		}
	}
	return "", false
}

// CacheCold reports whether a Claude Code pane of tab ws sits idle with
// its prompt cache run out at now.
func CacheCold(st *model.State, ws string, now time.Time) bool {
	return slices.ContainsFunc(st.Panes, func(p model.Pane) bool {
		return p.WorkspaceID == ws && !p.Exited && p.Provider == model.ProviderClaude &&
			!p.CacheExpires.IsZero() && !now.Before(p.CacheExpires) && !paneBusy(st, p)
	})
}
