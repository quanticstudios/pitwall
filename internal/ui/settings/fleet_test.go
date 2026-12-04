package settings

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/clipboard"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/transfer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/timelog"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const fleetPresets = `[[agents.preset]]
name = "Quick"
agent = "codex"
args = ["-m", "gpt-x", "-c", "model_reasoning_effort=low"]

[[agents.preset]]
name = "Standard"
agent = "claude"
args = ["--model", "sonnet", "--effort", "high"]

[[agents.preset]]
name = "Deep"
agent = "claude"
args = ["--model", "opus", "--effort", "xhigh"]

[fleet]
enabled = true

[fleet.small]
preset = "Quick"
fallbacks = ["Standard"]
`

// fleetPage loads cfg into a page as the window would, problems included.
func loadFleetPage(t *testing.T, p *Page, path string) {
	t.Helper()
	s, probs := config.LoadFile(path)
	p.s, p.probs = s, nil
	for _, pr := range probs {
		p.probs = append(p.probs, pr.String())
	}
}

func smallLane(t *testing.T, p *Page) []string {
	t.Helper()
	return p.s.Fleet.Lanes[0].Listed
}

// The lane editor adds, reorders and removes presets, and each change
// reads back from config.toml as the list it wrote.
func TestFleetLaneEditing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(fleetPresets), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	p.s.Path = path
	loadFleetPage(t, p, path)
	steps := []struct {
		name string
		edit func([]string) []string
		want []string
	}{
		{"add", func(l []string) []string { return append(l, "Deep") }, []string{"Quick", "Standard", "Deep"}},
		{"up", func(l []string) []string { return moved(l, 2, -1) }, []string{"Quick", "Deep", "Standard"}},
		{"first up stays", func(l []string) []string { return moved(l, 0, -1) }, []string{"Quick", "Deep", "Standard"}},
		{"down to the top", func(l []string) []string { return moved(moved(l, 0, 1), 1, 1) }, []string{"Deep", "Standard", "Quick"}},
		{"last down stays", func(l []string) []string { return moved(l, 2, 1) }, []string{"Deep", "Standard", "Quick"}},
		{"remove first", func(l []string) []string { return slices.Delete(slices.Clone(l), 0, 1) }, []string{"Standard", "Quick"}},
		{"remove to one", func(l []string) []string { return l[:1] }, []string{"Standard"}},
		{"remove all", func([]string) []string { return nil }, nil},
	}
	for _, st := range steps {
		p.saveLane("fleet.small", st.edit(smallLane(t, p)))
		if p.err != "" {
			t.Fatalf("%s: %s", st.name, p.err)
		}
		loadFleetPage(t, p, path)
		if len(p.probs) != 0 {
			t.Fatalf("%s: problems %v", st.name, p.probs)
		}
		if got := smallLane(t, p); !slices.Equal(got, st.want) {
			t.Fatalf("%s: lane %v, want %v", st.name, got, st.want)
		}
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "fallbacks") || strings.Contains(string(b), `preset = "`) {
		t.Errorf("an empty lane keeps keys:\n%s", b)
	}
}

// Renaming a preset renames it in every lane list; deleting it drops it,
// and only a lane it was the last preset of goes off.
func TestFleetPresetRenameDeleteLanes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := fleetPresets + "\n[fleet.big]\npreset = \"Standard\"\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	p.s.Path = path
	loadFleetPage(t, p, path)
	ps, _ := p.s.FindPreset("Standard")
	p.editPreset(&ps)
	p.pr.name.SetText("Careful")
	p.savePreset()
	loadFleetPage(t, p, path)
	big, _ := p.s.Fleet.Lane("big")
	if got := smallLane(t, p); p.pr.open || len(p.probs) != 0 || !slices.Equal(got, []string{"Quick", "Careful"}) || big.Preset != "Careful" {
		t.Fatalf("rename: small %v, big %+v, problems %v, editor error %q", got, big, p.probs, p.pr.err)
	}
	ps, _ = p.s.FindPreset("Careful")
	p.editPreset(&ps)
	p.deletePreset()
	loadFleetPage(t, p, path)
	if got := smallLane(t, p); len(p.probs) != 0 || !slices.Equal(got, []string{"Quick"}) || !strings.Contains(p.pr.note, "big lane is off") {
		t.Fatalf("delete: small %v, note %q, problems %v", got, p.pr.note, p.probs)
	}
}

