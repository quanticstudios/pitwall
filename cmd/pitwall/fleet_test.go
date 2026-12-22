package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func TestFleetCLIRejectsBadInput(t *testing.T) {
	for _, tc := range []struct {
		args        []string
		input, want string
	}{
		{[]string{"set"}, `[{"ticket":]`, "fleet map"},
		{[]string{"set"}, `[{}]`, "ticket is required"},
		{[]string{"set"}, `[{"ticket":"DEMO-1"},{"ticket":"DEMO-1"}]`, "twice"},
		{[]string{"set"}, `{"ticket":"DEMO-1","waits_for":[{}]}`, "invalid waits_for"},
		{[]string{"set"}, `{"ticket":"DEMO-1"} {}`, "fleet map"},
		{[]string{"ls", "extra"}, "", "usage:"},
		{[]string{"choose"}, "", "usage:"},
		{[]string{"ask"}, "", "usage:"},
		{[]string{"ask", "#1", "#2"}, "", "usage:"},
		{[]string{"fix", "--review", "-"}, "r", "usage:"},
		{[]string{"fix", "DEMO-1"}, "", "--review"},
		{[]string{"fix", "DEMO-1", "--review", "-"}, " \n", "the review is empty"},
		{[]string{"fix", "DEMO-1", "--review", "-", "--rejected", " "}, "r", "empty approach"},
		{[]string{"clear", "--json"}, "", "flag provided"},
		{[]string{"cast"}, "", "usage:"},
		{[]string{"cast", "--clear", "engineer=sol"}, "", "usage:"},
		{[]string{"cast", "not-a-pair"}, "", "use <agent>=<model>"},
		{[]string{"cast", "=sol"}, "", "use <agent>=<model>"},
		{[]string{"cast", "engineer="}, "", "use <agent>=<model>"},
	} {
		var stderr bytes.Buffer
		if code := runFleet(tc.args, strings.NewReader(tc.input), io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("%q %q: %d %s, want %q", tc.args, tc.input, code, &stderr, tc.want)
		}
	}
}

func TestPrintFleetShowsCast(t *testing.T) {
	var out bytes.Buffer
	data := map[string]any{
		"owner": "w1",
		"plans": map[string]any{
			"w1": map[string]any{
				"Cast": map[string]string{"engineer": "neon", "designer": "opus"},
			},
		},
	}
	if err := printFleet(&out, data); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "Cast: designer=opus, engineer=neon") {
		t.Fatalf("printFleet missing Cast line:\n%s", got)
	}
}

func TestFleetLocalTask(t *testing.T) {
	const local = `[{"ticket":"DEMO-1","local":true},{"ticket":"DEMO-2"}]`
	patch, err := readFleetMap(strings.NewReader(local))
	if err != nil || !patch.Tasks[0].Local || patch.Tasks[1].Local {
		t.Fatalf("readFleetMap = %+v, %v", patch.Tasks, err)
	}

	var out bytes.Buffer
	if err := printFleet(&out, map[string]any{"plans": map[string]model.FleetPlan{"w1": {Tasks: patch.Tasks}}}); err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(rows) != 5 || !strings.Contains(rows[2], "LOCAL") || !strings.Contains(rows[3], "yes") || strings.Contains(rows[4], "yes") {
		t.Fatalf("fleet ls:\n%s", out.String())
	}

	for level, want := range map[int]int{proto.LocalLevel - 1: 0, proto.LocalLevel: 1} {
		t.Run(fmt.Sprint("level ", level), func(t *testing.T) {
			gotReqs := fakeFleetDaemon(t, level)
			var stderr bytes.Buffer
			code := runFleet([]string{"set", "--tab", "@w1"}, strings.NewReader(local), io.Discard, &stderr)
			if reqs := gotReqs(); len(reqs) != want || (code == 0) != (want == 1) {
				t.Fatalf("code %d, %d requests, want %d: %s", code, len(reqs), want, &stderr)
			}
		})
	}
}

