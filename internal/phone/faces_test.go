package phone

import (
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func TestStatePreservesAgentFace(t *testing.T) {
	face := &model.AgentFace{Name: "designer", Title: "Designer", Color: "#CF8A28", Glyph: "pen", Avatar: "0123456789abcdef01234567"}
	tabs := []remote.Tab{
		{ID: "w1", Item: remote.Item{Pane: "p1", Session: "work", Tab: "eng-3619", Agent: "claude"}, Role: "designer", Face: face},
		{ID: "w2", Item: remote.Item{Pane: "p2", Session: "work", Tab: "plain", Agent: "codex"}},
	}
	st := State(tabs)
	if len(st.Workspaces) != 2 {
		t.Fatalf("len(Workspaces) = %d, want 2", len(st.Workspaces))
	}
	w1 := st.Workspaces[0]
	if w1.Lane.Agent != "designer" || w1.Lane.Face == nil || w1.Lane.Face.Avatar != face.Avatar || w1.Lane.Face.Color != "#CF8A28" {
		t.Fatalf("w1.Lane = %+v", w1.Lane)
	}
	if st.Faces["designer"].Glyph != "pen" {
		t.Fatalf("st.Faces = %+v", st.Faces)
	}
	w2 := st.Workspaces[1]
	if w2.Lane.Agent != "" || w2.Lane.Face != nil {
		t.Fatalf("unnamed tab should have no face: %+v", w2.Lane)
	}
}
