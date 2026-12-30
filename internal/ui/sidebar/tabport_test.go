package sidebar

import (
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/model"
)

// A tab's row shows its port block's first open port, else the lowest
// port a server it started listens on.
func TestTabPort(t *testing.T) {
	st := &model.State{
		Listening: map[string][]int{"a": {3010, 3012}},
		Servers: map[string][]model.Server{
			"a": {{PID: 1, Ports: []int{80}}},
			"b": {{PID: 2, Ports: []int{8000}}, {PID: 3, Ports: []int{5173, 9000}}, {PID: 4}},
		},
	}
	for _, tc := range []struct {
		ws    string
		port  int
		block bool
	}{{"a", 3010, true}, {"b", 5173, false}, {"c", 0, false}} {
		if port, block := tabPort(st, tc.ws); port != tc.port || block != tc.block {
			t.Errorf("tabPort(%s) = %d %v, want %d %v", tc.ws, port, block, tc.port, tc.block)
		}
	}
}

// TestHidePorts: a row has the port chip under the pointer unless [sidebar]
// ports is off.
func TestHidePorts(t *testing.T) {
	for _, hide := range []bool{false, true} {
		h := newWorkersHarness(t, false, false)
		h.st.Servers = map[string][]model.Server{"x": {{PID: 1, Ports: []int{39755}}}}
		h.s.HidePorts = hide
		h.frame()
		found := false
		for y := float32(0); y < 400 && !found; y += 6 {
			for x := float32(0); x < 288 && !found; x += 12 {
				h.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(x, y)})
				h.frame()
				found = h.s.row("x").port.Hovered()
			}
		}
		if found == hide {
			t.Errorf("HidePorts %v: port chip found %v", hide, found)
		}
	}
}
