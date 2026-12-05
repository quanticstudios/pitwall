package panel

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestCrewShot draws Crew with a lane in each state into
// $PITWALL_RENDER_DIR; it skips without it.
func TestCrewShot(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	now := time.Date(2026, 12, 3, 14, 40, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	ev := func(s model.LaneState, m int) model.WorkerEvent { return model.WorkerEvent{State: s, At: ago(m)} }
	in := Input{
		Now:  now,
		Pane: &model.Pane{ID: "lead", Provider: model.ProviderClaude},
		Workers: []Worker{
			{Worker: model.Worker{ID: "w1", Name: "eng-3531-phone-cells", Group: model.WorkDone}, State: model.LaneMerged, StartedAt: ago(95),
				History: []model.WorkerEvent{ev(model.LaneWorking, 95), ev(model.LaneCI, 70), ev(model.LanePROpen, 60), ev(model.LaneMerged, 30)}},
			{Worker: model.Worker{ID: "w2", Name: "eng-3534-cdp-endpoint", Group: model.WorkBlocked}, State: model.LaneFailed, StartedAt: ago(80),
				History: []model.WorkerEvent{ev(model.LaneWorking, 80), ev(model.LaneCI, 48), ev(model.LaneFailed, 39), ev(model.LaneWorking, 37), ev(model.LaneCI, 25), ev(model.LaneFailed, 16)}},
			{Worker: model.Worker{ID: "w3", Name: "eng-3530-browser-strip", Group: model.WorkNeedsYou}, State: model.LaneNeedsYou, StartedAt: ago(110),
				History: []model.WorkerEvent{ev(model.LaneWorking, 110), ev(model.LaneNeedsYou, 5)}},
			{Worker: model.Worker{ID: "w4", Name: "eng-3536-crew-timebox", Group: model.WorkMoving}, State: model.LanePROpen, StartedAt: ago(45),
				History: []model.WorkerEvent{ev(model.LaneWorking, 45), ev(model.LaneCI, 21), ev(model.LanePROpen, 10)}},
			{Worker: model.Worker{ID: "w5", Name: "eng-3537-idle-worker", Group: model.WorkDone}, State: model.LaneIdle, StartedAt: ago(30),
				History: []model.WorkerEvent{ev(model.LaneWorking, 30), ev(model.LaneIdle, 15)}},
		},
		Feed: &flow.Feed{Subagents: []flow.Subagent{{ID: "s1", Name: "recon", Type: "Explore", Start: ago(12), End: ago(2)}}},
	}
	size := image.Pt(432, 580)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var p Panel
	var ops op.Ops
	for range 3 {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(size), Now: now}
		p.Layout(gtx, theme.Dark(), in)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "crew-lanes.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
