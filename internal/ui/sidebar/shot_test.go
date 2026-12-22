package sidebar

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	lay "github.com/quanticstudios/pitwall/internal/layout"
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

func lightTheme(t *testing.T) *theme.Theme {
	t.Helper()
	lc, ok := config.Builtin("aide-light")
	if !ok {
		t.Fatal("aide-light theme not found")
	}
	th, err := theme.New(lc, config.Font{})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

// TestDocsSidebarShots renders the sidebar-only docs screenshots into
// $PITWALL_RENDER_DIR: approval-wait, claude-auto-continue, profiles-sidebar,
// fork (dark/light), session-dots (dark/light), session-preview (dark/light),
// and tab-hovercards (dark/light).
func TestDocsSidebarShots(t *testing.T) {
	if os.Getenv("PITWALL_RENDER_DIR") == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	now := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	dark := theme.Dark()
	light := lightTheme(t)
	themes := []struct {
		name string
		th   *theme.Theme
	}{{"dark", dark}, {"light", light}}

	// 1. approval-wait.png: sidebar approval card with "Waiting 22m" label.
	t.Run("approval-wait", func(t *testing.T) {
		st := model.State{
			Sessions: []model.Session{{ID: "s1", Name: "Work", Order: []string{"w1", "w2"}}},
			Workspaces: []model.Workspace{
				{ID: "w1", SessionID: "s1", Name: "Update API docs", NameSet: true},
				{ID: "w2", SessionID: "s1", Name: "Check webhook retries", NameSet: true},
			},
			Panes: []model.Pane{
				{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
				{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderCodex},
			},
			Activities: []model.Activity{
				{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StatePendingApproval,
					Detail: "Run the docs build?", UpdatedAt: now.Add(-22 * time.Minute)},
				{PaneID: "p2", WorkspaceID: "w2", Provider: model.ProviderCodex, State: model.StateAwaitingInput,
					Detail: "Keep the old endpoint?", UpdatedAt: now.Add(-8 * time.Minute)},
			},
		}
		s := &Sidebar{Answers: true, NeedYou: 2, MachineLoad: config.MachineLoadOff}
		shot(t, "docs-approval-wait", image.Pt(288, 360), 1, 3, func(int) time.Time { return now }, func(gtx layout.Context, _ *input.Router, _ int) {
			paint.Fill(gtx.Ops, dark.Sidebar)
			s.Layout(gtx, dark, &st, "s1", "w2")
		})
	})

	// 2. claude-auto-continue.png: hover card showing "Claude will continue on its own".
	t.Run("claude-auto-continue", func(t *testing.T) {
		st := cardState()
		st.Activities[0].State = model.StateError
		st.Activities[0].Detail = "You've hit your session limit · resets 3pm (UTC)"
		st.Activities[0].AutoContinues = true
		shot(t, "docs-claude-auto-continue", image.Pt(320, 325), 2, 2, func(int) time.Time { return now }, func(gtx layout.Context, _ *input.Router, _ int) {
			paint.Fill(gtx.Ops, dark.Bg)
			v := newView(gtx, dark, st, "", "agent")
			c := cardFor(v, st.Workspaces[0])
			o := op.Offset(image.Pt(gtx.Dp(10), gtx.Dp(10))).Push(gtx.Ops)
			drawCard(gtx, dark, c, 1)
			o.Pop()
		})
	})

	// 3. profiles-sidebar.png: account marks on rows, Work hover card, profile limits.
	t.Run("profiles-sidebar", func(t *testing.T) {
		st := cardState()
		st.Sessions = []model.Session{{ID: "s1", Name: "Profiles", Order: []string{"shell", "g1"}}}
		st.Projects[0].SessionID = "s1"
		st.Workspaces[0].SessionID = "s1"
		st.Workspaces[0].Profile = "work"
		st.Workspaces[1].SessionID = "s1"
		st.Workspaces[1].Name = "Update documentation"
		st.Workspaces[1].NameSet = true
		st.Workspaces[1].Profile = "personal"
		st.Workspaces[1].UpdatedAt = now.Add(-5 * time.Minute)
		st.Workspaces[0].UpdatedAt = now.Add(-2 * time.Minute)
		st.Activities[0].Detail = "Which database should the tests use?"
		st.Activities[0].UpdatedAt = now.Add(-2 * time.Minute)
		s := &Sidebar{
			ExpandAll:   true,
			MachineLoad: config.MachineLoadOff,
			Window:      image.Pt(650, 430),
			Profiles: map[string]config.Profile{
				"work":     {Label: "Work", Color: "#60a5fa"},
				"personal": {Label: "Personal", Color: "#c084fc"},
			},
			Limits: []flow.Limit{
				{Provider: model.ProviderClaude, Profile: "work", ProfileLabel: "Work",
					Windows: []flow.Window{{Minutes: 300, Used: 82, Resets: now.Add(2 * time.Hour)}}},
				{Provider: model.ProviderCodex, Profile: "personal", ProfileLabel: "Personal",
					Windows: []flow.Window{{Minutes: 300, Used: 34, Resets: now.Add(3 * time.Hour)}}},
			},
		}
		shot(t, "docs-profiles-sidebar", image.Pt(650, 430), 1, 3, func(i int) time.Time {
			return now.Add(time.Duration(i) * time.Second)
		}, func(gtx layout.Context, _ *input.Router, _ int) {
			paint.Fill(gtx.Ops, dark.Bg)
			sbGtx := gtx
			sbGtx.Constraints = layout.Exact(image.Pt(gtx.Dp(Width), gtx.Constraints.Max.Y))
			s.Layout(sbGtx, dark, st, "s1", "agent")
			v := newView(gtx, dark, st, "s1", "agent")
			c := cardFor(v, st.Workspaces[0])
			c.profile = "Work"
			o := op.Offset(image.Pt(gtx.Dp(318), gtx.Dp(70))).Push(gtx.Ops)
			drawCard(gtx, dark, c, 1)
			o.Pop()
		})
	})

	// 4. fork-dark.png and fork-light.png: tab menu with Fork in dark and light themes.
	t.Run("fork", func(t *testing.T) {
		for _, tc := range themes {
			st := model.State{
				Sessions: []model.Session{{ID: "s1", Name: "Fork review", Order: []string{"w1", "w2"}}},
				Workspaces: []model.Workspace{
					{ID: "w1", SessionID: "s1", Name: "Source agent", NameSet: true, Path: "/home/demo/src/api", RepoRoot: "/home/demo/src/api",
						Branch: "main", Tabs: []model.Tab{{ID: "t1", Layout: lay.Leaf("p1")}}, ActiveTab: "t1", UpdatedAt: now.Add(-time.Minute)},
					{ID: "w2", SessionID: "s1", Name: "Side question", NameSet: true, Path: "/home/demo/src/api", RepoRoot: "/home/demo/src/api",
						Branch: "main", Tabs: []model.Tab{{ID: "t2", Layout: lay.Leaf("p2")}}, ActiveTab: "t2", UpdatedAt: now.Add(-3 * time.Minute)},
				},
				Panes: []model.Pane{
					{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, SessionID: "sess-1"},
					{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderClaude, SessionID: "sess-2"},
				},
				Activities: []model.Activity{
					{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: now.Add(-time.Minute)},
					{PaneID: "p2", WorkspaceID: "w2", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: now.Add(-3 * time.Minute)},
				},
			}
			s := &Sidebar{Forks: true, Pane: "p1", MachineLoad: config.MachineLoadOff}
			s.menuWS = "w1"
			shot(t, "docs-fork-"+tc.name, image.Pt(288, 660), 1, 3, func(i int) time.Time {
				return now.Add(time.Duration(i) * time.Second)
			}, func(gtx layout.Context, _ *input.Router, _ int) {
				paint.Fill(gtx.Ops, tc.th.Sidebar)
				s.Layout(gtx, tc.th, &st, "s1", "w1")
			})
		}
	})

	// 5. session-dots (dark + light): host list dots & waiting agents.
	t.Run("session-dots", func(t *testing.T) {
		addSess := func(st *model.State, id, name string, count int, acts ...model.Activity) {
			st.Sessions = append(st.Sessions, model.Session{ID: id, Name: name})
			for i := range count {
				wid := id + "-w" + strconv.Itoa(i)
				st.Workspaces = append(st.Workspaces, model.Workspace{ID: wid, SessionID: id, Name: "Task " + strconv.Itoa(i), NameSet: true})
				if i < len(acts) {
					a := acts[i]
					a.WorkspaceID, a.PaneID = wid, wid+"-p"
					if a.Provider == "" {
						a.Provider = model.ProviderClaude
					}
					st.Activities = append(st.Activities, a)
				}
			}
		}
		st := model.State{Sessions: []model.Session{{ID: "local", Name: "main"}}}
		addSess(&st, "s-fleet", "fleet", 2, model.Activity{State: model.StateWorking})
		addSess(&st, "s-plan", "plan", 23, model.Activity{State: model.StateWorking}, model.Activity{State: model.StatePlanReady, Unseen: true})
		addSess(&st, "s-unseen", "unseen-done", 23, model.Activity{State: model.StateCompleted, Unseen: true}, model.Activity{State: model.StateCompleted, Unseen: true})
		addSess(&st, "s-pr", "pr-open", 23, model.Activity{State: model.StatePROpen, Unseen: true})
		addSess(&st, "s-seen", "seen-done", 23, model.Activity{State: model.StateWorking}, model.Activity{State: model.StateCompleted})
		addSess(&st, "s-seenonly", "seen-only", 1, model.Activity{State: model.StateCompleted})
		addSess(&st, "s-long", "do-not-truncate-this-name", 23, model.Activity{State: model.StateCompleted, Unseen: true})
		addSess(&st, "s-mixed", "mixed-needs", 23, model.Activity{State: model.StateError}, model.Activity{State: model.StateAwaitingInput}, model.Activity{State: model.StateCompleted, Unseen: true})
		hosts := []HostInfo{
			{Up: true, Sessions: []string{"local"}},
			{Name: "dev-box", Up: true, Sessions: []string{"s-fleet", "s-plan", "s-unseen", "s-pr", "s-seen", "s-seenonly", "s-long", "s-mixed"}},
		}
		for _, tc := range themes {
			s := &Sidebar{Hosts: hosts, MachineLoad: config.MachineLoadOff}
			shot(t, "docs-session-dots-"+tc.name, image.Pt(288, 660), 1, 3, func(int) time.Time { return now }, func(gtx layout.Context, _ *input.Router, _ int) {
				paint.Fill(gtx.Ops, tc.th.Sidebar)
				s.Layout(gtx, tc.th, &st, "local", "")
			})
		}
	})

	// 6. session-preview (dark + light): session preview hover card.
	t.Run("session-preview", func(t *testing.T) {
		st := model.State{
			Sessions: []model.Session{{ID: "local", Name: "main"}, {ID: "daily", Name: "daily-work"}},
		}
		items := []struct {
			name     string
			provider model.Provider
			state    model.AgentState
			unseen   bool
		}{
			{"Read failed test output", model.ProviderCodex, model.StateError, false},
			{"Approve the migration", model.ProviderClaude, model.StatePendingApproval, false},
			{"Choose retry policy", model.ProviderCodex, model.StateAwaitingInput, false},
			{"Review the API plan", model.ProviderClaude, model.StatePlanReady, true},
			{"Check the pull request", model.ProviderCodex, model.StatePROpen, true},
			{"Review finished task", model.ProviderClaude, model.StateCompleted, true},
			{"Write retry tests", model.ProviderClaude, model.StateWorking, false},
		}
		for i := range 23 {
			id := "d" + strconv.Itoa(i)
			name, prov, state, unseen := "Task "+strconv.Itoa(i+1), model.ProviderClaude, model.StateWorking, false
			if i%3 == 0 {
				prov = model.ProviderCodex
			}
			if i < len(items) {
				name, prov, state, unseen = items[i].name, items[i].provider, items[i].state, items[i].unseen
			}
			st.Workspaces = append(st.Workspaces, model.Workspace{ID: id, SessionID: "daily", Name: name, NameSet: true})
			st.Activities = append(st.Activities, model.Activity{PaneID: id + "-p", WorkspaceID: id, Provider: prov, State: state, Unseen: unseen})
		}
		hosts := []HostInfo{
			{Up: true, Sessions: []string{"local"}},
			{Name: "dev-box", Up: true, Sessions: []string{"daily"}},
		}
		for _, tc := range themes {
			s := &Sidebar{SessionPreview: true, Window: image.Pt(650, 620), Hosts: hosts, MachineLoad: config.MachineLoadOff}
			at := now
			shot(t, "docs-session-preview-"+tc.name, image.Pt(650, 620), 1, 6, func(i int) time.Time {
				return at.Add(time.Duration(i) * time.Second)
			}, func(gtx layout.Context, r *input.Router, i int) {
				paint.Fill(gtx.Ops, tc.th.Bg)
				if i == 0 || i == 1 {
					// Hover over the "daily-work" row under dev-box.
					r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(100+float32(i), float32(chromeTop+6+26+28+26+14))})
				}
				sbGtx := gtx
				sbGtx.Constraints = layout.Exact(image.Pt(gtx.Dp(Width), gtx.Constraints.Max.Y))
				s.Layout(sbGtx, tc.th, &st, "local", "")
			})
		}
	})

	// 7. tab-hovercards (dark + light): aligned hover card below hosts and waiting agent.
	t.Run("tab-hovercards", func(t *testing.T) {
		st := model.State{
			Sessions: []model.Session{{ID: "local", Name: "main"}, {ID: "remote", Name: "review"}},
			Workspaces: []model.Workspace{
				{ID: "t1", SessionID: "local", Name: "Align tab hover cards", NameSet: true, Path: "/tmp/sidebar", Branch: "hovercard-offset"},
				{ID: "t2", SessionID: "local", Name: "Run sidebar tests", NameSet: true, Path: "/tmp/sidebar"},
				{ID: "r1", SessionID: "remote", Name: "Review sidebar layout", NameSet: true, Path: "/srv/sidebar"},
			},
			Activities: []model.Activity{
				{PaneID: "rp1", WorkspaceID: "r1", Provider: model.ProviderClaude, State: model.StatePendingApproval},
			},
		}
		hosts := []HostInfo{
			{Up: true, Sessions: []string{"local"}},
			{Name: "test-host", Up: true, Sessions: []string{"remote"}},
		}
		for _, tc := range themes {
			s := &Sidebar{Window: image.Pt(620, 480), Hosts: hosts, MachineLoad: config.MachineLoadOff}
			at := now
			var rowY float32
			shot(t, "docs-tab-hovercards-"+tc.name, image.Pt(620, 480), 1, 6, func(i int) time.Time {
				return at.Add(time.Duration(i) * time.Second)
			}, func(gtx layout.Context, r *input.Router, i int) {
				paint.Fill(gtx.Ops, tc.th.Bg)
				if i == 1 || i == 2 {
					y := rowY
					if y == 0 {
						y = float32(chromeTop + 6 + 26 + 28 + 26 + 28 + 26 + 28 + 30)
					}
					r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: f32.Pt(100+float32(i), y)})
				}
				sbGtx := gtx
				sbGtx.Constraints = layout.Exact(image.Pt(gtx.Dp(Width), gtx.Constraints.Max.Y))
				s.Layout(sbGtx, tc.th, &st, "local", "t1")
				if i == 0 {
					var find func(input.SemanticNode) bool
					find = func(n input.SemanticNode) bool {
						found := n.Desc.Label == "Align tab hover cards"
						for _, ch := range n.Children {
							found = find(ch) || found
						}
						if found && n.Desc.Gestures&input.ClickGesture != 0 {
							rowY = float32(n.Desc.Bounds.Min.Y + 20)
						}
						return found
					}
					for _, n := range r.AppendSemantics(nil) {
						find(n)
					}
				}
			})
		}
	})
}

