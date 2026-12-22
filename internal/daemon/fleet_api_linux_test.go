//go:build linux

package daemon

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/web"
)

func TestFleetSocket(t *testing.T) {
	_, _, sock := controlDaemon(t, func(o *Options) {
		o.Usage = func(time.Time) web.Usage { return web.Usage{ShowCost: true} }
	})
	c := dialJSON(t, sock)
	if caps := c.hello(t)["capabilities"].([]any); !slices.Contains(caps, any("readUsage")) {
		t.Fatalf("welcome lacks readUsage: %v", caps)
	}
	if r := c.call(t, `{"type":"readUsage","id":"usage","days":1}`); r["ok"] != true ||
		dataOf(r)["usage"].(map[string]any)["showCost"] != true {
		t.Fatalf("readUsage: %v", r)
	}
	read := func() map[string]any {
		t.Helper()
		return dataOf(c.call(t, `{"type":"readFleet","id":"read","session":"work"}`))
	}
	if r := c.call(t, `{"type":"fleetSet","id":"set","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-1","Title":"Fix login"}]}}`); r["ok"] != true {
		t.Fatal(r)
	}
	if r := c.call(t, `{"type":"fleetSet","id":"bad","tab":"@w1","patch":{"RemoveTasks":["DEMO-1"],"Tasks":[{"ID":"DEMO-2","WaitsFor":[{"Task":"DEMO-1"}]}]}}`); r["ok"] != false {
		t.Fatalf("invalid patch: %v", r)
	}
	if r := c.call(t, `{"type":"fleetChoose","id":"choose","tab":"@w1"}`); r["ok"] != true {
		t.Fatal(r)
	}
	if r := c.call(t, `{"type":"fleetCast","id":"cast","tab":"@w1","cast":{"engineer":"neon"}}`); r["ok"] != true {
		t.Fatal(r)
	}
	data := read()
	plan := data["plans"].(map[string]any)["w1"].(map[string]any)
	cast := plan["Cast"].(map[string]any)
	if data["owner"] != "w1" || plan["Tasks"].([]any)[0].(map[string]any)["Title"] != "Fix login" || cast["engineer"] != "neon" {
		t.Fatalf("readFleet: %v", data)
	}
	if r := c.call(t, `{"type":"fleetCast","id":"cast-clear","tab":"@w1","clear":true}`); r["ok"] != true {
		t.Fatal(r)
	}
	if got := read()["plans"].(map[string]any)["w1"].(map[string]any)["Cast"]; got != nil {
		t.Fatalf("cast not cleared: %v", got)
	}
	if r := c.call(t, `{"type":"fleetClear","id":"clear","tab":"@w1"}`); r["ok"] != true {
		t.Fatal(r)
	}
	if data := read(); len(data["plans"].(map[string]any)) != 0 {
		t.Fatalf("plan still exists: %v", data)
	}
}

func TestFleetSocketRejectsUnknownTaskRouting(t *testing.T) {
	_, _, sock := controlDaemon(t, func(o *Options) {
		o.Fleet = func() config.Settings { return fleetRoutingSettings(config.RoutingStatic) }
	})
	c := dialJSON(t, sock)
	c.hello(t)
	if r := c.call(t, `{"type":"fleetSet","id":"valid","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-1","Lane":"small","Driver":"Sol"}]}}`); r["ok"] != true {
		t.Fatal(r)
	}
	for _, field := range []string{"Lane", "Driver"} {
		t.Run(field, func(t *testing.T) {
			req := fmt.Sprintf(`{"type":"fleetSet","id":"bad","tab":"@w1","patch":{"RemoveTasks":["DEMO-1"],"Tasks":[{"ID":"DEMO-2",%q:"unknown"}]}}`, field)
			if r := c.call(t, req); r["code"] != "invalid" {
				t.Fatalf("unknown %s: %v", field, r)
			}
		})
	}
	r := c.call(t, `{"type":"readFleet","id":"read","session":"work"}`)
	tasks := dataOf(r)["plans"].(map[string]any)["w1"].(map[string]any)["Tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["ID"] != "DEMO-1" {
		t.Fatalf("invalid patches changed the plan: %v", tasks)
	}
}