func TestFleetPresetReferencesOnDisk(t *testing.T) {
	const tables = "[fleet.small]\npreset = \"Quick\"\nfallbacks = [\"Standard\"]\n"
	for _, tc := range []struct {
		name, before, after, rename string
		want                        []string
	}{
		{"delete dotted primary", "small.preset = 'Standard'\n", "", "", nil},
		{"rename with new fallback on disk", tables, strings.Replace(tables, `["Standard"]`, `["Standard", "Deep"]`, 1), "Careful", []string{"Quick", "Careful", "Deep"}},
		{"rename inline references", `small = { preset = "Standard", fallbacks = ["Standard", "Deep", "Standard"], timebox = 40 }` + "\n", "", "Careful", []string{"Careful", "Careful", "Deep", "Careful"}},
		{"delete inline primary and fallback", `small = { preset = "Standard", fallbacks = ["Standard", "Deep"] }` + "\n", "", "", []string{"Deep"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			write := func(lane string) {
				t.Helper()
				cfg := strings.TrimSuffix(fleetPresets, tables) + lane
				if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(tc.before)
			p := &Page{}
			loadFleetPage(t, p, path)
			ps, _ := p.s.FindPreset("Standard")
			p.editPreset(&ps)
			if tc.after != "" {
				write(tc.after)
			}
			if tc.rename != "" {
				p.pr.name.SetText(tc.rename)
				p.savePreset()
			} else {
				p.deletePreset()
			}
			loadFleetPage(t, p, path)
			if got := smallLane(t, p); p.pr.open || p.result != Saved || !slices.Equal(got, tc.want) {
				t.Fatalf("lane %q, want %q, editor open %v, error %q", got, tc.want, p.pr.open, p.pr.err)
			}
			if _, ok := p.s.FindPreset("Standard"); ok {
				t.Fatal("Standard remains defined")
			}
		})
	}
}

func TestFleetDeleteDuplicatedPrimary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := strings.Replace(fleetPresets, `["Standard"]`, `["Quick", "Standard"]`, 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	loadFleetPage(t, p, path)
	ps, _ := p.s.FindPreset("Quick")
	p.editPreset(&ps)
	p.deletePreset()
	loadFleetPage(t, p, path)
	if l, ok := p.s.Fleet.Lane("small"); p.pr.open || !ok || l.Preset != "Standard" || len(l.Fallbacks) != 0 {
		t.Fatalf("lane %+v, enabled %v, editor error %q", l, ok, p.pr.err)
	}
}

func TestFleetRemoveFallbackWithoutPrimary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := strings.Replace(fleetPresets, `preset = "Quick"`+"\n"+`fallbacks = ["Standard"]`, `fallbacks = ["Standard", "Deep"]`, 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	loadFleetPage(t, p, path)
	d := &uiDriver{t: t, p: p, size: image.Pt(351, 360), w: func() gl.Widget { return fleetControl(t, p, "Small lane") }}
	d.click("fleet.small:rm:1")
	loadFleetPage(t, p, path)
	if got := smallLane(t, p); p.err != "" || !slices.Equal(got, []string{"Standard"}) {
		t.Fatalf("lane %q, error %q", got, p.err)
	}
	b, err := os.ReadFile(path)
	if _, on := p.s.Fleet.Lane("small"); err != nil || on || !strings.Contains(string(b), `fallbacks = ["Standard"]`) {
		t.Fatalf("lane enabled %v, error %v, config:\n%s", on, err, b)
	}
}

// A rename whose lane edit cannot be written changes neither the preset
// nor the lanes, and the editor stays open with the error.
func TestFleetPresetRenameWriteFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := strings.Replace(fleetPresets, `preset = "Quick"`+"\n"+`fallbacks = ["Standard"]`, `preset = "Standard"`+"\n"+`fallbacks = ["Standard", 2]`, 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	p.s.Path = path
	loadFleetPage(t, p, path)
	if got := smallLane(t, p); !slices.Equal(got, []string{"Standard"}) {
		t.Fatalf("setup: lane %v, problems %v", got, p.probs)
	}
	ps, _ := p.s.FindPreset("Standard")
	p.editPreset(&ps)
	p.pr.name.SetText("Careful")
	p.savePreset()
	if !p.pr.open || !strings.Contains(p.pr.err, "fleet.small.fallbacks") || p.result == Saved {
		t.Fatalf("editor open %v, error %q, result %v", p.pr.open, p.pr.err, p.result)
	}
	if b, _ := os.ReadFile(path); string(b) != cfg {
		t.Fatalf("config changed:\n%s", b)
	}
}

// A lane naming a preset that is gone lists it in place, marked, with a
// remove button even when no preset is left; editing another entry keeps
// it, while routing uses only the presets that exist.
func TestFleetLaneMissingPreset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := "[fleet]\nenabled = true\n\n[fleet.small]\npreset = \"Gone\"\nfallbacks = [\"Deep\", \"Lost\"]\n"
	if err := os.WriteFile(path, []byte(fleetPresets[:strings.Index(fleetPresets, "[fleet]")]+cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	p.s.Path = path
	loadFleetPage(t, p, path)
	if got := smallLane(t, p); !slices.Equal(got, []string{"Gone", "Deep", "Lost"}) {
		t.Fatalf("listed %v", got)
	}
	if l := p.s.Fleet.Lanes[0]; l.Preset != "" || !slices.Equal(l.Fallbacks, []string{"Deep"}) {
		t.Fatalf("routing lane %+v", l)
	}
	p.saveLane("fleet.small", moved(smallLane(t, p), 1, 1)) // Deep down past Lost
	loadFleetPage(t, p, path)
	if got := smallLane(t, p); !slices.Equal(got, []string{"Gone", "Lost", "Deep"}) {
		t.Fatalf("after a move %v", got)
	}

	// No presets at all: the missing names still get their buttons.
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	loadFleetPage(t, p, path)
	var ops op.Ops
	p.laneEditor("fleet.small", smallLane(t, p))(gl.Context{Ops: &ops, Constraints: gl.Exact(image.Pt(600, 400)), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}})
	for i := range 3 {
		if p.clicks[fmt.Sprint("fleet.small:rm:", i)] == nil {
			t.Errorf("no remove button for entry %d", i)
		}
	}
}

// uiDriver lays out a widget through a router, as the window does, and
// clicks the page's buttons from the keyboard.
type uiDriver struct {
	t    *testing.T
	p    *Page
	r    input.Router
	ops  op.Ops
	size image.Point
	w    func() gl.Widget // the widget, rebuilt each frame from the page
}

func (d *uiDriver) frame(before ...func(gl.Context)) {
	d.ops.Reset()
	gtx := gl.Context{Ops: &d.ops, Source: d.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(d.size), Now: time.Now()}
	for _, f := range before {
		f(gtx)
	}
	d.w()(gtx)
	d.r.Frame(&d.ops)
}

// click focuses the button id and presses Return on it.
func (d *uiDriver) click(id string) {
	d.t.Helper()
	d.frame()
	c := d.p.clicks[id]
	if c == nil {
		d.t.Fatalf("no button %q", id)
	}
	d.frame(func(gtx gl.Context) { gtx.Execute(key.FocusCmd{Tag: c}) })
	d.frame()
	d.r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	d.frame()
	d.r.Queue(key.Event{Name: key.NameReturn, State: key.Release})
	d.frame()
}

// A preset named as the Add preset prompt is added like any other.
func TestFleetAddPresetNamedAsPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := strings.Replace(fleetPresets, `name = "Deep"`, `name = "Add preset"`, 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	p.s.Path = path
	loadFleetPage(t, p, path)
	d := &uiDriver{t: t, p: p, size: image.Pt(700, 500), w: func() gl.Widget { return p.laneEditor("fleet.small", smallLane(t, p)) }}
	d.click("dd:pick:fleet.small.add")
	if p.dd != "pick:fleet.small.add" {
		t.Fatalf("the menu did not open: dd %q", p.dd)
	}
	d.click("pick:fleet.small.add:Add preset")
	if p.err != "" {
		t.Fatal(p.err)
	}
	loadFleetPage(t, p, path)
	if got := smallLane(t, p); !slices.Equal(got, []string{"Quick", "Standard", "Add preset"}) {
		t.Fatalf("lane %v, dd %q", got, p.dd)
	}
}

// fleetControl is the control of the Fleet row labeled label.
func fleetControl(t *testing.T, p *Page, label string) gl.Widget {
	t.Helper()
	for _, sec := range p.fleet() {
		for _, r := range sec.rows {
			if r.label == label {
				return r.control
			}
		}
	}
	t.Fatalf("no Fleet row %q", label)
	return nil
}

// The routing dropdown, the threshold and the caps save through their
// controls: a cap above 64 steps up, a typed threshold off the 5 point
// steps sticks, a value out of range is refused, and reset removes the
// key. Comments and other keys stay.
func TestFleetControlsSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := fleetPresets + "\n# my caps\n[fleet.concurrency]\nclaude = 80 # many\ncodex = 2\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	p.s.Path = path
	loadFleetPage(t, p, path)
	label := "Claude"
	d := &uiDriver{t: t, p: p, size: image.Pt(700, 300), w: func() gl.Widget { return fleetControl(t, p, label) }}
	reload := func() {
		t.Helper()
		if p.err != "" {
			t.Fatal(p.err)
		}
		loadFleetPage(t, p, path)
	}

	d.click("fleet.concurrency.claude+")
	reload()
	if got := p.s.Fleet.Concurrency[model.ProviderClaude]; got != 81 {
		t.Fatalf("claude cap after plus %d", got)
	}

	label = "Limit threshold"
	typeNum := func(id, v string) {
		t.Helper()
		d.frame()
		f := p.fl.nums[id]
		d.frame(func(gtx gl.Context) { gtx.Execute(key.FocusCmd{Tag: &f.e}) })
		f.e.SetText(v)
		d.frame()
		d.r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
		d.frame()
		d.r.Queue(key.Event{Name: key.NameReturn, State: key.Release})
		d.frame()
	}
	typeNum("fleet.limit_fallback_at", "87.125")
	reload()
	if got := p.s.Fleet.LimitFallbackAt; got != 87.125 {
		t.Fatalf("typed threshold %g", got)
	}
	typeNum("fleet.limit_fallback_at", "120")
	if p.err == "" {
		t.Fatal("a threshold of 120 saved")
	}
	p.err = ""
	reload()
	if got := p.s.Fleet.LimitFallbackAt; got != 87.125 {
		t.Fatalf("threshold after 120 %g", got)
	}

	label = "Codex"
	d.click("fleet.concurrency.codexreset")
	reload()
	if _, ok := p.s.Fleet.Concurrency[model.ProviderCodex]; ok {
		t.Fatalf("codex cap after reset %v", p.s.Fleet.Concurrency)
	}

	label = "Routing"
	d.click("dd:pick:fleet.routing")
	d.click("pick:fleet.routing:auto")
	reload()
	if p.s.Fleet.Routing != config.RoutingAuto {
		t.Fatalf("routing %q", p.s.Fleet.Routing)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{"# my caps", "claude = 81 # many", "limit_fallback_at = 87.125", `routing = "auto"`, "enabled = true"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("config lacks %q:\n%s", want, b)
		}
	}
}

