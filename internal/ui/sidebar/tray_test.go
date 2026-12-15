package sidebar

import (
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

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

// TestTrayGapBesideLooseTab: a folder sits 8dp from a loose tab, above and
// below it alike.
func TestTrayGapBesideLooseTab(t *testing.T) {
	h := newDragHarness(t)
	h.st.Sessions = []model.Session{{Order: []string{"g1", "u1", "g2", "u2"}}}
	h.frame()
	g1, u1, g2, u2 := h.elem('g', "g1"), h.elem('s', "u1"), h.elem('g', "g2"), h.elem('s', "u2")
	if a, b, c := u1.top-g1.tray, g2.head-u1.bot, u2.top-g2.tray; a != 8 || b != 8 || c != 8 {
		t.Fatalf("gaps %d, %d, %d; want 8 each", a, b, c)
	}
}
