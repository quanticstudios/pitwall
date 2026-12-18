package config

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/key"
	"github.com/BurntSushi/toml"

	"github.com/quanticstudios/pitwall/internal/vt"
)

func TestParseChord(t *testing.T) {
	for in, want := range map[string]Chord{
		"Alt+J":               {key.ModAlt, "J"},
		"ctrl+shift+t":        {key.ModCtrl | key.ModShift, "T"},
		"Control+PgDn":        {key.ModCtrl, key.NamePageDown},
		"Ctrl+Alt+left":       {key.ModCtrl | key.ModAlt, key.NameLeftArrow},
		"Ctrl++":              {key.ModCtrl, "+"},
		"Super+Enter":         {key.ModSuper, key.NameReturn},
		"Shift+Tab":           {key.ModShift, key.NameTab},
		"F5":                  {0, key.NameF5},
		"1":                   {0, "1"},
		"Ctrl+Shift+PageDown": {key.ModCtrl | key.ModShift, key.NamePageDown},
	} {
		got, err := ParseChord(in)
		if err != nil || got != want {
			t.Errorf("ParseChord(%q) = %v, %v; want %v", in, got, err, want)
		}
		if back, err := ParseChord(got.String()); err != nil || back != got {
			t.Errorf("%q does not round-trip through %q", in, got.String())
		}
	}
	for _, in := range []string{"", "Alt+", "Hyper+J", "Ctrl+Ctrl+J", "Ctrl+Shift", "Alt+Foo", "Shift+ä"} {
		if c, err := ParseChord(in); err == nil {
			t.Errorf("ParseChord(%q) = %v, want an error", in, c)
		}
	}
	re := regexp.MustCompile(ChordPattern())
	for _, s := range []string{"Alt+J", "ctrl+shift+t", "Ctrl++", "PgDn", "super+F12"} {
		if !re.MatchString(s) {
			t.Errorf("pattern rejects %q", s)
		}
	}
	for _, s := range []string{"Alt+", "Hyper+J", "Ctrl+Shift", "Alt+Foo"} {
		if re.MatchString(s) {
			t.Errorf("pattern accepts %q", s)
		}
	}
}

func chords(b *Bindings, action string) string {
	var out []string
	for _, c := range b.Global[action] {
		out = append(out, c.String())
	}
	return strings.Join(out, " ")
}

