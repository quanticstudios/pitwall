package settings

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The seats list adds, reorders and removes presets as [council] seats,
// and the chair falls back to the first seat when it is cleared.
func TestCouncilSettingsSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(fleetPresets), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	p.s.Path = path
	loadFleetPage(t, p, path)
	for _, want := range [][]string{{"Quick", "Deep"}, {"Quick", "Deep", "Standard"}, moved([]string{"Quick", "Deep", "Standard"}, 2, -1), nil} {
		p.saveSeats(want)
		if p.err != "" {
			t.Fatal(p.err)
		}
		loadFleetPage(t, p, path)
		if len(p.probs) != 0 {
			t.Fatalf("seats %v: problems %v", want, p.probs)
		}
		if got := p.s.Council.Seats; !slices.Equal(got, want) {
			t.Fatalf("seats %v, want %v", got, want)
		}
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "seats") {
		t.Errorf("no seats keeps the key:\n%s", b)
	}
	p.saveSeats([]string{"Quick", "Deep", "Standard", "Quick", "Deep", "Standard"})
	if p.err == "" {
		t.Error("a sixth seat saved")
	}
	p.err = ""
	p.saveSeats([]string{"Quick", "Deep"})
	p.saveValue("council", "chair", `"Deep"`)
	loadFleetPage(t, p, path)
	if p.s.Council.Chair != "Deep" {
		t.Fatalf("chair %q", p.s.Council.Chair)
	}
	p.save("council", "chair", nil)
	loadFleetPage(t, p, path)
	if p.s.Council.Chair != "Quick" {
		t.Fatalf("a cleared chair is %q, want the first seat", p.s.Council.Chair)
	}
}

// A parliament setting saves, its default clears the key, and the rows past
// the switch show only while it is on.
func TestParliamentSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(fleetPresets), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	p.s.Path = path
	loadFleetPage(t, p, path)
	if n := len(p.parliamentRows()); n != 1 {
		t.Errorf("%d rows while off", n)
	}
	pick := func(key, cur string, opts []parliamentOption, i int) {
		t.Helper()
		p.pickParliament(key, cur, opts, i)
		if p.err != "" {
			t.Fatal(p.err)
		}
		loadFleetPage(t, p, path)
	}
	onOff := []parliamentOption{{value: "false"}, {value: "true"}}
	pick("enabled", "false", onOff, 1)
	pick("depth", "auto", []parliamentOption{{value: "auto"}, {value: "deep"}}, 1)
	if got := p.s.Parliament; !got.Enabled || got.Depth != "deep" || len(p.parliamentRows()) != 3 {
		t.Errorf("saved %+v", got)
	}
	pick("enabled", "true", onOff, 0)
	if b, _ := os.ReadFile(path); p.s.Parliament.Enabled || strings.Count(string(b), "enabled") != 1 { // [fleet]'s
		t.Errorf("off keeps the key:\n%s", b)
	}
}

// Reordering keeps the chair on the same seat, removing is blocked at two
// seats, and seatSubtitle omits extra CLI flags.
func TestCouncilSeatOpsAndSubtitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(fleetPresets), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	p.s.Path = path
	loadFleetPage(t, p, path)

	p.saveSeats([]string{"Deep", "Quick", "Standard"})
	loadFleetPage(t, p, path)
	// Chair is implicitly "Deep" (seat 0). Moving Quick up keeps Deep as chair.
	p.moveSeat(p.s.Council.Seats, p.s.Council.Chair, 1, -1)
	loadFleetPage(t, p, path)
	if !slices.Equal(p.s.Council.Seats, []string{"Quick", "Deep", "Standard"}) || p.s.Council.Chair != "Deep" {
		t.Fatalf("after moveSeat: seats=%v chair=%q; want [Quick Deep Standard], Deep", p.s.Council.Seats, p.s.Council.Chair)
	}

	// Removing the chair falls back to seat 0 (Quick) and clears the key.
	p.removeSeat(p.s.Council.Seats, p.s.Council.Chair, 1)
	loadFleetPage(t, p, path)
	if !slices.Equal(p.s.Council.Seats, []string{"Quick", "Standard"}) || p.s.Council.Chair != "Quick" {
		t.Fatalf("after removeSeat(chair): seats=%v chair=%q; want [Quick Standard], Quick", p.s.Council.Seats, p.s.Council.Chair)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "chair =") {
		t.Errorf("chair key not cleared when chair is first seat:\n%s", b)
	}

	// At two seats, removeSeat does nothing.
	p.removeSeat(p.s.Council.Seats, p.s.Council.Chair, 0)
	loadFleetPage(t, p, path)
	if len(p.s.Council.Seats) != 2 {
		t.Fatalf("removeSeat removed a seat below 2: %v", p.s.Council.Seats)
	}

	// seatSubtitle strips extra CLI flags.
	ps := config.AgentPreset{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus", "--effort", "xhigh", "--verbose", "--dangerously-skip-permissions"}}
	if got := seatSubtitle(ps); got != "Claude Code, opus, xhigh" {
		t.Errorf("seatSubtitle = %q, want %q", got, "Claude Code, opus, xhigh")
	}
}

