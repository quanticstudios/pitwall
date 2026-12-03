package settings

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestDropdownEscKeepsSearch: Esc closes a fixed-value dropdown and gives
// the keyboard back to the search field that had it.
func TestDropdownEscKeepsSearch(t *testing.T) {
	var p Page
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1000, 700)), Now: time.Now()}
		p.Layout(gtx, theme.Dark(), config.Settings{}, nil)
		r.Frame(&ops)
	}
	frame()
	r.Source().Execute(key.FocusCmd{Tag: &p.search})
	p.search.SetText("dim")
	frame()
	p.dd = "pick:appearance.dim_inactive_panes"
	p.ddKit.Open(time.Now())
	frame()
	frame()
	if r.Source().Focused(&p.search) {
		t.Fatal("the open dropdown left the keyboard on search")
	}
	r.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	frame()
	frame()
	if p.dd != "" || !r.Source().Focused(&p.search) {
		t.Fatalf("after Esc: open %q, search focused %v; want closed, focused", p.dd, r.Source().Focused(&p.search))
	}
}
