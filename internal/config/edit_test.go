package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEditTOML(t *testing.T) {
	const src = `# my config
[keys]
preset = "aide" # I like Alt
# Next tab in sidebar order.
# next_tab = ["Ctrl+Tab", "Ctrl+PageDown"]  # aide: ["Alt+J", "Alt+Down"]
mono_like = [
  "a", # keep
  "b",
]

# Fonts.
[font]
ui_size = 13
`
	set := func(v string) *string { return &v }
	for _, tc := range []struct {
		name, table, key string
		value            *string
		want             string
	}{
		{"existing", "keys", "preset", set(`"conventional"`),
			strings.Replace(src, `preset = "aide" # I like Alt`, `preset = "conventional" # I like Alt`, 1)},
		{"commented default", "keys", "next_tab", set(`"Ctrl+J"`),
			strings.Replace(src, `# next_tab = ["Ctrl+Tab", "Ctrl+PageDown"]  # aide`, `next_tab = "Ctrl+J"  # aide`, 1)},
		{"multi-line value", "keys", "mono_like", set(`["c"]`),
			strings.Replace(src, "[\n  \"a\", # keep\n  \"b\",\n]", `["c"]`, 1)},
		{"append to table", "font", "mono_size", set("14"), src + "mono_size = 14\n"},
		{"append mid-file", "keys", "copy", set(`"Ctrl+C"`),
			strings.Replace(src, "]\n\n# Fonts.", "]\ncopy = \"Ctrl+C\"\n\n# Fonts.", 1)},
		{"missing table", "layout", "pane_gap", set("8"), src + "\n[layout]\npane_gap = 8\n"},
		{"remove", "keys", "mono_like", nil, strings.Replace(src, "mono_like = [\n  \"a\", # keep\n  \"b\",\n]\n", "", 1)},
		{"remove absent", "keys", "nope", nil, src},
		{"quoted key", "host_clipboard", Key("box.lan"), set(`"deny"`), src + "\n[host_clipboard]\n\"box.lan\" = \"deny\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := editTOML(src, tc.table, tc.key, tc.value); got != tc.want {
				t.Errorf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
	// Prose that starts with "key =" is not a default line.
	prose := "[keys]\n# toggle_sidebar = \"Ctrl+Shift+B\" or [] to give it back\n"
	if got := editTOML(prose, "keys", "toggle_sidebar", set(`"X"`)); got != "[keys]\ntoggle_sidebar = \"X\"\n"+prose[len("[keys]\n"):] {
		t.Errorf("prose uncommented:\n%s", got)
	}
	quoted := "[host_clipboard]\n\"box.lan\" = \"allow\"\n"
	if got := editTOML(quoted, "host_clipboard", Key("box.lan"), set(`"deny"`)); got != strings.Replace(quoted, "allow", "deny", 1) {
		t.Errorf("quoted key set again:\n%s", got)
	}
	if got := editTOML("", "font", "ui_size", set("14")); got != "[font]\nui_size = 14\n" {
		t.Errorf("empty file: %q", got)
	}
}

// TestHostKeys sets, sets again and removes host keys that need quotes, as
// [host_clipboard] keeps an ssh destination: one line each time, and gone
// after RemoveKey.
func TestHostKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	for _, host := range []string{"alice@box", "2001:db8::1", "box.lan"} {
		for _, v := range []string{"allow", "deny"} {
			if err := SetKey(path, "host_clipboard", Key(host), Quote(v)); err != nil {
				t.Fatalf("%s = %s: %v", host, v, err)
			}
			if s, probs := LoadFile(path); len(probs) != 0 || s.HostClipboard[host] != v {
				t.Fatalf("%s = %s: loaded %v %v", host, v, s.HostClipboard, probs)
			}
		}
		if err := RemoveKey(path, "host_clipboard", Key(host)); err != nil {
			t.Fatalf("remove %s: %v", host, err)
		}
		if s, _ := LoadFile(path); s.HostClipboard[host] != "" {
			t.Fatalf("%s still %q after RemoveKey", host, s.HostClipboard[host])
		}
	}
}

// TestSetKeyDefaultFile edits the file `config init` writes: every touched
// key loads, and the lines around it are unchanged.
func TestSetKeyDefaultFile(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.toml")
	if err := os.WriteFile(real, []byte(Default()), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.toml")
	if err := os.Symlink("real.toml", link); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct{ table, key, value string }{
		{"keys", "preset", Quote("aide")},
		{"keys", "next_tab", BindingValue([]Chord{{Name: "J", Mods: 1}})},
		{"keys.tab", "new", Quote("M")},
		{"font", "ui_size", Number(15)},
		{"layout", "pane_gap", Number(0)},
	} {
		if err := SetKey(link, e.table, e.key, e.value); err != nil {
			t.Fatal(err)
		}
	}
	s, probs := LoadFile(link)
	if len(probs) > 0 {
		t.Fatalf("problems: %v", probs)
	}
	if s.Keys.Preset != "aide" || s.Font.UISize != 15 || s.PaneGap != 0 ||
		s.Keys.Global["next_tab"][0].String() != "Ctrl+J" || s.Keys.Tab["new"][0].String() != "M" {
		t.Fatalf("not applied: %+v %+v", s.Keys.Global["next_tab"], s.Font)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("config.toml is no longer a symlink")
	}
	if fi, _ := os.Stat(real); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	got, _ := os.ReadFile(real)
	want := Default()
	for _, r := range [][2]string{
		{`preset = "conventional"`, `preset = "aide"`},
		{`# next_tab = ["Ctrl+Tab", "Ctrl+PageDown"]`, `next_tab = "Ctrl+J"`},
		{`# new = "N"`, `new = "M"`},
		{`# ui_size = 13`, `ui_size = 15`},
		{`# pane_gap = 4`, `pane_gap = 0`},
	} {
		if !strings.Contains(want, r[0]) {
			t.Fatalf("default file has no %q", r[0])
		}
		want = strings.Replace(want, r[0], r[1], 1)
	}
	if string(got) != want {
		t.Errorf("unrelated lines changed:\n%s", got)
	}

	if err := RemoveKey(link, "font", "ui_size"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(real)
	if strings.Contains(string(got), "ui_size = 15") || !strings.Contains(string(got), "# UI text size\n\n# Desktop chat text size") {
		t.Errorf("remove left:\n%s", got)
	}
}

// TestSetKeyBrokenFile: a file with a syntax error still gets the one key,
// and an edit never breaks a file that parsed.
func TestSetKeyBrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	broken := "[font]\nui_size = = 3\n"
	os.WriteFile(path, []byte(broken), 0o644)
	if err := SetKey(path, "keys", "preset", Quote("aide")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != broken+"\n[keys]\npreset = \"aide\"\n" {
		t.Errorf("got %q", got)
	}
	os.WriteFile(path, []byte("[font]\n"), 0o644)
	if err := SetKey(path, "font", "ui_size", "= 3"); err == nil {
		t.Error("an edit broke a valid file")
	}
	if err := SetKey(filepath.Join(t.TempDir(), "new", "config.toml"), "font", "ui_size", "14"); err != nil {
		t.Errorf("missing file: %v", err)
	}
}

func TestAllThemes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mine.toml"), []byte("name = \"tokyo-night\"\n[colors]\nbg = \"#123456\"\n"), 0o644)
	all := AllThemes(dir)
	last := all[len(all)-1]
	if len(all) != len(Themes)+1 || last.Name != "mine" || !last.Custom ||
		last.Theme.Colors.Bg != "#123456" || last.Theme.Colors.Fg != builtins["tokyo-night"].Colors.Fg {
		t.Fatalf("got %+v", last)
	}
}