// Add seat groups presets by agent, disables seated presets as "Seated",
// filters by query, and supports arrow keys, Enter and Esc.
func TestCouncilAddSeatPicker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := councilDemoPresets + "\n[council]\nseats = [\"Sage\", \"Sol\"]\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	var p Page
	p.Show(path)
	loadFleetPage(t, &p, path)
	p.cat = catCouncil
	p.th = theme.Dark()

	items, names := p.councilAddItems(p.s.Council.Seats, "")
	var headers []string
	seatedCount := 0
	for i, it := range items {
		if it.Header {
			headers = append(headers, it.Label)
			if names[i] != "" {
				t.Errorf("header %q mapped to preset name %q", it.Label, names[i])
			}
		}
		if it.Disabled {
			seatedCount++
			if it.Detail != "Seated" {
				t.Errorf("disabled item %q detail = %q, want Seated", it.Label, it.Detail)
			}
		}
	}
	if !slices.Equal(headers, []string{"Claude Code", "Codex", "Antigravity"}) {
		t.Fatalf("group headers = %v, want [Claude Code Codex Antigravity]", headers)
	}
	if seatedCount != 2 {
		t.Fatalf("seated disabled count = %d, want 2", seatedCount)
	}

	// Filtering to "atlas" keeps only the Antigravity group and Atlas.
	filtered, fNames := p.councilAddItems(p.s.Council.Seats, "atlas")
	if len(filtered) != 2 || !filtered[0].Header || filtered[0].Label != "Antigravity" || fNames[1] != "Atlas" {
		t.Fatalf("filtered(atlas) = %+v names=%v", filtered, fNames)
	}

	// Opening the Add seat dropdown and pressing Enter picks the first unseated preset.
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1100, 800)), Now: time.Now()}
		if p.Layout(gtx, theme.Dark(), p.s, p.probs) == Saved {
			loadFleetPage(t, &p, path)
		}
		r.Frame(&ops)
	}
	frame()
	p.dd = "pick:council.seats.add"
	p.ddFilter.SetText("atlas")
	p.ddKit.Open(time.Now())
	frame()
	frame()
	r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	frame()
	frame()
	if p.dd != "" {
		t.Fatalf("Add seat dropdown stayed open: %q", p.dd)
	}
	if !slices.Contains(p.s.Council.Seats, "Atlas") {
		t.Fatalf("Enter did not add Atlas: seats=%v", p.s.Council.Seats)
	}

	// Typing a query and pressing Enter in the same frame picks the filtered item.
	p.dd = "pick:council.seats.add"
	p.ddFilter.SetText("")
	p.ddKit.Open(time.Now())
	frame()
	frame()
	r.Queue(
		key.EditEvent{Text: "luna"},
		key.Event{Name: key.NameReturn, State: key.Press},
	)
	frame()
	if !slices.Contains(p.s.Council.Seats, "Luna") {
		t.Fatalf("same-frame edit+Enter did not add Luna: seats=%v", p.s.Council.Seats)
	}
}

// Unsupported agents (no read-only mode) are excluded from eligible seats,
// named limits match daemon's preset-aware check, and moveSeatTo preserves chair.
func TestCouncilEligibilityNamedLimitsAndMove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := councilDemoPresets + `
[[agents.preset]]
name = "Echo"
agent = "opencode"
args = ["--model", "sonnet"]

[council]
seats = ["Sage", "Echo", "Atlas"]
`
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	var p Page
	p.Show(path)
	loadFleetPage(t, &p, path)
	now := time.Now()
	p.Limits = []flow.Limit{
		{Provider: model.ProviderAntigravity, Name: "Gemini", Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 91, Resets: now.Add(time.Hour)}}},
	}
	infos := p.councilSeatInfos(p.s.Council, now)
	if !infos[0].eligible() {
		t.Fatalf("Sage should be eligible: %+v", infos[0])
	}
	if !infos[1].noReadOnly || infos[1].eligible() {
		t.Fatalf("Echo (opencode) should be noReadOnly and ineligible: %+v", infos[1])
	}
	if !infos[2].hasUse || infos[2].usePct != 91 || !infos[2].sitsOut || infos[2].eligible() {
		t.Fatalf("Atlas should match named Gemini limit 91%% and sit out: %+v", infos[2])
	}

	// moveSeatTo moves seat 2 to index 0 while keeping chair on Sage.
	p.moveSeatTo(p.s.Council.Seats, p.s.Council.Chair, 2, 0)
	loadFleetPage(t, &p, path)
	if !slices.Equal(p.s.Council.Seats, []string{"Atlas", "Sage", "Echo"}) || p.s.Council.Chair != "Sage" {
		t.Fatalf("after moveSeatTo(2,0): seats=%v chair=%q", p.s.Council.Seats, p.s.Council.Chair)
	}
}