type firstByteConn struct {
	net.Conn
	r io.Reader
}

func (c *firstByteConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// fakeFleetDaemon serves both gob (reporting level) and JSON-lines (accepting
// fleetSet like an older daemon that drops unknown fields) on one socket.
func fakeFleetDaemon(t *testing.T, level int) func() []map[string]any {
	t.Helper()
	t.Setenv("PITWALL_PANE", "")
	path := sockPath(t, "fleet.sock")
	t.Setenv("PITWALL_SOCKET", path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu   sync.Mutex
		reqs []map[string]any
		wg   sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(nc net.Conn) {
				defer wg.Done()
				defer nc.Close()
				_ = nc.SetDeadline(time.Now().Add(5 * time.Second))
				var b [1]byte
				if _, err := io.ReadFull(nc, b[:]); err != nil {
					return
				}
				conn := &firstByteConn{Conn: nc, r: io.MultiReader(bytes.NewReader(b[:]), nc)}
				if b[0] == '{' {
					br := bufio.NewReader(conn)
					if _, err := readJSONLine(br); err != nil {
						return
					}
					_, _ = nc.Write([]byte(`{"type":"welcome","protocol":1,"deltaVersion":1,"server":{"name":"pitwall","version":"test"},"capabilities":["fleetSet"]}` + "\n"))
					line, err := readJSONLine(br)
					if err != nil {
						return
					}
					var req map[string]any
					if json.Unmarshal(line, &req) != nil {
						return
					}
					mu.Lock()
					reqs = append(reqs, req)
					mu.Unlock()
					reply, _ := json.Marshal(map[string]any{"type": "result", "id": req["id"], "ok": true})
					_, _ = nc.Write(append(reply, '\n'))
					return
				}
				c := proto.NewConn(conn)
				if _, err := c.Recv(); err != nil {
					return
				}
				if _, err := c.Recv(); err != nil {
					return
				}
				_ = c.Send(proto.StateMsg{Level: level})
			}(nc)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		wg.Wait()
	})
	return func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), reqs...)
	}
}

func TestFleetSetStagesRequiresStagesLevel(t *testing.T) {
	const staged = `[{"ticket":"DEMO-1","stages":["designer","frontend"]}]`
	const plain = `[{"ticket":"DEMO-1","title":"Plain"}]`
	const wantErr = "this daemon is older than pitwall's stages; restart it to use stages"

	t.Run("old daemon refuses staged patch", func(t *testing.T) {
		gotReqs := fakeFleetDaemon(t, proto.StagesLevel-1)
		var out, stderr bytes.Buffer
		code := runFleet([]string{"set", "--tab", "@w1"}, strings.NewReader(staged), &out, &stderr)
		if code == 0 || !strings.Contains(stderr.String(), wantErr) {
			t.Fatalf("staged on level %d: code=%d stderr=%q, want %q", proto.StagesLevel-1, code, stderr.String(), wantErr)
		}
		if reqs := gotReqs(); len(reqs) != 0 {
			t.Fatalf("staged on old daemon sent %d JSON requests, want 0: %v", len(reqs), reqs)
		}
	})

	t.Run("old daemon accepts plain patch", func(t *testing.T) {
		gotReqs := fakeFleetDaemon(t, proto.StagesLevel-1)
		var out, stderr bytes.Buffer
		code := runFleet([]string{"set", "--tab", "@w1"}, strings.NewReader(plain), &out, &stderr)
		if code != 0 {
			t.Fatalf("plain on level %d: code=%d stderr=%q", proto.StagesLevel-1, code, stderr.String())
		}
		if reqs := gotReqs(); len(reqs) != 1 || reqs[0]["type"] != "fleetSet" {
			t.Fatalf("plain on old daemon requests = %v, want 1 fleetSet", reqs)
		}
	})

	t.Run("current daemon accepts staged patch", func(t *testing.T) {
		gotReqs := fakeFleetDaemon(t, proto.StagesLevel)
		var out, stderr bytes.Buffer
		code := runFleet([]string{"set", "--tab", "@w1"}, strings.NewReader(staged), &out, &stderr)
		if code != 0 {
			t.Fatalf("staged on level %d: code=%d stderr=%q", proto.StagesLevel, code, stderr.String())
		}
		if reqs := gotReqs(); len(reqs) != 1 || reqs[0]["type"] != "fleetSet" {
			t.Fatalf("staged on current daemon requests = %v, want 1 fleetSet", reqs)
		}
	})
}

