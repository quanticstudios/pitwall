//go:build !android

package mobile

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func TestWrapArgs(t *testing.T) {
	for _, tc := range []struct {
		in   string
		cols int
		want string
	}{
		{"go test ./...", 40, "go test ./..."},
		{"go test -race -count=50 ./internal/checkout/...", 34, "go test -race -count=50\n  ./internal/checkout/..."},
		{`git commit -m "fix the race" --amend`, 24, "git commit -m\n  \"fix the race\" --amend"},
		{`git commit -m "fix the race" --amend`, 20, "git commit -m\n  \"fix the race\"\n  --amend"},
		{`touch my\ long\ name x`, 12, "touch\n  my\\ long\\ name\n  x"},
		{"cd a\n  make", 6, "cd a\n  make"},
		{"echo  'a\nb  c'  d", 80, "echo  'a\nb  c'  d"},
	} {
		if got := wrapArgs(tc.in, tc.cols); got != tc.want {
			t.Errorf("wrapArgs(%q, %d) = %q, want %q", tc.in, tc.cols, got, tc.want)
		}
	}
}

type denyAPI struct {
	fakeAPI
	calls []string
}

func (f *denyAPI) Approve(_ context.Context, chat, request, decision, reason string) error {
	f.calls = append(f.calls, strings.Join([]string{chat, request, decision, reason}, "|"))
	return nil
}

func (f *denyAPI) Answer(_ context.Context, pane string, _ int64, allow bool) error {
	f.calls = append(f.calls, pane+map[bool]string{true: "|allow", false: "|deny"}[allow])
	return nil
}

// TestDenyWithReason: a denial's reason goes to Approve, by the request's
// id or a terminal prompt's time; a plain Deny and a reason typed and
// cancelled send none; Allow ticks; agents that take none offer none.
func TestDenyWithReason(t *testing.T) {
	ticks := 0
	defer func(f func()) { tick = f }(tick)
	tick = func() { ticks++ }
	api := &denyAPI{}
	var ops op.Ops
	var r input.Router
	env := chatEnv{Open: true, Online: true, Do: func(call func(context.Context, chatAPI) error, done func(error)) {
		done(call(context.Background(), api))
	}}
	var c chatView
	now := time.Unix(100, 0)
	draw := func() C {
		ops.Reset()
		now = now.Add(tapGuard) // each tap comes once the buttons have settled
		gtx := C{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(360, 700)}}
		c.askCard(gtx, Theme(), env)
		r.Frame(&ops)
		return gtx
	}
	term := remote.Tab{Item: remote.Item{Pane: "p", At: 7, Agent: "claude", State: "pending-approval", Answer: true, Detail: "ls"}}
	chat := remote.Tab{Item: remote.Item{Pane: "c", Agent: "codex", Requests: []remote.Request{{ID: "r1", Kind: "approval", Tool: "Bash", Command: "ls"}}}, Chat: true}

	c, env.Tab = newChat("p"), term
	draw()
	c.card.no.why.Click()
	draw()
	if gtx := draw(); !c.card.no.open || !gtx.Focused(&c.card.no.text) {
		t.Fatal("the reason's field did not open with the keyboard")
	}
	c.card.no.text.SetText(" use rg ")
	c.card.deny.Click()
	draw()

	c, env.Tab = newChat("c"), chat
	draw()
	c.card.reqs[0].no.why.Click()
	draw()
	c.card.reqs[0].no.text.SetText("too slow")
	c.card.reqs[0].deny.Click()
	draw()

	c, env.Tab = newChat("p"), term
	draw()
	c.card.no.why.Click()
	draw()
	c.card.no.text.SetText("never mind")
	c.card.no.cancel.Click()
	draw()
	c.card.deny.Click()
	draw()
	if ticks != 0 {
		t.Error("a denial ticked")
	}
	c.card.allow.Click()
	draw()
	if want := []string{"p|7|deny|use rg", "c|r1|deny|too slow", "p|deny", "p|allow"}; !slices.Equal(api.calls, want) || ticks != 1 {
		t.Fatalf("calls %q, want %q; %d ticks, want 1", api.calls, want, ticks)
	}

	agy := term
	agy.Agent = "antigravity"
	c, env.Tab = newChat("p"), agy
	draw()
	if slices.ContainsFunc(r.AppendSemantics(nil), func(n input.SemanticNode) bool { return n.Desc.Label == denyWhy }) {
		t.Error("Antigravity's card offers a reason, which its prompt refuses")
	}
	for _, tc := range []struct {
		t    remote.Tab
		kind string
		want bool
	}{
		{term, "plan", true}, {chat, "approval", true}, {chat, "plan", false},
		{remote.Tab{Item: remote.Item{Agent: "codex"}}, "approval", false},
		{remote.Tab{Item: remote.Item{Agent: "acp:x"}, Chat: true}, "approval", false},
	} {
		if got := takesReason(tc.t, tc.kind); got != tc.want {
			t.Errorf("takesReason(%s, chat %v, %s) = %v", tc.t.Agent, tc.t.Chat, tc.kind, got)
		}
	}
}

