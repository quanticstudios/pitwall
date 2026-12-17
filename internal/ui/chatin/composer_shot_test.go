package chatin

import (
	"cmp"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestComposerShots renders the composer, Ledger and Column, at 1440 dp
// wide in the dark theme: empty, typing, one and three queued, and the
// agent working, to $PITWALL_SHOTS or $PITWALL_TOOL_SHOTS. It skips without
// either env var.
func TestComposerShots(t *testing.T) {
	dir := cmp.Or(os.Getenv("PITWALL_SHOTS"), os.Getenv("PITWALL_TOOL_SHOTS"))
	if dir == "" {
		t.Skip("PITWALL_SHOTS and PITWALL_TOOL_SHOTS are not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mdl, eff := "claude-opus-5-5", "high"
	spinner := []session.Item{spin("t1", "Flibbertigibbeting… 11s · ↓ 789 tokens · thinking")}
	three := []session.QueuedInput{
		{ID: "q1", Text: "Then add a test for a refresh exactly at expiry."},
		{ID: "q2", Text: "After that, note the clock skew in AUTH.md."},
		{ID: "q3", Text: "Run the whole suite once more before you stop."},
	}
	for _, st := range []struct {
		name   string
		busy   bool
		typing string
		queue  []session.QueuedInput
		drag   float32 // the first row held this far down
	}{
		{"empty", false, "", nil, 0},
		{"typing", false, "Refresh the token a minute before it expires, and log the skew", nil, 0},
		{"working", true, "", nil, 0},
		{"queued-1", true, "", three[:1], 0},
		{"queued-3", true, "", three, 0},
		{"dragging", true, "", three, 42},
	} {
		for _, ledger := range []bool{true, false} {
			const scale = 1
			size := image.Pt(1440*scale, 260*scale)
			win, err := headless.NewWindow(size.X, size.Y)
			if err != nil {
				t.Skip("no headless GPU:", err)
			}
			th := theme.Dark()
			var c Composer
			if st.drag != 0 {
				c.q.drag, c.q.dy = st.queue[0].ID, st.drag
			}
			if st.typing != "" {
				c.SetText(st.typing)
			}
			var ops op.Ops
			snap := session.Snapshot{SessionID: "c1", SessionState: session.StateReady, Provider: "claude",
				Model: &mdl, Effort: &eff, PermissionMode: ModeDefault, QueuedInputs: st.queue}
			if st.busy {
				snap.SessionState, snap.Running, snap.Live = session.StateRunning, true, spinner
			}
			env := Env{Chat: "c1", Snap: &snap, Width: 760, Ledger: ledger, Commands: true, Queue: true, Steers: true, Join: true}
			var h int
			for i := range 3 {
				ops.Reset()
				gtx := layout.Context{Ops: &ops, Now: time.Date(2026, 11, 27, 13, 0, i, 0, time.UTC),
					Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(size)}
				paint.Fill(gtx.Ops, th.Bg)
				gtx.Constraints.Min.Y = 0
				h = c.Layout(gtx, th, env).Size.Y
				if err := win.Frame(&ops); err != nil {
					t.Fatal(err)
				}
			}
			img := image.NewRGBA(image.Rectangle{Max: size})
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			win.Release()
			name := "composer-" + st.name
			if ledger {
				name += "-ledger"
			}
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img.SubImage(image.Rect(0, 0, size.X, min(size.Y, h+8)))); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
}

// TestComposerSlimShots renders the slim five-control composer row in the
// five states from the ENG-3907 design spec (idle with a draft, near the
// limit at 82%, plan mode, a Codex chat, and fixed settings) plus the open
// unified model menu (with and without stashed drafts) to $PITWALL_SHOTS or
// $PITWALL_TOOL_SHOTS.
func TestComposerSlimShots(t *testing.T) {
	dir := cmp.Or(os.Getenv("PITWALL_SHOTS"), os.Getenv("PITWALL_TOOL_SHOTS"))
	if dir == "" {
		t.Skip("PITWALL_SHOTS and PITWALL_TOOL_SHOTS are not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	n := func(v int64) *int64 { return &v }
	opus, codexMdl, high := "claude-opus-5-5", "gpt-6.2-sol", "high"
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)

	type shotCase struct {
		name     string
		snap     session.Snapshot
		draft    string
		branch   string
		stashes  []Stash
		openMenu bool
		ledger   bool
		height   int
	}
	cases := []shotCase{
		{
			name: "composer-slim-idle-draft.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(120_000), MaxTokens: n(1_000_000)},
			},
			draft:  "Check why the retry backoff skips jitter on the first error",
			branch: "ch-fix-race",
			ledger: true,
			height: 150,
		},
		{
			name: "composer-slim-near-limit-82.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateRunning, Running: true, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(820_000), MaxTokens: n(1_000_000)},
			},
			branch: "ch-fix-race",
			ledger: true,
			height: 170,
		},
		{
			name: "composer-slim-plan.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModePlan,
				Usage: &session.Usage{ContextTokens: n(190_000), MaxTokens: n(1_000_000)},
			},
			ledger: true,
			height: 150,
		},
		{
			name: "composer-slim-codex.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderCodex,
				Model: &codexMdl, PermissionMode: ModeDefault,
				Usage: &session.Usage{ContextTokens: n(400_000), MaxTokens: n(1_000_000)},
			},
			ledger: true,
			height: 150,
		},
		{
			name: "composer-slim-fixed.png",
			snap: session.Snapshot{
				SessionID: "c1", PaneID: "p1", SessionState: session.StateReady, Provider: model.ProviderCodex,
				Model: &opus, Effort: &high, PermissionMode: ModeDefault,
				Usage: &session.Usage{ContextTokens: n(240_000), MaxTokens: n(1_000_000)},
			},
			ledger: true,
			height: 150,
		},
		{
			name: "composer-slim-column.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateRunning, Running: true, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(330_400), MaxTokens: n(1_000_000)},
			},
			branch: "ch-fix-race",
			ledger: false,
			height: 170,
		},
		{
			name: "composer-slim-menu.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateRunning, Running: true, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(330_400), MaxTokens: n(1_000_000)},
			},
			branch:   "ch-fix-race",
			openMenu: true,
			ledger:   true,
			height:   440,
		},
		{
			name: "composer-slim-menu-stash.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(120_000), MaxTokens: n(1_000_000)},
			},
			branch:   "ch-fix-race",
			stashes:  []Stash{{Text: "Follow up on the websocket reconnect test", At: now.Add(-12 * time.Minute)}},
			openMenu: true,
			ledger:   true,
			height:   440,
		},
	}

	const scale = 2
	th := theme.Dark()
	for _, sc := range cases {
		size := image.Pt(640*scale, sc.height*scale)
		win, err := headless.NewWindow(size.X, size.Y)
		if err != nil {
			t.Skip("no headless GPU:", err)
		}
		var c Composer
		if sc.draft != "" {
			c.SetText(sc.draft)
		}
		if len(sc.stashes) > 0 {
			c.SetStashes(sc.stashes)
		}
		snap := sc.snap
		env := Env{
			Chat: "c1", Snap: &snap, Width: 560, Ledger: sc.ledger, Focus: true,
			Branch: sc.branch, Commands: true, Queue: true, Steers: true, Join: true,
		}
		var ops op.Ops
		var cardH int
		for i := range 4 {
			ops.Reset()
			tNow := now.Add(time.Duration(i) * 300 * time.Millisecond)
			if sc.openMenu && i == 1 {
				c.which = &c.modelBtn
				c.snapMenu(tNow, true)
			}
			gtx := layout.Context{
				Ops: &ops, Now: tNow,
				Metric:      unit.Metric{PxPerDp: scale, PxPerSp: scale},
				Constraints: layout.Exact(size),
			}
			paint.Fill(gtx.Ops, th.Bg)
			yOff := 0
			if sc.openMenu {
				yOff = (sc.height - 150) * scale
			}
			o := op.Offset(image.Pt(0, yOff)).Push(gtx.Ops)
			gtx.Constraints.Min.Y = 0
			cardH = c.Layout(gtx, th, env).Size.Y
			o.Pop()
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
		}
		img := image.NewRGBA(image.Rectangle{Max: size})
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		win.Release()
		out := img.SubImage(image.Rect(0, 0, size.X, size.Y))
		if !sc.openMenu {
			out = img.SubImage(image.Rect(0, 0, size.X, min(size.Y, cardH+16*scale)))
		}
		f, err := os.Create(filepath.Join(dir, sc.name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, out); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}

// TestModelMenuShots renders the ENG-3916 two-column model menu states:
// closed, open on a Claude chat, open on a Codex chat ("No effort settings"),
// open with the permissions submenu, and open with stashed drafts in the footer,
// to $PITWALL_SHOTS or $PITWALL_TOOL_SHOTS.
func TestModelMenuShots(t *testing.T) {
	dir := cmp.Or(os.Getenv("PITWALL_SHOTS"), os.Getenv("PITWALL_TOOL_SHOTS"))
	if dir == "" {
		t.Skip("PITWALL_SHOTS and PITWALL_TOOL_SHOTS are not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	n := func(v int64) *int64 { return &v }
	opus, codexMdl, high := "claude-opus-5-5", "gpt-6.2-sol", "high"
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)

	type shotCase struct {
		name     string
		snap     session.Snapshot
		branch   string
		stashes  []Stash
		openMenu bool
		openSub  bool
		height   int
	}
	cases := []shotCase{
		{
			name: "model-menu-closed.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(120_000), MaxTokens: n(1_000_000)},
			},
			branch: "main",
			height: 150,
		},
		{
			name: "model-menu-claude.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(120_000), MaxTokens: n(1_000_000)},
			},
			branch:   "main",
			openMenu: true,
			height:   430,
		},
		{
			name: "model-menu-codex.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderCodex,
				Model: &codexMdl, PermissionMode: ModeDefault,
				Usage: &session.Usage{ContextTokens: n(400_000), MaxTokens: n(1_000_000)},
			},
			branch:   "main",
			openMenu: true,
			height:   430,
		},
		{
			name: "model-menu-permissions.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(120_000), MaxTokens: n(1_000_000)},
			},
			branch:   "main",
			openMenu: true,
			openSub:  true,
			height:   430,
		},
		{
			name: "model-menu-stash.png",
			snap: session.Snapshot{
				SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude,
				Model: &opus, Effort: &high, PermissionMode: ModeBypass,
				Usage: &session.Usage{ContextTokens: n(120_000), MaxTokens: n(1_000_000)},
			},
			branch:   "ch-fix-race",
			stashes:  []Stash{{Text: "Follow up on the websocket reconnect test", At: now.Add(-12 * time.Minute)}},
			openMenu: true,
			height:   430,
		},
	}

	const scale = 2
	th := theme.Dark()
	for _, sc := range cases {
		size := image.Pt(640*scale, sc.height*scale)
		win, err := headless.NewWindow(size.X, size.Y)
		if err != nil {
			t.Skip("no headless GPU:", err)
		}
		var c Composer
		if len(sc.stashes) > 0 {
			c.SetStashes(sc.stashes)
		}
		snap := sc.snap
		env := Env{
			Chat: "c1", Snap: &snap, Width: 560, Ledger: true, Focus: true,
			Branch: sc.branch, Commands: true, Queue: true, Steers: true, Join: true,
		}
		var ops op.Ops
		var cardH int
		for i := range 5 {
			ops.Reset()
			tNow := now.Add(time.Duration(i) * 300 * time.Millisecond)
			if sc.openMenu && i == 1 {
				c.openModelMenu(env, tNow)
				c.snapMenu(tNow, true)
			}
			if sc.openSub && i == 2 {
				c.modeSub = true
			}
			gtx := layout.Context{
				Ops: &ops, Now: tNow,
				Metric:      unit.Metric{PxPerDp: scale, PxPerSp: scale},
				Constraints: layout.Exact(size),
			}
			paint.Fill(gtx.Ops, th.Bg)
			yOff := 0
			if sc.openMenu {
				yOff = (sc.height - 140) * scale
			}
			o := op.Offset(image.Pt(0, yOff)).Push(gtx.Ops)
			gtx.Constraints.Min.Y = 0
			cardH = c.Layout(gtx, th, env).Size.Y
			o.Pop()
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
		}
		img := image.NewRGBA(image.Rectangle{Max: size})
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		win.Release()
		out := img.SubImage(image.Rect(0, 0, size.X, size.Y))
		if !sc.openMenu {
			out = img.SubImage(image.Rect(0, 0, size.X, min(size.Y, cardH+16*scale)))
		}
		f, err := os.Create(filepath.Join(dir, sc.name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, out); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}
