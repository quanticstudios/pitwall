//go:build !android

package mobile

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func renderShot(t *testing.T, a *App, now time.Time, path string) {
	t.Helper()
	const scale = 2
	size := image.Pt(360*scale, 760*scale)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	for range 3 {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Now:         now,
			Metric:      unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(size),
		}
		a.layoutFrame(gtx)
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
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func proposalAgentsApp(th *theme.Theme, now time.Time) *App {
	ago := func(m time.Duration) int64 { return now.Add(-m * time.Minute).UnixNano() }
	tab := func(id, name, agent, state, label string, at int64) remote.Tab {
		t := remote.Tab{ID: id, Branch: name}
		t.Pane, t.Tab, t.Session, t.Agent, t.State, t.Label, t.At = "p-"+id, name, "main", agent, state, label, at
		return t
	}
	arke := tab("arke", "arke", "codex", "awaiting-input", "Input", ago(14))
	arke.Detail, arke.Reply = "Four decisions before the device run", true
	billing := tab("billing", "billing", "claude", "pending-approval", "Approval", ago(2))
	billing.Detail, billing.Answer = "go test ./...", true
	away := tab("away", "since-you-left", "claude", "error", "Error", ago(12))
	away.Detail = "needs the card's placement"
	race := tab("race", "Fix the checkout race", "claude", "working", "Working", ago(1))
	race.Spinner = "Running go test -race ./cart"
	polish := tab("polish", "phone-polish", "claude", "completed", "Done", ago(40))
	polish.Detail = "15 fixes, PR #566 merged"

	ms := []phone.Machine{
		{ID: "d", Name: "desktop", Server: "https://desktop.tailnet.ts.net"},
		{ID: "b", Name: "box", Server: "https://box.tailnet.ts.net"},
	}
	a := &App{th: th, links: map[string]*link{}}
	a.sb.TreeOnly, a.sb.Fill, a.sb.Touch, a.sb.ExpandAll, a.sb.Answers = true, true, true, true, true
	a.sb.AllHosts, a.sb.SeparateWorkers, a.sb.Rev = true, true, 1
	a.fleet = phone.NewFleet(ms)
	a.fleet.Set("d", []remote.Tab{billing, away, polish})
	a.fleet.Set("b", []remote.Tab{arke, race})
	a.links["d"] = &link{m: ms[0], online: true, hello: phone.Hello{Start: true, Version: "v0.6.0", Latency: 18 * time.Millisecond}}
	a.links["b"] = &link{m: ms[1], online: true, hello: phone.Hello{Start: true, Version: "v0.6.0", Latency: 497 * time.Millisecond}}
	a.refresh()
	a.list.feed = true
	return a
}

func proposalTabsApp(th *theme.Theme, now time.Time) *App {
	ago := func(m time.Duration) int64 { return now.Add(-m * time.Minute).UnixNano() }
	tab := func(id, name, group, repo, branch, agent, state, label string, at int64) remote.Tab {
		t := remote.Tab{ID: id, Group: group, Repo: repo, Branch: branch, Icon: remote.NoIcon}
		t.Pane, t.Tab, t.Session, t.Agent, t.State, t.Label, t.At = "p-"+id, name, "demo", agent, state, label, at
		return t
	}
	rate := tab("rate", "Add rate limits", "api", "api", "feat/rate-limit", "claude", "pending-approval", "Approval", ago(2))
	rate.Answer, rate.Detail = true, "go test ./..."
	review := tab("review", "Review the PR", "api", "api", "review/1.4", "claude", "awaiting-input", "Input", ago(5))
	review.Reply = true
	race := tab("race", "Fix the checkout race", "", "cart", "fix/checkout-race", "claude", "working", "Working", ago(3))
	readme := tab("readme", "Update the README", "", "docs", "docs/install", "codex", "completed", "Done", ago(15))
	port := tab("port", "Port the docs site", "", "docs", "docs/site", "codex", "", "Parked", ago(60))
	port.Exited = true
	lap := tab("lap", "Sync dotfiles", "", "dotfiles", "main", "claude", "completed", "Done", ago(45))

	ms := []phone.Machine{
		{ID: "b", Name: "box", Server: "https://box.tailnet.ts.net"},
		{ID: "l", Name: "laptop", Server: "https://laptop.tailnet.ts.net"},
	}
	a := &App{th: th, links: map[string]*link{}}
	a.sb.TreeOnly, a.sb.Fill, a.sb.Touch, a.sb.ExpandAll, a.sb.Answers = true, true, true, true, true
	a.sb.AllHosts, a.sb.SeparateWorkers, a.sb.Rev = true, true, 1
	a.fleet = phone.NewFleet(ms)
	a.fleet.Set("b", []remote.Tab{rate, review, race, readme, port})
	a.fleet.Set("l", []remote.Tab{lap})
	a.links["b"] = &link{m: ms[0], online: true, hello: phone.Hello{Start: true, Version: "v0.6.0", Latency: 497 * time.Millisecond}}
	a.links["l"] = &link{m: ms[1], online: true, hello: phone.Hello{Start: true, Version: "v0.6.0", Latency: 18 * time.Millisecond}}
	a.refresh()
	return a
}

// TestListScreensShots renders Agents, Tabs and Machines at 360x760 dp, scale 2,
// dark, into PITWALL_SHOTS for visual comparison against the proposal.
func TestListScreensShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the list screens")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	th := Theme()

	renderShot(t, proposalAgentsApp(th, now), now, filepath.Join(dir, "agents.png"))
	renderShot(t, proposalTabsApp(th, now), now, filepath.Join(dir, "tabs.png"))

	prevVersion := Version
	Version = "v0.6.0"
	t.Cleanup(func() { Version = prevVersion })
	mach := proposalAgentsApp(th, now)
	mach.machines = true
	mach.updates.settings.CheckUpdates = true
	mach.updates.checked = true
	renderShot(t, mach, now, filepath.Join(dir, "machines.png"))
}
