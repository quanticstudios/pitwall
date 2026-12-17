package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

func enableFleetHistory(t *testing.T, d *Daemon) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fleet-messages.jsonl")
	d.mu.Lock()
	d.fleetJournal.open(path)
	d.mu.Unlock()
	t.Cleanup(d.closeFleetJournal)
}

func TestFleetMessagesSocketPages(t *testing.T) {
	f := &fakes{}
	f.saved.Sessions = []model.Session{{ID: "s", Name: "work"}, {ID: "other", Name: "other"}}
	f.saved.Workspaces = []model.Workspace{{ID: "worker", SessionID: "s"}, {ID: "outside", SessionID: "other"}}
	path := filepath.Join(t.TempDir(), "fleet.jsonl")
	at := time.Now().UTC()
	file, err := os.Create(path)
	must(t, err)
	enc := json.NewEncoder(file)
	for _, m := range []model.FleetMessage{
		{ID: "z", At: at, Seq: 1, To: model.FleetActor{Workspace: "worker"}},
		{ID: "a", At: at, Seq: 2, To: model.FleetActor{Workspace: "worker"}},
		{ID: "next", At: at.Add(time.Second), Seq: 3, To: model.FleetActor{Workspace: "worker"}},
		{ID: "outside", At: at.Add(2 * time.Second), Seq: 4, To: model.FleetActor{Workspace: "outside"}},
	} {
		must(t, enc.Encode(m))
	}
	must(t, file.Close())
	d, sock, stop := runDaemon(t, f, func(o *Options) { o.FleetMessages = path })
	defer stop()
	c := dialHello(t, sock, proto.Hello{Kind: "cli", Version: proto.Version, Level: proto.Level})
	query := proto.FleetMessages{ID: 1, Since: at, Session: "s", Limit: 1}
	read := func(want string) {
		t.Helper()
		r := c.waitFor("fleet page", func(m any) bool { _, ok := m.(proto.FleetMessagesResult); return ok }).(proto.FleetMessagesResult)
		if r.Err != "" || r.ID != query.ID || len(r.Messages) != 1 || r.Messages[0].ID != want {
			t.Fatalf("page for %+v: %+v, want %s", query, r, want)
		}
	}
	func() {
		d.fleetJournal.disk.Lock()
		defer d.fleetJournal.disk.Unlock()
		c.send(query)
		c.send(proto.Sync{})
		c.waitFor("sync during a blocked journal read", func(m any) bool { _, ok := m.(proto.StateMsg); return ok })
	}()
	read("z")
	query.ID++
	query.AfterSeq, query.AfterID = 1, "z"
	c.send(query)
	read("a")
	query.ID++
	query.AfterSeq, query.AfterID = 2, "gone-from-the-journal"
	c.send(query)
	read("next")
	query.ID++
	query.AfterSeq, query.AfterID = 0, ""
	query.Since = at.Add(time.Second)
	c.send(query)
	read("next")
}

func expectFleetMessage(t *testing.T, m model.FleetMessage, kind model.FleetMessageKind, state model.FleetMessageState, from model.FleetActorKind, pane string) {
	t.Helper()
	if m.ID == "" || m.At.IsZero() || m.Kind != kind || m.State != state || m.From.Kind != from || m.To.Pane != pane {
		t.Fatalf("message = %+v, want %s %s from %s to %s", m, kind, state, from, pane)
	}
}

func TestFleetMessageSendTransitions(t *testing.T) {
	t.Parallel()
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	enableFleetHistory(t, d)
	claudeHook(t, d, "wa", `{"hook_event_name":"UserPromptSubmit","prompt":"working"}`)
	send := func(from, text string) {
		t.Helper()
		must(t, d.handle(t.Context(), proto.Send{Pane: "wa", From: from, Text: text}))
	}
	send("pa", "review the fix")
	got := d.RecentFleetMessages("p")
	if len(got) != 1 {
		t.Fatalf("queued history = %+v", got)
	}
	queued := got[0]
	expectFleetMessage(t, queued, model.FleetSend, model.FleetQueued, model.FleetOrchestrator, "wa")
	if queued.From.Pane != "pa" || queued.From.Workspace != "p" || queued.To.Workspace != "w" {
		t.Fatalf("addresses = %+v", queued)
	}
	claudeHook(t, d, "wa", `{"hook_event_name":"Stop","last_assistant_message":"done"}`)
	waitUntil(t, "queued message recorded as delivered", func() bool {
		return d.RecentFleetMessages("p")[0].State == model.FleetDelivered
	})
	got, err := d.FleetMessages(queued.At, "w", 0)
	must(t, err)
	if len(got) != 1 || got[0].ID != queued.ID || !got[0].At.Equal(queued.At) || got[0].State != model.FleetDelivered {
		t.Fatalf("delivered history = %+v, queued = %+v", got, queued)
	}
	send("", "drop when this pane closes")
	pending := d.RecentFleetMessages("p")[1]
	must(t, d.handle(t.Context(), proto.ClosePane{Pane: "wa"}))
	got = d.RecentFleetMessages("p")
	if len(got) != 2 || got[1].ID != pending.ID {
		t.Fatalf("history after close = %+v", got)
	}
	expectFleetMessage(t, got[1], model.FleetSend, model.FleetDropped, model.FleetUnknown, "wa")
}

