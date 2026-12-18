//go:build !android

package mobile

import (
	"image"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// TestResumeGrace: back in the foreground the app reconnects quietly for a
// moment, so a stream that comes straight back never flashes Connecting;
// one still down after the grace shows it.
func TestResumeGrace(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	l := a.links["b"]
	a.list.lastMachine = "b"
	l.online, l.offline, l.resumed = false, "", now
	height := func(at time.Time) int {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: at, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(360, 760)}}
		return a.offlineLine(gtx).Size.Y
	}
	if h := height(now.Add(time.Second)); h != 0 {
		t.Errorf("1s after resume the offline line takes %d px", h)
	}
	if h := height(now.Add(resumeGrace + time.Second)); h == 0 {
		t.Error("still offline after the grace, and nothing says so")
	}
}