// dockShow draws a chat over time and keeps its last frame.
type dockShow struct {
	c     *chatView
	env   chatEnv
	r     input.Router
	ops   op.Ops
	scale float32
	text  float32
}

func (s *dockShow) frame(after time.Duration, focus any) {
	s.env.Now = s.env.Now.Add(after)
	s.ops.Reset()
	gtx := layout.Context{Ops: &s.ops, Source: s.r.Source(), Now: s.env.Now, Metric: unit.Metric{PxPerDp: s.scale, PxPerSp: s.scale * s.text},
		Constraints: layout.Exact(image.Pt(int(360*s.scale), int(780*s.scale)))}
	if focus != nil {
		gtx.Execute(key.FocusCmd{Tag: focus})
	}
	s.c.layout(gtx, Theme(), s.env)
	s.r.Frame(&s.ops)
}

func (s *dockShow) ask() {
	s.env.Tab.State, s.env.Tab.Label, s.env.Tab.Answer, s.env.Tab.Detail = "pending-approval", "Approval", true, demoRun
}

func newDockShow() *dockShow {
	c, env := chatShotBase()
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "completed", "Done", ""
	return &dockShow{c: c, env: env, scale: 1, text: 1}
}

// TestDockMoves: the box is one 56dp row at rest and grows while focused;
// an approval takes its place, over in 300ms, with the draft kept; every
// control keeps its tap area.
func TestDockMoves(t *testing.T) {
	s := newDockShow()
	check := func(what string, want int) {
		t.Helper()
		if s.c.dockH != want {
			t.Errorf("%s: dockH %d, want %d", what, s.c.dockH, want)
		}
		if small := smallNodes(&s.r); len(small) > 0 {
			t.Errorf("%s: %v", what, small)
		}
	}
	s.frame(0, nil)
	s.frame(0, nil)
	rest := s.c.dockH
	check("rest", 56+16)
	s.frame(0, &s.c.cmp.ed)
	s.frame(50*time.Millisecond, nil)
	if h := s.c.dockH; h <= rest {
		t.Errorf("focused, midway: dockH %d, want over %d", h, rest)
	}
	s.frame(400*time.Millisecond, nil)
	check("focused", 96+16)
	setDraft(&s.c.cmp.ed, "Also lock Len")

	s.ask()
	s.frame(0, nil)
	s.frame(60*time.Millisecond, nil)
	mid := s.c.dockH
	s.frame(400*time.Millisecond, nil)
	card := s.c.dockH
	if mid <= 112 || mid >= card {
		t.Errorf("approval rising: dockH %d, want between 112 and %d", mid, card)
	}
	check("approval", card)
	if s.c.cmp.ed.Text() != "Also lock Len" {
		t.Errorf("the draft became %q", s.c.cmp.ed.Text())
	}
	s.env.Tab.State, s.env.Tab.Answer = "completed", false
	s.frame(0, nil)
	s.frame(400*time.Millisecond, nil)
	check("after", 96+16)
}

// TestLongAskScrolls: a long command or plan scrolls in its box, so Deny
// and Allow stay in view, and the box is at most about 40% of the screen.
func TestLongAskScrolls(t *testing.T) {
	long := strings.Repeat("go test ./internal/checkout/...\n", 60)
	for name, set := range map[string]func(*remote.Tab){
		"terminal": func(t *remote.Tab) { t.Answer, t.Detail = true, long },
		"chat":     func(t *remote.Tab) { t.Requests = []remote.Request{{ID: "r", Kind: "approval", Command: long}} },
		"plan":     func(t *remote.Tab) { t.Requests = []remote.Request{{ID: "r", Kind: "plan", Detail: long}} },
	} {
		s := newDockShow()
		s.env.Tab.State = "pending-approval"
		set(&s.env.Tab)
		s.frame(0, nil)
		s.frame(0, nil)
		seen := 0
		for _, n := range s.r.AppendSemantics(nil) {
			if l := n.Desc.Label; l == "Allow" || l == "Approve" || l == "Deny" || l == "Keep planning" {
				if b := n.Desc.Bounds; b.Min.Y+44 > 780 || b.Empty() {
					t.Errorf("%s: %s at %v is out of view", name, l, b)
				}
				seen++
			}
		}
		if seen < 2 || s.c.dockH > 780*7/10 {
			t.Errorf("%s: %d buttons, dockH %d", name, seen, s.c.dockH)
		}
	}
}