// TestPresets pins the presets and checks none binds one chord twice.
func TestPresets(t *testing.T) {
	aide, conv := Preset("aide"), Preset("conventional")
	for _, tc := range []struct {
		b            *Bindings
		action, want string
	}{
		{aide, "next_tab", "Alt+J Alt+Down"},
		{aide, "prev_tab", "Alt+K Alt+Up"},
		{aide, "new_tab", "Alt+Shift+T"},
		{aide, "split_down", "Alt+Shift+N"},
		{aide, "goto_tab_3", "Alt+3"},
		{aide, "tab_prefix", "Ctrl+T"},
		{aide, "pane_prefix", "Ctrl+P"},
		{aide, "next_group", ""},
		{conv, "new_tab", "Ctrl+Shift+T"},
		{conv, "close_pane", "Ctrl+Shift+W"},
		{conv, "next_tab", "Ctrl+PageDown"},
		{conv, "prev_tab", "Ctrl+PageUp"},
		{conv, "agent_switcher", "Ctrl+Tab"},
		{aide, "agent_switcher", "Ctrl+Tab"},
		{conv, "goto_tab_9", "Alt+9"},
		{conv, "next_group", "Ctrl+Shift+PageDown"},
		{conv, "split_right", "Ctrl+Shift+O"},
		{conv, "split_down", "Ctrl+Shift+E"},
		{conv, "next_pane", ""},
		{conv, "navigate_left", "Ctrl+Alt+Left"},
		{conv, "navigate_down", "Ctrl+Alt+Down"},
		{conv, "close_tab", ""}, // every chord a program might want
		{Preset("mac"), "close_tab", "Shift+Super+W"},
		{aide, "next_pane", "Alt+L"},
		{aide, "navigate_right", "Alt+Right"},
		{aide, "navigate_up", "Alt+Shift+Up"},
		{aide, "close_tab", ""},
		{conv, "prev_group", "Ctrl+Shift+PageUp"},
		{conv, "switcher", "Ctrl+Shift+Space"},
		{conv, "copy", "Ctrl+Shift+C Ctrl+Insert"},
		{conv, "paste", "Ctrl+Shift+V Shift+Insert"},
		{aide, "paste", "Ctrl+Shift+V Shift+Insert"},
		{conv, "scroll_page_up", "Shift+PageUp"},
		{conv, "tab_prefix", ""},
		{conv, "pane_prefix", ""},
		{conv, "session_switcher", "Ctrl+Shift+S"},
		{conv, "session_new", "Ctrl+Shift+N"},
		{conv, "session_next", "Ctrl+Shift+]"},
		{conv, "session_prev", "Ctrl+Shift+["},
		{conv, "session_rename", ""},
		{aide, "session_switcher", "Alt+S"},
		{aide, "session_next", "Alt+]"},
		{aide, "session_prev", "Alt+["},
		{aide, "command_palette", "Ctrl+Shift+P"},
		{conv, "command_palette", "Ctrl+Shift+P"},
		{conv, "find", "Ctrl+Shift+F"},
		{aide, "find", "Ctrl+Shift+F"},
		{conv, "allow_prompt", "Ctrl+Shift+Y"},
		{conv, "deny_prompt", "Ctrl+Shift+D"},
		{aide, "allow_prompt", "Ctrl+Shift+Y"},
		{aide, "deny_prompt", "Ctrl+Shift+D"},
		{conv, "copy_mode", "Ctrl+Shift+X"},
		{aide, "copy_mode", "Ctrl+Shift+X"},
		{conv, "view_diff", "Ctrl+Shift+R"},
		{aide, "view_diff", "Ctrl+Shift+R"},
		{aide, "focus_sidebar", "Ctrl+Shift+B"},
		{conv, "focus_sidebar", "Ctrl+Shift+H"},
		{aide, "toggle_fleet", "Ctrl+Alt+F Alt+F"},
		{conv, "toggle_fleet", "Ctrl+Alt+F"},
	} {
		if got := chords(tc.b, tc.action); got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.b.Preset, tc.action, got, tc.want)
		}
	}
	if !Sometimes("toggle_fleet") {
		t.Error("toggle_fleet is not conditional (Sometimes)")
	}
	if a := Preset("mac").Action(key.Event{Name: "F", Modifiers: key.ModAlt}); a != "" {
		t.Errorf("mac takes Alt+F for %s", a)
	}
	if aide.Hold != key.ModAlt || conv.Hold != 0 {
		t.Errorf("hold: aide %v, conventional %v", aide.Hold, conv.Hold)
	}
	for _, name := range Presets {
		if _, issues := resolveKeys(Keys{Preset: name}); len(issues) > 0 {
			t.Errorf("%s: %v", name, issues)
		}
	}
	// Omarchy's universal paste sends Shift+Insert to terminals; Gio names
	// Insert by its xkb patch (third_party/gioui.org/PATCH.md).
	for _, b := range []*Bindings{aide, conv} {
		if a := b.Action(key.Event{Name: "Insert", Modifiers: key.ModShift}); a != "paste" {
			t.Errorf("%s: Shift+Insert runs %q", b.Preset, a)
		}
		if a := b.Action(key.Event{Name: "Insert", Modifiers: key.ModCtrl}); a != "copy" {
			t.Errorf("%s: Ctrl+Insert runs %q", b.Preset, a)
		}
	}
	// Gio names a shifted symbol key by the symbol it types: Ctrl+Shift+]
	// arrives as Ctrl+Shift+}, and the window must still take it.
	if a := conv.Action(key.Event{Name: "}", Modifiers: key.ModCtrl | key.ModShift}); a != "session_next" {
		t.Errorf("Ctrl+Shift+} runs %q", a)
	}
	if a := conv.Action(key.Event{Name: "}", Modifiers: key.ModCtrl}); a != "" {
		t.Errorf("Ctrl+} runs %q", a)
	}
	if a := aide.Action(key.Event{Name: "F", Modifiers: key.ModCtrl | key.ModShift}); a != "find" {
		t.Errorf("Ctrl+Shift+F runs %q", a)
	}
	if !slices.Contains(conv.WindowChords(), Chord{key.ModCtrl | key.ModShift, "F"}) {
		t.Error("the window does not take Ctrl+Shift+F")
	}
	if !slices.Contains(conv.WindowChords(), Chord{key.ModCtrl | key.ModShift, "{"}) {
		t.Error("the window does not take Ctrl+Shift+{")
	}
	// Plain Ctrl+letters and readline's Alt+B/F/D/. stay with the shell.
	for _, s := range []string{"Ctrl+T", "Ctrl+W", "Ctrl+C", "Ctrl+R", "Alt+B", "Alt+F", "Alt+D", "Alt+."} {
		c, _ := ParseChord(s)
		if a := conv.Action(key.Event{Name: c.Name, Modifiers: c.Mods}); a != "" {
			t.Errorf("conventional takes %s for %s", s, a)
		}
	}
}

