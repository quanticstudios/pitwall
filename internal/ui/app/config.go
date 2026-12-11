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
	// SidebarHosts records the owning host name for each remote tab or folder
	// id in SidebarTabs or SidebarFolders; absent means this machine ("").
	SidebarHosts map[string]string `json:"sidebar_hosts,omitempty"`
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

// setSidebarView keeps the header's choice of tree or inbox in
// config.toml's [sidebar] view, and shows it now.
func (u *ui) setSidebarView(inbox bool) {
	u.cfg.Sidebar.Inbox = inbox
	path := cmp.Or(u.cfg.Path, config.Path())
	var err error
	if inbox {
		err = config.SetKey(path, "sidebar", "view", config.Quote("inbox"))
	} else {
		err = config.RemoveKey(path, "sidebar", "view")
	}
	if err != nil {
		log.Printf("sidebar view: %q", err)
	}
}

// setMachineLoad keeps [sidebar] machine_load ("always", "warn" or "off") in
// config.toml and applies it immediately.
func (u *ui) setMachineLoad(mode string) {
	u.cfg.Sidebar.MachineLoad = mode
	u.sidebar.MachineLoad = mode
	path := cmp.Or(u.cfg.Path, config.Path())
	var err error
	if mode == config.MachineLoadAlways {
		err = config.RemoveKey(path, "sidebar", "machine_load")
	} else {
		err = config.SetKey(path, "sidebar", "machine_load", config.Quote(mode))
	}
	if err != nil {
		log.Printf("sidebar machine_load: %q", err)
	}
}
