package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/fake"
)

// holding are the files under root that hold value.
func holding(t *testing.T, root, value string) (out []string) {
	t.Helper()
	must(t, filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if bytes.Contains(b, []byte(value)) {
			out = append(out, p)
		}
		return err
	}))
	return out
}

func gone(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

func TestSecretDeadline(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		d := &Daemon{st: model.State{Panes: []model.Pane{{ID: "a", Provider: model.ProviderClaude}}}}
		saved := d.saveSecret(proto.SecretSave{Chat: "a", Value: "unused"})
		if saved.Err != "" {
			t.Fatal(saved.Err)
		}
		// A busy chat cannot receive commands until the provider returns.
		c := d.newChat("busy", nil, "")
		defer c.cancel()
		defer close(c.quit)
		d.chats = map[string]*chat{c.id: c}
		busy := d.saveSecret(proto.SecretSave{Chat: c.id, Value: "unused"})
		if busy.Err != "" {
			t.Fatal(busy.Err)
		}
		// Restart with the deadline between two minute checks.
		time.Sleep(24*time.Hour - 10*time.Second)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go d.secretLoop(ctx)
		time.Sleep(10*time.Second - time.Nanosecond)
		synctest.Wait()
		_, err := os.Stat(busy.Path)
		must(t, err)
		_, err = os.Stat(saved.Path)
		must(t, err)
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if !gone(busy.Path) {
			t.Fatal("the busy chat kept an unqueued secret at its 24-hour deadline")
		}
		if !gone(saved.Path) {
			t.Fatal("the unqueued secret remains at its 24-hour deadline")
		}
	})
}

// A secret for a pane's agent is a file only the user can read. It goes
// with the pane, or after a day unless a message still needs it.
func TestSecretFile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	d, f, _ := remoteDaemon(t)
	value := "v4lue-" + strings.Repeat("aB3", 8)
	r := d.saveSecret(proto.SecretSave{Chat: "a", ID: "s1", Value: value})
	if r.Err != "" || r.Chat != "a" || r.ID != "s1" || filepath.Dir(r.Path) != secretsDir("a") {
		t.Fatalf("saved %+v", r)
	}
	if b, err := os.ReadFile(r.Path); err != nil || string(b) != value {
		t.Fatalf("file %q, %v", b, err)
	}
	if runtime.GOOS != "windows" { // Windows has no mode bits
		for p, want := range map[string]os.FileMode{r.Path: 0o600, secretsDir("a"): 0o700, secretsDir(""): 0o700} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: mode %v, %v; want %v", p, fi.Mode().Perm(), err, want)
			}
		}
	}
	for _, m := range []proto.SecretSave{{Chat: "nope", Value: value}, {Chat: "", Value: value}, {Chat: "../a", Value: value}, {Chat: "a"},
		{Chat: "a", Value: value + strings.Repeat("x", proto.MaxSecret)}} {
		if r := d.saveSecret(m); r.Err == "" || r.Path != "" || strings.Contains(r.Err, value) {
			t.Errorf("save for %q: %+v", m.Chat, r)
		}
	}

	second := d.saveSecret(proto.SecretSave{Chat: "a", Value: value}).Path
	if second == r.Path || second == "" {
		t.Fatalf("a second secret at %q", second)
	}
	d.sweepSecrets(time.Now().Add(23*time.Hour + time.Minute))
	if gone(second) || gone(r.Path) {
		t.Fatal("a secret went before its day was over")
	}
	d.mu.Lock()
	d.mail.chat["a"] = &chatQueue{rows: []chatRow{{in: session.QueuedInput{ID: "q", Text: "use [Secret K, saved at " + r.Path + "]"}}}}
	d.mu.Unlock()
	dayLater := time.Now().Add(24 * time.Hour)
	d.sweepSecrets(dayLater)
	if gone(r.Path) || !gone(second) {
		t.Fatalf("a day on: the queued one gone %v, the other gone %v", gone(r.Path), gone(second))
	}
	d.mu.Lock()
	d.mail.chat["a"].sending = d.mail.chat["a"].rows
	d.mail.chat["a"].rows = nil
	d.mu.Unlock()
	d.sweepSecrets(dayLater)
	if gone(r.Path) {
		t.Fatal("active send lost its secret")
	}
	d.mu.Lock()
	delete(d.mail.chat, "a")
	d.mail.queue["a"] = []letter{{text: "use " + r.Path}}
	d.mu.Unlock()
	d.sweepSecrets(dayLater)
	if gone(r.Path) {
		t.Fatal("pending mail lost its secret")
	}
	d.mu.Lock()
	delete(d.mail.queue, "a")
	d.mu.Unlock()
	d.sweepSecrets(dayLater)
	if !gone(r.Path) {
		t.Fatal("the sent secret stays")
	}
	reply, _ := d.chatRequest(context.Background(), proto.ChatSend{Chat: "a", Text: "use [Secret K, saved at " + r.Path + "]"})
	if res := reply.(proto.ChatResult); res.Code != "invalid" || !strings.Contains(res.Message, "expired") || strings.Contains(res.Message, value) {
		t.Fatalf("expired pane send: %+v", res)
	}
	pane := f.pane(0)
	pane.mu.Lock()
	typed := len(pane.input)
	pane.mu.Unlock()
	if typed != 0 {
		t.Fatal("expired message reached the pane")
	}

	last := d.saveSecret(proto.SecretSave{Chat: "a", Value: value}).Path
	if err := haveSecrets("a", "use "+last+" now"); err != nil {
		t.Fatal(err)
	}
	must(t, os.MkdirAll(secretsDir("closed"), 0o700)) // a crash left it
	d.sweepSecrets(time.Now())
	if !gone(secretsDir("closed")) || gone(last) {
		t.Fatal("the sweep kept a closed chat's folder, or took an open one's")
	}
	d.mu.Lock()
	closing := d.removePane("a")
	d.mu.Unlock()
	closeAll(closing)
	if !gone(secretsDir("a")) {
		t.Fatal("the pane closed and its secrets stay")
	}
}