func write(t *testing.T, dir, name, s string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func msgs(ps []Problem) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.String())
	}
	return strings.Join(out, "\n")
}

func TestLoadDefaults(t *testing.T) {
	s, probs := LoadFile(filepath.Join(t.TempDir(), "config.toml"))
	if len(probs) > 0 {
		t.Fatal(msgs(probs))
	}
	if s.Keys.Preset != "conventional" || s.ThemeName != "aide-dark" || s.Font.MonoSize != 13 || !s.CopyOnSelect || !s.Links {
		t.Fatalf("defaults: %+v", s)
	}
	if s.Theme.Palette() != vt.DefaultPalette {
		t.Fatal("aide-dark's terminal colors differ from vt.DefaultPalette")
	}
	// The commented default file loads the same.
	p := write(t, t.TempDir(), "config.toml", Default())
	s2, probs := LoadFile(p)
	if len(probs) > 0 || !reflect.DeepEqual(s2.Keys.Global, s.Keys.Global) || s2.Theme.Colors != s.Theme.Colors {
		t.Fatalf("default file: %v", msgs(probs))
	}
}

// TestCopyOnSelect checks [terminal] copy_on_select: false turns it off, and
// a value that is not a bool is reported and keeps the default, on. links
// = false turns links off and leaves copy on select alone.
func TestCopyOnSelect(t *testing.T) {
	dir := t.TempDir()
	s, probs := LoadFile(write(t, dir, "config.toml", "[terminal]\ncopy_on_select = false\n"))
	if len(probs) > 0 || s.CopyOnSelect {
		t.Fatalf("off: %v %v", s.CopyOnSelect, msgs(probs))
	}
	s, probs = LoadFile(write(t, dir, "config.toml", "[terminal]\ncopy_on_select = \"no\"\n"))
	if got := msgs(probs); got != "config.toml:2: terminal.copy_on_select: want true or false" || !s.CopyOnSelect {
		t.Fatalf("bad value: %v %q", s.CopyOnSelect, got)
	}
	s, probs = LoadFile(write(t, dir, "config.toml", "[terminal]\nlinks = false\n"))
	if len(probs) > 0 || s.Links || !s.CopyOnSelect {
		t.Fatalf("links off: %v %v", s.Links, msgs(probs))
	}
}

// TestOSC52AndBell checks [terminal] osc52 and bell: on by default and
// when set to their on value, off with "off", and on with a problem for
// anything else.
func TestOSC52AndBell(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		body        string
		osc52, bell bool
		problem     string
	}{
		{"", true, true, ""},
		{`osc52 = "write"` + "\nbell = \"attention\"", true, true, ""},
		{`osc52 = "off"`, false, true, ""},
		{`bell = "off"`, true, false, ""},
		{`osc52 = "read"`, true, true, `config.toml:2: terminal.osc52: "read" is not write or off; using write`},
		{`bell = "visual"`, true, true, `config.toml:2: terminal.bell: "visual" is not attention or off; using attention`},
	} {
		s, probs := LoadFile(write(t, dir, "config.toml", "[terminal]\n"+tc.body+"\n"))
		if s.OSC52 != tc.osc52 || s.Bell != tc.bell || msgs(probs) != tc.problem {
			t.Errorf("%q: osc52 %v, bell %v, problems %q", tc.body, s.OSC52, s.Bell, msgs(probs))
		}
	}
}

// TestScrollback checks [terminal] scrollback: 10,000 by default, a whole
// number from 1,000 to 200,000, and the default with a problem otherwise.
func TestScrollback(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		body    string
		want    int
		problem string
	}{
		{"", 10000, ""},
		{"scrollback = 50000", 50000, ""},
		{"scrollback = 500000", 10000, "config.toml:2: terminal.scrollback: 500000 is not a whole number from 1000 to 200000"},
		{"scrollback = 1500.5", 10000, "config.toml:2: terminal.scrollback: 1500.5 is not a whole number from 1000 to 200000"},
	} {
		s, probs := LoadFile(write(t, dir, "config.toml", "[terminal]\n"+tc.body+"\n"))
		if s.Scrollback != tc.want || msgs(probs) != tc.problem {
			t.Errorf("%q: scrollback %d, problems %q", tc.body, s.Scrollback, msgs(probs))
		}
	}
}