func TestFleetCapStepsAboveFloatPrecision(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("the config caps worker counts at the platform int range")
	}
	p, d, path := fleetCapDriver(t, "9007199254740994")
	d.click("fleet.concurrency.claude+")
	loadFleetPage(t, p, path)
	if got := p.s.Fleet.Concurrency[model.ProviderClaude]; int64(got) <= 9007199254740994 {
		t.Fatalf("plus changed 9007199254740994 to %d", got)
	}
}

func TestFleetCapEnterAfterMouseStep(t *testing.T) {
	p, d, path := fleetCapDriver(t, "80")
	e := &p.fl.nums["fleet.concurrency.claude"].e
	d.frame(func(gtx gl.Context) { gtx.Execute(key.FocusCmd{Tag: e}) })
	d.frame()
	click := func(id string) {
		t.Helper()
		tr, ok := d.r.Source().Transform(p.clicks["fleet.concurrency.claude"+id])
		if !ok {
			t.Fatalf("button %q has no pointer area", id)
		}
		at := tr.Transform(f32.Pt(8, 8))
		d.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at})
		d.frame()
		loadFleetPage(t, p, path)
	}
	click("+")
	if got := p.s.Fleet.Concurrency[model.ProviderClaude]; got != 81 || !d.r.Source().Focused(e) {
		t.Fatalf("after plus: cap %d, field focused %v", got, d.r.Source().Focused(e))
	}
	d.frame()
	d.r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	d.frame()
	loadFleetPage(t, p, path)
	if got := p.s.Fleet.Concurrency[model.ProviderClaude]; got != 81 || e.Text() != "81" {
		t.Fatalf("after Enter: cap %d, field %q", got, e.Text())
	}
	for _, step := range []struct {
		button, field string
		cap           int
	}{{"-", "80", 80}, {"reset", "0", 0}} {
		d.frame()
		click(step.button)
		if got := p.s.Fleet.Concurrency[model.ProviderClaude]; got != step.cap || e.Text() != step.field || !d.r.Source().Focused(e) {
			t.Fatalf("after %s: cap %d, field %q, focused %v", step.button, got, e.Text(), d.r.Source().Focused(e))
		}
	}
}

