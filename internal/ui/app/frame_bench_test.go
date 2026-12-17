package app

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/io/input"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// BenchmarkIdleFrame is one window frame of the fake backend's session,
// nothing changed since the last one but the clock, with the sidebar's
// tree and with its inbox.
func BenchmarkIdleFrame(b *testing.B) {
	b.Run("Tree", func(b *testing.B) { idleFrames(b, false) })
	b.Run("Inbox", func(b *testing.B) { idleFrames(b, true) })
}

func idleFrames(b *testing.B, inbox bool) {
	old := findAide
	findAide = func() []string { return nil }
	b.Cleanup(func() { findAide = old })
	fb := NewFakeBackend()
	cfg, _ := config.LoadFile(filepath.Join(b.TempDir(), "config.toml"))
	cfg.Sidebar.Inbox = inbox
	u := &ui{b: fb, th: theme.Dark(), cfg: cfg, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
	st := fb.State()
	u.nav.sync(&st)
	var r input.Router
	var ops op.Ops
	now := time.Now()
	frame := func() {
		ops.Reset()
		now = now.Add(16 * time.Millisecond)
		u.layout(gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1600, 1000)), Now: now})
		r.Frame(&ops)
	}
	for range 3 {
		frame()
	}
	for b.Loop() {
		frame()
	}
}
