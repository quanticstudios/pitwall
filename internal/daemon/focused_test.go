package daemon

import (
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
)

// The agent switcher orders tabs by when a window last showed them focused,
// which the daemon keeps on the tab so it outlives the window.
func TestSeePaneStampsFocusedAt(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Workspaces: []model.Workspace{
			{ID: "w1", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "a"}}}, ActiveTab: "t1"},
			{ID: "w2", Tabs: []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "b"}}}, ActiveTab: "t2"},
		},
		Panes: []model.Pane{{ID: "a", WorkspaceID: "w1"}, {ID: "b", WorkspaceID: "w2"}},
	}
	d, err := NewWith(f.options())
	if err != nil {
		t.Fatal(err)
	}
	at := func(ws string) model.Workspace {
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, w := range d.snapshot().Workspaces {
			if w.ID == ws {
				return w
			}
		}
		t.Fatalf("no tab %s", ws)
		return model.Workspace{}
	}
	d.seePane("a")
	d.seePane("b")
	a, b := at("w1").FocusedAt, at("w2").FocusedAt
	if a.IsZero() || !b.After(a) {
		t.Fatalf("FocusedAt w1 %v, w2 %v: want both set, w2 later", a, b)
	}
	d.seePane("") // no pane focused: nothing changes
	if at("w2").FocusedAt != b {
		t.Fatal("SeePane \"\" moved FocusedAt")
	}

	// A stamp the clock has not passed, as when Windows' coarse clock gives
	// two quick focus changes the same time: the newer focus still sorts first.
	ahead := time.Now().Add(time.Hour)
	d.mu.Lock()
	d.workspace("w2").FocusedAt = ahead
	d.mu.Unlock()
	d.seePane("a")
	if got := at("w1").FocusedAt; !got.After(ahead) {
		t.Fatalf("FocusedAt w1 %v, not after w2's %v", got, ahead)
	}
}
