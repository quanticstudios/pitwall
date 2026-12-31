package web

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

const actToken = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// fakeActor is a fleet with one tab and two queued tasks that keeps what
// it was asked to do.
type fakeActor struct {
	mu  sync.Mutex
	did []any
}

func (f *fakeActor) add(v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, v)
}

func (f *fakeActor) all() []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.did)
}

func (f *fakeActor) FleetState() model.State { return f.State() }
func (f *fakeActor) State() model.State {
	return model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Tasks: []model.Task{
			{ID: "t1", SessionID: "s", Dir: "/r", Cmd: []string{"claude", "fix it with ghp_abcdefghijklmnopqrstuvwxyz0123456789"}},
			{ID: "t2", SessionID: "s", Dir: "/r", Cmd: []string{"codex", "second"}},
		},
	}
}
func (f *fakeActor) Watch(func(), func(string, int)) func() { return func() {} }
func (f *fakeActor) WorkerQuestion(tab string) (*WorkerQuestion, error) {
	if tab != "w" {
		return nil, ControlError("not-found", "no tab "+tab)
	}
	return &WorkerQuestion{ID: "q1", Tab: "w", Pane: "p", Kind: "question", Prompt: "Which?", Options: []WorkerOption{{Label: "One"}}}, nil
}
func (f *fakeActor) AnswerWorker(a WorkerAnswer) error {
	f.add(a)
	return nil
}
func (f *fakeActor) MoveTask(id, before string) error {
	f.add([2]string{id, before})
	return nil
}
func (f *fakeActor) Act(_ context.Context, req any) error {
	f.add(req)
	return nil
}