// TestMacPreset checks the mac preset puts the app's keys on Cmd, which a
// config spells Super or Cmd, that Cmd is the Command key on macOS and the
// logo key elsewhere, and that macOS alone defaults to it.
func TestMacPreset(t *testing.T) {
	mac := Preset("mac")
	for action, want := range map[string]string{
		"copy": "Super+C", "paste": "Super+V", "new_tab": "Super+T", "close_pane": "Super+W",
		"command_palette": "Shift+Super+P", "find": "Super+F", "open_settings": "Super+,",
		"split_right": "Super+D", "copy_mode": "Shift+Super+X", "goto_tab_2": "Super+2",
		"next_tab": "Shift+Super+]", "agent_switcher": "Ctrl+Tab", "allow_prompt": "Shift+Super+Y", "deny_prompt": "Shift+Super+N",
		"new_task": "Shift+Super+A", "view_diff": "Shift+Super+R", "focus_sidebar": "Shift+Super+B",
	} {
		if got := chords(mac, action); got != want {
			t.Errorf("mac %s = %q, want %q", action, got, want)
		}
	}
	if a := mac.Action(key.Event{Name: "C", Modifiers: key.ModSuper}); a != "copy" {
		t.Errorf("Super+C runs %q", a)
	}
	if a := mac.Action(key.Event{Name: "C", Modifiers: key.ModCtrl | key.ModShift}); a != "" {
		t.Errorf("mac: Ctrl+Shift+C runs %q", a)
	}
	if c, err := ParseChord("Cmd+K"); err != nil || c != (Chord{key.ModSuper, "K"}) {
		t.Errorf("Cmd+K = %v, %v", c, err)
	}
	if superFor("darwin") != key.ModCommand || superFor("linux") != key.ModSuper {
		t.Error("Super is not Command on macOS and the logo key elsewhere")
	}
	if defaultPreset("darwin") != "mac" || defaultPreset("linux") != "conventional" || defaultPreset("windows") != "conventional" {
		t.Error("only macOS defaults to mac")
	}
	if Presets[0] != DefaultPreset || len(Presets) != 3 {
		t.Errorf("Presets = %v", Presets)
	}
	if s, _ := LoadFile(write(t, t.TempDir(), "config.toml", "[keys]\npreset = \"aide\"\n")); s.Keys.Preset != "aide" {
		t.Errorf("a chosen preset gives %q", s.Keys.Preset)
	}
}

func TestHosts(t *testing.T) {
	dir := t.TempDir()
	s, probs := LoadFile(write(t, dir, "config.toml", "[[hosts]]\nname = \"box\"\nssh = \"me@box\"\nwindow = true\n\n[[hosts]]\nname = \"gpu\"\nport = 22\n"))
	if got := msgs(probs); !strings.Contains(got, `hosts.port: unknown key "port"`) {
		t.Fatalf("problems: %q", got)
	}
	if want := []Host{{"box", "me@box", true}, {Name: "gpu"}}; !slices.Equal(s.Hosts, want) {
		t.Fatalf("hosts %v, want %v", s.Hosts, want)
	}
	if _, probs = LoadFile(write(t, dir, "config.toml", "hosts = \"box\"\n")); msgs(probs) != "config.toml:1: hosts: want an array of tables" {
		t.Fatalf("not a table: %q", msgs(probs))
	}
	// local is this machine in the window, so an entry with that name is ignored.
	s, probs = LoadFile(write(t, dir, "config.toml", "[[hosts]]\nname = \"local\"\nssh = \"me@box\"\n\n[[hosts]]\nname = \"box\"\n"))
	if got := msgs(probs); !strings.Contains(got, "hosts[0].name: the name local means this machine") {
		t.Fatalf("problems: %q", got)
	}
	if want := []Host{{Name: "box"}}; !slices.Equal(s.Hosts, want) {
		t.Fatalf("hosts %v, want %v", s.Hosts, want)
	}
}

