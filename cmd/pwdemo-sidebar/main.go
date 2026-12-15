// Command pwdemo-sidebar shows the sidebar against a fake state that covers
// every agent state, for visual checks against aide.
//
// Flags force states that are hard to reach by clicking:
//
//	-update label  show the footer's update button with this label
//	-numbers       show the goto_tab digits on the first nine rows
//	-active id     the active tab (default ws-sidebar); groups other than
//	               its own start collapsed
//	-expand-all    start every group expanded
//	-unseen        mark every needs-you activity unseen
//	-size WxH      window size in dp (default 900x860)
//	-theme name    a built-in theme, or omarchy (default aide-dark)
//	-ui-size n     [font] ui_size
//	-answers       show Allow and Deny on approvals
//	-pane id       the focused pane of the active tab
//	-gh            act as if the gh CLI is installed, for the PR menu entries
//	-inbox         start on the inbox in place of the tree
//	-no-shelf      keep working tabs in the inbox's Active section
//	-settle-all    settle every agent tab, for the inbox's empty Active
//	-mock kind     the sidebar mock's data: "tiles" (four machines) or
//	               "ladder" (one tab per state)
//	-shot out.png  draw offscreen at 1px per dp and write a PNG, no window
//	-click x,y     with -shot, click there (dp) first; repeatable
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"slices"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	pwlayout "github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func main() {
	var sb sidebar.Sidebar
	flag.StringVar(&sb.Update, "update", "", "footer update button label")
	flag.StringVar(&sb.Host, "host", "", "ssh host named in the header, as pitwall --host shows it")
	numbers := flag.Bool("numbers", false, "show goto_tab digits on the first nine rows")
	active := flag.String("active", "ws-sidebar", "active tab id")
	flag.BoolVar(&sb.ExpandAll, "expand-all", false, "start every group expanded")
	unseen := flag.Bool("unseen", false, "mark every needs-you activity unseen")
	size := flag.String("size", "900x860", "window size WxH in dp")
	flag.BoolVar(&sb.ShowCost, "cost", false, "show token use in hover cards in dollars, as [usage] show_cost does")
	themeName := flag.String("theme", "aide-dark", "built-in theme, or omarchy")
	uiSize := flag.Float64("ui-size", 0, "[font] ui_size; 0 for the default")
	flag.BoolVar(&sb.Answers, "answers", false, "show Allow and Deny on approvals")
	flag.StringVar(&sb.Pane, "pane", "", "the focused pane of the active tab")
	flag.BoolVar(&sb.GH, "gh", false, "act as if the gh CLI is installed, for the PR menu entries")
	flag.BoolVar(&sb.Inbox, "inbox", false, "start on the inbox in place of the tree")
	noShelf := flag.Bool("no-shelf", false, "keep working tabs in the inbox's Active section")
	settleAll := flag.Bool("settle-all", false, "settle every agent tab")
	mock := flag.String("mock", "", `"tiles" or "ladder": the sidebar mock's data in place of the fake state`)
	shotPath := flag.String("shot", "", "draw offscreen at 1px per dp, write this PNG and exit")
	var clicks []f32.Point
	flag.Func("click", "with -shot, click at x,y (dp) before the shot; repeatable", func(v string) error {
		var p f32.Point
		_, err := fmt.Sscanf(v, "%f,%f", &p.X, &p.Y)
		clicks = append(clicks, p)
		return err
	})
	shared := flag.String("shared", "", `"divider" or "sections": a shared session, with acme-api and ws-trio on box and ws-deploy on gpu, which is down`)
	flag.Parse()
	sb.WorkingShelf, sb.Shelves = !*noShelf, true
	tc, ok := config.Builtin(*themeName)
	if *themeName == config.OmarchyName {
		var err error
		if tc, _, err = config.LoadOmarchy(); err != nil {
			log.Fatalf("-theme omarchy: %v", err)
		}
		ok = true
	}
	if !ok {
		log.Fatalf("-theme %q: no such built-in theme", *themeName)
	}
	th, err := theme.New(tc, config.Font{UISize: *uiSize})
	if err != nil {
		log.Print(err)
	}
	sb.Usage = fakeUsage
	var width, height int
	if _, err := fmt.Sscanf(*size, "%dx%d", &width, &height); err != nil {
		log.Fatalf("-size %q: want WxH", *size)
	}
	if *numbers {
		sb.Numbers = [9]bool{true, true, true, true, true, true, true, true, true}
	}
	st := fakeState(time.Now())
	if *mock != "" {
		var a string
		st, a = mockState(&sb, *mock, time.Now())
		set := false
		flag.Visit(func(f *flag.Flag) { set = set || f.Name == "active" })
		if !set { // an -active given beside -mock wins
			*active = a
		}
	}
	if *settleAll {
		for i := range st.Workspaces {
			st.Workspaces[i].Settled, st.Workspaces[i].SnoozedUntil = time.Now(), time.Time{}
		}
	}
	if *unseen {
		for i := range st.Activities {
			st.Activities[i].Unseen = model.NeedsYou(st.Activities[i].State)
		}
	}
	if *shared != "" {
		sb.HostSections = *shared == "sections"
		sb.Hosts = []sidebar.HostInfo{{Up: true},
			{Name: "box", SSH: "me@box", Up: true, Latency: 38 * time.Millisecond},
			{Name: "gpu", SSH: "gpu", Note: "ssh: connect to host gpu: Connection refused", Retry: time.Now().Add(time.Hour)}}
		on := map[string]string{"p-api": "box", "ws-trio": "box", "ws-deploy": "gpu"}
		for _, ws := range st.Workspaces {
			if h := on[ws.ProjectID]; h != "" {
				on[ws.ID] = h
			}
		}
		sb.HostOf = func(id string) string { return on[id] }
	}
	if *shotPath != "" {
		if err := shot(th, &sb, st, *active, *shotPath, width, height, clicks); err != nil {
			log.Fatal(err)
		}
		return
	}
	go func() {
		w := new(app.Window)
		w.Option(app.Title("pwdemo-sidebar"), app.Size(unit.Dp(width), unit.Dp(height)))
		if err := run(w, th, &sb, st, *active); err != nil {
			log.Fatal(err)
		}
		os.Exit(0)
	}()
	app.Main()
}

