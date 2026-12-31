package mobile

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
)

var phoneCommands = []session.Command{
	{Name: "compact", Description: "Free up context by summarizing the conversation so far", Hint: "[instructions]"},
	{Name: "config", Description: "Open settings", Terminal: true},
	{Name: "review", Description: "Review a pull request"},
	{Name: "code-review", Description: "Review the diff for correctness bugs", Source: "user"},
	{Name: "release", Description: "Cut a release and tag it", Source: "project"},
	{Name: "pdf", Description: "Read and fill PDF forms", Source: "plugin"},
}

func slashNames(cs []session.Command) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

// The phone's / menu: a /word at the start lists every command, one in
// the middle only skills, Codex none there; a tap on a row puts /name in
// place of the word; Back shuts it until the draft changes; a chat from
// an older daemon, which sends no commands, gets none. With
// PITWALL_SLASH_SHOTS set it writes the menus as PNGs there.
func TestPhoneSlashMenu(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	env := chatEnv{Online: true, Open: true, Tab: remote.Tab{Item: remote.Item{Pane: "p1", Agent: "claude", State: "completed", Tab: "skill menu"}, Send: true, Picker: true}}
	const w, h, scale = 400, 760, 2
	win, err := headless.NewWindow(w*scale, h*scale)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(image.Pt(w*scale, h*scale)), Now: time.Unix(1e9, 0)}
		c.layout(gtx, th, env)
		r.Frame(&ops)
	}
	draft := func(s string, caret int) []string {
		t.Helper()
		setDraft(&c.cmp.ed, s)
		c.cmp.ed.SetCaret(caret, caret)
		frame()
		frame()
		return slashNames(c.slashes.Rows())
	}
	shot := func(name string) {
		dir := os.Getenv("PITWALL_SLASH_SHOTS")
		if dir == "" {
			return
		}
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, w*scale, h*scale))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		png.Encode(f, img)
	}
	tap := func(label string) {
		t.Helper()
		for _, n := range r.AppendSemantics(nil) {
			if n.Desc.Label == label {
				p := f32.Pt(float32(n.Desc.Bounds.Min.X+n.Desc.Bounds.Max.X)/2, float32(n.Desc.Bounds.Min.Y+n.Desc.Bounds.Max.Y)/2)
				r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: p},
					pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: p})
				frame()
				frame()
				return
			}
		}
		t.Fatalf("no row %q", label)
	}

	frame()
	r.Source().Execute(key.FocusCmd{Tag: &c.cmp.ed}) // the field has the keyboard, as after a tap on it
	if got := draft("/re", 3); got != nil {
		t.Fatalf("an older daemon's chat listed %q", got)
	}
	c.slashes.cmds = phoneCommands
	if got := draft("/", 1); !slices.Equal(got, slashNames(phoneCommands)) {
		t.Fatalf("/ lists %q", got)
	}
	if got := draft("/re", 3); !slices.Equal(got, []string{"review", "release", "code-review"}) {
		t.Fatalf("/re lists %q", got)
	}
	shot("phone-slash-start.png")
	tap("/release")
	if got, caret := c.cmp.ed.Text(), c.cmp.ed.Len(); got != "/release " || caret != len("/release ") {
		t.Fatalf("pick: %q", got)
	}
	if len(c.slashes.Rows()) != 0 {
		t.Fatalf("the menu stayed open after a pick: %q", slashNames(c.slashes.Rows()))
	}

	if got := draft("please run /re and then push", 14); !slices.Equal(got, []string{"release", "code-review"}) {
		t.Fatalf("mid-draft /re lists %q", got)
	}
	shot("phone-slash-mid.png")
	tap("/code-review")
	if got, _ := c.cmp.ed.Selection(); c.cmp.ed.Text() != "please run /code-review and then push" || got != 24 {
		t.Fatalf("mid-draft pick: %q, caret %d", c.cmp.ed.Text(), got)
	}

	for _, s := range []string{"use /com", "see /tmp/x", "and/or", "see https://x.io/a"} {
		if got := draft(s, len(s)); got != nil {
			t.Errorf("%q lists %q", s, got)
		}
	}

	if draft("/re", 3); !c.handleBack(C{}) || c.slashes.Rows() != nil {
		t.Fatal("Back left the menu up")
	}
	if got := draft("/re", 3); got != nil {
		t.Fatalf("the menu came back on the same draft: %q", got)
	}
	if got := draft("/rel", 4); !slices.Equal(got, []string{"release"}) {
		t.Fatalf("after Back, typing on lists %q", got)
	}

	env.Tab.Agent = "codex"
	for _, s := range []string{"run /re", "run $re", "$re"} {
		if got := draft(s, len(s)); got != nil {
			t.Fatalf("codex %q lists %q", s, got)
		}
	}
	if got := draft("/rel", 4); !slices.Equal(got, []string{"release"}) {
		t.Fatalf("codex at the start lists %q", got)
	}
	tap("$release")
	if got := c.cmp.ed.Text(); got != "$release " { // Codex reads a skill as $name
		t.Fatalf("codex pick: %q", got)
	}
}

type recordSendAPI struct {
	fakeAPI
	sent []string
}

func (r *recordSendAPI) Send(_ context.Context, _, text string) (uint64, error) {
	r.sent = append(r.sent, text)
	return 1, nil
}