func TestLoadOverridesAndProblems(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "config.toml", `[keys]
preset = "aide"
switcher_modifier = ""
next_tab = "Ctrl+J"
new_tab = ["ctrl+shift+t", "Ctrl+Shift+T"]
split_right = []
next_tabb = "Alt+X"
close_tab = "Alt+K"
prev_tab = "Hyper+Q"
find = "super+f"

[keys.tab]
new = "A"

[theme]
name = "tokyo-night"

[theme.colors]
bg = "#123456"
fg = "white"

[theme.terminal]
ansi = ["#000000"]

[font]
mono_size = 99
`)
	s, probs := LoadFile(p)
	want := []string{
		`config.toml:7: keys.next_tabb: unknown key "next_tabb" in [keys] (did you mean "next_tab"?)`,
		`config.toml:8: keys.close_tab: Alt+K is also bound to keys.prev_tab`,
		`config.toml:9: keys.prev_tab: "Hyper+Q": unknown modifier "Hyper" (use Ctrl, Alt, Shift, Super)`,
		`config.toml:20: theme.colors.fg: "white" is not a #rrggbb color`,
		`config.toml:23: theme.terminal.ansi: has 1 colors, want 16`,
		`config.toml:26: font.mono_size: 99 is outside 6-48`,
	}
	if got := msgs(probs); got != strings.Join(want, "\n") {
		t.Fatalf("problems:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
	b := s.Keys
	if b.Hold != 0 || chords(b, "next_tab") != "Ctrl+J" || chords(b, "new_tab") != "Ctrl+Shift+T" ||
		chords(b, "split_right") != "" || chords(b, "close_tab") != "" || chords(b, "prev_tab") != "Alt+K Alt+Up" ||
		chords(b, "find") != "Super+F" {
		t.Fatalf("bindings: %v", b.Global)
	}
	if b.TabAction(key.Event{Name: "A"}) != "new" || b.TabAction(key.Event{Name: "N"}) != "" {
		t.Fatal("tab override not applied")
	}
	tn, _ := Builtin("tokyo-night")
	if s.Theme.Colors.Bg != "#123456" || s.Theme.Colors.Fg != tn.Colors.Fg || len(s.Theme.Terminal.ANSI) != 16 || s.Font.MonoSize != 13 {
		t.Fatalf("theme fallback: %+v %+v", s.Theme.Colors, s.Font)
	}
}

// TestRenamedActions: the session-era names still bind their tab action,
// with a note each and no problem; the new name wins when both are set.
func TestRenamedActions(t *testing.T) {
	p := write(t, t.TempDir(), "config.toml", `[keys]
preset = "aide"
next_session = "Alt+Y"
jump_session_2 = "Super+2"
new_session = "Alt+Shift+Y"
new_tab = "Alt+Shift+U"
`)
	s, probs := LoadFile(p)
	if len(probs) > 0 {
		t.Fatal(msgs(probs))
	}
	want := []string{
		`config.toml:3: keys.next_session: renamed to next_tab; the old name still works for now`,
		`config.toml:4: keys.jump_session_2: renamed to goto_tab_2; the old name still works for now`,
		`config.toml:5: keys.new_session: renamed to new_tab, which is also set; this line is ignored`,
	}
	if got := msgs(s.Notes); got != strings.Join(want, "\n") {
		t.Fatalf("notes:\n%s", got)
	}
	if chords(s.Keys, "next_tab") != "Alt+Y" || chords(s.Keys, "goto_tab_2") != "Super+2" || chords(s.Keys, "new_tab") != "Alt+Shift+U" {
		t.Fatalf("bindings: %v", s.Keys.Global)
	}
}

func TestSyntaxErrorAndCustomTheme(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "config.toml", "[keys]\npreset = \"aide\n")
	s, probs := LoadFile(p)
	if len(probs) != 1 || probs[0].Line != 2 || s.Keys.Preset != "conventional" {
		t.Fatalf("syntax error: %v", msgs(probs))
	}

	write(t, dir, "config.toml", "[theme]\nname = \"mine\"\n[theme.colors]\nred = \"#ff0000\"\n")
	write(t, dir, "themes/mine.toml", "name = \"aide-light\"\n[colors]\nbg = \"#fefefe\"\nbogus = \"#000000\"\n")
	s, probs = LoadFile(p)
	if got := msgs(probs); got != `themes/mine.toml:4: colors.bogus: unknown key "bogus" in [colors]` {
		t.Fatalf("theme file problems: %q", got)
	}
	light, _ := Builtin("aide-light")
	if s.ThemeName != "mine" || s.Theme.Colors.Bg != "#fefefe" || s.Theme.Colors.Red != "#ff0000" || s.Theme.Colors.Fg != light.Colors.Fg {
		t.Fatalf("custom theme: %+v", s.Theme.Colors)
	}

	write(t, dir, "config.toml", "[theme]\nname = \"tokyo-nite\"\n")
	s, probs = LoadFile(p)
	if len(probs) != 1 || !strings.Contains(probs[0].String(), `config.toml:2: theme.name: no theme "tokyo-nite"`) ||
		!strings.Contains(probs[0].Msg, `did you mean "tokyo-night"?`) || s.ThemeName != "aide-dark" {
		t.Fatalf("unknown theme: %v", msgs(probs))
	}
}

