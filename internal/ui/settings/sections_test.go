package settings

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/config"
)

// sectionsBase has a comment and an unrelated key in each table the new
// rows write, which every edit must keep.
const sectionsBase = `# my settings
[chat]
# chat note
width = "full"

[git]
# git note
send_failures_on_fail = false

[terminal]
# terminal note
copy_on_select = false

[updates]
# updates note
check = false
`

// TestConfigSectionRows: the chat mode, git, terminal and update rows
// save through the config writer, load back as set, and leave the file's
// comments and other keys as they were. An invalid hint pattern saves
// nothing.
func TestConfigSectionRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(sectionsBase), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &pageDriver{size: image.Pt(1000, 9000)}
	d.p.Show(path)
	d.p.focusSearch = false
	reload := func() {
		s, probs := config.LoadFile(path)
		if len(probs) != 0 {
			t.Fatalf("config problems: %v", probs)
		}
		d.s = s
		d.frame()
		d.frame()
	}
	reload()
	click := func(cat int, ids ...string) {
		t.Helper()
		d.p.cat = cat
		d.frame()
		for _, id := range ids {
			c := d.p.clicks[id]
			if c == nil {
				t.Fatalf("no button %q", id)
			}
			c.Click()
			d.frame()
			reload()
		}
	}
	typeIn := func(cat int, id, text string) {
		t.Helper()
		d.p.cat = cat
		d.frame()
		f := d.p.lists[id]
		if f == nil {
			t.Fatalf("no field %q", id)
		}
		d.r.Source().Execute(key.FocusCmd{Tag: &f.e})
		d.frame()
		f.e.SetText(text)
		d.key(key.NameReturn)
		reload()
	}

	click(catAppearance, "chat.claude:terminal", "chat.codex:terminal", "chat.antigravity:terminal")
	click(catAgents, "git.archive_on_merge", "git.conflict_radar", "git.keep_turns+", "dd:pick:git.merge_method", "pick:git.merge_method:rebase")
	click(catTerminal, "terminal.persist_scrollback+", "terminal.graphics:off")
	typeIn(catTerminal, "terminal.open_path", "bat --paging=always")
	typeIn(catTerminal, "terminal.hint_patterns", `ENG-\d+ a\sb`)
	typeIn(catTerminal, "terminal.hint_patterns", `ok (unclosed`)
	if d.p.err == "" {
		t.Error("an invalid hint pattern showed no error")
	}
	click(catAbout, "updates.screen_patterns")

	s := d.s
	if s.Chat.Claude || s.Chat.Codex || s.Chat.Antigravity {
		t.Errorf("chat modes: claude %v codex %v agy %v, want terminal for all", s.Chat.Claude, s.Chat.Codex, s.Chat.Antigravity)
	}
	if s.ConflictRadar || s.UpdateScreenPatterns {
		t.Errorf("after a click each: conflict radar %v, screen pattern updates %v; want both off", s.ConflictRadar, s.UpdateScreenPatterns)
	}
	if !s.ArchiveOnMerge || s.KeepTurns != config.DefaultKeepTurns+5 || s.MergeMethod != "rebase" {
		t.Errorf("git: archive %v keep %d merge %q", s.ArchiveOnMerge, s.KeepTurns, s.MergeMethod)
	}
	if s.PersistScrollback != config.DefaultPersistScrollback+1000 || s.Graphics {
		t.Errorf("terminal: persist %d graphics %v", s.PersistScrollback, s.Graphics)
	}
	if got := strings.Join(s.OpenPath, "|"); got != "bat|--paging=always" {
		t.Errorf("open_path %q", got)
	}
	if got := strings.Join(patternSources(s.HintPatterns), "|"); got != `ENG-\d+|a\sb` {
		t.Errorf("hint_patterns %q, want the valid pair kept", got)
	}
	b, _ := os.ReadFile(path)
	for _, line := range []string{"# my settings", "# chat note", `width = "full"`, "# git note", "send_failures_on_fail = false",
		"# terminal note", "copy_on_select = false", "# updates note", "check = false"} {
		if !strings.Contains(string(b), line) {
			t.Errorf("the edits lost %q:\n%s", line, b)
		}
	}
}

// TestHintPatternsLossyReadOnly: when config.toml holds a hint pattern
// with a space, or one that does not compile, the row has no field that
// could save the list back split or short, and the file stays as it was.
func TestHintPatternsLossyReadOnly(t *testing.T) {
	for name, list := range map[string]string{
		"space":   `["foo bar", "ENG-\\d+"]`,
		"invalid": `["(bad", "ENG-\\d+"]`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			body := "[terminal]\nhint_patterns = " + list + "\n"
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			d := &pageDriver{size: image.Pt(1000, 9000)}
			d.p.Show(path)
			d.p.focusSearch = false
			s, probs := config.LoadFile(path)
			d.s = s
			for _, pr := range probs {
				d.probs = append(d.probs, pr.String())
			}
			d.p.cat = catTerminal
			d.frame()
			d.frame()
			if d.p.lists["terminal.hint_patterns"] != nil {
				t.Fatal("the hint patterns row has a field that would rewrite the list")
			}
			if b, _ := os.ReadFile(path); string(b) != body {
				t.Fatalf("the file changed:\n%s", b)
			}
		})
	}
}

// TestKeepTurnsTakesLargeCounts: Checkpoints kept takes 5000, as config
// does; it has no top limit there.
func TestKeepTurnsTakesLargeCounts(t *testing.T) {
	d := newPage(t, 1000, 9000)
	d.p.cat = catAgents
	d.frame()
	f := d.p.fl.nums["git.keep_turns"]
	if f == nil {
		t.Fatal("no Checkpoints kept field")
	}
	d.r.Source().Execute(key.FocusCmd{Tag: &f.e})
	d.frame()
	f.e.SetText("5000")
	d.key(key.NameReturn)
	if b, _ := os.ReadFile(d.p.path()); !strings.Contains(string(b), "keep_turns = 5000\n") {
		t.Fatalf("typing 5000 saved:\n%s\nerror %q", b, d.p.err)
	}
}