// Over the wire and a restart: the value is in the secret's own file and
// in nothing else the daemon writes or logs, a queued message keeps the
// file past its day, and archiving the chat deletes it.
func TestSecretRestart(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	var logged lockedBuf
	prev := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(prev)

	value := "v4lue-" + strings.Repeat("aB3", 8)
	f := &fakes{statsCalls: map[string]int{}}
	opts := func(o *Options) {
		o.Chats, o.Queues = filepath.Join(state, "pitwall", "chats"), filepath.Join(state, "pitwall", "queues.json")
		chatProvider(fake.Options{})(o)
	}
	hello := proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: t.TempDir()}
	d, sock, stop := runDaemon(t, f, opts)
	gui := dialHello(t, sock, hello)
	chat := chatCall[proto.ChatResult](gui, proto.ChatNew{Dir: t.TempDir(), Provider: model.ProviderClaude, Prompt: "approval"}).Chat
	waitChat(gui, "approval", func(s model.State) bool { return chatOf(s).Pending == 1 })
	saved := chatCall[proto.SecretSaved](gui, proto.SecretSave{Chat: chat, ID: "s1", Value: value})
	if saved.Err != "" || saved.Path == "" || saved.ID != "s1" {
		t.Fatalf("saved %+v", saved)
	}
	text := "use [Secret K, saved at " + saved.Path + "]"
	if r := chatCall[proto.ChatResult](gui, proto.ChatSend{Chat: chat, Text: text, How: "queue"}); r.Message != "queued" {
		t.Fatalf("queue: %+v", r)
	}
	d.sweepSecrets(time.Now().Add(24 * time.Hour))
	if gone(saved.Path) {
		t.Fatal("the live queue lost its secret")
	}
	stop()
	if got := holding(t, state, value); len(got) != 1 || got[0] != saved.Path {
		t.Fatalf("the value is in %q, want its file alone", got)
	}
	dir := filepath.Join(state, "pitwall", "chats", chat)
	checkReference := func(name string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		must(t, err)
		if bytes.Contains(b, []byte(value)) || !bytes.Contains(b, []byte(filepath.Base(saved.Path))) {
			t.Fatalf("%s must contain the reference and omit the value", name)
		}
	}
	checkReference("config.json")

	// Startup must also clean up files without a save time in their name.
	legacy := filepath.Join(secretsDir(chat), "secret-1234567890")
	must(t, os.WriteFile(legacy, []byte("unused"), 0o600))
	old := time.Now().Add(-25 * time.Hour)
	must(t, os.Chtimes(legacy, old, old))

	other, err := writeSecret(secretsDir(chat), "unused")
	must(t, err)
	// A write 12 hours after saving must not restart the clock.
	later := time.Now().Add(12 * time.Hour)
	must(t, os.Chtimes(other, later, later))
	must(t, os.Chtimes(saved.Path, later, later))
	dayLater := time.Now().Add(24 * time.Hour)
	d, sock, stop = runDaemon(t, f, opts)
	gui = dialHello(t, sock, hello)
	waitUntil(t, "startup deletes the old file", func() bool { return gone(legacy) })
	d.sweepSecrets(dayLater)
	waitUntil(t, "the sweep deletes the unused file", func() bool { return gone(other) })
	if gone(saved.Path) {
		t.Fatal("the sweep deleted the queued secret")
	}
	if r := chatCall[proto.ChatResult](gui, proto.ChatQueue{Chat: chat, Action: "resume"}); r.Code != "" {
		t.Fatalf("resume: %+v", r)
	}
	waitUntil(t, "the fake agent completes the queued turn", func() bool {
		raw := chatCall[proto.ChatDeltas](gui, proto.ChatRead{Chat: chat}).Snapshot
		if bytes.Contains(raw, []byte(value)) {
			t.Fatal("snapshot contains the secret")
		}
		var snap session.Snapshot
		must(t, json.Unmarshal(raw, &snap))
		return len(snap.QueuedInputs) == 0 && !snap.Busy() && slices.ContainsFunc(snap.Content, func(i session.Item) bool { return i.Text == text })
	})
	checkReference("events.jsonl")
	stop()
	checkReference("snapshot.json")
	if got := holding(t, state, value); len(got) != 1 || got[0] != saved.Path {
		t.Fatalf("after delivery the value is in %q", got)
	}
	d, sock, stop = runDaemon(t, f, opts)
	gui = dialHello(t, sock, hello)
	d.sweepSecrets(dayLater)
	waitUntil(t, "the sweep deletes the delivered secret", func() bool { return gone(saved.Path) })
	if r := chatCall[proto.ChatResult](gui, proto.ChatSend{Chat: chat, Text: "use " + saved.Path}); r.Code != "invalid" || !strings.Contains(r.Message, "expired") {
		t.Fatalf("a message naming a gone secret: %+v", r)
	}
	if r := chatCall[proto.SecretSaved](gui, proto.SecretSave{Chat: chat, Value: value}); r.Err != "" {
		t.Fatal(r.Err)
	}
	chatCall[proto.ChatResult](gui, proto.ChatArchive{Chat: chat})
	waitUntil(t, "the archived chat's secrets go", func() bool { return gone(secretsDir(chat)) })
	stop()
	if got := holding(t, state, value); len(got) != 0 {
		t.Fatalf("the value stays in %q", got)
	}
	if strings.Contains(logged.String(), value) {
		t.Fatal("the log holds the value")
	}
}