func TestFleetCapRejectsNegativePaste(t *testing.T) {
	p, d, path := fleetCapDriver(t, "80")
	e := &p.fl.nums["fleet.concurrency.claude"].e
	d.frame(func(gtx gl.Context) { gtx.Execute(key.FocusCmd{Tag: e}) })
	d.frame()
	e.SetCaret(0, e.Len())
	d.frame(func(gtx gl.Context) { gtx.Execute(clipboard.ReadCmd{Tag: e}) })
	d.r.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader("-5")) }})
	d.frame()
	d.r.Queue(key.Event{Name: key.NameReturn, State: key.Press})
	d.frame()
	loadFleetPage(t, p, path)
	if got := p.s.Fleet.Concurrency[model.ProviderClaude]; got != 80 || p.err == "" {
		t.Fatalf("after pasting -5: cap %d, error %q", got, p.err)
	}
}

func fleetCapDriver(t *testing.T, cap string) (*Page, *uiDriver, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(fleetPresets+"\n[fleet.concurrency]\nclaude = "+cap+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	loadFleetPage(t, p, path)
	d := &uiDriver{t: t, p: p, size: image.Pt(700, 300), w: func() gl.Widget { return fleetControl(t, p, "Claude") }}
	d.frame()
	return p, d, path
}

// Escalate repeat red is a dropdown whose description names Respawn's
// whole ladder.
func TestFleetEscalateDropdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(fleetPresets), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	p.s.Path = path
	loadFleetPage(t, p, path)
	d := &uiDriver{t: t, p: p, size: image.Pt(700, 300), w: func() gl.Widget { return fleetControl(t, p, "Escalate repeat red") }}
	d.click("dd:pick:fleet.escalate")
	d.click("pick:fleet.escalate:respawn")
	loadFleetPage(t, p, path)
	if p.err != "" || p.s.Fleet.Escalate != "respawn" {
		t.Fatalf("escalate %q, error %q", p.s.Fleet.Escalate, p.err)
	}
	for _, want := range []string{"next preset in the worker's lane", "big lane's first preset", "same preset again", "once per task"} {
		if !strings.Contains(escalateDesc, want) {
			t.Errorf("description lacks %q", want)
		}
	}
}