// Explicit mid-text /skill picks from the phone's / menu prepend the
// skill on send (and cap to one on Claude -p chats); free-text /words
// are never rewritten.
func TestPhoneMidTextSkillSend(t *testing.T) {
	th := Theme()
	const w, h, scale = 400, 760, 2
	win, err := headless.NewWindow(w*scale, h*scale)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()

	run := func(agent string, chat bool, setup func(c *chatView, draft func(string, int), tap func(string))) (sent string) {
		t.Helper()
		c := newChat("p1")
		c.slashes.cmds = phoneCommands
		api := &recordSendAPI{}
		env := chatEnv{
			Online: true, Open: true,
			Tab: remote.Tab{Item: remote.Item{Pane: "p1", Agent: agent, State: "completed"}, Chat: chat, Send: true},
			Do: func(fn func(context.Context, chatAPI) error, done func(error)) {
				done(fn(context.Background(), api))
			},
		}
		var r input.Router
		var ops op.Ops
		frame := func() {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: scale, PxPerSp: scale},
				Constraints: layout.Exact(image.Pt(w*scale, h*scale)), Now: time.Unix(1e9, 0)}
			c.layout(gtx, th, env)
			r.Frame(&ops)
		}
		draft := func(s string, caret int) {
			setDraft(&c.cmp.ed, s)
			c.cmp.ed.SetCaret(caret, caret)
			frame()
			frame()
		}
		tap := func(label string) {
			t.Helper()
			for _, n := range r.AppendSemantics(nil) {
				if n.Desc.Label == label {
					p := f32.Pt(float32(n.Desc.Bounds.Min.X+n.Desc.Bounds.Max.X)/2, float32(n.Desc.Bounds.Min.Y+n.Desc.Bounds.Max.Y)/2)
					r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: p},
						pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: p})
					frame()
					frame()
					return
				}
			}
			t.Fatalf("no row %q", label)
		}
		frame()
		r.Source().Execute(key.FocusCmd{Tag: &c.cmp.ed})
		setup(&c, draft, tap)
		c.sendDraft(env)
		if len(api.sent) != 1 {
			t.Fatalf("sent %+v, want 1", api.sent)
		}
		if c.cmp.ed.Text() != "" {
			t.Fatalf("box not cleared after send: %q", c.cmp.ed.Text())
		}
		return api.sent[0]
	}

	// agy mid-text pick sends verbatim as written.
	if got := run("antigravity", false, func(c *chatView, draft func(string, int), tap func(string)) {
		draft("please run /re and then push", 14)
		tap("/code-review")
	}); got != "please run /code-review and then push" {
		t.Errorf("agy pick sent %q", got)
	}

	// Free-text /skill without picking from menu is never rewritten.
	if got := run("antigravity", false, func(c *chatView, draft func(string, int), _ func(string)) {
		draft("don't run /code-review yet", 26)
	}); got != "don't run /code-review yet" {
		t.Errorf("free text sent %q", got)
	}

	// Claude with two mid-text picks sends verbatim as written.
	for _, chat := range []bool{false, true} {
		if got := run("claude", chat, func(c *chatView, draft func(string, int), tap func(string)) {
			draft("run /re", 7)
			tap("/release")
			s := c.cmp.ed.Text() + "and /pd"
			draft(s, len(s))
			tap("/pdf")
		}); got != "run /release and /pdf " {
			t.Errorf("claude (chat=%v) two picks sent %q", chat, got)
		}
	}
}

// TestPickWhileTheKeyboardTypes: a pick takes in what the keyboard typed in
// the same frame first: the end of a word it was composing, then Enter or a
// tap on a row.
func TestPickWhileTheKeyboardTypes(t *testing.T) {
	th := Theme()
	env := chatEnv{Online: true, Open: true, Tab: remote.Tab{Item: remote.Item{Pane: "p1", Agent: "claude", State: "completed"}, Send: true, Picker: true}}
	typed := func(at int, s string) []event.Event {
		end := key.Range{Start: at + len(s), End: at + len(s)}
		return []event.Event{key.EditEvent{Range: key.Range{Start: at, End: at}, Text: s}, key.SelectionEvent(end), key.CompositionEvent{Start: -1, End: -1}}
	}
	for _, c := range []struct {
		name, more, tap, want string
	}{
		{"enter ends the composing word", "", "", "/review "},
		{"enter after a letter that changes the first row", "l", "", "/release "},
		{"tap after a letter", "l", "/release", "/release "},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newChat("p1")
			v.slashes.cmds = phoneCommands
			var r input.Router
			var ops op.Ops
			frame := func() {
				ops.Reset()
				gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
					Constraints: layout.Exact(image.Pt(400, 760)), Now: time.Unix(1e9, 0)}
				v.layout(gtx, th, env)
				r.Frame(&ops)
			}
			frame()
			r.Source().Execute(key.FocusCmd{Tag: &v.cmp.ed})
			frame()
			r.Queue(append(typed(0, "/re"), key.CompositionEvent{Start: 0, End: 3})...)
			frame()
			frame()
			if len(v.slashes.Rows()) == 0 {
				t.Fatal("the menu did not open")
			}
			evs := typed(3, c.more)
			if c.tap == "" {
				evs = append(evs, key.Event{Name: key.NameReturn, State: key.Press})
			} else {
				for _, n := range r.AppendSemantics(nil) {
					if n.Desc.Label == c.tap {
						p := f32.Pt(float32(n.Desc.Bounds.Min.X+20), float32(n.Desc.Bounds.Min.Y+20))
						evs = append(evs, pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: p},
							pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: p})
						break
					}
				}
			}
			r.Queue(evs...)
			frame()
			frame()
			if got, caret := v.cmp.ed.Text(), caretOf(&v.cmp.ed); got != c.want || caret != len(c.want) {
				t.Errorf("%q with the caret at %d, want %q", got, caret, c.want)
			}
		})
	}
}
