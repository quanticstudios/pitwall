package sidebar

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// shot draws frames of draw at size dp, scale times, and writes the last
// as name.png into $PITWALL_RENDER_DIR; it skips without it or a GPU.
func shot(t *testing.T, name string, size image.Point, scale float32, frames int, now func(i int) time.Time, draw func(gtx layout.Context, r *input.Router, i int)) {
	t.Helper()
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	px := image.Pt(int(float32(size.X)*scale), int(float32(size.Y)*scale))
	win, err := headless.NewWindow(px.X, px.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	for i := range frames {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(px), Now: now(i)}
		paint.Fill(gtx.Ops, theme.Dark().Sidebar)
		draw(gtx, &r, i)
		r.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: px})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestScopeMenuShot draws the board with its Scope menu open.
func TestScopeMenuShot(t *testing.T) {
	h := newBoardHarness(3)
	h.s.bd.open = true
	shot(t, "board-scope-menu", image.Pt(800, 600), 1, 3, func(int) time.Time { return h.now.Add(time.Second) }, func(gtx layout.Context, _ *input.Router, _ int) {
		h.s.Board(gtx, theme.Dark(), &h.st, BoardOptions{})
	})
}

func shotPortraitPNG(t *testing.T) []byte {
	t.Helper()
	const sz = 64
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	for y := range sz {
		for x := range sz {
			// Warm teal-to-indigo backdrop.
			r := uint8(28 + (y*24)/sz)
			g := uint8(96 + (x*42)/sz)
			b := uint8(152 + (y*48)/sz)
			c := color.NRGBA{R: r, G: g, B: b, A: 255}
			// Shoulders / sweater at bottom.
			dx, dy := x-32, y-58
			if dx*dx*2+dy*dy*3 < 700 {
				c = color.NRGBA{R: 224, G: 112, B: 62, A: 255}
			}
			// Head circle.
			hx, hy := x-32, y-26
			if hx*hx+hy*hy < 196 {
				c = color.NRGBA{R: 245, G: 214, B: 184, A: 255}
				// Hair crown.
				if y < 22 || (y < 26 && (x < 22 || x > 42)) {
					c = color.NRGBA{R: 62, G: 38, B: 30, A: 255}
				}
				// Eyes.
				if (y >= 26 && y <= 29) && ((x >= 25 && x <= 28) || (x >= 36 && x <= 39)) {
					c = color.NRGBA{R: 28, G: 24, B: 26, A: 255}
				}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestSidebarFacesShot draws the sidebar at 1440x900 with three named workers
// (one using a portrait PNG) plus an unnamed worker keeping the agent mark.
func TestSidebarFacesShot(t *testing.T) {
	now := time.Date(2026, 12, 5, 14, 30, 0, 0, time.Local)
	const portraitHash = "0123456789abcdef01234567"
	faces := &FaceCache{}
	faces.PutBytes("", portraitHash, "designer.png", shotPortraitPNG(t))

	designerFace := &model.AgentFace{Name: "designer", Title: "Designer", Color: "#CF8A28", Glyph: "pen", Avatar: portraitHash}
	frontendFace := &model.AgentFace{Name: "frontend", Title: "Frontend engineer", Color: "#2BB3B1", Glyph: "code"}
	investigatorFace := &model.AgentFace{Name: "investigator", Title: "Investigator", Color: "#EA6A67", Glyph: "search"}
	orchFace := &model.AgentFace{Name: "orchestrator", Title: "Orchestrator", Color: "#9A86F7", Glyph: "headset"}

	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "pitwall"}},
		Faces: map[string]model.AgentFace{
			"designer":     *designerFace,
			"frontend":     *frontendFace,
			"investigator": *investigatorFace,
			"orchestrator": *orchFace,
		},
		Workspaces: []model.Workspace{
			{
				ID: "orch", SessionID: "s1", Name: "orchestrator", NameSet: true, Label: "orchestrator",
				Path: "/src/pitwall", RepoRoot: "/src/pitwall", Branch: "main",
				Lane: model.Lane{Agent: "orchestrator", Face: orchFace},
			},
			{
				ID: "w1", SessionID: "s1", Parent: "orch", Name: "eng-3600-empty-chat", NameSet: true, Label: "eng-3600-empty-chat",
				Path: "/src/pitwall/.worktrees/eng-3600", RepoRoot: "/src/pitwall", Branch: "eng-3600-empty-chat",
				Lane: model.Lane{Agent: "designer", Face: designerFace},
			},
			{
				ID: "w2", SessionID: "s1", Parent: "orch", Name: "eng-3601-faces-ui", NameSet: true, Label: "eng-3601-faces-ui",
				Path: "/src/pitwall/.worktrees/eng-3601", RepoRoot: "/src/pitwall", Branch: "eng-3601-faces-ui",
				Lane: model.Lane{Agent: "frontend", Face: frontendFace},
			},
			{
				ID: "w3", SessionID: "s1", Parent: "orch", Name: "eng-3598-wake", NameSet: true, Label: "eng-3598-wake",
				Path: "/src/pitwall/.worktrees/eng-3598", RepoRoot: "/src/pitwall", Branch: "eng-3598-wake",
				Lane: model.Lane{Agent: "investigator", Face: investigatorFace},
			},
			{
				ID: "w5", SessionID: "s1", Name: "design-system", NameSet: true, Label: "design-system",
				Path: "/src/pitwall/.worktrees/design", RepoRoot: "/src/pitwall", Branch: "design-system",
				Lane: model.Lane{Agent: "designer", Face: designerFace},
			},
			{
				ID: "w4", SessionID: "s1", Name: "unnamed-tab", NameSet: true, Label: "unnamed-tab",
				Path: "/src/pitwall", RepoRoot: "/src/pitwall", Branch: "main",
			},
		},
		Panes: []model.Pane{
			{ID: "po", WorkspaceID: "orch", Provider: model.ProviderClaude},
			{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
			{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderAntigravity},
			{ID: "p3", WorkspaceID: "w3", Provider: model.ProviderCodex},
			{ID: "p5", WorkspaceID: "w5", Provider: model.ProviderClaude},
			{ID: "p4", WorkspaceID: "w4", Provider: model.ProviderCodex},
		},
		Activities: []model.Activity{
			{PaneID: "po", WorkspaceID: "orch", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
			{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
			{PaneID: "p2", WorkspaceID: "w2", Provider: model.ProviderAntigravity, State: model.StateWorking, UpdatedAt: now},
			{PaneID: "p3", WorkspaceID: "w3", Provider: model.ProviderCodex, State: model.StateAwaitingInput, Detail: "Can I add a log line to the daemon resume path?", UpdatedAt: now},
			{PaneID: "p5", WorkspaceID: "w5", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
			{PaneID: "p4", WorkspaceID: "w4", Provider: model.ProviderCodex, State: model.StateCompleted, UpdatedAt: now},
		},
	}

	s := &Sidebar{Faces: faces, ExpandAll: true}
	th := theme.Dark()
	shot(t, "sidebar-faces-1440x900", image.Pt(1440, 900), 1, 3, func(i int) time.Time {
		return now.Add(time.Duration(i) * time.Second)
	}, func(gtx layout.Context, _ *input.Router, _ int) {
		paint.Fill(gtx.Ops, th.Bg)
		sbGtx := gtx
		sbGtx.Constraints = layout.Exact(image.Pt(gtx.Dp(Width), gtx.Constraints.Max.Y))
		s.Layout(sbGtx, th, &st, "s1", "w2")
		// Divider line between sidebar and main pane area.
		divX := gtx.Dp(Width)
		paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(divX, 0, divX+1, gtx.Constraints.Max.Y)).Op())
	})
}
