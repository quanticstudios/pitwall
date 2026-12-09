package sidebar

import "testing"

// TestGroupTray: an open group's tray runs from its header to 4dp under
// its last tab; a closed group's is its header; trays sit 8dp apart.
func TestGroupTray(t *testing.T) {
	h := newDragHarness(t) // g1 open with tab a, g2 closed
	g1, a, g2 := h.elem('g', "g1"), h.elem('s', "a"), h.elem('g', "g2")
	if g1.tray != a.bot+4 {
		t.Fatalf("g1's tray ends at %d, want %d (4dp under tab a)", g1.tray, a.bot+4)
	}
	if g2.tray != g2.bot {
		t.Fatalf("closed g2's tray ends at %d, want its header's bottom %d", g2.tray, g2.bot)
	}
	if gap := g2.head - g1.tray; gap != 8 {
		t.Fatalf("trays %ddp apart, want 8", gap)
	}
}
