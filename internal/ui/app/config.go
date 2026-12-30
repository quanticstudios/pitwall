package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// loaded is a config read off the UI goroutine, ready to apply.
type loaded struct {
	s     config.Settings
	th    *theme.Theme
	probs []string
	gen   uint64 // configWriter generation when the read started
}

func loadConfig() loaded {
	s, probs := config.Load()
	th, err := theme.New(s.Theme, s.Font)
	l := loaded{s: s, th: th}
	for _, p := range probs {
		l.probs = append(l.probs, p.String())
	}
	if err != nil {
		for _, m := range strings.Split(err.Error(), "\n") {
			l.probs = append(l.probs, "config.toml: "+m)
		}
	}
	return l
}

// apply switches the window to l's keys, theme and spacing.
func (u *ui) apply(l loaded) {
	u.cfg, u.th, u.nav.keys, u.probs = l.s, l.th, l.s.Keys, l.probs
	u.updates.on.Store(l.s.CheckUpdates)
	anim.SetReduced(l.s.ReduceMotion)
	if u.notifications != nil {
		u.notifications.setRules(l.s.Notifications)
	}
}

// reportProblems shows config problems as one desktop notification, once
// per distinct set. The window keeps running on the defaults for them.
func reportProblems(probs []string, last *string) {
	s := strings.Join(probs, "\n")
	if s == *last {
		return
	}
	*last = s
	if s == "" {
		return
	}
	log.Printf("config: %q", probs)
	body := probs
	if len(body) > 8 {
		body = append(body[:8:8], fmt.Sprintf("… and %d more (pitwall config check)", len(probs)-8))
	}
	go desktopCommand(context.Background(), false, "config", "", "pitwall config has problems", strings.Join(body, "\n")).Run()
}

// refreshSchemas rewrites the schema files when they differ from this
// build's, so editors validate against the keys this pitwall knows. It
// writes nothing for a user who has neither a config nor a schema.
func refreshSchemas() {
	_, errC := os.Stat(config.Path())
	_, errS := os.Stat(config.SchemaPath())
	if errC != nil && errS != nil {
		return
	}
	for path, data := range map[string][]byte{config.SchemaPath(): config.Schema(), config.ThemeSchemaPath(): config.ThemeSchema()} {
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
			continue
		}
		if err := writeAtomic(path, data); err != nil {
			log.Printf("schema: %q", err)
		}
	}
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// watchConfig polls the files files returns once a second and calls
// reload when any changed, appeared or went away.
func watchConfig(stop <-chan struct{}, files func() []string, reload func()) {
	stamp := func() string {
		var b strings.Builder
		for _, f := range files() {
			if fi, err := os.Stat(f); err == nil {
				fmt.Fprint(&b, fi.ModTime().UnixNano(), fi.Size())
			}
			b.WriteByte('|')
		}
		return b.String()
	}
	last := stamp()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if s := stamp(); s != last {
				last = s
				reload()
			}
		}
	}
}

// guiState is what the window remembers between runs, outside config.toml.
type guiState struct {
	SidebarHidden bool `json:"sidebar_hidden"`
	// SidebarTabs is each tab's left sidebar override ("open" or "closed"),
	// by tab id; absent tabs follow their parent, folder or window.
	SidebarTabs map[string]string `json:"sidebar_tabs,omitempty"`
	// SidebarFolders is each folder's left sidebar override ("open" or
	// "closed"), by group id; absent folders follow the window.
	SidebarFolders map[string]string `json:"sidebar_folders,omitempty"`
	// PanelTabs is the tabs whose agent panel is "open", by tab id.
	PanelTabs map[string]string `json:"panel_tabs,omitempty"`
	// Welcome keeps the first-run card up, across restarts, until the user
	// dismisses it or does anything else.
	Welcome bool `json:"welcome,omitempty"`
	// TaskAgent is the agent the New task dialog last started.
	TaskAgent string `json:"task_agent,omitempty"`
	// TaskModels remembers the last model started per agent.
	TaskModels map[string]string `json:"task_models,omitempty"`
	// Reviewed is the review view's marks: repository root, then path,
	// then the hash of the change that was reviewed (review.File.Hash).
	Reviewed map[string]map[string]string `json:"reviewed,omitempty"`
	// ReviewBase is the base each tab's review view diffs from, by tab id,
	// when the user picked one other than the default branch.
	ReviewBase map[string]reviewPick `json:"review_base,omitempty"`
	// Recent is the command palette's last run actions, newest first
	// (paletteEntry.id).
	Recent []string `json:"recent_actions,omitempty"`
}