// TestMergeWhenGreenShot draws Merge when green: on in the first tab, with
// its menu and hover card, and turned off by a refusal in the second.
func TestMergeWhenGreenShot(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	th := theme.Dark()
	pr := func(n int, ci model.CheckState) model.PR {
		return model.PR{Number: n, State: model.PROpen, URL: "https://example.invalid/pull", Base: "main", Checks: []model.Check{{Name: "linux", State: ci}}}
	}
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "Work", Order: []string{"w1", "w2"}}},
		Workspaces: []model.Workspace{
			{ID: "w1", SessionID: "s1", Name: "Fix login redirect", NameSet: true, Path: "/src/api", RepoRoot: "/src/api", Branch: "fix-login",
				AutoMerge: model.AutoMerge{On: true, Number: 41, Branch: "fix-login", Base: "main", Why: "checks are running"}},
			{ID: "w2", SessionID: "s1", Name: "Update API docs", NameSet: true, Path: "/src/api", RepoRoot: "/src/api", Branch: "api-docs",
				AutoMerge: model.AutoMerge{Why: "GitHub refused the merge: the base branch policy prohibits the merge."}},
		},
		Panes: []model.Pane{{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude}, {ID: "p2", WorkspaceID: "w2", Provider: model.ProviderCodex}},
		Stats: map[string]model.BranchStats{"w1": {Additions: 12, Ahead: 1}, "w2": {Additions: 4, Ahead: 1}},
		PRs:   map[string]model.PR{"w1": pr(41, model.CheckPending), "w2": pr(42, model.CheckPass)},
	}
	s := &Sidebar{GH: true, MergeGreen: true, MachineLoad: config.MachineLoadOff, Window: image.Pt(980, 760)}
	shot(t, "merge-when-green", image.Pt(980, 760), 1, 4, func(i int) time.Time { return now.Add(time.Duration(i) * time.Second) }, func(gtx layout.Context, _ *input.Router, i int) {
		paint.Fill(gtx.Ops, th.Bg)
		if i > 0 {
			s.menuWS = "w1"
		}
		sb := gtx
		sb.Constraints = layout.Exact(image.Pt(gtx.Dp(Width), gtx.Constraints.Max.Y))
		s.Layout(sb, th, &st, "s1", "w2")
		v := newView(gtx, th, &st, "s1", "w2")
		for j, w := range st.Workspaces {
			o := op.Offset(image.Pt(gtx.Dp(640), gtx.Dp(unit.Dp(40+260*j)))).Push(gtx.Ops)
			drawCard(gtx, th, cardFor(v, w), 1)
			o.Pop()
		}
	})
}