// A chat archived with a message in its queue loses its secrets. Send now,
// once it is back, says so and the agent gets nothing.
func TestSecretGoneFromQueue(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path, err := writeSecret(secretsDir("c1"), "v4lue")
	if err != nil {
		t.Fatal(err)
	}
	drv := &stubDriver{emit: func(session.Event) {}}
	c := &chat{id: "c1", drv: drv, cfg: session.Config{Queue: []session.QueuedMessage{{ID: "q1", Text: "use [Secret K, saved at " + path + "]"}}}}
	dropSecrets("c1")
	_, _, err = (&Daemon{}).chatQueue(context.Background(), c, proto.ChatQueue{Action: "now", ID: "q1"})
	if err == nil || !strings.Contains(err.Error(), "expired") || len(drv.got()) != 0 || len(c.cfg.Queue) != 1 {
		t.Fatalf("send now: %v, the driver got %q, queue %+v", err, drv.got(), c.cfg.Queue)
	}
}

type refusingInterrupt struct {
	*stubDriver
	sweep func()
}

func (d refusingInterrupt) Interrupt(context.Context) error {
	d.sweep()
	return session.ErrClosed
}

func TestSecretSendNowDuringInterrupt(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	c := &chat{id: "c1", snap: session.Snapshot{SessionState: session.StateRunning}}
	d := &Daemon{chats: map[string]*chat{c.id: c}}
	path, err := writeSecret(secretsDir(c.id), "unused")
	must(t, err)
	deadline := time.Now().Add(secretTTL)
	// Pause the sweep on a failed removal before it reaches the message's file.
	first := filepath.Join(secretsDir(c.id), "secret-1-dir")
	must(t, os.MkdirAll(filepath.Join(first, "child"), 0o700))
	r, w := io.Pipe()
	defer log.SetOutput(log.Writer())
	defer r.Close()
	log.SetOutput(w)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer w.Close()
		d.sweepSecrets(deadline)
	}()
	_, err = r.Read(make([]byte, 1))
	must(t, err)
	c.drv = refusingInterrupt{&stubDriver{steer: session.ErrUnsupported}, func() {
		r.Close()
		<-done
		if gone(path) {
			t.Error("Send Now lost its queued secret before Interrupt returned")
		}
	}}
	m := session.Message{ID: "q1", Text: "use [Secret K, saved at " + path + "]"}
	_, _, err = d.chatSend(t.Context(), c, m, "now")
	if err != session.ErrClosed || len(c.cfg.Queue) != 0 {
		t.Fatalf("refused interrupt: %v, queue %+v", err, c.cfg.Queue)
	}
	d.sweepSecrets(deadline)
	if !gone(path) {
		t.Fatal("the refused message kept its expired secret")
	}
}

type expiringSteer struct {
	*stubDriver
	sweep func()
}

func (d expiringSteer) Steer(context.Context, session.Message) error {
	d.sweep()
	return d.steer
}

func TestSecretExpiresDuringSteer(t *testing.T) {
	for _, steer := range []error{session.ErrUnsupported, session.ErrIdle} {
		t.Run(steer.Error(), func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			c := &chat{id: "c1", snap: session.Snapshot{SessionState: session.StateRunning}}
			d := &Daemon{chats: map[string]*chat{c.id: c}}
			path, err := writeSecret(secretsDir(c.id), "unused")
			must(t, err)
			drv := &stubDriver{steer: steer, emit: func(session.Event) {}}
			c.drv = expiringSteer{drv, func() { d.sweepSecrets(time.Now().Add(secretTTL)) }}
			_, _, err = d.chatSend(t.Context(), c, session.Message{Text: "use " + path}, "now")
			if err == nil || !strings.Contains(err.Error(), "expired") || len(c.cfg.Queue) != 0 || len(drv.got()) != 0 {
				t.Fatalf("send now: %v, queue %+v, driver calls %v", err, c.cfg.Queue, drv.got())
			}
		})
	}
}
