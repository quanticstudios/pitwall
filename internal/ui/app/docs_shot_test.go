package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
	"github.com/quanticstudios/pitwall/internal/vt"
)

func saveShot(t *testing.T, dir, name string, size image.Point, frames int, draw func(gtx gl.Context, r *input.Router, i int)) {
	t.Helper()
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	now := time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
	for i := range frames {
		now = now.Add(300 * time.Millisecond)
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(size), Now: now}
		draw(gtx, &r, i)
		r.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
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

// TestDocsAppShots renders the app-level docs screenshots into
// $PITWALL_RENDER_DIR: profiles (New task + New tab), fork-delete (dark/light),
// worktree-teardown-dark, and scrollback-dark-wide.
func TestDocsAppShots(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	dark := theme.Dark()
	lc, _ := config.Builtin("aide-light")
	light, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	themes := []struct {
		name string
		th   *theme.Theme
	}{{"dark", dark}, {"light", light}}

	// 1. profiles.png: New task dialog beside New tab dialog, showing Default / Personal / Work.
	t.Run("profiles", func(t *testing.T) {
		cfg := config.Settings{Profiles: map[string]config.Profile{
			"personal": {Label: "Personal", Color: "#c084fc"},
			"work":     {Label: "Work", Color: "#60a5fa"},
		}}
		fb1 := NewFakeBackend()
		st1 := fb1.State()
		uTask := &ui{b: fb1, th: dark, cfg: cfg, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
		uTask.nav.sync(&st1)
		uTask.task = taskDialog{
			projects: []taskProject{{name: "pitwall", dir: "/srv/demo/pitwall"}},
			agents: []foundAgent{
				{cmd: "claude", name: "Claude Code", hooks: true},
				{cmd: "codex", name: "Codex", hooks: true},
			},
			picked: []bool{true, false},
			modes:  []int{0, 0},
			models: make([]taskModel, 2),
		}
		uTask.task.scroll.Axis = gl.Vertical
		uTask.task.profile.reset(cfg)
		uTask.task.profile.picked = 2 // Work
		uTask.task.prompt.SetText("Add account profiles to pitwall")
		uTask.modal.open(modalTask, "")

		fb2 := NewFakeBackend()
		st2 := fb2.State()
		uTab := &ui{b: fb2, th: dark, cfg: cfg, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
		uTab.nav.sync(&st2)
		uTab.profile.reset(cfg)
		uTab.profile.picked = 1 // Personal
		uTab.modal.open(modalProfile, "")

		saveShot(t, dir, "docs-profiles", image.Pt(1120, 850), 4, func(gtx gl.Context, _ *input.Router, _ int) {
			paint.Fill(gtx.Ops, dark.Bg)
			left := gtx
			left.Constraints = gl.Exact(image.Pt(580, 850))
			c1 := clip.Rect{Max: image.Pt(580, 850)}.Push(gtx.Ops)
			uTask.layoutModal(left, &st1)
			c1.Pop()

			o := op.Offset(image.Pt(580, 0)).Push(gtx.Ops)
			right := gtx
			right.Constraints = gl.Exact(image.Pt(540, 850))
			c2 := clip.Rect{Max: image.Pt(540, 850)}.Push(gtx.Ops)
			uTab.layoutModal(right, &st2)
			c2.Pop()
			o.Pop()
		})
	})

	// 2. fork-delete-dark.png and fork-delete-light.png: shared-folder warning before deleting a worktree.
	t.Run("fork-delete", func(t *testing.T) {
		for _, tc := range themes {
			fb := NewFakeBackend()
			path := "/home/demo/src/api/.worktrees/source"
			fb.st.Workspaces = []model.Workspace{
				{ID: "w-src", SessionID: "s1", Name: "Source worktree", NameSet: true, Path: path, WorktreeRoot: "/home/demo/src/api", Branch: "source",
					Tabs: []model.Tab{{ID: "t1", Layout: layout.Leaf("p1")}}, ActiveTab: "t1"},
				{ID: "w-side", SessionID: "s1", Name: "Side question", NameSet: true, Path: path, Branch: "source",
					Tabs: []model.Tab{{ID: "t2", Layout: layout.Leaf("p2")}}, ActiveTab: "t2"},
			}
			fb.st.Sessions = []model.Session{{ID: "s1", Name: "main", Order: []string{"w-src", "w-side"}}}
			st := fb.State()
			u := &ui{b: fb, th: tc.th, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
			u.nav.sync(&st)
			u.openDelete(&st, "w-src")
			fb.mu.Lock()
			fb.tree = proto.WorktreeInfo{Query: proto.WorktreeQuery{WorkspaceID: "w-src"}, Unmerged: false, UsedBy: []string{"Side question"}}
			fb.mu.Unlock()
			saveShot(t, dir, "docs-fork-delete-"+tc.name, image.Pt(520, 360), 4, func(gtx gl.Context, _ *input.Router, _ int) {
				paint.Fill(gtx.Ops, tc.th.Bg)
				u.layoutModal(gtx, &st)
			})
		}
	})

	// 3. worktree-teardown-dark.png: full 1280x800 window with worktree delete dialog showing repo teardown.
	t.Run("worktree-teardown", func(t *testing.T) {
		fb := NewFakeBackend()
		// Add a second tab sharing w4's worktree folder so the shared-folder warning shows.
		var w4Path string
		for _, w := range fb.st.Workspaces {
			if w.ID == "w4" {
				w4Path = w.Path
			}
		}
		fb.st.Workspaces = append(fb.st.Workspaces, model.Workspace{
			ID: "w4-side", SessionID: "s2", Name: "side question", NameSet: true, Path: w4Path, Branch: "fix-checkout-race",
		})
		st := fb.State()
		u := &ui{b: fb, th: dark, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
		u.cfg.Sidebar.MachineLoad = config.MachineLoadOff
		u.nav.sync(&st)
		u.nav.selectWorkspace(&st, "w4", "")
		u.openDelete(&st, "w4")
		fb.mu.Lock()
		fb.tree.Teardown = "docker compose down"
		fb.tree.UsedBy = []string{"side question"}
		fb.mu.Unlock()
		saveShot(t, dir, "docs-worktree-teardown-dark", image.Pt(1280, 800), 4, func(gtx gl.Context, _ *input.Router, _ int) {
			u.layout(gtx)
		})
	})

	// 4. scrollback-dark-wide.png: full 1280x800 window with Scrollback commands modal open.
	t.Run("scrollback-dark-wide", func(t *testing.T) {
		fb := NewFakeBackend()
		st := fb.State()
		u := &ui{b: fb, th: dark, panes: map[string]*paneUI{}, nav: nav{keys: aide}}
		u.cfg.Sidebar.MachineLoad = config.MachineLoadOff
		u.nav.sync(&st)
		u.nav.selectWorkspace(&st, "w1", "")
		u.openCommandBrowser()
		ts := time.Date(2026, 12, 18, 15, 42, 10, 0, time.Local)
		u.browser.take(proto.CommandResult{
			Pane:       u.browser.pane,
			ID:         u.browser.id,
			Integrated: true,
			Blocks: []vt.CommandBlock{
				{Command: "printf hello", Output: "hello\n", Started: ts, ExitCode: 0, Finished: true, StatusKnown: true},
				{Command: "true", Output: "", Started: ts.Add(4 * time.Second), ExitCode: 0, Finished: true, StatusKnown: true},
				{Command: "false", Output: "failed\n", Started: ts.Add(9 * time.Second), ExitCode: 1, Finished: true, StatusKnown: true},
			},
		})
		saveShot(t, dir, "docs-scrollback-dark-wide", image.Pt(1280, 800), 4, func(gtx gl.Context, _ *input.Router, _ int) {
			u.layout(gtx)
		})
	})
}