// validate checks v against the subset of JSON Schema that Schema emits.
func validate(root, s map[string]any, v any, path string) []string {
	if ref, ok := s["$ref"].(string); ok {
		s = root["$defs"].(map[string]any)[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
	}
	var errs []string
	fail := func(f string, a ...any) { errs = append(errs, path+": "+fmt.Sprintf(f, a...)) }
	if alts, ok := s["oneOf"].([]any); ok {
		n := 0
		for _, a := range alts {
			if len(validate(root, a.(map[string]any), v, path)) == 0 {
				n++
			}
		}
		if n != 1 {
			fail("matches %d of oneOf", n)
		}
	}
	if alts, ok := s["anyOf"].([]any); ok {
		if !slices.ContainsFunc(alts, func(a any) bool { return len(validate(root, a.(map[string]any), v, path)) == 0 }) {
			fail("matches none of anyOf")
		}
	}
	if e, ok := s["enum"].([]any); ok && !slices.Contains(e, v) {
		fail("%v not in %v", v, e)
	}
	switch s["type"] {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			fail("not an object")
			break
		}
		props, _ := s["properties"].(map[string]any)
		for k, x := range m {
			ps, ok := props[k].(map[string]any)
			if !ok {
				ps, ok = s["additionalProperties"].(map[string]any)
			}
			if !ok {
				fail("unknown property %q", k)
				continue
			}
			errs = append(errs, validate(root, ps, x, path+"."+k)...)
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			fail("not an array")
			break
		}
		if n, ok := s["minItems"].(float64); ok && float64(len(a)) < n {
			fail("fewer than %v items", n)
		}
		if n, ok := s["maxItems"].(float64); ok && float64(len(a)) > n {
			fail("more than %v items", n)
		}
		for i, x := range a {
			errs = append(errs, validate(root, s["items"].(map[string]any), x, fmt.Sprint(path, "[", i, "]"))...)
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			fail("not a string")
		} else if p, ok := s["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(str) {
			fail("%q does not match %s", str, p)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			fail("not a boolean")
		}
	case "number", "integer":
		n, ok := v.(float64)
		if i, isInt := v.(int64); isInt {
			n, ok = float64(i), true
		}
		if !ok {
			fail("not a number")
		} else if s["type"] == "integer" && math.Trunc(n) != n {
			fail("not an integer")
		} else if m, ok := s["minimum"].(float64); ok && n < m {
			fail("below %v", m)
		} else if m, ok := s["maximum"].(float64); ok && n > m {
			fail("above %v", m)
		}
	}
	return errs
}

func TestSchema(t *testing.T) {
	var root map[string]any
	if err := json.Unmarshal(Schema(), &root); err != nil {
		t.Fatal(err)
	}
	if root["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Fatal("not draft 2020-12")
	}
	keys := root["properties"].(map[string]any)["keys"].(map[string]any)["properties"].(map[string]any)
	for _, a := range []string{"next_tab", "next_group", "goto_tab_9", "tab_prefix", "pin_switcher", "scroll_page_down"} {
		if _, ok := keys[a]; !ok {
			t.Errorf("schema lacks action %s", a)
		}
	}
	check := func(name, doc string, valid bool) {
		t.Helper()
		var m map[string]any
		if _, err := toml.Decode(doc, &m); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		errs := validate(root, root, m, "")
		if valid != (len(errs) == 0) {
			t.Errorf("%s: valid=%v, errors %v", name, valid, errs)
		}
	}
	// The default file with every commented option switched on.
	var on []string
	for _, l := range strings.Split(Default(), "\n") {
		if s, ok := strings.CutPrefix(l, "# "); ok && strings.Contains(s, " = ") {
			l = s
		}
		on = append(on, l)
	}
	full := strings.Join(on, "\n")
	check("default", Default(), true)
	check("default, all set", full, true)
	check("profile", "[profiles.work]\nlabel = \"Work\"\ncolor = \"#aabbcc\"\ncodex_home = \"~/.codex-work\"\n", true)
	check("profile typo", "[profiles.work]\ncodx_home = \"~/.codex-work\"\n", false)
	if _, probs := LoadFile(write(t, t.TempDir(), "config.toml", full)); len(probs) > 0 {
		t.Errorf("default with all set: %s", msgs(probs))
	}
	check("typo'd action", "[keys]\nnext_sesion = \"Alt+J\"\n", false)
	check("bad chord", "[keys]\nnext_tab = \"Alt+Foo\"\n", false)
	check("bad chord in array", "[keys]\nnext_tab = [\"Alt+J\", \"Hyper+J\"]\n", false)
	check("old action name", "[keys]\nnext_session = \"Alt+J\"\n", true)
	check("bad color", "[theme.colors]\nbg = \"#12345\"\n", false)
	check("bad preset", "[keys]\npreset = \"emacs\"\n", false)
	check("short ansi", "[theme.terminal]\nansi = [\"#000000\"]\n", false)
	check("custom theme name", "[theme]\nname = \"mine\"\n", true)
	check("unbind", "[keys]\ntab_prefix = []\nswitcher_modifier = \"\"\n", true)
	check("pane keys", "[keys]\npane_prefix = \"Ctrl+Shift+P\"\n[keys.pane]\nsplit_down = \"S\"\nfullscreen = [\"Z\", \"F\"]\n", true)
	check("typo'd pane key", "[keys.pane]\nsplit_dwn = \"S\"\n", false)
	check("copy on select off", "[terminal]\ncopy_on_select = false\n", true)
	check("copy on select string", "[terminal]\ncopy_on_select = \"no\"\n", false)
	check("links off", "[terminal]\nlinks = false\n", true)
	check("links string", "[terminal]\nlinks = \"no\"\n", false)

	var ts map[string]any
	if err := json.Unmarshal(ThemeSchema(), &ts); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	toml.Decode("name = \"aide-light\"\n[colors]\nbg = \"#ffffff\"\n[terminal]\ncursor = \"#000000\"\n", &m)
	if errs := validate(ts, ts, m, ""); len(errs) > 0 {
		t.Errorf("theme file: %v", errs)
	}
}

