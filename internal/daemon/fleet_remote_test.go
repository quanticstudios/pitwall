package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	phoneclient "github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/web"
)

func TestFleetTransportFacts(t *testing.T) {
	dir := t.TempDir()
	d := &Daemon{
		o: Options{RemoteDir: dir, WebPath: filepath.Join(dir, "web.json")},
		st: model.State{
			Sessions: []model.Session{{ID: "s", Name: "work", FleetOwner: "owner"}, {ID: "other", Name: "other"}},
			Workspaces: []model.Workspace{
				{ID: "owner", SessionID: "s", Name: "Owner", RepoRoot: "/fixture/project"},
				{ID: "worker", SessionID: "s", Parent: "owner", Name: "Worker", Branch: "topic", RepoRoot: "/fixture/project",
					Lane: model.Lane{Driver: "review", Model: "demo"}},
				{ID: "elsewhere", SessionID: "other"},
			},
			Fleet: map[string]model.FleetPlan{
				"owner": {Tasks: []model.FleetTask{
					{ID: "build", Workspace: "worker"},
					{ID: "review", WaitsFor: []model.FleetWait{{Task: "build", Until: model.WaitPR}}},
				}},
				"elsewhere": {Tasks: []model.FleetTask{{ID: "elsewhere"}}},
			},
			Stats: map[string]model.BranchStats{"worker": {DefaultBranch: "trunk", Additions: 7, Pushed: true}},
			PRs:   map[string]model.PR{"worker": {Number: 43, Base: "trunk", State: model.PROpen}},
		},
	}

	stop := d.serveWeb(config.WebSettings{Enabled: true})
	if stop == nil {
		t.Fatal("failed to start WebSocket listener")
	}
	defer stop()
	wf, err := web.Read(d.o.WebPath)
	must(t, err)
	ws, _ := dialWebToken(t, strings.TrimSuffix(strings.TrimPrefix(wf.URL, "ws://"), "/ws"), wf.Token)
	c := fleetPhone(t, d)
	ctx := t.Context()
	want := fleet.Build(fleet.Input{State: model.State{
		Workspaces: d.st.Workspaces[:2], Fleet: map[string]model.FleetPlan{"owner": d.st.Fleet["owner"]},
		Stats: d.st.Stats, PRs: d.st.PRs,
	}})
	if len(want.Lanes()) != 2 || want.Repos[0].Base != "trunk" || want.Lanes()[0].Stage != fleet.StagePR ||
		want.Lanes()[0].Driver.Model != "demo" || want.Lanes()[1].WaitsFor[0].Until != model.WaitPR {
		t.Fatalf("bad native fixture: %+v", want)
	}
	for _, tc := range []struct {
		name string
		read func(*testing.T) fleet.Graph
	}{
		{"native", func(*testing.T) fleet.Graph { return want }},
		{"websocket", func(t *testing.T) fleet.Graph {
			r := ws.call(map[string]any{"type": "readFleet", "session": "s"})
			if r["ok"] != true {
				t.Fatalf("readFleet: %v", r)
			}
			if r := ws.call(map[string]any{"type": "subscribeFleet", "session": "s"}); r["ok"] != true {
				t.Fatalf("subscribeFleet: %v", r)
			}
			ev := ws.wait(map[string]any{"type": "fleet", "owner": "owner"})
			if !reflect.DeepEqual(ev["graph"], dataOf(r)["graph"]) {
				t.Fatal("WebSocket read and push disagree")
			}
			b, err := json.Marshal(ev)
			must(t, err)
			var snap fleet.Snapshot
			must(t, json.Unmarshal(b, &snap))
			return snap.Graph
		}},
		{"sse", func(t *testing.T) fleet.Graph {
			next := fleetPhoneEvents(t, c)
			if e := next("hello"); !e.Hello.Fleet {
				t.Fatal("stream omitted fleet capability")
			}
			ev := next("fleet-plan")
			ss, err := c.FleetSnapshots(ctx)
			must(t, err)
			if !reflect.DeepEqual(ss, ev.Fleet) || len(ss) != 2 || ss[0].Session.ID != "s" || ss[0].Owner != "owner" || len(ss[0].Plans) != 1 {
				t.Fatalf("HTTP snapshot and SSE disagree or include plans from another session: %+v", ss)
			}
			return ss[0].Graph
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := tc.read(t)
			for i := range graph.Repos {
				root := graph.Repos[i].Root
				if tc.name != "native" && (strings.HasPrefix(root, "/") || filepath.Base(root) != "project") {
					t.Fatalf("network repo root %q", root)
				}
				graph.Repos[i].Root = filepath.Base(root)
			}
			expected := want
			expected.Repos[0].Root = "project"
			if !reflect.DeepEqual(expected, graph) {
				t.Fatalf("%s graph differs from native", tc.name)
			}
		})
	}
}