func TestFleetMessagePrompt(t *testing.T) {
	d, f := talkDaemon(t)
	enableFleetHistory(t, d)
	for _, m := range []proto.Prompt{{Pane: "a", From: "b", Text: "review"}, {Pane: "b", Text: "check"}} {
		claudeHook(t, d, m.Pane, `{"hook_event_name":"Stop","last_assistant_message":"done"}`)
		must(t, d.prompt(m))
	}
	got := d.RecentFleetMessages("w")
	if len(got) != 2 {
		t.Fatalf("prompt history = %+v", got)
	}
	expectFleetMessage(t, got[0], model.FleetPrompt, model.FleetDelivered, model.FleetOrchestrator, "a")
	expectFleetMessage(t, got[1], model.FleetPrompt, model.FleetDelivered, model.FleetUnknown, "b")
	if got[0].From.Pane != "b" || got[0].Excerpt != "review" || gotAfter(t, f.pane(0), 0, len("review\r")) != "review\r" {
		t.Fatalf("prompt = %+v", got[0])
	}
}

func TestFleetMessageBroadcastRecipients(t *testing.T) {
	t.Parallel()
	d, f := talkDaemon(t)
	enableFleetHistory(t, d)
	for _, pane := range []string{"a", "b"} {
		claudeHook(t, d, pane, `{"hook_event_name":"UserPromptSubmit","prompt":"working"}`)
	}
	must(t, d.BroadcastFleet("", []string{"a", "b", "a"}, "check in"))
	must(t, d.handle(t.Context(), proto.OpenPane{WorkspaceID: "w", Target: "a"}))
	must(t, d.handle(t.Context(), proto.ClosePane{Pane: "b"}))
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"done"}`)
	waitUntil(t, "broadcast delivery", func() bool {
		return d.RecentFleetMessages("w")[0].State == model.FleetDelivered
	})
	got, err := d.FleetMessages(time.Time{}, "w", 0)
	must(t, err)
	if len(got) != 2 || got[0].Broadcast == "" || got[0].Broadcast != got[1].Broadcast || got[0].ID == got[1].ID {
		t.Fatalf("broadcast = %+v", got)
	}
	expectFleetMessage(t, got[0], model.FleetBroadcast, model.FleetDelivered, model.FleetUnknown, "a")
	expectFleetMessage(t, got[1], model.FleetBroadcast, model.FleetDropped, model.FleetUnknown, "b")
	if f.pane(2).got() != "" {
		t.Fatalf("new pane received %q", f.pane(2).got())
	}
}

func TestFleetMessageFormAnswers(t *testing.T) {
	d, _ := talkDaemon(t)
	enableFleetHistory(t, d)
	owner := &client{}
	const desktop = `<form title="Review"><input id="password"/><input id="note"/><button id="go">Proceed</button></form>`
	must(t, d.openForm(owner, proto.OpenForm{Pane: "a", ID: "desktop", Spec: desktop}))
	answers := `{"button":"go","password":"private-value","note":"free text"}`
	must(t, d.handle(t.Context(), proto.FormAnswer{ID: "desktop", Answers: answers}))
	if got := owner.msgs[0].(proto.FormAnswer).Answers; got != answers {
		t.Fatalf("form owner got %q", got)
	}
	must(t, d.openForm(owner, proto.OpenForm{Pane: "b", ID: "phone", Spec: `<form><button id="ok">Accept</button></form>`}))
	if err := d.phoneFormAnswer("phone", "outside-spec", false); err == nil {
		t.Fatal("accepted a button outside the spec")
	}
	must(t, d.phoneFormAnswer("phone", "ok", false))
	d.closeFleetJournal()
	path := d.fleetJournal.path
	data, err := os.ReadFile(path)
	must(t, err)
	got, err := logs.ReadJSONL(path, func(m model.FleetMessage) bool { return true })
	must(t, err)
	if len(got) != 2 || got[0].Excerpt != "Proceed" || got[1].Excerpt != "Accept" ||
		strings.Contains(string(data), "private-value") || strings.Contains(string(data), "free text") {
		t.Fatalf("form history = %+v", got)
	}
	expectFleetMessage(t, got[0], model.FleetForm, model.FleetDelivered, model.FleetYou, "a")
	expectFleetMessage(t, got[1], model.FleetForm, model.FleetDelivered, model.FleetYou, "b")
}

func TestFleetMessageManagedAnswer(t *testing.T) {
	d, _ := talkDaemon(t)
	enableFleetHistory(t, d)
	d.mu.Lock()
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "managed", Chat: "chat", Parent: "w"})
	d.mu.Unlock()
	req := session.InputRequest{ID: "ask", Questions: []session.Question{{ID: "known"}}}
	c := &chat{id: "chat", drv: &stubDriver{}, snap: session.Snapshot{SessionID: "chat", PendingUserInputs: []session.InputRequest{req}}}
	m := proto.ChatAnswer{Chat: "chat", Request: "ask", Answers: map[string][]string{"known": {"Blue"}, "unasked": {"Ignore"}}}
	must(t, d.chatAnswer(t.Context(), c, m))
	if err := d.chatAnswer(t.Context(), c, m); err == nil {
		t.Fatal("answered the same request twice")
	}
	c.snap.PendingUserInputs, c.drv = []session.InputRequest{req}, nil
	if err := d.chatAnswer(t.Context(), c, m); err == nil {
		t.Fatal("answered without a driver")
	}
	got := d.RecentFleetMessages("w")
	if len(got) != 1 || got[0].Excerpt != "Blue" || got[0].To.Workspace != "managed" {
		t.Fatalf("managed answers = %+v", got)
	}
	expectFleetMessage(t, got[0], model.FleetAnswer, model.FleetDelivered, model.FleetYou, "")
}

func TestFleetMessageRedactionAndClamp(t *testing.T) {
	d, _ := talkDaemon(t)
	enableFleetHistory(t, d)
	const token = "abc123-example"
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"done"}`)
	text := "token=" + token + "\n" + strings.Repeat("界", 255)
	must(t, d.prompt(proto.Prompt{Pane: "a", Text: text}))
	d.closeFleetJournal()
	b, err := os.ReadFile(d.fleetJournal.path)
	must(t, err)
	if strings.Contains(string(b), token) {
		t.Fatal("journal contained the token")
	}
	got := d.RecentFleetMessages("w")
	if len(got) != 1 || !strings.HasPrefix(got[0].Excerpt, "token="+logs.Redacted) || utf8.RuneCountInString(got[0].Excerpt) != 240 {
		t.Fatalf("redacted history = %+v", got)
	}
}

func TestFleetMessageWindowAndRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fleet-messages.jsonl")
	now := time.Now().In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UTC()
	write := func(path string, messages []model.FleetMessage) {
		t.Helper()
		f, err := os.Create(path)
		must(t, err)
		enc := json.NewEncoder(f)
		for _, m := range messages {
			must(t, enc.Encode(m))
		}
		must(t, f.Close())
	}
	const pageSize = 64
	messages := make([]model.FleetMessage, fleetRecentLimit+2)
	for i := range messages {
		offset := i - 1
		if pageSize <= i && i <= pageSize+2 {
			offset = pageSize - 1
		}
		messages[i] = model.FleetMessage{ID: fmt.Sprintf("%03d", i), At: today.Add(time.Duration(offset) * time.Nanosecond),
			To: model.FleetActor{Workspace: "worker", Orchestrator: "owner"}, State: model.FleetDelivered}
	}
	last := messages[len(messages)-1]
	messages[len(messages)-1].State = model.FleetQueued
	slices.Reverse(messages)
	write(path+".1", messages)
	slices.Reverse(messages)
	messages[len(messages)-1] = last
	write(path, []model.FleetMessage{last, {ID: "other", At: today, To: model.FleetActor{Workspace: "unrelated"}}})
	d, _ := talkDaemonWith(t, func(o *Options) { o.FleetMessages = path })
	t.Cleanup(d.closeFleetJournal)
	page, err := d.FleetMessages(today, "owner", pageSize)
	must(t, err)
	want := messages[1:]
	for start := 0; start < len(want); start += pageSize {
		end := min(start+pageSize, len(want))
		if !slices.Equal(page, want[start:end]) {
			t.Fatalf("page starting at %d = %+v", start, page)
		}
		cursor := page[len(page)-1]
		page, err = d.FleetMessagesAfter(cursor.At, cursor.ID, "owner", pageSize)
		must(t, err)
	}
	if len(page) != 0 {
		t.Fatalf("extra page = %+v", page)
	}
	short, err := d.NewestFleetMessages(today, "worker", 2)
	must(t, err)
	if !slices.Equal(short, []model.FleetMessage{last, messages[len(messages)-2]}) {
		t.Fatalf("newest messages = %+v", short)
	}
	if recent := d.RecentFleetMessages("owner"); len(recent) != fleetRecentLimit || recent[len(recent)-1].ID != last.ID {
		t.Fatalf("live history has %d rows, want %d", len(recent), fleetRecentLimit)
	}
}

