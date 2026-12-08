package sidebar

import (
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

// A council seat's status report is no line under its tab's row.
func TestTabProgramSkipsSeats(t *testing.T) {
	ws := model.Workspace{ID: "w", Council: &model.Council{Seats: []model.CouncilSeat{{Name: "Sage", Pane: "seat"}}}}
	st := &model.State{Workspaces: []model.Workspace{ws}, Panes: []model.Pane{
		{ID: "seat", WorkspaceID: "w", Program: &model.Program{State: "working", Message: "Reading brief.md"}},
	}}
	if p := tabProgram(st, ws, nil); p != nil {
		t.Errorf("the seat's report is the tab's: %+v", *p)
	}
	if p := tabProgramOf(st, ws); p != nil {
		t.Errorf("the board card takes the seat's report: %+v", *p)
	}
	ws.Council = nil
	if tabProgram(st, ws, nil) == nil {
		t.Error("a pane's report without a council is lost")
	}
}
