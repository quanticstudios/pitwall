package sidebar

import (
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/store"
)

// forkPane picks the focused agent, else the first agent in layout order.
func (s *Sidebar) forkPane(st *model.State, ws model.Workspace) string {
	return agentPane(st, ws, s.Pane, func(p model.Pane) bool { _, err := store.ForkCmd(p); return err == nil })
}

// agentPane is tab ws's agent pane pane, else its first in layout order,
// when ok takes it; "" otherwise.
func agentPane(st *model.State, ws model.Workspace, pane string, ok func(model.Pane) bool) string {
	panes := st.AgentPanes(ws)
	for _, ap := range panes {
		if ap.Pane.ID == pane {
			panes = []model.AgentPane{ap}
			break
		}
	}
	if len(panes) > 0 && ok(panes[0].Pane) {
		return panes[0].Pane.ID
	}
	return ""
}

// MoveSource is what Move to worktree moves out of tab ws
// (proto.MoveToWorktree): its chat, or the agent, pane when it is one, that
// Fork would fork; "" when the tab has neither, or is a worktree pitwall
// made, or is in no git repository.
func MoveSource(st *model.State, ws model.Workspace, pane string) string {
	if _, git := st.Stats[ws.ID]; !git || ws.WorktreeRoot != "" {
		return ""
	}
	if ws.Chat != "" {
		return ws.Chat
	}
	return agentPane(st, ws, pane, func(p model.Pane) bool { _, err := store.ForkCmd(p); return err == nil })
}

// HandoffSource is what a handoff of tab ws recaps (proto.ChatHandoff):
// its chat, or the agent, pane when it is one, that pitwall reads as a
// chat; "" for none.
func HandoffSource(st *model.State, ws model.Workspace, pane string) string {
	if ws.Chat != "" {
		return ws.Chat
	}
	return agentPane(st, ws, pane, model.PaneChat)
}
