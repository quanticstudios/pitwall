//go:build !android

package mobile

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// usageShot draws the Usage tab over got, a machine's answer each in
// pairing order or nil with its note, on the tab of the machine named pick,
// 360 by 780 dp at scale 2, dark, to path.
func usageShot(t *testing.T, got []*phone.MachineUsage, notes []string, pick, open string, first int, path string) {
	t.Helper()
	a := &App{th: theme.Dark(), links: map[string]*link{}}
	var machines []phone.Machine
	for i, g := range got {
		name := "laptop"
		if g != nil {
			name = g.Machine
		}
		m := phone.Machine{ID: "m" + strconv.Itoa(i+1), Name: name}
		machines = append(machines, m)
		a.links[m.ID] = &link{m: m, online: g != nil}
		if name == pick {
			a.usage.machine = m.ID
		}
	}
	a.fleet = phone.NewFleet(machines)
	a.list.usage = true
	a.usage.got, a.usage.notes = got, notes
	a.sumUsage()
	if open != "" {
		a.usage.row(open)
		a.usage.open[open] = true
	}
	a.usage.list.Position.First = first // scrolled to the models
	a.refresh()
	const scale = 2
	size := image.Pt(360*scale, 780*scale)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	now := time.Date(2026, 12, 5, 9, 41, 0, 0, time.UTC)
	for range 3 {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale}, Constraints: layout.Exact(size)}
		fillMax(gtx, a.th.Bg)
		a.listLayout(gtx)
		r.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// TestUsageShots renders the Usage tab at 360 dp, dark: three machines'
// tabs on desktop's, on box's with a model opened, on an offline laptop's,
// one machine, and none with limits yet, to PITWALL_USAGE_SHOTS for the PR.
func TestUsageShots(t *testing.T) {
	dir := os.Getenv("PITWALL_USAGE_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_USAGE_SHOTS to render the phone's PNGs")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 9, 41, 0, 0, time.UTC)
	win := func(min int64, used float64, resets time.Duration) flow.Window {
		return flow.Window{Minutes: min, Used: used, Resets: now.Add(resets)}
	}
	claude := flow.Limit{Provider: model.ProviderClaude, Seen: now.Add(-2 * time.Minute), Windows: []flow.Window{win(300, 42, 2*time.Hour+14*time.Minute), win(10080, 81, 3*24*time.Hour)}}
	codex := flow.Limit{Provider: model.ProviderCodex, Seen: now.Add(-3 * time.Hour), Windows: []flow.Window{win(300, 12, time.Hour)}}
	spark := flow.Limit{Provider: model.ProviderCodex, Name: "GPT-Spark", Seen: now.Add(-3 * time.Hour), Windows: []flow.Window{win(10080, 96, 30*time.Hour)}}
	mu := func(p model.Provider, m string, priced bool, cost float64, tokens int64) remote.ModelUse {
		return remote.ModelUse{Provider: p, Model: m, Priced: priced, Cost: cost, Tokens: tokens}
	}
	desktop := phone.MachineUsage{Machine: "desktop", UsageReport: remote.UsageReport{ShowCost: true, Limits: []flow.Limit{claude, codex},
		Models: []remote.ModelUse{mu(model.ProviderClaude, "claude-opus-5-5", true, 412.37, 380_000_000), mu(model.ProviderClaude, "claude-sonnet-5-5", true, 61.02, 95_400_000),
			mu(model.ProviderCodex, "gpt-6.1-sol", true, 18.4, 41_000_000)}}}
	older := claude
	older.Seen = now.Add(-time.Hour)
	box := phone.MachineUsage{Machine: "box", UsageReport: remote.UsageReport{ShowCost: true, Limits: []flow.Limit{older, spark},
		Models: []remote.ModelUse{mu(model.ProviderClaude, "claude-opus-5-5", true, 120.5, 98_000_000), mu(model.ProviderCodex, "gpt-6.1-terra", false, 0, 12_500_000)}}}
	three := []*phone.MachineUsage{&desktop, &box, nil}
	notes := []string{"", "", "laptop is offline. Its usage shows once it connects."}
	usageShot(t, three, notes, "desktop", "", 0, filepath.Join(dir, "usage-desktop.png"))
	usageShot(t, three, notes, "box", "claude/claude-opus-5-5", 0, filepath.Join(dir, "usage-box.png"))
	usageShot(t, three, notes, "laptop", "", 0, filepath.Join(dir, "usage-offline.png"))
	usageShot(t, []*phone.MachineUsage{&desktop}, []string{""}, "", "", 0, filepath.Join(dir, "usage-one.png"))
	usageShot(t, []*phone.MachineUsage{{Machine: "desktop", UsageReport: remote.UsageReport{ShowCost: false,
		Models: []remote.ModelUse{mu(model.ProviderClaude, "claude-sonnet-5-5", true, 61.02, 95_400_000)}}}}, []string{""}, "", "", 0, filepath.Join(dir, "usage-no-limits.png"))
}