func TestDistance(t *testing.T) {
	if d := distance("next_sesion", "next_session"); d != 1 {
		t.Fatalf("distance = %d", d)
	}
	if s := suggest("zzzz", []string{"next_session"}); s != "" {
		t.Fatalf("far suggestion %q", s)
	}
}

// TestPaneKeys: [keys.pane] overrides the preset's pane-mode keys, and a
// clash inside the table sends the key the file set back to its preset.
func TestPaneKeys(t *testing.T) {
	p := write(t, t.TempDir(), "config.toml", "[keys]\npreset = \"aide\"\n\n[keys.pane]\nsplit_down = \"S\"\nclose = \"N\"\n")
	s, probs := LoadFile(p)
	if got := msgs(probs); !strings.Contains(got, "keys.pane.close: N is also bound to keys.pane.new") {
		t.Errorf("problems: %s", got)
	}
	b := s.Keys
	if b.PaneModeAction(key.Event{Name: "S"}) != "split_down" || b.PaneModeAction(key.Event{Name: "D"}) != "" {
		t.Error("split_down did not move to S")
	}
	if b.PaneModeAction(key.Event{Name: "X"}) != "close" || b.PaneModeAction(key.Event{Name: key.NameTab}) != "next" {
		t.Error("close is not back on X, or Tab is not next")
	}
	if b.Action(key.Event{Name: "P", Modifiers: key.ModCtrl}) != "pane_prefix" {
		t.Error("aide's Ctrl+P is not pane_prefix")
	}
}

// TestShiftHomeEndUnbound: no preset takes Shift+Home or Shift+End, which
// vim, readline and the agents' text boxes use to select.
func TestShiftHomeEndUnbound(t *testing.T) {
	for _, p := range Presets {
		for _, n := range []key.Name{key.NameHome, key.NameEnd} {
			if a := Preset(p).Action(key.Event{Name: n, Modifiers: key.ModShift}); a != "" {
				t.Errorf("%s binds Shift+%s to %s", p, n, a)
			}
		}
	}
}

// TestHintPatterns checks hint_patterns compiles each pattern, drops one
// that does not compile with a problem, and that the hints keys are bound.
func TestHintPatterns(t *testing.T) {
	s, probs := LoadFile(write(t, t.TempDir(), "config.toml", "[terminal]\nhint_patterns = ['ENG-\\d+', '(']\n"))
	if len(s.HintPatterns) != 1 || s.HintPatterns[0].String() != `ENG-\d+` {
		t.Errorf("patterns %v", s.HintPatterns)
	}
	if len(probs) != 1 || !strings.Contains(probs[0].Msg, "does not compile") {
		t.Errorf("problems %v", probs)
	}
	for _, p := range Presets {
		b := Preset(p)
		if len(b.Global["hints"]) == 0 || len(b.Global["hints_all"]) == 0 {
			t.Errorf("%s: hints %v, hints_all %v", p, b.Global["hints"], b.Global["hints_all"])
		}
	}
}

