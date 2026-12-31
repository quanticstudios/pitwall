package sidebar

import (
	"fmt"
	"image/color"

	"gioui.org/layout"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// reviewerNames are the agents that give a second opinion, by name.
var reviewerNames = map[model.Provider]string{model.ProviderClaude: "Claude Code", model.ProviderCodex: "Codex"}

// ReviewerName is reviewer's name, "Claude Code" or "Codex".
func ReviewerName(reviewer model.Provider) string { return reviewerNames[reviewer] }

// Reviewed is the pane whose changes a second opinion on tab ws reviews:
// the first of its live agent panes to open, which a reviewer never is.
// It is nil when the tab runs no agent.
func Reviewed(st *model.State, ws model.Workspace) *model.Pane {
	for i, p := range st.Panes {
		if p.WorkspaceID == ws.ID && !p.Exited && isAgent(p.Provider) && ws.Council.Seat(p.ID) == nil {
			return &st.Panes[i]
		}
	}
	return nil
}

// Reviewers are the agents that can give tab ws's agent a second opinion,
// the first the default: the other of Claude Code and Codex, or both for
// any other agent.
func Reviewers(st *model.State, ws model.Workspace) []model.Provider {
	if p := Reviewed(st, ws); p != nil {
		if r := agent.Reviewer(p.Provider); r != "" {
			return []model.Provider{r}
		}
	}
	return []model.Provider{model.ProviderClaude, model.ProviderCodex}
}

// OpinionBlocked says why a reviewer cannot give tab ws's agent a second
// opinion, "" when it can, in a few words for the menu's right edge.
// installed is whether the reviewer's CLI is on PATH.
func OpinionBlocked(st *model.State, ws model.Workspace, installed bool) string {
	p := Reviewed(st, ws)
	switch {
	case p == nil:
		return "no agent"
	case !agent.HooksFor(p.Provider) || p.HooksMissing:
		return "no hooks" // pitwall cannot tell when its turn ends
	case !installed:
		return "not installed"
	}
	return ""
}

// opinionAct is each reviewer's menu action.
var opinionAct = map[model.Provider]int{model.ProviderClaude: actOpinionClaude, model.ProviderCodex: actOpinionCodex}

// opinionEntries are tab ws's Second opinion menu entries, one per reviewer.
func (s *Sidebar) opinionEntries(v *view, ws model.Workspace) []menuEntry {
	var out []menuEntry
	for _, r := range Reviewers(v.st, ws) {
		why := OpinionBlocked(v.st, ws, s.Installed[r])
		out = append(out, menuEntry{c: &s.menuItem[opinionAct[r]], icon: icEye, text: "Second opinion from " + ReviewerName(r), off: why != "", hint: why})
	}
	return out
}

// councilEntry is the tab menu's Ask the council, greyed with the reason
// when no council can start; ok is false without a Council callback.
func (s *Sidebar) councilEntry(ws model.Workspace, sep bool) (e menuEntry, ok bool) {
	if s.Council == nil {
		return menuEntry{}, false
	}
	why := s.Council(ws)
	return menuEntry{c: &s.menuItem[actCouncil], icon: icCouncil, text: "Ask the council", off: why != "", hint: why, sep: sep}, true
}

// Lucide's messages-square, for Ask the council.
const icCouncil = "M14 9a2 2 0 0 1-2 2H6l-4 4V4a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2zM18 9h2a2 2 0 0 1 2 2v11l-4-4h-6a2 2 0 0 1-2-2v-1"

// opinionClick is the SecondOpinion or AskCouncil event of a click on one of tab ws's
// Second opinion entries this frame, nil for none or an off entry.
func (s *Sidebar) opinionClick(gtx layout.Context, v *view, ws model.Workspace) Event {
	for r, act := range opinionAct {
		if s.menuItem[act].Clicked(gtx) && OpinionBlocked(v.st, ws, s.Installed[r]) == "" {
			return SecondOpinion{WorkspaceID: ws.ID, Agent: r}
		}
	}
	if s.menuItem[actCouncil].Clicked(gtx) && s.Council != nil && s.Council(ws) == "" {
		return AskCouncil{WorkspaceID: ws.ID}
	}
	return nil
}

// councilChip is a sitting council's chip on its tab's row: a pulsing dot,
// Council, and how many seats have answered this round of those taking
// part, "2/3".
func councilChip(gtx layout.Context, th *theme.Theme, t float64, c *model.Council, base color.NRGBA) layout.Dimensions {
	done, n := 0, 0
	for _, s := range c.Seats {
		if !s.Active() {
			continue
		}
		n++
		if s.State == model.SeatDone {
			done++
		}
	}
	text := "Council"
	if c.Run != nil {
		text = "Parliament"
	} else if c.Phase != model.CouncilChairing {
		text += fmt.Sprintf(" %d/%d", done, n)
	}
	return statePill(gtx, th, t, model.Activity{State: model.StateWorking}, text, th.Purple, base)
}