// An Add preset menu of 14 presets opened near the foot of a 360 dp
// high page stays on the page and scrolls instead of running past it.
func TestDropdownStaysOnPage(t *testing.T) {
	var cfg strings.Builder
	for i := range 14 {
		fmt.Fprintf(&cfg, "[[agents.preset]]\nname = \"Preset %02d\"\nagent = \"claude\"\n\n", i)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(cfg.String()+"[fleet]\nenabled = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	p.s.Path = path
	loadFleetPage(t, p, path)
	page := image.Pt(351, 360)
	at := image.Pt(20, 300) // the editor's place on the page
	d := &uiDriver{t: t, p: p, size: page}
	d.w = func() gl.Widget {
		return func(gtx gl.Context) gl.Dimensions {
			p.ddAt.page = page
			o := op.Offset(at).Push(gtx.Ops)
			g := gtx
			g.Constraints = gl.Constraints{Max: page.Sub(at)}
			p.laneEditor("fleet.small", nil)(g)
			o.Pop()
			p.ddAt.layer(gtx)
			return gl.Dimensions{Size: page}
		}
	}
	t.Run("keyboard without pointer movement", func(t *testing.T) {
		keyboard := &uiDriver{t: t, p: p, size: page, w: d.w}
		defer func() { p.dd = "" }()
		keyboard.click("dd:pick:fleet.small.add")
		r, bounds := p.ddKit.Rect(), p.ddKit.Bounds
		if p.dd == "" || !r.In(bounds) || r.Dy() >= 14*30 || r.Max.Y > 0 {
			t.Fatalf("keyboard menu %v, open %q, want a bounded list above the trigger in %v", r, p.dd, bounds)
		}
	})
	d.frame()
	// The trigger sits under the "Off" line: press down the editor until
	// a press lands on it.
	for y := at.Y; y < page.Y && p.dd == ""; y += 4 {
		pos := f32.Pt(float32(at.X+20), float32(y))
		d.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pos})
		d.frame()
		d.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pos})
		d.frame()
		d.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos})
		d.frame()
	}
	d.frame()
	if p.dd != "pick:fleet.small.add" {
		t.Fatalf("the menu did not open")
	}
	origin := p.ddKit.Bounds.Min.Mul(-1)
	r := p.ddKit.Rect().Add(origin)
	if !r.In(image.Rectangle{Max: page}) {
		t.Fatalf("panel %v leaves the page %v", r, page)
	}
	if r.Dy() >= 14*30 {
		t.Fatalf("panel %v holds all 14 presets without scrolling", r)
	}
	if origin.Y < at.Y {
		t.Fatalf("trigger origin %v above the editor at %v", origin, at)
	}
}