// fakeUsage is the token use hover cards show: a Claude session past
// half its context, a Codex one near its window, nothing for the rest.
func fakeUsage(ws string) *flow.Usage {
	switch ws {
	case "ws-sidebar":
		return &flow.Usage{Model: "claude-opus-5-5", Context: 612_000, Models: map[string]flow.Tokens{
			"claude-opus-5-5": {Input: 3_200, Output: 88_400, CacheRead: 9_120_000, CacheWrite: 640_000, CacheWrite1h: 640_000},
		}}
	case "ws-term":
		return &flow.Usage{Model: "gpt-6.1-sol", Context: 231_000, Window: 258_400, Models: map[string]flow.Tokens{
			"gpt-6.1-sol": {Input: 120_000, Output: 22_000, CacheRead: 1_800_000},
		}}
	}
	return nil
}

func run(w *app.Window, th *theme.Theme, sb *sidebar.Sidebar, st model.State, active string) error {
	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			return e.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: e.Size}.Op())
			_, events := sb.Layout(gtx, th, &st, "", active)
			for _, ev := range events {
				log.Printf("event %#v", ev)
				apply(sb, &st, &active, ev)
			}
			if len(events) > 0 {
				w.Invalidate()
			}
			e.Frame(gtx.Ops)
		}
	}
}

