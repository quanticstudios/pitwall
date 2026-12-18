//go:build !android

package mobile

import (
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/phone"
)

// TestBackClosesSearchFirst: Search opens focused, for typing at once, and
// Back closes it before it would leave the app.
func TestBackClosesSearchFirst(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	var r input.Router
	runShellFrame(a, &r, now)
	a.list.searchBtn.Click()
	runShellFrame(a, &r, now)
	runShellFrame(a, &r, now)
	if !a.list.searching || !r.Source().Focused(&a.list.search) {
		t.Fatalf("search open %v, focused %v", a.list.searching, r.Source().Focused(&a.list.search))
	}
	r.Queue(key.Event{Name: key.NameBack, State: key.Press})
	runShellFrame(a, &r, now)
	if a.list.searching {
		t.Fatal("Back left search open")
	}
}

// TestBackFoldsMachineFirst: in Machines, Back disarms Remove, then folds
// the open machine, and only then leaves.
func TestBackFoldsMachineFirst(t *testing.T) {
	ms := []phone.Machine{{ID: "d", Name: "desktop", Server: "https://desktop.invalid"}}
	a := &App{th: Theme(), dir: t.TempDir(), w: new(app.Window), ui: make(chan func(), 16), machines: true,
		fleet: phone.NewFleet(ms), links: map[string]*link{"d": {m: ms[0], online: true, conn: new(phone.Conn)}}}
	now := time.Now()
	var r input.Router
	a.mach.expanded, a.mach.armed = "d", "d"
	runShellFrame(a, &r, now)
	back := func() {
		r.Queue(key.Event{Name: key.NameBack, State: key.Press})
		runShellFrame(a, &r, now)
	}
	back()
	if a.mach.armed != "" || a.mach.expanded != "d" || !a.machines {
		t.Fatalf("first Back: armed %q expanded %q in Machines %v", a.mach.armed, a.mach.expanded, a.machines)
	}
	back()
	if a.mach.expanded != "" || !a.machines {
		t.Fatalf("second Back: expanded %q in Machines %v", a.mach.expanded, a.machines)
	}
	back()
	if a.machines {
		t.Fatal("third Back stayed in Machines")
	}
}
