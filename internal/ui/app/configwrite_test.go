package app

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/settings"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// blockWriter blocks w on a gate until the returned release function is called.
func blockWriter(t *testing.T, w *configWriter, reload func()) (release func()) {
	t.Helper()
	started := make(chan struct{})
	ch := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(ch) }) }
	t.Cleanup(release)
	w.enqueue(func() error {
		close(started)
		<-ch
		return nil
	}, nil, reload)
	<-started
	return release
}

// newTestSettingsUI creates a temp XDG config.toml and a ui wired to it.
func newTestSettingsUI(t *testing.T, initial string) (*ui, string) {
	t.Helper()
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	path := filepath.Join(cfgDir, "pitwall", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := config.LoadFile(path)
	s.Path = path
	u := &ui{cfg: s, th: theme.Dark(), invalidate: func() {}}
	t.Cleanup(u.cfgWrite.flush)
	return u, path
}

// TestConfigWriteOffUIAndOrdered verifies that config edits from UI handlers
// update in-memory state immediately, run off the UI goroutine through one
// shared FIFO writer, keep strict ordering so the last write wins without
// clobbering sibling keys, and surface write errors via log.
func TestConfigWriteOffUIAndOrdered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("# keep\n[font]\nui_size = 13\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u := &ui{cfg: config.Settings{Path: path, Font: config.Font{UISize: 13}}}
	t.Cleanup(u.cfgWrite.flush)

	// Block the shared background writer so we can observe that UI calls return
	// immediately without touching disk while queued behind it.
	release := blockWriter(t, &u.cfgWrite, nil)

	// Rapid toggle on the same key: inbox -> tree -> inbox. Last write must win.
	u.setSidebarView(true)
	if !u.cfg.Sidebar.Inbox {
		t.Fatal("setSidebarView(true) did not update in-memory state immediately")
	}
	u.setSidebarView(false)
	if u.cfg.Sidebar.Inbox {
		t.Fatal("setSidebarView(false) did not update in-memory state immediately")
	}
	u.setSidebarView(true)
	if !u.cfg.Sidebar.Inbox {
		t.Fatal("second setSidebarView(true) did not update in-memory state immediately")
	}

	// Queue every other app config write behind the same writer.
	u.setMachineLoad(config.MachineLoadOff)
	u.setMachineLoad(config.MachineLoadWarn)
	u.setTools(config.ToolsNone)
	u.setTools(config.ToolsZen)
	u.saveDockFold(true)
	u.saveDockFold(false)
	u.saveDockFold(true)
	u.setHostColor("box", "#112233")
	u.setHostColor("box", "#445566")
	u.rememberClipboard("box", false)
	u.rememberClipboard("box", true)
	u.stepChatSize("chat_text_bigger", time.Now())
	u.stepChatSize("chat_text_bigger", time.Now())

	// In-memory state must reflect the latest value of every change on the same frame.
	if u.cfg.Sidebar.MachineLoad != config.MachineLoadWarn || u.sidebar.MachineLoad != config.MachineLoadWarn {
		t.Fatalf("machine_load in memory = %q/%q, want warn", u.cfg.Sidebar.MachineLoad, u.sidebar.MachineLoad)
	}
	if u.cfg.Chat.ToolCalls != config.ToolsZen {
		t.Fatalf("tool_calls in memory = %q, want zen", u.cfg.Chat.ToolCalls)
	}
	if !u.cfg.Chat.DockFolded {
		t.Fatal("inbox_dock in memory = false, want true")
	}
	if u.cfg.HostColors["box"] != "#445566" {
		t.Fatalf("host_colors[box] in memory = %q, want #445566", u.cfg.HostColors["box"])
	}
	if u.cfg.HostClipboard["box"] != "allow" {
		t.Fatalf("host_clipboard[box] in memory = %q, want allow", u.cfg.HostClipboard["box"])
	}
	if u.cfg.Font.ChatSize != 15 {
		t.Fatalf("chat_size in memory = %v, want 15", u.cfg.Font.ChatSize)
	}

	// Because the shared writer is still blocked on the gate, config.toml on
	// disk must still hold the untouched initial content.
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "# keep\n[font]\nui_size = 13\n" {
		t.Fatalf("config.toml changed while writer was blocked: err=%v raw=%q", err, raw)
	}

	release()
	u.cfgWrite.flush()

	s, probs := config.LoadFile(path)
	if len(probs) != 0 {
		t.Fatalf("config.LoadFile probs = %v", probs)
	}
	if !s.Sidebar.Inbox {
		t.Error("persisted sidebar.view: want inbox")
	}
	if s.Sidebar.MachineLoad != config.MachineLoadWarn {
		t.Errorf("persisted sidebar.machine_load = %q, want warn", s.Sidebar.MachineLoad)
	}
	if s.Chat.ToolCalls != config.ToolsZen {
		t.Errorf("persisted chat.tool_calls = %q, want zen", s.Chat.ToolCalls)
	}
	if !s.Chat.DockFolded {
		t.Error("persisted chat.inbox_dock: want folded")
	}
	if s.HostColors["box"] != "#445566" {
		t.Errorf("persisted host_colors[box] = %q, want #445566", s.HostColors["box"])
	}
	if s.HostClipboard["box"] != "allow" {
		t.Errorf("persisted host_clipboard[box] = %q, want allow", s.HostClipboard["box"])
	}
	if s.Font.ChatSize != 15 {
		t.Errorf("persisted font.chat_size = %v, want 15", s.Font.ChatSize)
	}
}

// TestConfigWriterFIFOAndErrorRecovery verifies strict FIFO execution order,
// error logging on failure, and continued draining after a failed write.
func TestConfigWriterFIFOAndErrorRecovery(t *testing.T) {
	var w configWriter
	release := blockWriter(t, &w, nil)
	var order []int
	for i := 1; i <= 5; i++ {
		n := i
		w.enqueue(func() error {
			order = append(order, n)
			return nil
		}, nil, nil)
	}
	release()
	w.flush()
	if !slices.Equal(order, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("execution order = %v, want [1 2 3 4 5]", order)
	}

	// Pointing config path at an existing directory causes SetKey to fail;
	// the error must be logged and subsequent writes to a valid path must still run.
	dir := t.TempDir()
	var buf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(oldOut) })

	u := &ui{cfg: config.Settings{Path: dir}}
	u.setSidebarView(true)
	u.cfgWrite.flush()
	if !strings.Contains(buf.String(), "sidebar view:") {
		t.Fatalf("expected logged error for failed sidebar view write, got %q", buf.String())
	}

	good := filepath.Join(dir, "config.toml")
	u.cfg.Path = good
	u.setSidebarView(true)
	u.cfgWrite.flush()
	if s, probs := config.LoadFile(good); len(probs) != 0 || !s.Sidebar.Inbox {
		t.Fatalf("subsequent write after error failed: inbox=%v probs=%v", s.Sidebar.Inbox, probs)
	}
}