func TestFleetAskCLI(t *testing.T) {
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "work", Order: []string{"w1", "w2"}}},
		Workspaces: []model.Workspace{
			{ID: "w1", SessionID: "s1", Name: "lead", NameSet: true, Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p1"}}}},
			{ID: "w2", SessionID: "s1", Parent: "w1", Name: "eng-3725-issue-screen", NameSet: true, Branch: "eng-3725-issue-screen",
				FleetMeta: model.FleetMeta{Ticket: "ENG-3725"},
				Tabs:      []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "pw2"}}}},
		},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
			{ID: "pw2", WorkspaceID: "w2", Provider: model.ProviderClaude},
		},
	}

	serve := func(t *testing.T, level int) func() []proto.AskStatus {
		t.Helper()
		t.Setenv("PITWALL_PANE", "")
		path := sockPath(t, "ask.sock")
		t.Setenv("PITWALL_SOCKET", path)
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		var (
			mu   sync.Mutex
			asks []proto.AskStatus
			wg   sync.WaitGroup
		)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				nc, err := ln.Accept()
				if err != nil {
					return
				}
				wg.Add(1)
				go func(nc net.Conn) {
					defer wg.Done()
					defer nc.Close()
					_ = nc.SetDeadline(time.Now().Add(5 * time.Second))
					c := proto.NewConn(nc)
					if _, err := c.Recv(); err != nil {
						return
					}
					for {
						m, err := c.Recv()
						if err != nil {
							return
						}
						switch x := m.(type) {
						case proto.Sync:
							_ = c.Send(proto.StateMsg{State: st, Level: level})
						case proto.AskStatus:
							mu.Lock()
							asks = append(asks, x)
							mu.Unlock()
						}
					}
				}(nc)
			}
		}()
		t.Cleanup(func() {
			ln.Close()
			wg.Wait()
		})
		return func() []proto.AskStatus {
			mu.Lock()
			defer mu.Unlock()
			return append([]proto.AskStatus(nil), asks...)
		}
	}

	t.Run("old daemon refuses fleet ask", func(t *testing.T) {
		got := serve(t, proto.AskStatusLevel-1)
		var out, stderr bytes.Buffer
		if code := runFleet([]string{"ask", "#2"}, strings.NewReader(""), &out, &stderr); code == 0 || !strings.Contains(stderr.String(), "older") {
			t.Fatalf("old daemon: code=%d stderr=%q", code, stderr.String())
		}
		if len(got()) != 0 {
			t.Fatalf("old daemon received %+v", got())
		}
	})

	for _, tc := range []struct {
		name, arg string
		want      proto.AskStatus
	}{
		{"tab address", "#2", proto.AskStatus{Workspace: "w2"}},
		{"pane id", "@pw2", proto.AskStatus{Workspace: "w2", Pane: "pw2"}},
		{"ticket", "ENG-3725", proto.AskStatus{Workspace: "w2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := serve(t, proto.AskStatusLevel)
			var out, stderr bytes.Buffer
			if code := runFleet([]string{"ask", tc.arg}, strings.NewReader(""), &out, &stderr); code != 0 {
				t.Fatalf("fleet ask %s: code=%d stderr=%q", tc.arg, code, stderr.String())
			}
			asks := got()
			if len(asks) != 1 || asks[0] != tc.want {
				t.Fatalf("asks = %+v, want [%+v]", asks, tc.want)
			}
		})
	}
}