func TestFleetPhoneEvents(t *testing.T) {
	t.Parallel()
	d := &Daemon{o: Options{RemoteDir: t.TempDir()}, st: model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "o", SessionID: "s"}, {ID: "w", SessionID: "s", Parent: "o"},
		},
		Fleet: map[string]model.FleetPlan{"o": {Tasks: []model.FleetTask{{ID: "t", Workspace: "w"}}}},
	}}
	c := fleetPhone(t, d)
	next := fleetPhoneEvents(t, c)
	next("fleet-plan")
	change := func(f func()) {
		d.mu.Lock()
		defer d.mu.Unlock()
		f()
		if d.phoneTick != nil {
			close(d.phoneTick)
			d.phoneTick = nil
		}
	}
	change(func() {
		d.st.Fleet["o"] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "t", Workspace: "w", Title: "Reviewed title"}}}
	})
	if got := next("fleet-plan").Fleet[0].Plans["o"].Tasks[0].Title; got != "Reviewed title" {
		t.Fatalf("fleet-plan title = %q", got)
	}
	change(func() {
		d.st.Activities = []model.Activity{{WorkspaceID: "w", State: model.StateAwaitingInput}}
	})
	if got := next("fleet-lanes").Fleet[0].Graph.Lanes()[0].State; got != model.LaneNeedsYou {
		t.Fatalf("fleet-lanes state = %q", got)
	}
	const token = "sk-abcdefghijklmnopqrstuvwxyz0123"
	m := model.FleetMessage{ID: "m", At: time.Now().UTC(), Seq: 1, Kind: model.FleetSend,
		To:      model.FleetActor{Workspace: "w", Orchestrator: "o"},
		Excerpt: fleetExcerpt("token=" + token + " " + strings.Repeat("é", 250)),
	}
	d.mu.Lock()
	d.fleetJournal.recent = make(map[string][]model.FleetMessage)
	d.fleetJournal.add(m, model.FleetQueued)
	d.fleetJournal.add(m, model.FleetDelivered)
	d.mu.Unlock()
	for _, want := range []model.FleetMessageState{model.FleetQueued, model.FleetDelivered} {
		got := next("fleet-message").Message
		if got.ID != m.ID || got.Seq != 1 || got.State != want || strings.Contains(got.Excerpt, token) || utf8.RuneCountInString(got.Excerpt) != 240 {
			t.Fatalf("fleet-message state %q, id %q, seq %d, excerpt length %d", got.State, got.ID, got.Seq, utf8.RuneCountInString(got.Excerpt))
		}
	}
	page, err := c.FleetMessages(t.Context(), "live", "w", "", 0)
	must(t, err)
	if len(page.Messages) != 1 || page.Messages[0].State != model.FleetDelivered || page.Messages[0].Excerpt != m.Excerpt {
		t.Fatal("journal page differs from the delivered message")
	}
}

func TestFleetMessagePageAfterRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fleet-messages.jsonl")
	at := time.Now().UTC().Add(-time.Minute)
	row := func(id string, seq uint64) []byte {
		b, err := json.Marshal(model.FleetMessage{ID: id, At: at, Seq: seq, State: model.FleetDelivered})
		must(t, err)
		return append(b, '\n')
	}
	first, cursor, next := row("z1", 1), row("z2", 2), row("a3", 3)
	file, err := logs.OpenRotating(path, int64(len(first)*2))
	must(t, err)
	defer file.Close()
	write := func(b []byte) {
		_, err := file.Write(b)
		must(t, err)
	}
	write(first)
	write(cursor)
	write(next)

	d := &Daemon{o: Options{RemoteDir: t.TempDir()}, fleetJournal: fleetJournal{path: path}}
	c := fleetPhone(t, d)
	page, err := c.FleetMessages(t.Context(), "live", "", "", 2)
	must(t, err)
	if len(page.Messages) != 2 || page.Messages[0].ID != "z1" || page.Messages[1].ID != "z2" || page.Next == "" {
		t.Fatalf("first page = %+v", page)
	}

	write(first) // a same-timestamp row can be written after its successor
	write(row("a4", 4))
	retained, err := d.FleetMessages(at, "", 0)
	must(t, err)
	if len(retained) != 3 || retained[0].ID != "z1" || retained[1].ID != "a3" {
		t.Fatalf("rotation fixture = %+v", retained)
	}
	page, err = c.FleetMessages(t.Context(), "live", "", page.Next, 2)
	must(t, err)
	if len(page.Messages) != 2 || page.Messages[0].ID != "a3" || page.Messages[1].ID != "a4" || page.Next != "" {
		t.Fatalf("page after rotated cursor = %+v", page)
	}
}