// TestConfigWriteStaleReloadDoesNotClobberInMemoryState verifies that a
// background config reload started before a newer local write does not
// overwrite the immediate in-memory state when applied on the next frame.
func TestConfigWriteStaleReloadDoesNotClobberInMemoryState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	u := &ui{
		cfg: config.Settings{Path: path},
		th:  theme.Dark(),
	}
	t.Cleanup(u.cfgWrite.flush)

	staleGen := u.cfgWrite.gen()
	// Local write happens after reload captured staleGen.
	release := blockWriter(t, &u.cfgWrite, nil)
	u.setSidebarView(true)

	// Deliver a stale reload with Inbox=false that predates the local write.
	reloaded := make(chan struct{}, 1)
	u.reloadNow = func() {
		select {
		case reloaded <- struct{}{}:
		default:
		}
	}
	u.cfgMu.Lock()
	u.next = &loaded{s: config.Settings{Path: path}, th: theme.Dark(), gen: staleGen}
	u.cfgMu.Unlock()

	u.applyPendingConfig()
	if !u.cfg.Sidebar.Inbox {
		t.Fatal("stale reload overwrote immediate in-memory Sidebar.Inbox=true")
	}

	release()
	u.cfgWrite.flush()
	select {
	case <-reloaded:
	default:
		t.Fatal("expected deferred reload to run once writer drained")
	}
}

// TestSettingsSharesConfigWriterOrder verifies that openSettings wires both
// Page.Enqueue and ModelsView.OnEdit onto ui's shared ordered configWriter so
// interleaved settings and window config edits serialize off the UI goroutine.
func TestSettingsSharesConfigWriterOrder(t *testing.T) {
	u, path := newTestSettingsUI(t, "# initial\n")
	u.openSettings()

	release := blockWriter(t, &u.cfgWrite, nil)

	edits := u.settings.Models.SetScore("sol", settings.AxisCost, 5)
	if len(edits) == 0 {
		t.Fatal("SetScore emitted no edits")
	}
	u.settings.Models.OnEdit(edits)
	u.setSidebarView(true)
	u.settings.Enqueue(func() error {
		return config.SetKey(path, "sidebar", "view", config.Quote("tree"))
	}, nil)

	// Nothing has touched disk while the shared writer is blocked.
	if raw, _ := os.ReadFile(path); string(raw) != "# initial\n" {
		t.Fatalf("config.toml changed while shared writer was blocked:\n%s", raw)
	}

	release()
	u.cfgWrite.flush()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "[models.sol]\ncost = 5\n") {
		t.Fatalf("models edit missing:\n%s", raw)
	}
	if !strings.Contains(string(raw), `view = "tree"`) {
		t.Fatalf("last queued sidebar.view edit did not win:\n%s", raw)
	}
}