func TestFleetMessageSameTimestamp(t *testing.T) {
	at := time.Unix(10, 0).UTC()
	path := filepath.Join(t.TempDir(), "fleet-messages.jsonl")
	open := func() *Daemon {
		d, _ := talkDaemonWith(t, func(o *Options) { o.FleetMessages = path })
		d.fleetJournal.now = func() time.Time { return at }
		t.Cleanup(d.closeFleetJournal)
		return d
	}
	send := func(d *Daemon, id string) model.FleetMessage {
		d.mu.Lock()
		defer d.mu.Unlock()
		m := d.newFleetMessage(model.FleetActor{Kind: model.FleetYou}, "a", model.FleetSend, id)
		m.ID = id
		d.fleetJournal.add(m, model.FleetQueued)
		return m
	}
	d := open()
	first, second := send(d, "z"), send(d, "a")
	if got := d.RecentFleetMessages("w"); len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Fatalf("recent history = %+v, want z then a", got)
	}
	page, err := d.FleetMessages(at, "w", 1)
	must(t, err)
	if len(page) != 1 || page[0].ID != first.ID {
		t.Fatalf("first page = %+v, want z", page)
	}
	cursor := page[0]
	d.mu.Lock()
	d.fleetJournal.add(first, model.FleetDelivered)
	d.mu.Unlock()
	d.closeFleetJournal()

	d = open()
	third := send(d, "m")
	if first.Seq == 0 || second.Seq != first.Seq+1 || third.Seq != second.Seq+1 {
		t.Fatalf("sequences = %d, %d, %d", first.Seq, second.Seq, third.Seq)
	}
	for _, want := range []model.FleetMessage{second, third} {
		page, err = d.FleetMessagesAfter(cursor.At, cursor.ID, "w", 1)
		must(t, err)
		want.State = model.FleetQueued
		if len(page) != 1 || page[0] != want {
			t.Fatalf("page after %s = %+v, want %+v", cursor.ID, page, want)
		}
		cursor = page[0]
	}
	page, err = d.FleetMessagesAfter(cursor.At, cursor.ID, "w", 1)
	must(t, err)
	if len(page) != 0 {
		t.Fatalf("extra page = %+v", page)
	}
}

type failedFleetWriter struct {
	started chan struct{}
	release chan struct{}
}

func (w failedFleetWriter) Write([]byte) (int, error) {
	select {
	case w.started <- struct{}{}:
	default:
	}
	<-w.release
	return 0, errors.New("disk unavailable")
}

func TestFleetMessageWriteFailureDoesNotDelayOrResend(t *testing.T) {
	t.Parallel()
	d, f := talkDaemon(t)
	enableFleetHistory(t, d)
	d.closeFleetJournal()
	out := failedFleetWriter{started: make(chan struct{}, 1), release: make(chan struct{})}
	d.mu.Lock()
	d.fleetJournal.writer = logs.NewWriter("test ", nil, out)
	d.mu.Unlock()
	release := sync.OnceFunc(func() { close(out.release) })
	t.Cleanup(release)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"done"}`)
	sent := make(chan error, 1)
	go func() {
		_, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "once", Wait: true})
		sent <- err
	}()
	select {
	case <-out.started:
	case <-time.After(3 * time.Second):
		t.Fatal("journal writer did not start")
	}
	select {
	case err := <-sent:
		must(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("send waited for the journal writer")
	}
	release()
	d.closeFleetJournal()
	d.deliver("a")
	want := scriptHeader + "once\r"
	if got := gotAfter(t, f.pane(0), 0, len(want)); got != want {
		t.Fatalf("pane input = %q", got)
	}
}