// At the narrowest window with the sidebar open, a lane's long preset
// name gives way to its buttons: remove stays at the line's right edge.
func TestFleetLaneNarrowLongName(t *testing.T) {
	long := "A preset with a very long name that runs past a narrow page"
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := strings.Replace(fleetPresets, `name = "Quick"`, "name = \""+long+"\"", 1)
	cfg = strings.Replace(cfg, `preset = "Quick"`, "preset = \""+long+"\"", 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	p.s.Path = path
	loadFleetPage(t, p, path)
	w := 300 // what a 640 dp window leaves the lane editor beside the sidebar
	d := &uiDriver{t: t, p: p, size: image.Pt(w, 200), w: func() gl.Widget { return p.laneEditor("fleet.small", smallLane(t, p)) }}
	d.frame()
	pos := f32.Pt(float32(w-14), 14) // the middle of the first line's last button
	d.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pos})
	d.frame()
	d.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos})
	d.frame()
	loadFleetPage(t, p, path)
	if got := smallLane(t, p); !slices.Equal(got, []string{"Standard"}) {
		t.Fatalf("lane after pressing remove at the right edge: %v", got)
	}
}

// A cap under a name Settings does not show, and a bad escalation, show
// on the Fleet page next to where they belong.
func TestFleetUnknownCapAndEscalation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := strings.Replace(fleetPresets, "enabled = true\n", "enabled = true\nescalate = \"loud\"\n", 1) + "\n[fleet.concurrency]\nantigravity = 2\nclaude = 1\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{th: theme.Dark()}
	loadFleetPage(t, p, path)
	var other, escalate bool
	for _, sec := range p.fleet() {
		for _, r := range sec.rows {
			switch {
			case sec.title == "Concurrency" && r.label == "Other keys":
				other = r.below != nil
			case r.label == "Escalate repeat red":
				escalate = r.below != nil
			}
		}
	}
	if !other || !escalate {
		t.Errorf("unknown cap shown %v, escalation shown %v; problems %v", other, escalate, p.probs)
	}
}

// A bad threshold, cap or routing shows under its own row and no other.
func TestFleetProblemsInline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := strings.Replace(fleetPresets, "enabled = true\n", "enabled = true\nrouting = \"fastest\"\nlimit_fallback_at = 0\n", 1) +
		"fallbacks = [\"Nope\"]\n\n[fleet.concurrency]\npi = 1.5\nclaude = 2\n"
	cfg = strings.Replace(cfg, "fallbacks = [\"Standard\"]\n", "", 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	loadFleetPage(t, p, path)
	for _, k := range []string{"fleet.routing", "fleet.limit_fallback_at", "fleet.concurrency.pi", "fleet.small.fallbacks"} {
		if p.problemsAt(k) == nil {
			t.Errorf("%s: no inline problem in %v", k, p.probs)
		}
	}
	for _, k := range []string{"fleet.concurrency.claude", "fleet.concurrency.p", "fleet.small.preset", "fleet.normal.fallbacks"} {
		if p.problemsAt(k) != nil {
			t.Errorf("%s: shows a problem it does not have", k)
		}
	}
	if p.problemsUnder("fleet.concurrency", []string{"claude", "pi"}) != nil {
		t.Error("known cap keys show as unknown")
	}
	if f := p.s.Fleet; f.LimitFallbackAt != config.DefaultLimitFallbackAt || f.Concurrency[model.ProviderClaude] != 2 || f.Routing != config.RoutingStatic {
		t.Errorf("resolved %+v", f)
	}
}