func apply(sb *sidebar.Sidebar, st *model.State, active *string, ev sidebar.Event) {
	ws := func(id string) *model.Workspace {
		for i := range st.Workspaces {
			if st.Workspaces[i].ID == id {
				return &st.Workspaces[i]
			}
		}
		return &model.Workspace{}
	}
	switch ev := ev.(type) {
	case sidebar.SelectWorkspace:
		*active = ev.WorkspaceID
	case sidebar.RenameTab:
		ws(ev.WorkspaceID).Name, ws(ev.WorkspaceID).NameSet = ev.Name, ev.Name != ""
	case sidebar.DetachSession:
		ws(ev.WorkspaceID).Detached = true
	case sidebar.AttachSession:
		ws(ev.WorkspaceID).Detached = false
		*active = ev.WorkspaceID
	case sidebar.SetProjectAppearance:
		for i := range st.Projects {
			if st.Projects[i].ID == ev.ProjectID {
				st.Projects[i].Icon, st.Projects[i].Color = ev.Icon, ev.Color
			}
		}
	case sidebar.MoveToGroup:
		for _, id := range ev.WorkspaceIDs {
			ws(id).ProjectID = ev.GroupID
		}
	case sidebar.NewGroup:
		id := fmt.Sprintf("g-%d", len(st.Projects)+1)
		st.Projects = append(st.Projects, model.Project{ID: id, Name: "New group", Kind: model.ProjectGroup})
		for _, w := range ev.WorkspaceIDs {
			ws(w).ProjectID = id
		}
	case sidebar.RenameGroup:
		for i := range st.Projects {
			if st.Projects[i].ID == ev.GroupID {
				st.Projects[i].Name = ev.Name
			}
		}
	case sidebar.Ungroup:
		st.Projects = slices.DeleteFunc(st.Projects, func(p model.Project) bool { return p.ID == ev.GroupID })
		for i := range st.Workspaces {
			if st.Workspaces[i].ProjectID == ev.GroupID {
				st.Workspaces[i].ProjectID = ""
			}
		}
	case sidebar.SetTabOptions:
		ws(ev.WorkspaceID).Pinned, ws(ev.WorkspaceID).Color = ev.Pinned, ev.Color
	case sidebar.SetTabSidebar:
		if sb.TabSidebar == nil {
			sb.TabSidebar = map[string]string{}
		}
		if ev.Mode == sidebar.SidebarInherit {
			delete(sb.TabSidebar, ev.WorkspaceID)
		} else {
			sb.TabSidebar[ev.WorkspaceID] = ev.Mode
		}
	case sidebar.SetGroupSidebar:
		if sb.GroupSidebar == nil {
			sb.GroupSidebar = map[string]string{}
		}
		if ev.Mode == sidebar.SidebarInherit {
			delete(sb.GroupSidebar, ev.GroupID)
		} else {
			sb.GroupSidebar[ev.GroupID] = ev.Mode
		}
	case sidebar.SetInbox:
		w := ws(ev.WorkspaceID)
		w.Settled, w.SnoozedUntil = time.Time{}, ev.SnoozedUntil
		if ev.Settled {
			w.Settled = time.Now()
		}
	case sidebar.DeleteWorkspace:
		for i := range st.Workspaces {
			if st.Workspaces[i].ID == ev.WorkspaceID {
				st.Workspaces = append(st.Workspaces[:i], st.Workspaces[i+1:]...)
				break
			}
		}
	}
}