func guiStatePath() string { return filepath.Join(config.StateDir(), "gui.json") }

func loadGUIState() guiState {
	var g guiState
	data, err := os.ReadFile(guiStatePath())
	if err == nil {
		err = json.Unmarshal(data, &g)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("%q: %q", guiStatePath(), err)
	}
	return g
}

func saveGUIState(g guiState) {
	data, _ := json.Marshal(g)
	if err := writeAtomic(guiStatePath(), append(data, '\n')); err != nil {
		log.Printf("%q", err)
	}
}

var guiStateMu sync.Mutex

// lockGUI acquires an exclusive OS lock on f; a var for tests.
var lockGUI = lockGUIFile

// withGUILock runs fn while holding both the in-process mutex and the OS file
// lock for gui.json. If the lock cannot be acquired, it logs the error, skips
// fn, and returns false.
func withGUILock(fn func()) bool {
	guiStateMu.Lock()
	defer guiStateMu.Unlock()
	path := guiStatePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("gui lock: %q", err)
		return false
	}
	lf, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		log.Printf("gui lock: %q", err)
		return false
	}
	defer lf.Close()
	if err := lockGUI(lf); err != nil {
		log.Printf("gui lock: %q", err)
		return false
	}
	fn()
	return true
}

// updateGUIState loads gui.json under an exclusive lock, applies fn to the
// current file state, and writes it back atomically when fn reports a change.
func updateGUIState(fn func(*guiState) bool) bool {
	return withGUILock(func() {
		g := loadGUIState()
		if fn(&g) {
			saveGUIState(g)
		}
	})
}

func (u *ui) updateGUI(fn func(*guiState) bool) bool {
	if u.report != nil { // a real window, not a test
		return updateGUIState(fn)
	}
	return false
}

// configWriter runs config.toml edits in submission order on one background
// goroutine so frames never block on fsync and two quick edits land in order
// with the last one winning. The zero value is ready to use and stops its
// goroutine once the queue drains.
type configWriter struct {
	mu      sync.Mutex
	done    chan struct{} // open while running; closed when drain exits
	queue   []configJob
	running bool
	writing bool
	nextGen uint64
	pending func() // reload to run once the queue drains
}

type configJob struct {
	run    func() error
	done   func(error)
	reload func()
}

// enqueue queues fn to run off the UI goroutine in FIFO order. done, if set,
// runs on the writer goroutine after fn returns. reload, if set, runs on the
// writer goroutine once the queue drains after at least one job with reload
// succeeds.
func (w *configWriter) enqueue(fn func() error, done func(error), reload func()) {
	w.mu.Lock()
	w.nextGen++
	w.queue = append(w.queue, configJob{run: fn, done: done, reload: reload})
	w.startLocked()
	w.mu.Unlock()
}

// requestReload arranges for reload to run off the UI goroutine once the queue
// drains.
func (w *configWriter) requestReload(reload func()) {
	if reload == nil {
		return
	}
	w.mu.Lock()
	w.pending = reload
	w.startLocked()
	w.mu.Unlock()
}

// startLocked ensures a drain goroutine is running; caller holds w.mu.
func (w *configWriter) startLocked() {
	if !w.running {
		w.running = true
		done := make(chan struct{})
		w.done = done
		go w.drain(done)
	}
}