func TestSetPreset(t *testing.T) {
	const src = `[agents]
max_running = 2

# Quick one.
[[agents.preset]]
name = "Quick"
agent = "codex"
args = [
  "-m", "gpt-x", # small
]

[[agents.preset]]
name = "Deep"
agent = "claude"
env = ["A=b"]

# Lanes.
[fleet.small]
preset = "Quick"
`
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() string { b, _ := os.ReadFile(p); return string(b) }
	if err := SetPreset(p, "Quick", &AgentPreset{Name: "Fast", Agent: "codex", Args: []string{"-m", "gpt-y"}, Guard: true}); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(src, "name = \"Quick\"\nagent = \"codex\"\nargs = [\n  \"-m\", \"gpt-x\", # small\n]\n",
		"name = \"Fast\"\nagent = \"codex\"\nargs = [\"-m\", \"gpt-y\"]\nguard = true\n", 1)
	if got := read(); got != want {
		t.Fatalf("edit:\n%s", got)
	}
	if err := SetPreset(p, "", &AgentPreset{Name: "Mid", Agent: "pi"}); err != nil {
		t.Fatal(err)
	}
	want = strings.Replace(want, "env = [\"A=b\"]\n", "env = [\"A=b\"]\n\n[[agents.preset]]\nname = \"Mid\"\nagent = \"pi\"\n", 1)
	if got := read(); got != want {
		t.Fatalf("add:\n%s", got)
	}
	if err := SetPreset(p, "", &AgentPreset{Name: "Deep", Agent: "pi"}); err == nil {
		t.Error("a second Deep saved")
	}
	if err := SetPreset(p, "Deep", nil); err != nil {
		t.Fatal(err)
	}
	want = strings.Replace(want, "[[agents.preset]]\nname = \"Deep\"\nagent = \"claude\"\nenv = [\"A=b\"]\n\n", "", 1)
	if got := read(); got != want {
		t.Fatalf("delete:\n%s", got)
	}
	// A key set in [agents] stays out of the presets after it.
	if err := SetKey(p, "agents", "guard_workers", "true"); err != nil {
		t.Fatal(err)
	}
	if got := read(); !strings.HasPrefix(got, "[agents]\nmax_running = 2\nguard_workers = true\n") {
		t.Fatalf("set key:\n%s", got)
	}
	if err := SetPreset(filepath.Join(t.TempDir(), "new.toml"), "", &AgentPreset{Name: "A", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
}

// SetPresetKeys renames a preset and the lane that names it in one
// write; a failing preset edit writes neither.
func TestSetPresetKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	src := "[[agents.preset]]\nname = \"A\"\nagent = \"claude\"\n\n[fleet.small]\npreset = \"A\" # mine\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	b := `"B"`
	if err := SetPresetKeys(path, "A", &AgentPreset{Name: "B", Agent: "claude"}, KeyEdit{Table: "fleet.small", Key: "preset", Value: &b}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if want := "[[agents.preset]]\nname = \"B\"\nagent = \"claude\"\n\n[fleet.small]\npreset = \"B\" # mine\n"; string(got) != want {
		t.Fatalf("got\n%s", got)
	}
	if err := SetPresetKeys(path, "Gone", nil, KeyEdit{Table: "fleet.small", Key: "preset"}); err == nil {
		t.Fatal("removing a missing preset succeeded")
	}
	if again, _ := os.ReadFile(path); string(again) != string(got) {
		t.Fatalf("a failed edit wrote:\n%s", again)
	}
}