const councilDemoPresets = `[[agents.preset]]
name = "Sage"
agent = "claude"
args = ["--model", "opus", "--effort", "high", "--verbose"]

[[agents.preset]]
name = "Quill"
agent = "claude"
args = ["--model", "sonnet", "--effort", "medium"]

[[agents.preset]]
name = "Sol"
agent = "codex"
args = ["-m", "gpt-5.4", "-c", "model_reasoning_effort=high"]

[[agents.preset]]
name = "Luna"
agent = "codex"
args = ["-m", "gpt-5.4-mini", "-c", "model_reasoning_effort=medium"]

[[agents.preset]]
name = "Atlas"
agent = "agy"
args = ["--model", "gemini-2.5-pro", "--effort", "high"]
`

// TestCouncilSettingsShots renders Settings, Council in dark and light (plus
// open Add seat, open Chair, and low-seat warning states) to $PITWALL_RENDER_DIR.
func TestCouncilSettingsShots(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	now := time.Now()
	defaultLimits := []flow.Limit{
		{Provider: model.ProviderClaude, Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 41}}},
		{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 58}}},
		{Provider: model.ProviderAntigravity, Name: "Gemini", Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 91}}},
	}
	warnLimits := []flow.Limit{
		{Provider: model.ProviderClaude, Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 41}}},
		{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 88}}},
		{Provider: model.ProviderAntigravity, Name: "Gemini", Seen: now, Windows: []flow.Window{{Minutes: 10080, Used: 91}}},
	}

	shots := []struct {
		file   string
		theme  string
		extra  string
		limits []flow.Limit
		openDD string
		height int
	}{
		{file: "settings-council-dark.png", theme: "aide-dark", limits: defaultLimits, height: 1500},
		{file: "settings-council-light.png", theme: "aide-light", limits: defaultLimits, height: 1500},
		{file: "settings-council-full-dark.png", theme: "aide-dark", limits: defaultLimits, height: 1760},
		{file: "settings-council-full-light.png", theme: "aide-light", limits: defaultLimits, height: 1760},
		{file: "settings-council-add-dark.png", theme: "aide-dark", limits: defaultLimits, openDD: "pick:council.seats.add", height: 1760},
		{file: "settings-council-chair-dark.png", theme: "aide-dark", limits: defaultLimits, openDD: "pick:council.chair", height: 1760},
		{file: "settings-council-warn-dark.png", theme: "aide-dark", limits: warnLimits, height: 1500},
		{file: "settings-council-parliament-dark.png", theme: "aide-dark", extra: "\n[parliament]\nenabled = true\n", limits: defaultLimits, height: 2300},
		{file: "settings-council-off-dark.png", theme: "aide-dark", extra: "rounds = 1\nsend_verdict = false\nsit_out_at = 0\n", limits: defaultLimits, height: 1760},
	}

	for _, tc := range shots {
		path := filepath.Join(t.TempDir(), "config.toml")
		councilCfg := tc.extra
		if councilCfg == "" {
			councilCfg = "rounds = 2\n"
		}
		cfg := "[theme]\nname = \"" + tc.theme + "\"\n\n" + councilDemoPresets + "\n[council]\nseats = [\"Sage\", \"Sol\", \"Atlas\"]\n" + councilCfg
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		var p Page
		p.Show(path)
		loadFleetPage(t, &p, path)
		p.Limits = tc.limits
		p.cat = catCouncil
		th, err := theme.New(p.s.Theme, p.s.Font)
		if err != nil {
			t.Fatal(err)
		}
		p.th = th
		sz := image.Pt(2200, tc.height)
		w, err := headless.NewWindow(sz.X, sz.Y)
		if err != nil {
			t.Skip("no headless GPU:", err)
		}
		var r input.Router
		var ops op.Ops
		for frame := range 4 {
			if frame == 2 && tc.openDD != "" {
				p.dd = tc.openDD
				p.ddKit.Open(now)
			}
			ops.Reset()
			gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}, Constraints: gl.Exact(sz), Now: now}
			p.Layout(gtx, th, p.s, p.probs)
			r.Frame(&ops)
			if err := w.Frame(&ops); err != nil {
				t.Fatal(err)
			}
		}
		img := image.NewRGBA(image.Rectangle{Max: sz})
		if err := w.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		w.Release()
		f, err := os.Create(filepath.Join(dir, tc.file))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}
