//go:build !android

package mobile

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/app"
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

// badgePNG256 builds a 256x256 PNG app icon with a colored field and inner
// diamond so downscaling into a 32dp or 20dp tile is unmistakable.
func badgePNG256(t *testing.T, bg, fg color.NRGBA) []byte {
	t.Helper()
	const n = 256
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := range n {
		for x := range n {
			dx, dy := x-n/2, y-n/2
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			c := bg
			if dx+dy < n/3 {
				c = fg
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

// attachShotFixtureIcons creates real fixture repos (SVG pitwall logo, 256px
// PNG, ICO, and a bare repo for letter fallback), serves them over per-host
// HTTP servers using remote.Icons hashes, wires the app's tabs to those repos,
// and waits for App.repoIcon to fetch every icon before rendering.
func attachShotFixtureIcons(t *testing.T, a *App, repoForTab map[string]string) {
	t.Helper()
	root := t.TempDir()
	pitwallSVG, err := os.ReadFile("../../../packaging/pitwall.svg")
	if err != nil {
		t.Fatal(err)
	}
	apiPNG := badgePNG256(t, color.NRGBA{R: 32, G: 112, B: 230, A: 255}, color.NRGBA{R: 245, G: 248, B: 255, A: 255})
	cartICO := solidICO(32, color.NRGBA{R: 235, G: 145, B: 35, A: 255})
	dotSVG := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" fill="#2d333b"/><circle cx="16" cy="16" r="9" fill="#3fb950"/></svg>`)

	repos := map[string]struct {
		dir   string
		ctype string
		data  []byte
	}{
		"pitwall":  {makeFixtureRepo(t, root, "pitwall", "public/favicon.svg", pitwallSVG), "image/svg+xml", pitwallSVG},
		"api":      {makeFixtureRepo(t, root, "api", "public/favicon.png", apiPNG), "image/png", apiPNG},
		"cart":     {makeFixtureRepo(t, root, "cart", "favicon.ico", cartICO), "image/x-icon", cartICO},
		"dotfiles": {makeFixtureRepo(t, root, "dotfiles", "public/favicon.svg", dotSVG), "image/svg+xml", dotSVG},
		"docs":     {makeFixtureRepo(t, root, "docs", "", nil), "", nil},
	}

	icons := &remote.Icons{}
	byHash := map[string]struct {
		ctype string
		data  []byte
	}{}
	hashes := map[string]string{}
	for name, r := range repos {
		h := icons.Of(r.dir)
		hashes[name] = h
		if r.data != nil {
			byHash[h] = struct {
				ctype string
				data  []byte
			}{r.ctype, r.data}
		}
	}

	a.w = new(app.Window)
	a.ui = make(chan func(), 32)
	a.sb.RepoIcons = a.repoIcon

	// Serve icons from one test server per paired machine so every host uses App.repoIcon.
	var dirs []string
	for i := range a.fleet.Machines {
		m := a.fleet.Machines[i]
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			entry, ok := byHash[filepath.Base(r.URL.Path)]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", entry.ctype)
			w.Write(entry.data)
		}))
		t.Cleanup(ts.Close)
		c := a.fleet.Client(m.ID)
		c.Server = ts.URL + "/"
		c.Token = "tok"

		tabs := append([]remote.Tab(nil), a.fleet.TabsOf(m.ID)...)
		for j := range tabs {
			repo := tabs[j].Repo
			if r, ok := repoForTab[tabs[j].ID]; ok {
				repo = r
				tabs[j].Repo = r
			}
			if h, ok := hashes[repo]; ok {
				tabs[j].Icon = h
				dirs = append(dirs, phone.IconDir(m.ID, h, repo))
			}
		}
		a.fleet.Set(m.ID, tabs)
	}
	a.refresh()

	for _, dir := range dirs {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			a.drain()
			if _, ok := a.repoIcon("", dir); ok {
				break
			}
		}
	}
}

