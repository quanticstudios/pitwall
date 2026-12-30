package config

import "testing"

func TestSidebar(t *testing.T) {
	for _, tc := range []struct {
		body    string
		want    SidebarSettings
		problem string
	}{
		{"", SidebarSettings{MachineLoad: MachineLoadAlways, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, ""},
		{"view = \"inbox\"\nworking_shelf = false\nsettle_after_days = 0\nsettle_on_merge = false\nsessions = false\nsession_preview = false\nports = false", SidebarSettings{Inbox: true, MachineLoad: MachineLoadAlways}, ""},
		{`workers = "separate"`, SidebarSettings{SeparateWorkers: true, MachineLoad: MachineLoadAlways, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, ""},
		{`machine_load = "always"`, SidebarSettings{MachineLoad: MachineLoadAlways, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, ""},
		{`machine_load = "warn"`, SidebarSettings{MachineLoad: MachineLoadWarn, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, ""},
		{`machine_load = "off"`, SidebarSettings{MachineLoad: MachineLoadOff, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, ""},
		{`machine_load = "never"`, SidebarSettings{MachineLoad: MachineLoadAlways, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, `config.toml:2: sidebar.machine_load: "never" is not always, warn or off; using always`},
		{`workers = "nested"`, SidebarSettings{MachineLoad: MachineLoadAlways, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, `config.toml:2: sidebar.workers: "nested" is not folded or separate; using folded`},
		{`view = "list"`, SidebarSettings{MachineLoad: MachineLoadAlways, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, `config.toml:2: sidebar.view: "list" is not tree or inbox; using tree`},
		{`settle_after_days = 1.5`, SidebarSettings{MachineLoad: MachineLoadAlways, WorkingShelf: true, Sessions: true, SessionPreview: true, Ports: true, SettleAfterDays: 3, SettleOnMerge: true}, `config.toml:2: sidebar.settle_after_days: 1.5 is not a whole number from 0 to 365`},
	} {
		s, probs := LoadFile(write(t, t.TempDir(), "config.toml", "[sidebar]\n"+tc.body+"\n"))
		if s.Sidebar != tc.want || msgs(probs) != tc.problem {
			t.Errorf("%q: %+v, problems %q", tc.body, s.Sidebar, msgs(probs))
		}
	}
}

func TestMachineLoadKeyActions(t *testing.T) {
	for _, preset := range []string{"aide", "conventional"} {
		b := Preset(preset)
		for _, name := range []string{"show_machine_load", "hide_machine_load"} {
			if len(b.Global[name]) != 0 {
				t.Errorf("%s preset bound %s to %v, want unbound", preset, name, b.Global[name])
			}
		}
	}
	s, probs := LoadFile(write(t, t.TempDir(), "config.toml", "[keys]\nshow_machine_load = \"Alt+Shift+L\"\nhide_machine_load = \"Alt+Shift+H\"\n"))
	if len(probs) != 0 {
		t.Fatalf("problems: %v", probs)
	}
	if len(s.Keys.Global["show_machine_load"]) != 1 || len(s.Keys.Global["hide_machine_load"]) != 1 {
		t.Fatalf("custom machine load bindings not loaded: show=%v hide=%v", s.Keys.Global["show_machine_load"], s.Keys.Global["hide_machine_load"])
	}
}
