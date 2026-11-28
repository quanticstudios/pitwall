package daemon

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// codexSet sets a Codex pane's model and effort through its /model menus
// and its permissions through /permissions, for the running session only,
// as phoneCommand does Claude Code's. Anything unexpected backs out of the
// menus with Esc and changes nothing.
func (d *Daemon) codexSet(id string, m proto.ChatSet) error {
	if m.Provider != "" && m.Provider != model.ProviderCodex {
		return chatError{"unsupported", "this chat is Codex in a pane; it cannot switch provider"}
	}
	if m.Model != "" || m.Effort != "" {
		if err := d.codexModel(id, m.Model, m.Effort); err != nil {
			return err
		}
	}
	if m.Mode != "" {
		return d.codexMode(id, m.Mode)
	}
	return nil
}

// codexModel picks mdl, or the current model for "", and then eff, or the
// effort the menu starts on for "", and presses s, which keeps them to
// this session: Enter would save them to Codex's config.toml.
func (d *Daemon) codexModel(pane, mdl, eff string) error {
	defer d.paneCommandLock(pane)()
	p, since, err := d.typeCommand(pane, "/model")
	if err != nil {
		return err
	}
	m := menuKeys{d, pane, p, since}
	if mdl == "" {
		mdl = "current"
	}
	if err := m.codexPick(agent.CodexModelMenu, mdl, key.NameReturn); err != nil {
		return err
	}
	if eff == "" {
		session := false
		waitMenu(func() (int, int, bool) {
			head, _, _, s, ok := agent.CodexMenu(p.Snapshot())
			session = s
			return 0, 0, ok && strings.Contains(head, agent.CodexEffortMenu)
		}, func(_, _ int, ok bool) bool { return ok })
		if !session {
			eff = "more-reasoning…" // the cursor starts on More reasoning when the effort is Max or Ultra
		}
	}
	switch {
	case eff == "max" || eff == "ultra" || eff == "more-reasoning…":
		if err := m.codexPick(agent.CodexEffortMenu, "more-reasoning…", key.NameReturn); err != nil {
			return err
		}
		if eff == "more-reasoning…" {
			eff = ""
		}
		return m.codexPick(agent.CodexAdvancedMenu, eff, "s")
	}
	return m.codexPick(agent.CodexEffortMenu, eff, "s")
}

// codexMode picks mode, one of agent.CodexModes, in /permissions, and
// confirms Full Access, which the phone's pick already chose. Codex's
// screen does not show the mode, so the phone shows the last one set.
func (d *Daemon) codexMode(pane, mode string) error {
	if !slices.Contains(agent.CodexModes, mode) {
		return invalid("not a Codex permission: %q", mode)
	}
	defer d.paneCommandLock(pane)()
	p, since, err := d.typeCommand(pane, "/permissions")
	if err != nil {
		return err
	}
	m := menuKeys{d, pane, p, since}
	if err := m.codexPick(agent.CodexModeMenu, mode, key.NameReturn); err != nil {
		return err
	}
	for deadline := time.Now().Add(menuWait.get()); mode == "full-access" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		head, _, _, _, open := agent.CodexMenu(p.Snapshot())
		if !open {
			break // Codex asked once already
		}
		if strings.Contains(head, agent.CodexFullAccess) {
			if err := m.codexPick(agent.CodexFullAccess, "yes,-continue-anyway", key.NameReturn); err != nil {
				return err
			}
			break
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.panes[pane] == p {
		if d.phoneSettings == nil {
			d.phoneSettings = map[string]phoneSettings{}
		}
		s := d.phoneSettings[pane]
		s.mode = mode
		d.phoneSettings[pane] = s
		d.changed()
	}
	return nil
}

// codexPick moves the cursor of Codex's open menu titled title to value's
// row (agent.CodexRow), or leaves it where it is for "", reading the
// screen after each step, and presses k there. A menu taller than its
// pane shows some of its rows; Down wraps from its last row to its first,
// so while the row is out of view it walks down until it shows or the
// cursor comes round.
func (m menuKeys) codexPick(title, value string, k key.Name) error {
	up := func(g vt.Grid) bool {
		head, _, _, _, ok := agent.CodexMenu(g)
		return ok && strings.Contains(head, title)
	}
	read := func() (target, at int, ok bool) {
		g := m.p.Snapshot()
		_, rows, cursor, _, _ := agent.CodexMenu(g)
		if target = agent.CodexRow(rows, value); value == "" {
			target = cursor
		}
		return target, cursor, up(g)
	}
	target, at, ok := waitMenu(read, func(_, _ int, ok bool) bool { return ok })
	if !ok {
		return m.codexCancel(fmt.Errorf("Codex's %q menu did not open, so nothing changed; try again in a moment", title))
	}
	seen := map[int]bool{}
	for range maxMenuSteps {
		if target == at {
			return m.press(up, k)
		}
		if seen[at] {
			return m.codexCancel(fmt.Errorf("Codex here offers no %s, so nothing changed", value))
		}
		seen[at] = true
		step := key.NameDownArrow
		if target >= 0 && target < at {
			step = key.NameUpArrow
		}
		if err := m.press(up, step); err != nil {
			return err
		}
		from := at
		if target, at, ok = waitMenu(read, func(_, at int, ok bool) bool { return ok && at != from }); !ok || at == from {
			return m.codexCancel(errors.New("Codex's menu did not move, so nothing changed"))
		}
	}
	return m.codexCancel(fmt.Errorf("Codex's menu did not reach %s, so nothing changed", value))
}

// codexCancel backs out of Codex's open menus with Esc, which saves
// nothing: Esc in a reasoning menu goes back to the one before it.
func (m menuKeys) codexCancel(err error) error {
	open := func(g vt.Grid) bool { _, _, _, _, ok := agent.CodexMenu(g); return ok }
	for range 3 {
		if !open(m.p.Snapshot()) {
			break
		}
		if e := m.press(open, key.NameEscape); e != nil {
			return e
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

// phoneCodexModels are Codex's models for the phone's model chip, read
// once from its models cache; a var for tests.
//
// shortcut: read once per daemon; a Codex update that changes its models
// shows after a daemon restart.
var phoneCodexModels = sync.OnceValue(func() []string {
	home, _ := os.UserHomeDir()
	return agent.CodexModels(agent.CodexDir(home))
})
