package app

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/settings"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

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
	started := make(chan struct{})
	release := make(chan struct{})
	u.cfgWrite.do(func() error {
		close(started)
		<-release
		return nil
	}, nil, nil)
	<-started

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

	close(release)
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
	started := make(chan struct{})
	release := make(chan struct{})
	var order []int
	w.do(func() error {
		close(started)
		<-release
		order = append(order, 1)
		return nil
	}, nil, nil)
	<-started
	for i := 2; i <= 5; i++ {
		n := i
		w.do(func() error {
			order = append(order, n)
			return nil
		}, nil, nil)
	}
	close(release)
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
	started := make(chan struct{})
	release := make(chan struct{})
	u.cfgWrite.do(func() error {
		close(started)
		<-release
		return nil
	}, nil, nil)
	<-started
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

	close(release)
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
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	path := filepath.Join(cfgDir, "pitwall", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# initial\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := config.LoadFile(path)
	s.Path = path

	u := &ui{cfg: s, th: theme.Dark()}
	t.Cleanup(u.cfgWrite.flush)
	u.openSettings()

	started := make(chan struct{})
	release := make(chan struct{})
	u.cfgWrite.do(func() error {
		close(started)
		<-release
		return nil
	}, nil, nil)
	<-started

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

	close(release)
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