func fakeState(now time.Time) model.State {
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	st := model.State{
		Projects: []model.Project{
			{ID: "p-api", Name: "acme-api", Root: "/home/me/src/acme-api", Kind: model.ProjectGit, Color: "sky", Icon: "server"},
			{ID: "p-web", Name: "web-app-storefront-checkout", Root: "/home/me/src/web-app", Kind: model.ProjectGit, Color: "violet", Icon: "globe"},
			{ID: "p-notes", Name: "notes", Root: "/home/me/notes", Kind: model.ProjectFolder, Color: "amber"},
		},
		Stats: map[string]model.BranchStats{
			"ws-sidebar":  {Additions: 412, Deletions: 38, MergeStatus: model.MergeClean},
			"ws-term":     {Additions: 1290, Deletions: 211},
			"ws-daemon":   {Additions: 57, Deletions: 3},
			"ws-conflict": {Additions: 18, Deletions: 44, MergeStatus: model.MergeConflicts},
			"ws-plan":     {Ahead: 2, MergeStatus: model.MergeClean, Compare: "https://gitlab.com/acme/api/-/compare/main...plan"},
			"ws-hotkeys":  {Additions: 6, Deletions: 6},
		},
		// One PR chip per state: open with each CI rollup and review, a
		// draft, merged and closed, each with why it cannot merge yet.
		PRs: map[string]model.PR{
			"ws-sidebar": {Number: 123, State: model.PROpen, Review: model.ReviewApproved, URL: "https://github.com/acme/api/pull/123",
				Checks: []model.Check{{Name: "build", State: model.CheckPass}, {Name: "test", State: model.CheckPass}}, Reason: model.ReasonReady},
			"ws-term": {Number: 131, State: model.PROpen, Review: model.ReviewChanges, URL: "https://github.com/acme/api/pull/131",
				Checks: []model.Check{{Name: "build", State: model.CheckPass}, {Name: "test (ubuntu-latest)", State: model.CheckFail}, {Name: "lint", State: model.CheckPending}},
				Reason: model.ReasonChecksFailing, Detail: "test (ubuntu-latest)"},
			"ws-daemon": {Number: 9, State: model.PROpen, Draft: true, URL: "https://github.com/acme/api/pull/9",
				Checks: []model.Check{{Name: "build", State: model.CheckPending}}, Reason: model.ReasonChecksPending, Detail: "build"},
			"ws-pi":      {Number: 118, State: model.PRMerged, URL: "https://github.com/acme/api/pull/118"},
			"ws-hotkeys": {Number: 77, State: model.PRClosed, URL: "https://github.com/acme/web/pull/77"},
			"ws-conflict": {Number: 140, State: model.PROpen, Review: model.ReviewRequired, Conflicts: true, URL: "https://github.com/acme/api/pull/140",
				Reason: model.ReasonConflicting, Detail: "conflicts with main"},
			"ws-propen": {Number: 152, State: model.PROpen, Review: model.ReviewRequired, URL: "https://github.com/acme/api/pull/152",
				Checks: []model.Check{{Name: "build", State: model.CheckPass}, {Name: "test", State: model.CheckPending}}, Reason: model.ReasonChecksPending, Detail: "test"},
		},
	}
	add := func(id, project, name, branch string, updated time.Duration, provider model.Provider, state model.AgentState) {
		st.Workspaces = append(st.Workspaces, model.Workspace{ID: id, ProjectID: project, Name: name, Branch: branch, Path: "/home/me/src/" + name, UpdatedAt: ago(updated)})
		if state != "" {
			detail := ""
			if provider == model.ProviderTerminal {
				detail = "go"
			}
			st.Activities = append(st.Activities, model.Activity{PaneID: id + "-pane", WorkspaceID: id, Provider: provider, State: state, Detail: detail, UpdatedAt: ago(updated)})
		}
	}
	add("ws-main", "", "~", "", 3*time.Hour, "", "")
	if home, err := os.UserHomeDir(); err == nil {
		st.Workspaces[0].Path = home
	}
	// A tab with three agents and a shell, one of them asking.
	add("ws-trio", "", "Ship the billing API", "billing-api", 3*time.Minute, "", "")
	st.Workspaces[len(st.Workspaces)-1].Tabs = []model.Tab{{Layout: &pwlayout.Node{Children: []*pwlayout.Node{
		{Pane: "trio-1"}, {Pane: "trio-2"}, {Pane: "trio-sh"}, {Pane: "trio-3"}}}}}
	st.Stats["ws-trio"] = model.BranchStats{Additions: 96, Deletions: 12}
	st.Panes = append(st.Panes,
		model.Pane{ID: "trio-1", WorkspaceID: "ws-trio", Provider: model.ProviderClaude, Title: "Write the migration"},
		model.Pane{ID: "trio-2", WorkspaceID: "ws-trio", Provider: model.ProviderCodex, Title: "Review the handlers"},
		model.Pane{ID: "trio-sh", WorkspaceID: "ws-trio"},
		model.Pane{ID: "trio-3", WorkspaceID: "ws-trio", Provider: model.ProviderClaude, Prompt: "update the API docs"})
	st.Activities = append(st.Activities,
		model.Activity{PaneID: "trio-1", WorkspaceID: "ws-trio", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: ago(time.Minute)},
		model.Activity{PaneID: "trio-2", WorkspaceID: "ws-trio", Provider: model.ProviderCodex, State: model.StatePendingApproval,
			Detail: "Bash: go test ./internal/billing/...", Buttons: []string{"Allow always"}, UpdatedAt: ago(3 * time.Minute)},
		model.Activity{PaneID: "trio-3", WorkspaceID: "ws-trio", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: ago(8 * time.Minute)})
	// An orchestrator with three workers it opened, one asking.
	add("ws-orch", "", "Ship the inbox and tab search", "", 2*time.Minute, model.ProviderClaude, model.StateWorking)
	add("ws-w1", "", "settle-hover", "settle-hover", time.Minute, model.ProviderClaude, model.StateWorking)
	add("ws-w2", "", "tab-search", "tab-search", 2*time.Minute, model.ProviderCodex, model.StatePendingApproval)
	st.Activities[len(st.Activities)-1].Detail = "Bash: go test ./internal/ui/app/..."
	add("ws-w3", "", "eng-2945-migrations", "eng-2945-migrations", 6*time.Minute, model.ProviderClaude, model.StateCompleted)
	add("ws-w4", "", "cache-store", "cache-store", 3*time.Minute, model.ProviderClaude, model.StateAwaitingInput)
	st.Activities[len(st.Activities)-1].Detail = "Which database should the cache use?"
	st.Activities[len(st.Activities)-1].Buttons = []string{"Redis", "SQLite"}
	for i := len(st.Workspaces) - 4; i < len(st.Workspaces); i++ {
		st.Workspaces[i].Parent = "ws-orch"
	}
	add("ws-sidebar", "p-api", "Add rate limiting to the public API", "rate-limit", 40*time.Second, model.ProviderClaude, model.StateWorking)
	st.Workspaces[len(st.Workspaces)-1].Status = "CI 3/7 · waiting on review" // from pitwall status
	add("ws-term", "p-api", "Paginate the orders endpoint", "orders-pagination", 2*time.Minute, model.ProviderCodex, model.StateConnecting)
	add("ws-daemon", "p-api", "Rotate the signing keys", "key-rotation", 5*time.Minute, model.ProviderClaude, model.StatePendingApproval)
	st.Activities[len(st.Activities)-1].Buttons = []string{"Allow always"}
	add("ws-conflict", "p-api", "Retry failed webhooks", "webhook-retry", 9*time.Minute, model.ProviderClaude, model.StateError)
	add("ws-pi", "p-api", "Port the parser", "parser-port", 7*time.Minute, model.ProviderPi, model.StateCompleted)
	// A finished turn whose branch has an open pull request.
	add("ws-propen", "p-api", "Cache the price lookups", "price-cache", 4*time.Minute, model.ProviderCodex, model.StatePROpen)
	add("ws-plan", "p-api", "Split the billing service", "billing-split", 22*time.Minute, model.ProviderClaude, model.StatePlanReady)
	st.Activities[len(st.Activities)-1].Buttons = []string{"Approve plan"}
	// A working agent whose screen has been still for 24 minutes.
	add("ws-quiet", "p-api", "Summarize the incident", "incident-notes", 25*time.Minute, model.ProviderGemini, model.StateWorking)
	st.Activities[len(st.Activities)-1].QuietSince = ago(24 * time.Minute)
	add("ws-hotkeys", "p-web", "Fix the checkout race", "fix/checkout-race", 12*time.Minute, model.ProviderClaude, model.StateAwaitingInput)
	// A question's options: short, long enough to cut, too many to fit, and a
	// multi-select form, which only opens its tab.
	add("ws-q-short", "p-web", "Pick the cache", "cache-store", 2*time.Minute, model.ProviderClaude, model.StateAwaitingInput)
	st.Activities[len(st.Activities)-1].Detail = "Which database should the cache use?"
	st.Activities[len(st.Activities)-1].Buttons = []string{"Redis", "SQLite"}
	add("ws-q-long", "p-web", "Pick the migration", "migrate-orders", 3*time.Minute, model.ProviderClaude, model.StateAwaitingInput)
	st.Activities[len(st.Activities)-1].Detail = "How should the orders table move?"
	st.Activities[len(st.Activities)-1].Buttons = []string{"Copy it in one long transaction", "Backfill in batches behind a flag"}
	add("ws-q-many", "p-web", "Pick the region", "region-pick", 4*time.Minute, model.ProviderClaude, model.StateAwaitingInput)
	st.Activities[len(st.Activities)-1].Detail = "Which region should it deploy to?"
	st.Activities[len(st.Activities)-1].Buttons = []string{"Frankfurt", "Amsterdam", "Helsinki", "Warsaw", "Dublin", "Madrid"}
	add("ws-q-menu", "p-web", "Pick the checks", "ci-checks", 5*time.Minute, model.ProviderClaude, model.StateAwaitingInput)
	st.Activities[len(st.Activities)-1].Menu = true
	add("ws-release", "p-web", "Release 2.3", "release/2.3", 26*time.Hour, model.ProviderCodex, model.StateCompleted)
	add("ws-ci", "", "CI watch", "", 30*time.Second, model.ProviderTerminal, model.StateTerminalRunning)
	// The inbox's pinned, settled and snoozed tabs.
	st.Workspaces[slices.IndexFunc(st.Workspaces, func(w model.Workspace) bool { return w.ID == "ws-hotkeys" })].Pinned = true
	st.Workspaces[len(st.Workspaces)-2].Settled = ago(2 * time.Hour)
	for i := range st.Workspaces {
		if st.Workspaces[i].ID == "ws-pi" {
			st.Workspaces[i].SnoozedUntil, st.Workspaces[i].SnoozedAt = now.Add(3*time.Hour), ago(time.Minute)
		}
	}
	// Programs that report with OSC 7501 or pitwall status: a build with
	// progress, a failed deploy, and builds that two agents run.
	add("ws-build", "", "Release build", "", 20*time.Second, model.ProviderTerminal, model.StateWorking)
	add("ws-deploy", "", "Deploy staging", "", 3*time.Minute, model.ProviderTerminal, model.StateError)
	st.Activities[len(st.Activities)-2].Detail, st.Activities[len(st.Activities)-1].Detail = "Compiling 112/280", "Apply failed: 2 errors"
	st.Panes = append(st.Panes,
		model.Pane{ID: "ws-build-pane", WorkspaceID: "ws-build", Program: &model.Program{App: "cargo", State: "working", Progress: 40, Message: "Compiling 112/280", UpdatedAt: ago(20 * time.Second)}},
		model.Pane{ID: "ws-deploy-pane", WorkspaceID: "ws-deploy", Program: &model.Program{App: "terraform", State: "error", Progress: -1, Message: "Apply failed: 2 errors", UpdatedAt: ago(3 * time.Minute)}},
		model.Pane{ID: "ws-sidebar-pane", WorkspaceID: "ws-sidebar", Provider: model.ProviderClaude, Program: &model.Program{App: "make", State: "working", Progress: 65, Message: "Running tests", UpdatedAt: ago(time.Minute)}})
	st.Panes[0].Program = &model.Program{App: "go", State: "working", Progress: 30, UpdatedAt: ago(time.Minute)} // trio-1, a sub-row
	add("ws-notes", "p-notes", "notes", "", 4*24*time.Hour, "", "")
	add("ws-old", "p-web", "Old spike", "spike/new-router", 9*24*time.Hour, "", "")
	st.Workspaces[len(st.Workspaces)-1].Detached = true
	for i := range st.Workspaces {
		if st.Workspaces[i].ProjectID == "p-notes" {
			st.Workspaces[i].Path = "/home/me/notes"
		}
	}
	return st
}