func writeTiming(t *testing.T, path string, evs ...timelog.Event) {
	t.Helper()
	var b strings.Builder
	for _, e := range evs {
		e.V = timelog.Version
		j, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(j, '\n'))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fleetEvents are a repo's 30 days: Quick merged first try in 20m, Deep
// bounced CI twice on one head and once on another, was respawned, and
// opened its PR in 1h 30m.
func fleetEvents(repo string, now time.Time) []timelog.Event {
	day := 24 * time.Hour
	at := func(d time.Duration) time.Time { return now.Add(-d) }
	return []timelog.Event{
		{T: at(40 * day), Kind: timelog.Turn, Tab: "old"},
		{T: at(3 * day), Kind: timelog.PR, Repo: repo, Task: "t1", Tab: "a", Preset: "Quick", Start: at(3*day + 20*time.Minute)},
		{T: at(2 * day), Kind: timelog.Merged, Repo: repo, Task: "t1", Tab: "a", Preset: "Quick", FirstTry: true},
		{T: at(2 * day), Kind: timelog.PR, Repo: repo, Task: "t2", Tab: "b", Preset: "Deep", Start: at(2*day + 90*time.Minute)},
		{T: at(day), Kind: timelog.Checks, CI: "fail", Head: "h1", Repo: repo, Task: "t2", Tab: "b", Preset: "Deep"},
		{T: at(day), Kind: timelog.Checks, CI: "fail", Head: "h1", Repo: repo, Task: "t2", Tab: "b", Preset: "Deep"},
		{T: at(day), Kind: timelog.Checks, CI: "fail", Head: "h2", Repo: repo, Task: "t2", Tab: "b", Preset: "Deep"},
		{T: at(day), Kind: timelog.Respawn, Repo: repo, Task: "t2", Tab: "b", Preset: "Standard", PrevPreset: "Deep"},
		{T: at(day), Kind: timelog.PR, Repo: "/elsewhere", Task: "t9", Tab: "z", Preset: "Quick", Start: at(day + time.Minute)},
	}
}

// waitOutcomes lays the table out until the background read lands.
func waitOutcomes(t *testing.T, p *Page) *timelog.FleetSummary {
	t.Helper()
	var ops op.Ops
	for range 200 {
		ops.Reset()
		p.outcomes(gl.Context{Ops: &ops, Constraints: gl.Exact(image.Pt(800, 600)), Now: time.Now()})
		p.fl.mu.Lock()
		sum := p.fl.sum
		p.fl.mu.Unlock()
		if sum != nil {
			return sum
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("outcomes never read")
	return nil
}

// The table has a line per preset with its counts, says when the log no
// longer covers the 30 days, and says when the repo has none.
func TestFleetOutcomesTable(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	now := time.Now()
	p := &Page{th: theme.Dark(), Repo: repo}
	p.fl.path = filepath.Join(dir, "timing.jsonl")
	writeTiming(t, p.fl.path, fleetEvents(repo, now)...)

	sum := waitOutcomes(t, p)
	var got [][5]string
	for _, o := range sum.Presets {
		got = append(got, outcomeCells(o))
	}
	want := [][5]string{
		{"Deep", "0", "2", "1", "1h 30m"},
		{"Quick", "1", "0", "0", "20m"},
	}
	if !slices.Equal(got, want) || partialNote(*sum) != "" {
		t.Errorf("full window: %v, note %q", got, partialNote(*sum))
	}

	// The log rotated: its oldest line is 3 days old.
	writeTiming(t, p.fl.path, fleetEvents(repo, now)[1:]...)
	p.fl.read = false
	if sum = waitOutcomes(t, p); !sum.Partial || !strings.Contains(partialNote(*sum), "reaches back only to "+now.Add(-72*time.Hour).Format("Jan 2")) {
		t.Errorf("partial: %+v, note %q", sum, partialNote(*sum))
	}

	// Another repo, with no outcomes in this one.
	p.Repo = filepath.Join(dir, "other")
	if sum = waitOutcomes(t, p); len(sum.Presets) != 0 {
		t.Errorf("empty: %+v", sum)
	}

	// Only lines from before fleet outcomes: no history, not an empty month.
	legacy, _ := json.Marshal(timelog.Event{V: 2, T: now.Add(-time.Hour), Kind: timelog.Turn, Tab: "a"})
	if err := os.WriteFile(p.fl.path, append(legacy, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	p.Repo, p.fl.read = repo, false
	if sum = waitOutcomes(t, p); partialNote(*sum) != outcomesNone {
		t.Errorf("legacy-only log: %+v, note %q", sum, partialNote(*sum))
	}

	for d, want := range map[time.Duration]string{20 * time.Second: "under 1m", 42 * time.Minute: "42m", 2 * time.Hour: "2h", 185 * time.Minute: "3h 5m"} {
		if got := fmtSpan(d); got != want {
			t.Errorf("fmtSpan(%s) = %q, want %q", d, got, want)
		}
	}
}

func TestFleetAgentOutcomesTable(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	now := time.Now()
	p := &Page{th: theme.Dark(), Repo: repo}
	p.fl.path = filepath.Join(dir, "timing.jsonl")
	writeTiming(t, p.fl.path,
		timelog.Event{V: 3, T: now.Add(-31 * 24 * time.Hour), Kind: timelog.Turn},
		timelog.Event{V: 3, T: now.Add(-2 * time.Hour), Kind: timelog.Spawn, Repo: repo, Task: "t1", Tab: "w1", Attempt: 1, AgentName: "designer", Preset: "Deep", ModelName: "opus"},
		timelog.Event{V: 3, T: now.Add(-90 * time.Minute), Kind: timelog.PR, Repo: repo, Task: "t1", Tab: "w1", Attempt: 1, AgentName: "designer", Preset: "Deep", ModelName: "opus", Start: now.Add(-2 * time.Hour)},
		timelog.Event{V: 3, T: now.Add(-80 * time.Minute), Kind: timelog.Merged, Repo: repo, Task: "t1", Tab: "w1", Attempt: 1, AgentName: "designer", Preset: "Deep", ModelName: "opus", FirstTry: true},
	)
	sum := waitOutcomes(t, p)
	if len(sum.Agents) != 1 {
		t.Fatalf("agents = %+v", sum.Agents)
	}
	want := [8]string{"designer", "opus", "1", "100%", "1", "0", "0", "30m"}
	if got := agentOutcomeCells(sum.Agents[0]); got != want {
		t.Fatalf("agentOutcomeCells = %v, want %v", got, want)
	}
}

// TestFleetShots renders Settings, Fleet in dark and light to
// $PITWALL_SETTINGS_SHOTS: lanes with fallbacks, a bad cap shown inline
// and the outcomes table over a rotated log.
func TestFleetShots(t *testing.T) {
	outDir := os.Getenv("PITWALL_SETTINGS_SHOTS")
	if outDir == "" {
		t.Skip("PITWALL_SETTINGS_SHOTS is not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, shot := range []struct {
		name, file string
		width      int
		clean      bool // no config errors, every lane on: README's docs/media/fleet-settings.webp
	}{
		{"aide-dark", "dark", 1100, false}, {"aide-light", "light", 1100, false},
		// A 640 dp window with the sidebar open leaves Settings 351 dp.
		{"aide-dark", "narrow-dark", 351, false}, {"aide-light", "narrow-light", 351, false},
		{"aide-dark", "readme-dark", 1002, true},
	} {
		name := shot.name
		dir := t.TempDir()
		repo := filepath.Join(dir, "repo")
		path := filepath.Join(dir, "config.toml")
		cfg := "[theme]\nname = \"" + name + "\"\n\n" + strings.Replace(fleetPresets, "enabled = true\n", "enabled = true\nrouting = \"auto\"\n", 1) +
			"\n[fleet.normal]\npreset = \"Standard\"\nfallbacks = [\"Deep\"]\n\n[fleet.concurrency]\nclaude = 3\ngemini = 1.5\nantigravity = 2\n"
		if shot.clean {
			cfg = "[theme]\nname = \"" + name + "\"\n\n" + strings.Replace(fleetPresets, "enabled = true\n", "enabled = true\nrouting = \"auto\"\n", 1) +
				"\n[fleet.normal]\npreset = \"Standard\"\nfallbacks = [\"Deep\"]\n\n[fleet.big]\npreset = \"Deep\"\n\n[fleet.concurrency]\nclaude = 3\n"
		}
		if shot.width < 600 {
			cfg = strings.ReplaceAll(cfg, `"Standard"`, `"Standard with a long name for a narrow page"`)
		}
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		var p Page
		p.Show(path)
		loadFleetPage(t, &p, path)
		p.cat, p.Repo = catFleet, repo
		p.fl.path = filepath.Join(dir, "timing.jsonl")
		writeTiming(t, p.fl.path, fleetEvents(repo, time.Now())[1:]...)
		th, err := theme.New(p.s.Theme, p.s.Font)
		if err != nil {
			t.Fatal(err)
		}
		p.th = th
		waitOutcomes(t, &p)

		sz := image.Pt(shot.width, 4000)
		w, err := headless.NewWindow(sz.X, sz.Y)
		if err != nil {
			t.Fatalf("headless.NewWindow: %v", err)
		}
		var ops op.Ops
		for range 2 {
			ops.Reset()
			gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(sz), Now: time.Now()}
			p.Layout(gtx, th, p.s, p.probs)
			if err := w.Frame(&ops); err != nil {
				t.Fatalf("Frame: %v", err)
			}
		}
		img := image.NewRGBA(image.Rectangle{Max: sz})
		if err := w.Screenshot(img); err != nil {
			t.Fatalf("Screenshot: %v", err)
		}
		w.Release()
		f, err := os.Create(filepath.Join(outDir, "settings-fleet-"+shot.file+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