func (w *configWriter) gen() uint64 {
	w.mu.Lock()
	g := w.nextGen
	w.mu.Unlock()
	return g
}

func (w *configWriter) state() (gen uint64, writing bool) {
	w.mu.Lock()
	gen, writing = w.nextGen, w.writing || len(w.queue) > 0
	w.mu.Unlock()
	return gen, writing
}

func (w *configWriter) drain(done chan struct{}) {
	for {
		w.mu.Lock()
		if len(w.queue) == 0 {
			r := w.pending
			w.pending = nil
			if r == nil {
				w.running = false
				close(done)
				w.mu.Unlock()
				return
			}
			w.mu.Unlock()
			r()
			continue
		}
		job := w.queue[0]
		w.queue[0] = configJob{}
		w.queue = w.queue[1:]
		if len(w.queue) == 0 {
			w.queue = nil
		}
		w.writing = true
		w.mu.Unlock()

		err := job.run()

		w.mu.Lock()
		if err == nil && job.reload != nil {
			w.pending = job.reload
		}
		w.writing = false
		var r func()
		if len(w.queue) == 0 && w.pending != nil {
			r = w.pending
			w.pending = nil
		}
		w.mu.Unlock()

		if r != nil {
			r()
		}
		if job.done != nil {
			job.done(err)
		}
	}
}

// flush waits until every queued write and pending reload have finished.
func (w *configWriter) flush() {
	for {
		w.mu.Lock()
		if !w.running {
			w.mu.Unlock()
			return
		}
		done := w.done
		w.mu.Unlock()
		<-done
	}
}

// writeConfig queues a config.toml edit off the UI goroutine in order and logs
// any failure under label.
func (u *ui) writeConfig(label string, fn func() error) {
	u.cfgWrite.enqueue(fn, func(err error) {
		if err != nil {
			log.Printf("%s: %q", label, err)
		}
	}, nil)
}

// applyPendingConfig applies a background-reloaded config unless a newer local
// write superseded it; in that case it schedules a fresh reload once idle.
func (u *ui) applyPendingConfig() {
	u.cfgMu.Lock()
	l := u.next
	if l == nil {
		u.cfgMu.Unlock()
		return
	}
	u.next = nil
	if curGen, writing := u.cfgWrite.state(); writing || curGen != l.gen {
		u.cfgMu.Unlock()
		u.cfgWrite.requestReload(u.reloadNow)
		return
	}
	u.watchTheme = l.s.ThemeName
	u.cfgMu.Unlock()
	u.apply(*l)
	if u.settings.Shown() {
		u.settings.ReloadThemes()
	}
	if u.report != nil {
		u.report(l.probs)
	}
}

// setSidebarView keeps the header's choice of tree or inbox in
// config.toml's [sidebar] view, and shows it now.
func (u *ui) setSidebarView(inbox bool) {
	u.cfg.Sidebar.Inbox = inbox
	path := cmp.Or(u.cfg.Path, config.Path())
	u.writeConfig("sidebar view", func() error {
		if inbox {
			return config.SetKey(path, "sidebar", "view", config.Quote("inbox"))
		}
		return config.RemoveKey(path, "sidebar", "view")
	})
}

// setMachineLoad keeps [sidebar] machine_load ("always", "warn" or "off") in
// config.toml and applies it immediately.
func (u *ui) setMachineLoad(mode string) {
	u.cfg.Sidebar.MachineLoad = mode
	u.sidebar.MachineLoad = mode
	path := cmp.Or(u.cfg.Path, config.Path())
	u.writeConfig("sidebar machine_load", func() error {
		if mode == config.MachineLoadAlways {
			return config.RemoveKey(path, "sidebar", "machine_load")
		}
		return config.SetKey(path, "sidebar", "machine_load", config.Quote(mode))
	})
}