// TestDockShots renders the bottom of the chat to PITWALL_SHOTS.
func TestDockShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the PNGs")
	}
	size := image.Pt(720, 1560)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	snap := func(s *dockShow, name string) {
		if err := win.Frame(&s.ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rectangle{Max: size})
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	const settled = 500 * time.Millisecond
	for _, text := range []float32{1, 2} {
		at := map[float32]string{1: "", 2: "-200"}[text]
		show := func() *dockShow {
			s := newDockShow()
			s.scale, s.text = 2, text
			return s
		}
		s := show()
		s.frame(0, nil)
		s.frame(0, nil)
		snap(s, "rest"+at)
		s.frame(0, &s.c.cmp.ed)
		if text == 1 {
			s.frame(40*time.Millisecond, nil)
			snap(s, "grow-040")
			s.frame(40*time.Millisecond, nil)
			snap(s, "grow-080")
		}
		s.frame(settled, nil)
		snap(s, "focused"+at)
		setDraft(&s.c.cmp.ed, "Should we also lock Len, and run the benchmarks again?")
		s.frame(settled, nil)
		snap(s, "text"+at)

		s = show()
		s.frame(0, nil)
		s.ask()
		s.frame(0, nil)
		if text == 1 {
			for _, ms := range []string{"040", "080", "120"} {
				s.frame(40*time.Millisecond, nil)
				snap(s, "swap-"+ms)
			}
		}
		s.frame(settled, nil)
		snap(s, "approval"+at)
		s.c.card.no.why.Click()
		s.frame(settled, nil)
		s.frame(settled, nil)
		snap(s, "reason"+at)

		s = show()
		s.ask()
		s.env.Tab.Detail = strings.Repeat("docker run --rm -v \"$PWD/a long name:/src\" golang:1.27 go test ./...\n", 12)
		s.frame(0, nil)
		s.frame(settled, nil)
		snap(s, "long"+at)

		s = show()
		s.env.Tab.Chat, s.env.Tab.State = true, "pending-approval"
		s.env.Tab.Requests = []remote.Request{{ID: "r", Kind: "approval", Tool: "Bash", Command: demoRun}}
		s.frame(0, nil)
		s.frame(settled, nil)
		snap(s, "request"+at)

		s = show()
		s.env.Tab.State = "plan-ready"
		s.env.Tab.Requests = []remote.Request{{ID: "r", Kind: "plan", Detail: strings.Repeat("Give Cart a mutex, hold it in Add, Remove and Total, then run the race test again. ", 12)}}
		s.frame(0, nil)
		s.frame(settled, nil)
		snap(s, "plan"+at)

		s = show()
		s.env.Tab.State = "awaiting-input"
		s.env.Tab.Question = &agent.Question{ID: "q", Prompt: "How should the retry loop finding be filed?", Other: true, Options: []agent.QuestionOption{
			{Label: "Blocking (Recommended)", Description: "The PR waits for a fix", Selected: true},
			{Label: "Comment only", Description: "Merge goes ahead"}, {Label: "Follow-up ticket", Description: "Filed after merge"}}}
		s.frame(0, nil)
		s.frame(settled, nil)
		snap(s, "question"+at)
	}
}

// Back shuts the reason field before it leaves the chat.
func TestBackClosesDenyReason(t *testing.T) {
	c := newChat("p")
	c.swap.card = true
	c.card.reqs = []*reqState{{}}
	c.card.reqs[0].no.open = true
	if !c.handleBack(layout.Context{Ops: new(op.Ops)}) || c.card.reqs[0].no.open {
		t.Error("Back did not close the reason field")
	}
	if c.handleBack(layout.Context{Ops: new(op.Ops)}) {
		t.Error("a second Back stayed in the chat")
	}
}
