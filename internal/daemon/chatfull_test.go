package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
)

// fullDisk makes the chats folder root unwritable, which stands in for a
// full disk, and returns what gives the space back.
func fullDisk(t *testing.T, root, chat string) (free func()) {
	t.Helper()
	unixPerms(t)
	mode := func(m os.FileMode) {
		for _, dir := range []string{root, filepath.Join(root, chat)} {
			if err := os.Chmod(dir, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	mode(0500)
	free = func() { mode(0700) }
	t.Cleanup(free)
	return free
}

func queueTexts(q []session.QueuedMessage) []string {
	out := []string{}
	for _, m := range q {
		out = append(out, m.Text)
	}
	return out
}

// diskQueue is the queue in the chat's config.json, what a restart reads.
func diskQueue(t *testing.T, root, chat string) []string {
	t.Helper()
	cfg, err := eventlog.ReadConfig(filepath.Join(root, chat))
	if err != nil {
		t.Fatal(err)
	}
	return queueTexts(cfg.Queue)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// TestChatQueueFullDiskRestart: a message queued while the disk is full is
// refused with the reason, so a restart loses nothing pitwall accepted.
func TestChatQueueFullDiskRestart(t *testing.T) {
	parallel(t)
	root := t.TempDir()
	f := &fakes{statsCalls: map[string]int{}}
	prov := &stubProvider{}
	opts := func(o *Options) {
		o.Chats = root
		o.Providers = map[model.Provider]session.Provider{model.ProviderCodex: prov}
	}
	hello := proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: t.TempDir()}
	sock, stop := runWith(t, f, opts)
	gui := dialHello(t, sock, hello)
	r := chatCall[proto.ChatResult](gui, proto.ChatNew{Provider: model.ProviderCodex, Dir: t.TempDir(), Prompt: "long job"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	id := r.Chat
	waitChat(gui, "running", func(s model.State) bool { return chatOf(s).State == session.StateRunning })
	if r := chatCall[proto.ChatResult](gui, proto.ChatSend{Chat: id, Text: "stored"}); r.Code != "" {
		t.Fatalf("queue with space: %+v", r)
	}

	free := fullDisk(t, root, id)
	if r := chatCall[proto.ChatResult](gui, proto.ChatSend{Chat: id, Text: "lost"}); r.Code != "busy" || !strings.Contains(r.Message, "permission denied") {
		t.Fatalf("queue on a full disk: %+v, want busy with the reason", r)
	}
	stop()
	sock, stop = runWith(t, f, opts)
	defer stop()
	gui = dialHello(t, sock, hello)
	waitChat(gui, "chat back", func(s model.State) bool { c := chatOf(s); return c.ID == id && c.Queued == 1 })
	free()
	if r := chatCall[proto.ChatResult](gui, proto.ChatSend{Chat: id, Text: "after", How: "queue"}); r.Code != "" {
		t.Fatalf("queue with space again: %+v", r)
	}
	if got, want := diskQueue(t, root, id), []string{"stored", "after"}; !slices.Equal(got, want) {
		t.Fatalf("queue on disk %q, want %q", got, want)
	}
}

// fullDiskChat is a chat on disk with a turn running and one, two and three
// queued.
func fullDiskChat(t *testing.T) (d *Daemon, drv *stubDriver, root, id string) {
	t.Helper()
	root = t.TempDir()
	d, prov := chatDaemon(t, func(o *Options) { o.Chats = root })
	r := chatDo(t, d, proto.ChatNew{Dir: t.TempDir(), Prompt: "long job"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	id = r.Chat
	eventually(t, "the turn", func() bool { return chatSnap(t, d, id).Busy() })
	for _, text := range []string{"one", "two", "three"} {
		if r := chatDo(t, d, proto.ChatSend{Chat: id, Text: text}); r.Code != "" {
			t.Fatalf("queue %s: %+v", text, r)
		}
	}
	return d, prov.driver(t), root, id
}

// chatSnap is chat id's snapshot, read without saving the chat.
func chatSnap(t *testing.T, d *Daemon, id string) (s session.Snapshot) {
	t.Helper()
	c, err := d.chat(id)
	if err != nil {
		t.Fatal(err)
	}
	if !c.run(func() { s = c.snap }) {
		t.Fatal("the chat is closed")
	}
	return s
}

// TestChatQueueFullDiskChanges: on a full disk every change to the queue is
// refused and leaves the queue as it was, for a client and on disk.
func TestChatQueueFullDiskChanges(t *testing.T) {
	parallel(t)
	d, drv, root, id := fullDiskChat(t)
	drv.steer = nil // it takes a message mid-turn
	queued := chatSnap(t, d, id).QueuedInputs
	two := queued[1].ID
	free := fullDisk(t, root, id)
	for name, m := range map[string]any{
		"edit":     proto.ChatQueue{Chat: id, Action: "edit", ID: two, Text: "changed"},
		"remove":   proto.ChatQueue{Chat: id, Action: "remove", ID: two},
		"move":     proto.ChatQueue{Chat: id, Action: "move", ID: two, Index: 0},
		"separate": proto.ChatQueue{Chat: id, Action: "separate", ID: two},
		"steer":    proto.ChatQueue{Chat: id, Action: "steer", ID: two},
		"replace":  proto.ChatQueue{Chat: id},
		"send":     proto.ChatSend{Chat: id, Text: "four", How: "queue"},
		"join":     proto.ChatSend{Chat: id, Text: "four", Join: true},
	} {
		if r := chatDo(t, d, m); r.Code != "busy" || !strings.Contains(r.Message, "permission denied") {
			t.Errorf("%s on a full disk: %+v, want busy with the reason", name, r)
		}
		if got := chatSnap(t, d, id).QueuedInputs; !slices.EqualFunc(got, queued, func(a, b session.QueuedInput) bool {
			return a.ID == b.ID && a.Text == b.Text && a.Alone == b.Alone
		}) {
			t.Errorf("queue after a refused %s: %+v, want %+v", name, got, queued)
		}
	}
	want := []string{"one", "two", "three"}
	if got := diskQueue(t, root, id); !slices.Equal(got, want) {
		t.Errorf("queue on disk %q, want %q", got, want)
	}
	if got := drv.got(); !slices.Equal(got, []string{"send long job"}) {
		t.Errorf("driver calls %q", got)
	}
	free()
	if r := chatDo(t, d, proto.ChatQueue{Chat: id, Action: "remove", ID: two}); r.Code != "" {
		t.Fatalf("remove with space again: %+v", r)
	}
	if got, want := diskQueue(t, root, id), []string{"one", "three"}; !slices.Equal(got, want) {
		t.Fatalf("queue on disk %q, want %q", got, want)
	}
}

// TestChatFullDiskRecovers: the chat says it is not saved, keeps the queue
// waiting, and once there is space saves itself and sends the queue, with no
// command from a client.
func TestChatFullDiskRecovers(t *testing.T) {
	parallel(t)
	d, drv, root, id := fullDiskChat(t)
	free := fullDisk(t, root, id)
	if r := chatDo(t, d, proto.ChatPin{Chat: id, Pinned: true}); r.Code != "" {
		t.Fatalf("pin: %+v", r)
	}
	drv.end(session.TurnCompleted)
	eventually(t, "the turn's end", func() bool { return !chatSnap(t, d, id).Busy() })
	if r := chatDo(t, d, proto.ChatSend{Chat: id, Text: "four", Join: true}); r.Code != "busy" {
		t.Fatalf("join at idle on a full disk: %+v, want busy", r)
	}
	s := chatSnap(t, d, id)
	if got := systemLines(s); len(got) != 1 || !strings.Contains(got[0], "cannot save this chat: permission denied") {
		t.Fatalf("system lines on a full disk: %q, want one that says it is not saved", got)
	}
	if got := drv.got(); len(got) != 1 || len(s.QueuedInputs) != 3 {
		t.Fatalf("driver calls %q with %d queued; a restart would send what the disk still queues again", got, len(s.QueuedInputs))
	}
	free()
	eventually(t, "the queue to go", func() bool { return len(drv.got()) == 2 })
	eventually(t, "the chat on disk", func() bool {
		cfg, err := eventlog.ReadConfig(filepath.Join(root, id))
		return err == nil && cfg.Pinned && len(cfg.Queue) == 0
	})
	if got := systemLines(chatSnap(t, d, id)); len(got) != 2 || got[1] != "The chat is saved again." {
		t.Fatalf("system lines after the recovery: %q", got)
	}
}

// TestChatFullDiskTranscript: a transcript line the log could not take is in
// the snapshot the chat writes once there is space, with what came after it.
func TestChatFullDiskTranscript(t *testing.T) {
	parallel(t)
	d, drv, root, id := fullDiskChat(t)
	c, err := d.chat(id)
	if err != nil {
		t.Fatal(err)
	}
	c.run(func() { c.unlogged = true; c.failed(os.ErrPermission) }) // as publish does when an append fails
	drv.event(session.Event{Type: session.EventContent, ItemID: "a1", Kind: session.KindAssistantText, Text: "while full"})
	eventually(t, "the save", func() bool { return slices.Contains(systemLines(chatSnap(t, d, id)), "The chat is saved again.") })
	drv.event(session.Event{Type: session.EventContent, ItemID: "a2", Kind: session.KindAssistantText, Text: "after"})
	eventually(t, "the last line", func() bool {
		return slices.ContainsFunc(chatSnap(t, d, id).Content, func(it session.Item) bool { return it.ID == "a2" })
	})
	want := chatSnap(t, d, id)
	copied := t.TempDir() // Open may change the files, and the chat is still open
	if err := os.CopyFS(copied, os.DirFS(filepath.Join(root, id))); err != nil {
		t.Fatal(err)
	}
	l, _, got, _, err := eventlog.Open(copied)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ids := func(s session.Snapshot) (out []string) {
		for _, it := range s.Content {
			out = append(out, it.ID)
		}
		return out
	}
	if !slices.Equal(ids(got), ids(want)) {
		t.Fatalf("transcript on disk %q, want %q", ids(got), ids(want))
	}
}

// noFolderSync makes the folder sync after a write to the chat's folder
// fail: the new file is in place, but a power cut may bring the old one back.
func noFolderSync(t *testing.T, root, chat string) (fix func()) {
	t.Helper()
	unixPerms(t)
	dir := filepath.Join(root, chat)
	if err := os.Chmod(dir, 0300); err != nil { // files can come and go, the folder does not open
		t.Fatal(err)
	}
	fix = func() {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(fix)
	return fix
}

// TestChatQueueFolderSyncRestart: a message that reached config.json is
// accepted although the folder did not sync, because a restart loads it. The
// chat says it is not saved.
func TestChatQueueFolderSyncRestart(t *testing.T) {
	parallel(t)
	root := t.TempDir()
	f := &fakes{statsCalls: map[string]int{}}
	opts := func(o *Options) {
		o.Chats = root
		o.Providers = map[model.Provider]session.Provider{model.ProviderCodex: &stubProvider{}}
	}
	hello := proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: t.TempDir()}
	sock, stop := runWith(t, f, opts)
	gui := dialHello(t, sock, hello)
	r := chatCall[proto.ChatResult](gui, proto.ChatNew{Provider: model.ProviderCodex, Dir: t.TempDir(), Prompt: "long job"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	id := r.Chat
	waitChat(gui, "running", func(s model.State) bool { return chatOf(s).State == session.StateRunning })
	fix := noFolderSync(t, root, id)
	if r := chatCall[proto.ChatResult](gui, proto.ChatSend{Chat: id, Text: "kept"}); r.Code != "" {
		t.Fatalf("queue without a folder sync: %+v, want it accepted: a restart sends it", r)
	}
	if got, want := diskQueue(t, root, id), []string{"kept"}; !slices.Equal(got, want) {
		t.Fatalf("queue on disk %q, want %q", got, want)
	}
	stop()
	fix()
	sock, stop = runWith(t, f, opts)
	defer stop()
	gui = dialHello(t, sock, hello)
	waitChat(gui, "chat back", func(s model.State) bool { c := chatOf(s); return c.ID == id && c.Queued == 1 })
}

// TestChatFolderSyncRecovers: without a folder sync the chat says so and
// sends nothing from the queue, whose mark a power cut could undo, until the
// folder syncs.
func TestChatFolderSyncRecovers(t *testing.T) {
	parallel(t)
	d, drv, root, id := fullDiskChat(t)
	drv.steer = nil // it takes a message mid-turn
	fix := noFolderSync(t, root, id)
	if r := chatDo(t, d, proto.ChatQueue{Chat: id, Action: "steer", ID: chatSnap(t, d, id).QueuedInputs[1].ID}); r.Code != "busy" {
		t.Fatalf("steer without a folder sync: %+v, want busy", r)
	}
	drv.end(session.TurnCompleted)
	eventually(t, "the turn's end", func() bool { return !chatSnap(t, d, id).Busy() })
	s := chatSnap(t, d, id)
	if got := systemLines(s); len(got) != 1 || !strings.Contains(got[0], "cannot save this chat: permission denied") {
		t.Fatalf("system lines %q, want one that says it is not saved", got)
	}
	if got := drv.got(); len(got) != 1 || len(s.QueuedInputs) != 3 {
		t.Fatalf("driver calls %q with %d queued, want nothing sent", got, len(s.QueuedInputs))
	}
	fix()
	eventually(t, "the queue to go", func() bool { return len(drv.got()) == 2 })
}

// TestChatQueueWaitsForTranscript: a turn's end the log could not take holds
// the queue until the transcript is on disk, also while config.json can be
// written.
func TestChatQueueWaitsForTranscript(t *testing.T) {
	parallel(t)
	d, drv, root, id := fullDiskChat(t)
	c, err := d.chat(id)
	if err != nil {
		t.Fatal(err)
	}
	c.run(func() { c.log.Close() }) // appends fail, config.json does not
	drv.end(session.TurnCompleted)
	eventually(t, "the turn's end", func() bool { return !chatSnap(t, d, id).Busy() || len(drv.got()) > 1 })
	if r := chatDo(t, d, proto.ChatSend{Chat: id, Text: "four", How: "queue"}); r.Code != "" {
		t.Fatalf("queue with a writable config: %+v", r)
	}
	if got := drv.got(); len(got) != 1 {
		t.Fatalf("driver calls %q before the transcript was saved", got)
	}
	if got, want := diskQueue(t, root, id), []string{"one", "two", "three", "four"}; !slices.Equal(got, want) {
		t.Fatalf("queue on disk %q, want %q", got, want)
	}
	c.run(func() {
		if c.log, _, _, _, err = eventlog.Open(filepath.Join(root, id)); err != nil {
			t.Error(err)
		}
	})
	eventually(t, "the queue to go", func() bool { return len(drv.got()) == 2 })
}
