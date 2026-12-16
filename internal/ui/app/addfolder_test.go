package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

func TestAddFolderPaletteAndFooterLoadMode(t *testing.T) {
	es := paletteEntries(conventional)
	got := rank(es, "add folder")
	if len(got) == 0 || got[0].action.Name != "add_folder" {
		t.Fatalf("palette query %q ranked %v first, want add_folder", "add folder", names(got))
	}

	path := filepath.Join(t.TempDir(), "config.toml")
	u, keys := keyWindow(t, conventional)
	u.cfg.Path = path

	typed := func(s string) []key.Event {
		var out []key.Event
		for _, r := range strings.ToUpper(s) {
			n := key.Name(r)
			if r == ' ' {
				n = key.NameSpace
			}
			out = append(out, press(n, 0))
		}
		return out
	}

	// Command palette opens the Add folder modal.
	cs := key.ModCtrl | key.ModShift
	keys(press("P", cs))
	keys(typed("add folder")...)
	keys(press(key.NameReturn, 0))
	if u.modal.kind != modalAddProject {
		t.Fatalf("running add folder from palette opened modal %v, want modalAddProject", u.modal.kind)
	}

	// A user-bound [keys] add_folder chord opens the Add folder modal.
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[keys]\nadd_folder = \"Alt+Shift+F\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, probs := config.LoadFile(cfgPath)
	if len(probs) != 0 {
		t.Fatalf("config.LoadFile probs = %v", probs)
	}
	u2, keys2 := keyWindow(t, loaded.Keys)
	keys2(press("F", key.ModAlt|key.ModShift))
	if u2.modal.kind != modalAddProject {
		t.Fatalf("bound add_folder chord opened modal %v, want modalAddProject", u2.modal.kind)
	}

	// Footer bar chart menu emits SetMachineLoad for warn, off, always and persists [sidebar] machine_load.
	st := u.b.State()
	t.Cleanup(u.cfgWrite.flush)
	for _, mode := range []string{config.MachineLoadWarn, config.MachineLoadOff, config.MachineLoadAlways} {
		u.sidebarEvent(&st, sidebar.SetMachineLoad{Mode: mode})
		if u.cfg.Sidebar.MachineLoad != mode || u.sidebar.MachineLoad != mode {
			t.Fatalf("SetMachineLoad{%q}: cfg=%q sidebar=%q", mode, u.cfg.Sidebar.MachineLoad, u.sidebar.MachineLoad)
		}
		u.cfgWrite.flush()
		s, probs := config.LoadFile(path)
		if len(probs) != 0 || s.Sidebar.MachineLoad != mode {
			t.Fatalf("persisted [sidebar] machine_load after %q: got %q probs=%v", mode, s.Sidebar.MachineLoad, probs)
		}
	}
}