// TestFleetActScope: only the fleet.act token is welcomed with the fleet
// commands and runs them; the plain and git.write tokens are refused each.
func TestFleetActScope(t *testing.T) {
	f := &fakeActor{}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats, s.Fleet = newFakeChats(t), f
	s.GitWrite, s.FleetAct = fixed(gitToken), fixed(actToken)
	var v viewer

	frames := []map[string]any{
		{"type": "readWorkerQuestion", "tab": "w"},
		{"type": "answerWorker", "tab": "w", "question": "q1", "option": 0},
		{"type": "queueList"},
		{"type": "queueStart", "task": "t1"},
		{"type": "queueMove", "task": "t2", "before": "t1"},
		{"type": "queueDrop", "task": "t1"},
		{"type": "respawnAs", "tab": "w", "pane": "p", "preset": "Deep"},
	}
	for _, tok := range []string{goodToken, gitToken} {
		c, _ := dial(t, hs, "", "")
		c.send(t, hi(tok, Protocol))
		caps := c.json(t)["capabilities"].([]any)
		if slices.Contains(caps, any(FleetScope)) {
			t.Fatalf("capabilities %v offer %s", caps, FleetScope)
		}
		for i, frame := range frames {
			if slices.Contains(caps, frame["type"]) {
				t.Fatalf("capabilities %v offer %s", caps, frame["type"])
			}
			frame["id"] = string(rune('a' + i))
			c.send(t, frame)
			if m := expectResult(t, &v, c, frame["id"].(string), false); m["code"] != "refused" {
				t.Fatalf("%s without the scope: %v", frame["type"], m)
			}
		}
	}
	if did := f.all(); len(did) != 0 {
		t.Fatalf("a refused command ran: %v", did)
	}

	c, _ := dial(t, hs, "", "")
	c.send(t, hi(actToken, Protocol))
	caps := c.json(t)["capabilities"].([]any)
	if !slices.Contains(caps, any(FleetScope)) || !slices.Contains(caps, any("listSessions")) || slices.Contains(caps, any(GitScope)) {
		t.Fatalf("fleet.act capabilities %v", caps)
	}
	got := map[string]map[string]any{}
	for _, frame := range frames {
		if !slices.Contains(caps, frame["type"]) {
			t.Fatalf("capabilities %v lack %s", caps, frame["type"])
		}
		c.send(t, frame)
		m := expectResult(t, &v, c, frame["id"].(string), true)
		if errs := validate(schemaRoot(t), schemaRoot(t), any(m), "frame"); len(errs) > 0 {
			t.Fatalf("%s result: %v", frame["type"], errs)
		}
		got[frame["type"].(string)], _ = m["data"].(map[string]any)
	}
	if q, _ := got["readWorkerQuestion"]["workerQuestion"].(map[string]any); q["id"] != "q1" || q["prompt"] != "Which?" {
		t.Fatalf("question %v", got["readWorkerQuestion"])
	}
	tasks := got["queueList"]["tasks"].([]any)
	if len(tasks) != 2 || tasks[0].(map[string]any)["title"] != "fix it with [redacted]" {
		t.Fatalf("tasks %v", tasks)
	}
	zero := 0
	want := []any{
		WorkerAnswer{Tab: "w", Question: "q1", Option: &zero},
		proto.DropTask{ID: "t1", Start: true},
		[2]string{"t2", "t1"},
		proto.DropTask{ID: "t1"},
		proto.RespawnAs{Workspace: "w", Pane: "p", Preset: "Deep"},
	}
	if did := f.all(); !reflect.DeepEqual(did, want) {
		t.Fatalf("did %+v, want %+v", did, want)
	}
	for i, frame := range []map[string]any{
		{"type": "answerWorker", "tab": "w", "question": "q1"},
		{"type": "answerWorker", "tab": "w", "question": "q1", "option": 0, "text": "x"},
		{"type": "answerWorker", "tab": "w", "question": "q1", "action": "jump"},
		{"type": "answerWorker", "tab": "w", "option": 0},
		{"type": "answerWorker", "tab": "w", "question": "q1", "option": 0, "force": true},
		{"type": "queueMove"},
		{"type": "respawnAs", "tab": "w", "preset": "Deep"},
	} {
		frame["id"] = string(rune('p' + i))
		c.send(t, frame)
		if m := expectResult(t, &v, c, frame["id"].(string), false); m["code"] != "invalid" {
			t.Fatalf("%v: %v", frame, m)
		}
	}
	c.send(t, map[string]any{"type": "queueDrop", "id": "z", "task": "gone"})
	if m := expectResult(t, &v, c, "z", false); m["code"] != "not-found" {
		t.Fatalf("a task that is gone: %v", m)
	}
}

// TestFleetActNeedsGrant: a server with no fleet.act token granted takes
// none, and web.json gets one only from GrantFleet.
func TestFleetActNeedsGrant(t *testing.T) {
	s, hs := newServer(t, fixed(goodToken))
	s.Chats, s.Fleet, s.FleetAct = newFakeChats(t), &fakeActor{}, fixed("")
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(actToken, Protocol))
	if code, _ := c.closed(t); code != 4001 {
		t.Fatalf("close code %d, want 4001", code)
	}

	path := filepath.Join(t.TempDir(), "web.json")
	g, _ := Grant(path, true)
	if g.FleetAct != "" {
		t.Fatalf("git.write granted fleet.act: %+v", g)
	}
	f, err := GrantFleet(path, true)
	if err != nil || !tokenRe.MatchString(f.FleetAct) || f.FleetAct == f.Token || f.GitWrite != g.GitWrite {
		t.Fatalf("grant: %+v %v", f, err)
	}
	r, _ := Rotate(path)
	if r.FleetAct == f.FleetAct || !tokenRe.MatchString(r.FleetAct) {
		t.Fatalf("rotate kept the fleet.act token: %+v", r)
	}
	if f, _ := GrantFleet(path, false); f.FleetAct != "" || f.GitWrite != r.GitWrite || f.Token != r.Token {
		t.Fatalf("revoke: %+v", f)
	}
	if r, _ := Rotate(path); r.FleetAct != "" {
		t.Fatalf("rotate granted fleet.act: %+v", r)
	}
}