// TestConfigWriterConcurrentFlushAndEnqueue verifies that flushing while other
// goroutines concurrently enqueue writes or request reloads never panics or
// races on WaitGroup reuse.
func TestConfigWriterConcurrentFlushAndEnqueue(t *testing.T) {
	var w configWriter
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 400; i++ {
			w.enqueue(func() error { return nil }, nil, nil)
		}
		close(stop)
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				w.flush()
			}
		}
	}()
	wg.Wait()
	w.flush()
}

// TestConfigWriterCoalescesReloads verifies that back-to-back successful writes
// coalesce into a single reload once the queue drains, a failed write alone
// does not trigger reload, and a failed write after a successful write still
// runs the earlier pending reload once.
func TestConfigWriterCoalescesReloads(t *testing.T) {
	var w configWriter
	var reloads atomic.Int32
	reload := func() { reloads.Add(1) }

	// Multiple queued successful writes coalesce into one reload.
	release := blockWriter(t, &w, reload)
	w.enqueue(func() error { return nil }, nil, reload)
	w.enqueue(func() error { return nil }, nil, reload)
	release()
	w.flush()
	if got := reloads.Load(); got != 1 {
		t.Fatalf("coalesced reload count = %d, want 1", got)
	}

	// A failed write does not schedule reload.
	w.enqueue(func() error { return errors.New("disk full") }, nil, reload)
	w.flush()
	if got := reloads.Load(); got != 1 {
		t.Fatalf("reload count after failed write = %d, want 1", got)
	}

	// A successful write followed by a failed write still reloads once.
	release2 := blockWriter(t, &w, reload)
	w.enqueue(func() error { return errors.New("disk full") }, nil, reload)
	release2()
	w.flush()
	if got := reloads.Load(); got != 2 {
		t.Fatalf("reload count after ok+fail = %d, want 2", got)
	}
}

// TestConfigWriteStaleReloadRejectedWhenWriterIdle verifies that a stale
// reload (gen < curGen) arriving after the writer has already drained and
// become idle is still rejected and triggers a fresh reload instead of
// overwriting in-memory state.
func TestConfigWriteStaleReloadRejectedWhenWriterIdle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	u := &ui{
		cfg: config.Settings{Path: path},
		th:  theme.Dark(),
	}
	t.Cleanup(u.cfgWrite.flush)

	staleGen := u.cfgWrite.gen()
	u.setSidebarView(true)
	u.cfgWrite.flush() // writer is now completely idle (writing == false)

	if curGen, writing := u.cfgWrite.state(); writing || curGen <= staleGen {
		t.Fatalf("expected idle writer with newer gen: gen=%d stale=%d writing=%v", curGen, staleGen, writing)
	}

	reloaded := make(chan struct{}, 1)
	u.reloadNow = func() {
		select {
		case reloaded <- struct{}{}:
		default:
		}
	}
	u.cfgMu.Lock()
	u.next = &loaded{s: config.Settings{Path: path}, th: theme.Dark(), gen: staleGen}
	u.cfgMu.Unlock()

	u.applyPendingConfig()
	if !u.cfg.Sidebar.Inbox {
		t.Fatal("stale reload after writer became idle overwrote Sidebar.Inbox=true")
	}

	u.cfgWrite.flush()
	select {
	case <-reloaded:
	default:
		t.Fatal("expected fresh reload to be scheduled after rejecting idle stale reload")
	}
}

// TestReopenSettingsDoesNotRaceWithSaveCompletion verifies that reopening
// Settings while a background save completion calls Page.Post does not race on
// Page.Enqueue or Page.Invalidate.
func TestReopenSettingsDoesNotRaceWithSaveCompletion(t *testing.T) {
	u, _ := newTestSettingsUI(t, "# initial\n")
	u.openSettings()

	started := make(chan struct{})
	release := make(chan struct{})
	u.settings.Enqueue(func() error {
		close(started)
		<-release
		return nil
	}, func(error) {
		u.settings.Post(func() {})
	})
	<-started
	close(release)
	for i := 0; i < 20; i++ {
		u.openSettings()
	}
	u.cfgWrite.flush()
}