func TestFleetSocketMutatesClosedPlans(t *testing.T) {
	d, _, sock := controlDaemon(t, func(*Options) {})
	c := dialJSON(t, sock)
	c.hello(t)
	call := func(msg string) {
		t.Helper()
		if r := c.call(t, msg); r["ok"] != true {
			t.Fatalf("%s: %v", msg, r)
		}
	}
	const set = `{"type":"fleetSet","id":"set","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-1"}]}}`
	const clear = `{"type":"fleetClear","id":"clear","tab":"@w1"}`
	call(set)
	call(`{"type":"killTab","id":"kill","tab":"@w1"}`)
	r := c.call(t, `{"type":"readFleet","id":"read","session":"work"}`)
	if _, ok := dataOf(r)["plans"].(map[string]any)["w1"]; !ok {
		t.Fatalf("closed tab's plan is missing: %v", r)
	}
	call(clear)
	call(set) // The archive can own a plan even after clear.
	if r := c.call(t, `{"type":"fleetChoose","id":"choose","tab":"@w1"}`); r["ok"] != false {
		t.Fatalf("selected a closed orchestrator: %v", r)
	}
	d.mu.Lock()
	d.st.Closed = nil
	d.mu.Unlock()
	call(`{"type":"fleetSet","id":"patch","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-2"}]}}`)
	if p := snapshot(d).Fleet["w1"]; p.Task("DEMO-2") == nil {
		t.Fatalf("plan with no archived tab: %+v", p)
	}
	call(clear)
	if _, ok := snapshot(d).Fleet["w1"]; ok {
		t.Fatal("plan still exists after clear")
	}
}

func TestFleetSocketTaskStartAndRouting(t *testing.T) {
	settings := fleetRoutingSettings(config.RoutingStatic)
	now := time.Now()
	d, _, sock := controlDaemon(t, func(o *Options) {
		o.Fleet = func() config.Settings { return settings }
		o.Limits = func() []flow.Limit {
			return []flow.Limit{{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{
				{Minutes: 300, Used: 90, Resets: now.Add(time.Hour)},
			}}}
		}
	})
	repo := gitRepo(t)
	c := dialJSON(t, sock)
	c.hello(t)
	if r := c.call(t, `{"type":"fleetSet","id":"set","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-1"}]}}`); r["ok"] != true {
		t.Fatal(r)
	}
	start := fmt.Sprintf(`{"type":"worktreeNew","id":"start","repo":%q,"name":"demo-1","parentPane":"p1","task":"DEMO-1","lane":"small","routing":"auto","ticket":"DEMO-1","title":"Fix login","stack":"fleet/cli","cmd":["fix login"]}`, repo)
	r := c.call(t, start)
	if r["ok"] != true {
		t.Fatal(r)
	}
	id := dataOf(r)["tab"].(string)
	if again := c.call(t, start); again["ok"] != true || dataOf(again)["tab"] != id {
		t.Fatalf("task retry: %v", again)
	}
	st := snapshot(d)
	w := st.Workspace(id)
	if w == nil || w.Lane.Driver != "Opus" || w.FleetMeta != (model.FleetMeta{Ticket: "DEMO-1", Title: "Fix login", Stack: "fleet/cli"}) {
		t.Fatalf("workspace: %+v", w)
	}
	if p := st.Fleet["w1"]; p.Task("DEMO-1").Workspace != id || len(st.Workspaces) != 3 {
		t.Fatalf("task binding: %+v, tabs: %d", p, len(st.Workspaces))
	}
	r = c.call(t, fmt.Sprintf(`{"type":"worktreeNew","id":"default","repo":%q,"name":"demo-2","lane":"small","cmd":["fix login"]}`, repo))
	if r["ok"] != true {
		t.Fatal(r)
	}
	st = snapshot(d)
	if w := st.Workspace(dataOf(r)["tab"].(string)); w == nil || w.Lane.Driver != "Sol" {
		t.Fatalf("one launch changed the configured routing: %+v", w)
	}
}

func TestFleetSocketRetryClosedTask(t *testing.T) {
	_, _, sock := controlDaemon(t, func(*Options) {})
	repo := gitRepo(t)
	c := dialJSON(t, sock)
	c.hello(t)
	const set = `{"type":"fleetSet","id":"set","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-1"}]}}`
	if r := c.call(t, set); r["ok"] != true {
		t.Fatal(r)
	}
	const start = `{"type":"worktreeNew","id":"start","repo":%q,"name":%q,"parentPane":"p1","task":"DEMO-1","cmd":["make"]}`
	r := c.call(t, fmt.Sprintf(start, repo, "demo-1"))
	if r["ok"] != true {
		t.Fatal(r)
	}
	id := dataOf(r)["tab"].(string)
	if r := c.call(t, fmt.Sprintf(`{"type":"killTab","id":"kill","tab":"@%s"}`, id)); r["ok"] != true {
		t.Fatal(r)
	}
	r = c.call(t, fmt.Sprintf(start, repo, "demo-1"))
	if r["code"] != "conflict" || r["message"] != `fleet task "DEMO-1"'s tab is closed; run pitwall fleet fix DEMO-1 for a fix round on its branch, or remove the task to start it again` {
		t.Fatalf("retry of a closed tab: %v", r)
	}
	if r := c.call(t, `{"type":"fleetSet","id":"remove","tab":"@w1","patch":{"RemoveTasks":["DEMO-1"]}}`); r["ok"] != true {
		t.Fatal(r)
	}
	if r := c.call(t, set); r["ok"] != true {
		t.Fatal(r)
	}
	r = c.call(t, fmt.Sprintf(start, repo, "demo-1-retry"))
	if r["ok"] != true || dataOf(r)["tab"] == id || dataOf(r)["pane"] == nil {
		t.Fatalf("start after removing and readding the task: %v", r)
	}
}

func TestFleetWebSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.json")
	d, _, sock := controlDaemon(t, func(o *Options) { o.WebPath = path })
	stop := d.serveWeb(config.WebSettings{Enabled: true})
	if stop == nil {
		t.Fatal("serveWeb failed")
	}
	defer stop()
	wf, err := web.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	client, welcome := dialWebToken(t, strings.TrimSuffix(strings.TrimPrefix(wf.URL, "ws://"), "/ws"), wf.Token)
	caps := welcome["capabilities"].([]any)
	for _, typ := range []string{"readFleet", "subscribeFleet", "unsubscribeFleet"} {
		if !slices.Contains(caps, any(typ)) {
			t.Errorf("welcome lacks %s: %v", typ, caps)
		}
	}
	for _, typ := range []string{"fleetSet", "fleetChoose", "fleetCast", "fleetClear", "fleetFix", "worktreeNew"} {
		if r := client.call(map[string]any{"type": typ}); r["code"] != "unsupported" || slices.Contains(caps, any(typ)) {
			t.Errorf("WebSocket accepted %s: %v, capabilities %v", typ, r, caps)
		}
	}
	if r := client.call(map[string]any{"type": "subscribeFleet", "session": "work"}); r["ok"] != true {
		t.Fatal(r)
	}
	client.wait(map[string]any{"type": "fleet", "owner": "", "plans": map[string]any{}})
	local := dialJSON(t, sock)
	local.hello(t)
	if r := local.call(t, `{"type":"fleetSet","id":"set","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-1"}]}}`); r["ok"] != true {
		t.Fatal(r)
	}
	ev := client.until("fleet plan with DEMO-1", func() map[string]any {
		for _, m := range client.pushed {
			if m["type"] == "fleet" && at(m, "plans.w1.Tasks.0.ID") == "DEMO-1" {
				return m
			}
		}
		return nil
	})
	if at(ev, "plans.w1.Tasks.0.QueuedAt") == nil {
		t.Fatalf("queued task missing QueuedAt in fleet event: %v", ev)
	}
	if r := client.call(map[string]any{"type": "unsubscribeFleet"}); r["ok"] != true {
		t.Fatal(r)
	}
}

// TestFleetFixSocket: fleetFix answers with the new agent's tab and pane,
// and each refusal with its code.
func TestFleetFixSocket(t *testing.T) {
	d, _, sock := controlDaemon(t, func(o *Options) {
		o.Fleet = func() config.Settings {
			return config.Settings{Presets: []config.AgentPreset{{Name: "Deep", Agent: "claude"}}}
		}
	})
	d.mu.Lock()
	d.workspace("w2").Path = t.TempDir()
	d.mu.Unlock()
	c := dialJSON(t, sock)
	c.hello(t)
	if r := c.call(t, `{"type":"fleetSet","id":"set","tab":"@w1","patch":{"Tasks":[{"ID":"DEMO-1","Workspace":"w2"}]}}`); r["ok"] != true {
		t.Fatal(r)
	}
	for req, code := range map[string]string{
		`"tab":"DEMO-1"`:                                 "invalid",
		`"tab":"DEMO-1","review":" "`:                    "invalid",
		`"tab":"DEMO-1","review":"r","fromPane":"gone"`:  "refused",
		`"tab":"DEMO-1","review":"r","preset":"missing"`: "conflict",
	} {
		if r := c.call(t, `{"type":"fleetFix","id":"no",`+req+`}`); r["ok"] == true || r["code"] != code {
			t.Errorf("%s: %v, want %s", req, r, code)
		}
	}
	if r := c.call(t, `{"type":"killTab","id":"kill","tab":"@w2"}`); r["ok"] != true {
		t.Fatal(r)
	}
	r := c.call(t, `{"type":"fleetFix","id":"fix","tab":"DEMO-1","session":"s","fromPane":"p1","review":"r","rejected":["a cookie"],"preset":"Deep"}`)
	if r["ok"] != true || dataOf(r)["tab"] == nil || dataOf(r)["pane"] == nil {
		t.Fatal(r)
	}
	task := at(dataOf(c.call(t, `{"type":"readFleet","id":"read","session":"work"}`)), "plans.w1.Tasks.0")
	if at(task, "Outcome.Fixes") != 1.0 || at(task, "Outcome.Rejected.0") != "a cookie" || at(task, "Workspace") != dataOf(r)["tab"] {
		t.Fatalf("task %v", task)
	}
}