func TestPersistScrollback(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
		bad  bool
	}{
		{"", 2000, false}, {"persist_scrollback = 0", 0, false},
		{"persist_scrollback = 42", 42, false}, {"persist_scrollback = 200000", 200000, false},
		{"persist_scrollback = -1", 2000, true}, {"persist_scrollback = 1.5", 2000, true},
		{"persist_scrollback = 200001", 2000, true},
	} {
		s, probs := LoadFile(write(t, t.TempDir(), "config.toml", "[terminal]\n"+tc.body+"\n"))
		if s.PersistScrollback != tc.want || (len(probs) > 0) != tc.bad {
			t.Errorf("%s: got %d, problems %v", tc.body, s.PersistScrollback, probs)
		}
	}
	if !strings.Contains(Default(), "persist_scrollback = 2000") || !strings.Contains(string(Schema()), "persist_scrollback") {
		t.Fatal("generated config or schema omits persist_scrollback")
	}
}

// TestDecisionsTableIgnored: a config from when pitwall had decision models
// loads with one note, keeps its other settings and stays as it was on disk.
func TestDecisionsTableIgnored(t *testing.T) {
	const text = `[decisions]
provider = "jev"
model = "jev-latest"
[decisions.approvals]
mode = "auto"
allow_above = 0.99
[decisions.agents]
enabled = true
[decisions.triage]
holdout = "not a number"
[font]
ui_size = 15
`
	path := write(t, t.TempDir(), "config.toml", text)
	s, probs := LoadFile(path)
	if len(probs) > 0 {
		t.Errorf("problems: %s", msgs(probs))
	}
	if got := msgs(s.Notes); strings.Count(got, "no longer supported") != 1 || !strings.Contains(got, "config.toml:1: decisions: no longer supported") {
		t.Errorf("notes: %q", got)
	}
	if s.Font.UISize != 15 {
		t.Errorf("font size %v", s.Font.UISize)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != text {
		t.Errorf("config.toml changed: %q, %v", b, err)
	}
	// A subtable alone counts as the table, and no table gets no note.
	s, probs = LoadFile(write(t, t.TempDir(), "config.toml", "[decisions.triage]\nenabled = true\n"))
	if len(probs) > 0 || !strings.Contains(msgs(s.Notes), "decisions: no longer supported") {
		t.Errorf("subtable: notes %q, problems %s", msgs(s.Notes), msgs(probs))
	}
	if s, _ = LoadFile(write(t, t.TempDir(), "config.toml", "")); len(s.Notes) != 0 {
		t.Errorf("empty config notes: %s", msgs(s.Notes))
	}
	var root, m map[string]any
	if err := json.Unmarshal(Schema(), &root); err != nil {
		t.Fatal(err)
	}
	if _, err := toml.Decode(text, &m); err != nil {
		t.Fatal(err)
	}
	if errs := validate(root, root, m, ""); len(errs) > 0 {
		t.Errorf("schema flags [decisions]: %v", errs)
	}
}

// TestToggleMonitorKey: toggle_monitor's default chord is bound in every
// preset and runs toggle_monitor there, so no other action has it.
func TestToggleMonitorKey(t *testing.T) {
	want := map[string]string{"conventional": "Ctrl+Alt+M", "aide": "Ctrl+Alt+M", "mac": "Super+Alt+M"}
	for _, name := range Presets {
		b := Preset(name)
		c, err := ParseChord(want[name])
		if err != nil {
			t.Fatal(err)
		}
		if got := chords(b, "toggle_monitor"); got != c.String() {
			t.Errorf("%s: toggle_monitor = %q, want %q", name, got, c)
		}
		for act, cs := range b.Global {
			if act != "toggle_monitor" && slices.Contains(cs, c) {
				t.Errorf("%s: %s also runs %s", name, c, act)
			}
		}
		if a := b.Action(key.Event{Name: c.Name, Modifiers: c.Mods}); a != "toggle_monitor" {
			t.Errorf("%s: %s runs %q", name, want[name], a)
		}
	}
}

func TestDimInactivePanes(t *testing.T) {
	for _, tc := range []struct {
		text  string
		want  bool
		probs int
	}{
		{"", false, 0},
		{"[appearance]\ndim_inactive_panes = \"off\"\n", false, 0},
		{"[appearance]\ndim_inactive_panes = \"on\"\n", true, 0},
		{"[appearance]\ndim_inactive_panes = \"heavy\"\n", false, 1},
	} {
		s, problems := LoadFile(write(t, t.TempDir(), "config.toml", tc.text))
		if len(problems) != tc.probs || s.DimInactivePanes != tc.want {
			t.Errorf("%q: dim %v, problems %v", tc.text, s.DimInactivePanes, problems)
		}
	}
	if !strings.Contains(Default(), `# dim_inactive_panes = "off"`) || !strings.Contains(string(Schema()), `"dim_inactive_panes"`) {
		t.Fatal("dim_inactive_panes missing from default config or schema")
	}
}