func TestFleetMessagePagesByPhoneOwner(t *testing.T) {
	d := &Daemon{o: Options{RemoteDir: t.TempDir()}, st: model.State{
		Sessions:   []model.Session{{ID: "s", Name: "work", FleetOwner: "open"}},
		Workspaces: []model.Workspace{{ID: "open", SessionID: "s"}},
		Closed:     []model.ClosedTab{{Tab: model.Workspace{ID: "closed", SessionID: "s"}}},
		Fleet:      map[string]model.FleetPlan{"open": {}, "closed": {}},
	}}
	d.fleetJournal.open(filepath.Join(t.TempDir(), "fleet-messages.jsonl"))
	at := time.Now().UTC()
	for i, row := range []struct{ id, owner string }{
		{"open1", "open"}, {"closed1", "closed"}, {"open2", "open"}, {"closed2", "closed"},
	} {
		d.fleetJournal.add(model.FleetMessage{
			ID: row.id, At: at, Seq: uint64(i + 1),
			To: model.FleetActor{Workspace: "worker", Orchestrator: row.owner},
		}, model.FleetDelivered)
	}
	d.fleetJournal.close()

	f := phoneclient.NewFleet([]phoneclient.Machine{{ID: "m1", Creds: fleetPhoneCreds(t, d)}})
	c := f.Client("m1")
	ctx := t.Context()
	ss, err := c.FleetSnapshots(ctx)
	must(t, err)
	if len(ss) != 1 || ss[0].Owner != "m1/open" {
		t.Fatalf("snapshots = %+v", ss)
	}
	if _, ok := ss[0].Plans["m1/closed"]; !ok {
		t.Fatal("snapshot omitted the closed orchestrator")
	}
	for _, tc := range []struct{ filter, owner string }{
		{ss[0].Owner, "open"}, {"m1/closed", "closed"}, {"open", "open"},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			first, err := c.FleetMessages(ctx, "live", tc.filter, "", 1)
			must(t, err)
			if len(first.Messages) != 1 || first.Messages[0].ID != "m1/"+tc.owner+"1" || first.Next == "" {
				t.Fatalf("first page = %+v", first)
			}
			last, err := c.FleetMessages(ctx, "live", tc.filter, first.Next, 1)
			must(t, err)
			if len(last.Messages) != 1 || last.Messages[0].ID != "m1/"+tc.owner+"2" || last.Next != "" {
				t.Fatalf("last page = %+v", last)
			}
		})
	}
}

func TestFleetMessageWatchOverflow(t *testing.T) {
	d := &Daemon{}
	ch, stop := d.watchFleetMessages()
	defer stop()
	d.mu.Lock()
	for range cap(ch) + 1 {
		d.fleetJournal.publish(model.FleetMessage{ID: "m"})
	}
	d.mu.Unlock()
	for range cap(ch) {
		<-ch
	}
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("overflow sent another message")
		}
	default:
		t.Fatal("overflow left the subscription open")
	}
}

func fleetPhone(t *testing.T, d *Daemon) *phoneclient.Client {
	t.Helper()
	return phoneclient.NewClient(fleetPhoneCreds(t, d))
}

func fleetPhoneCreds(t *testing.T, d *Daemon) phoneclient.Creds {
	t.Helper()
	srv := httptest.NewServer(d.remoteServer().Handler())
	t.Cleanup(srv.Close)
	code, err := remote.Pair(d.o.RemoteDir, "phone", time.Now())
	must(t, err)
	creds, err := phoneclient.Pair(t.Context(), srv.URL+"/", code, "")
	must(t, err)
	return creds
}

func fleetPhoneEvents(t *testing.T, c *phoneclient.Client) func(string) phoneclient.Event {
	t.Helper()
	events := make(chan phoneclient.Event, 16)
	ended := make(chan error, 1)
	go func() {
		ended <- c.Stream(t.Context(), "", func(e phoneclient.Event) { events <- e })
	}()
	return func(want string) phoneclient.Event {
		t.Helper()
		end := time.After(5 * time.Second)
		for {
			select {
			case e := <-events:
				if e.Name == want {
					return e
				}
			case err := <-ended:
				t.Fatalf("stream ended before %s: %v", want, err)
			case <-end:
				t.Fatalf("no %s event", want)
			}
		}
	}
}