// proposalTabsScrollApp extends proposalTabsApp with extra tabs on laptop
// below the fold so the Tabs list can scroll cleanly through and past the
// collapsible large title band.
func proposalTabsScrollApp(th *theme.Theme, now time.Time) *App {
	a := proposalTabsApp(th, now)
	ago := func(m time.Duration) int64 { return now.Add(-m * time.Minute).UnixNano() }
	tab := func(id, name, repo, branch, agent, state, label string, at int64) remote.Tab {
		t := remote.Tab{ID: id, Repo: repo, Branch: branch, Icon: remote.NoIcon}
		t.Pane, t.Tab, t.Session, t.Agent, t.State, t.Label, t.At = "p-"+id, name, "demo", agent, state, label, at
		return t
	}
	lap := a.fleet.TabsOf("l")
	lap = append(lap,
		tab("bench", "Benchmark sidebar draw", "pitwall", "perf/sidebar", "claude", "working", "Working", ago(8)),
		tab("apk", "Sign release APK", "pitwall", "release/v0.6.1", "codex", "completed", "Done", ago(25)),
		tab("tail", "Tailnet ACL review", "infra", "net/acl", "claude", "completed", "Done", ago(52)),
		tab("clean", "Prune stale worktrees", "pitwall", "chore/gc", "codex", "", "Parked", ago(90)),
	)
	lap[len(lap)-1].Exited = true
	a.fleet.Set("l", lap)
	a.refresh()
	return a
}

// proposalMachinesScrollApp builds a Machines screen with enough paired
// machines to scroll past its collapsible large title band.
func proposalMachinesScrollApp(th *theme.Theme, now time.Time) *App {
	ms := []phone.Machine{
		{ID: "d", Name: "desktop", Server: "https://desktop.tailnet.ts.net"},
		{ID: "b", Name: "box", Server: "https://box.tailnet.ts.net"},
		{ID: "l", Name: "laptop", Server: "https://laptop.tailnet.ts.net"},
		{ID: "m", Name: "mac-studio", Server: "https://mac-studio.tailnet.ts.net"},
		{ID: "g", Name: "gpu-rig", Server: "https://gpu-rig.tailnet.ts.net"},
		{ID: "w", Name: "workstation", Server: "https://workstation.tailnet.ts.net"},
		{ID: "ci", Name: "build-box", Server: "https://build-box.tailnet.ts.net"},
	}
	a := &App{th: th, links: map[string]*link{}, machines: true}
	a.fleet = phone.NewFleet(ms)
	for _, m := range ms {
		a.links[m.ID] = &link{m: m, online: true, hello: phone.Hello{Start: true, Version: "v0.6.0"}}
	}
	a.updates.settings.CheckUpdates = true
	a.updates.checked = true
	a.refresh()
	return a
}

// TestListScreensShots renders Agents, Tabs (top, mid-collapse and collapsed)
// and Machines (top and collapsed) at 360x760 dp, scale 2, dark, into
// PITWALL_SHOTS for visual review.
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

	agents := proposalAgentsApp(th, now)
	attachShotFixtureIcons(t, agents, map[string]string{
		"arke":    "api",
		"billing": "pitwall",
		"away":    "cart",
		"race":    "docs",
		"polish":  "pitwall",
	})
	renderShot(t, agents, now, filepath.Join(dir, "agents.png"))

	agentsMid := proposalAgentsApp(th, now)
	agentsMid.triage.list.Position = layout.Position{First: 0, Offset: 108}
	renderShot(t, agentsMid, now, filepath.Join(dir, "agents-mid.png"))

	agentsCollapsed := proposalAgentsApp(th, now)
	agentsCollapsed.triage.list.Position = layout.Position{First: 1, Offset: 16}
	renderShot(t, agentsCollapsed, now, filepath.Join(dir, "agents-collapsed.png"))

	tabs := proposalTabsApp(th, now)
	attachShotFixtureIcons(t, tabs, map[string]string{
		"rate":   "pitwall",
		"review": "api",
		"race":   "cart",
		"readme": "docs",
		"port":   "docs",
		"lap":    "dotfiles",
	})
	renderShot(t, tabs, now, filepath.Join(dir, "tabs.png"))

	tabsMid := proposalTabsScrollApp(th, now)
	tabsMid.list.tabsList.Position = layout.Position{First: 0, Offset: 108}
	renderShot(t, tabsMid, now, filepath.Join(dir, "tabs-mid.png"))

	tabsCollapsed := proposalTabsScrollApp(th, now)
	tabsCollapsed.list.tabsList.Position = layout.Position{First: 1, Offset: 16}
	renderShot(t, tabsCollapsed, now, filepath.Join(dir, "tabs-collapsed.png"))

	prevVersion := Version
	Version = "v0.6.0"
	t.Cleanup(func() { Version = prevVersion })
	mach := proposalAgentsApp(th, now)
	mach.machines = true
	mach.updates.settings.CheckUpdates = true
	mach.updates.checked = true
	renderShot(t, mach, now, filepath.Join(dir, "machines.png"))

	machCollapsed := proposalMachinesScrollApp(th, now)
	machCollapsed.mach.list.Position = layout.Position{First: 1, Offset: 12}
	renderShot(t, machCollapsed, now, filepath.Join(dir, "machines-collapsed.png"))
}
