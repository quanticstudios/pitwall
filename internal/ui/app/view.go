package app

import (
	"maps"
	"slices"
)

// Viewer is optionally implemented by a Backend: Show tells the daemon
// which panes the window draws, so it sends frames of those alone, and
// which of them it draws at the live screen (proto.View).
type Viewer interface {
	Show(panes, live []string)
}

// showPanes tells the backend the panes layoutPanes drew this frame, the
// picture in picture pane, and any opened Crew worker lanes, which stream at
// the live screen.
func (u *ui) showPanes(drawn map[string]bool) {
	u.panel.drawnPanes = drawn
	if v, ok := u.b.(Viewer); ok {
		ids, live := slices.Sorted(maps.Keys(drawn)), []string(nil)
		addLive := func(p string) {
			if p != "" && !drawn[p] && !slices.Contains(ids, p) {
				ids = append(ids, p)
				live = append(live, p)
			}
		}
		addLive(u.nav.pip)
		if u.nav.panelOpen() {
			for _, p := range u.panel.view.OpenPanes() {
				addLive(p)
			}
		}
		v.Show(ids, live)
	}
}
