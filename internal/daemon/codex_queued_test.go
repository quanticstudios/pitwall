package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

const shiftLeft, shiftRight = "\x1b[1;2D", "\x1b[1;2C"

// fakeQueuedTUI draws Codex 0.179's questions asked mid-turn, as the
// codex-ask-queued fixtures recorded them: a banner over the input box
// until Shift+Left, then one page per question, "1 of 2" over all but the
// last, and an Other row that takes typed text.
type fakeQueuedTUI struct {
	p       *fakePane
	qs      [][]string // each question's prompt, then its options
	draft   string     // text in Codex's input box
	stuck   bool       // Shift+Left does nothing
	open    bool
	cursor  int
	typed   string
	read    int
	answers []string
}

func newFakeQueuedTUI(p *fakePane, qs ...[]string) *fakeQueuedTUI {
	f := &fakeQueuedTUI{p: p, qs: qs}
	p.mu.Lock()
	p.screen = f.draw()
	p.wrote = f.onWrite
	p.mu.Unlock()
	return f
}

// onWrite runs under p.mu.
func (f *fakeQueuedTUI) onWrite() {
	in := string(f.p.input[f.read:])
	f.read = len(f.p.input)
	in = strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "").Replace(in)
	for in != "" {
		switch {
		case strings.HasPrefix(in, shiftLeft):
			in = in[len(shiftLeft):]
			f.open = f.open || !f.stuck
		case strings.HasPrefix(in, shiftRight):
			in = in[len(shiftRight):]
			f.open = false
		case strings.HasPrefix(in, "\x1b[B"), strings.HasPrefix(in, "\x1bOB"):
			in = in[3:]
			f.cursor = min(f.cursor+1, len(f.qs[0])-2)
		case strings.HasPrefix(in, "\x1b[A"), strings.HasPrefix(in, "\x1bOA"):
			in = in[3:]
			f.cursor = max(f.cursor-1, 0)
		case in[0] == '\r':
			in = in[1:]
			if !f.open {
				continue
			}
			ans := f.typed
			if len(f.qs[0]) > 1 && f.cursor != len(f.qs[0])-2 {
				ans = f.qs[0][1+f.cursor]
			}
			f.answers = append(f.answers, ans)
			f.qs, f.cursor, f.typed = f.qs[1:], 0, ""
			f.open = len(f.qs) > 0
		default:
			if f.open && (len(f.qs[0]) == 1 || f.cursor == len(f.qs[0])-2) {
				f.typed += in[:1]
			}
			in = in[1:]
		}
	}
	f.p.screen = f.draw()
}

func (f *fakeQueuedTUI) draw() []string {
	rows := []string{"• Working (30s • esc to interrupt)", "", "• Queued follow-up inputs"}
	if !f.open {
		if len(f.qs) > 0 {
			n := "1 question"
			if len(f.qs) > 1 {
				n = "2 questions"
			}
			rows = append(rows, "  ? "+n+" · 8s", "    shift+← to answer")
		} else {
			rows = rows[:1]
		}
		return append(rows, "", "", "› "+f.draft, "", "  ← for agents · ? for shortcuts")
	}
	rows = append(rows, "", "")
	if len(f.qs) > 1 {
		rows = append(rows, "  1 of "+string(rune('0'+len(f.qs))))
	}
	q := f.qs[0]
	rows = append(rows, "  "+q[0], "")
	if len(q) == 1 { // free text: no options
		rows = append(rows, "  "+f.typed)
	}
	for i, o := range q[1:] {
		mark := "  "
		if i == f.cursor {
			mark = "› "
		}
		if i == len(q)-2 && f.typed != "" {
			o = f.typed
		}
		rows = append(rows, "  "+mark+string(rune('1'+i))+". "+o)
	}
	footer := "  enter submit   ^] skip   shift+→ main prompt"
	if len(f.qs) > 1 {
		footer += "   shift+← next question"
	}
	return append(rows, "", footer)
}

func (f *fakeQueuedTUI) state() (opens int, answers []string, open bool) {
	f.p.mu.Lock()
	defer f.p.mu.Unlock()
	return strings.Count(string(f.p.input), shiftLeft), append([]string(nil), f.answers...), f.open
}

func queuedChat(t *testing.T, state model.AgentState) (*Daemon, *fakes, *paneChat, paneLive) {
	t.Helper()
	d, f, _ := remoteDaemon(t)
	d.mu.Lock()
	d.st.Panes[0].Provider = model.ProviderCodex
	d.st.Activities = []model.Activity{{PaneID: "a", Provider: model.ProviderCodex, State: state, UpdatedAt: time.Now()}}
	d.mu.Unlock()
	pc, l, ok := d.paneChatOf("a")
	if !ok {
		t.Fatal("no pane chat")
	}
	return d, f, pc, l
}

// waitOpens waits for Shift+Left to reach the pane n times in all: it goes
// through the pane's input queue in the background.
func waitOpens(t *testing.T, tui *fakeQueuedTUI, n int) {
	t.Helper()
	waitUntil(t, "Shift+Left", func() bool { opens, _, _ := tui.state(); return opens >= n })
	time.Sleep(20 * time.Millisecond)
	if opens, _, _ := tui.state(); opens != n {
		t.Fatalf("Shift+Left sent %d times, want %d", opens, n)
	}
}

func catchUpInputs(pc *paneChat, l paneLive) []session.InputRequest {
	pc.mu.Lock()
	defer pc.mu.Unlock()
	pc.catchUp(l)
	return pc.snap.PendingUserInputs
}

// A Codex pane waiting on queued questions opens them with one Shift+Left,
// and the chat card then answers them a page at a time, Other typed in.
func TestPaneChatOpensCodexQueuedQuestions(t *testing.T) {
	d, f, pc, l := queuedChat(t, model.StateAwaitingInput)
	tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Blue", "Other"}, []string{"Favorite fruit?", "Apple", "Pear", "Other"})

	catchUpInputs(pc, l)
	waitOpens(t, tui, 1)
	in := catchUpInputs(pc, l)
	catchUpInputs(pc, l)
	if opens, _, open := tui.state(); opens != 1 || !open {
		t.Fatalf("Shift+Left sent %d times, open %v; want once", opens, open)
	}
	if len(in) != 1 || len(in[0].Questions) != 1 || in[0].Questions[0].Prompt != "Favorite color?" || len(in[0].Questions[0].Options) != 2 {
		t.Fatalf("card for the first page: %+v", in)
	}
	q := in[0].Questions[0]
	if err := d.paneAnswer("a", l, proto.ChatAnswer{Chat: "a", Request: in[0].ID, Step: "answer", Answers: map[string][]string{q.ID: {"Blue"}}}); err != nil {
		t.Fatal(err)
	}
	first := in[0].ID
	pc.mu.Lock()
	batch := pc.queuedID // the id the batch's Open questions card shows under
	pc.mu.Unlock()
	in = catchUpInputs(pc, l)
	if len(in) != 1 || in[0].Questions[0].Prompt != "Favorite fruit?" || in[0].Done[0] || in[0].ID == first {
		t.Fatalf("card for the second page, not %s: %+v", first, in)
	}
	q = in[0].Questions[0]
	if err := d.paneAnswer("a", l, proto.ChatAnswer{Chat: "a", Request: in[0].ID, Step: "answer", Answers: map[string][]string{q.ID: {"kiwi"}}}); err != nil {
		t.Fatal(err)
	}
	if in = catchUpInputs(pc, l); len(in) != 0 {
		t.Fatalf("answered questions still pending: %+v", in)
	}
	if opens, answers, _ := tui.state(); opens != 1 || strings.Join(answers, ",") != "Blue,kiwi" {
		t.Fatalf("Shift+Left %d times, answers %q", opens, answers)
	}

	// A second batch, after the first was answered, opens again.
	f.pane(0).mu.Lock()
	tui.qs = [][]string{{"Favorite tree?", "Oak", "Other"}}
	f.pane(0).screen = tui.draw()
	f.pane(0).mu.Unlock()
	catchUpInputs(pc, l)
	waitOpens(t, tui, 2)
	pc.mu.Lock()
	again := pc.queuedID
	pc.mu.Unlock()
	if again == "" || again == batch {
		t.Fatalf("second batch's card id %q, first batch's %q", again, batch)
	}
}

// Shift+Left goes only to a pane that waits on the banner with an empty
// input box, and a banner that stays collapsed gets an Open questions card.
func TestPaneChatCodexQueuedGuards(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state model.AgentState
		draft string
	}{
		{"working", model.StateWorking, ""},
		{"draft", model.StateAwaitingInput, "half a message"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, f, pc, l := queuedChat(t, tc.state)
			tui := &fakeQueuedTUI{p: f.pane(0), qs: [][]string{{"Favorite color?", "Red", "Other"}}, draft: tc.draft}
			f.pane(0).mu.Lock()
			f.pane(0).screen, f.pane(0).wrote = tui.draw(), tui.onWrite
			f.pane(0).mu.Unlock()
			catchUpInputs(pc, l)
			if opens, _, _ := tui.state(); opens != 0 {
				t.Fatalf("Shift+Left sent %d times", opens)
			}
		})
	}

	// Keys the user just typed in the terminal hold Shift+Left back.
	t.Run("user typed", func(t *testing.T) {
		d, f, pc, _ := queuedChat(t, model.StateAwaitingInput)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Other"})
		d.mu.Lock()
		d.live.tuiKeyAt = map[string]time.Time{"a": time.Now()}
		d.mu.Unlock()
		_, l, _ := d.paneChatOf("a")
		catchUpInputs(pc, l)
		if opens, _, _ := tui.state(); opens != 0 {
			t.Fatalf("Shift+Left sent %d times while the user typed", opens)
		}
		d.mu.Lock()
		d.live.tuiKeyAt["a"] = time.Now().Add(-time.Minute)
		d.mu.Unlock()
		_, l, _ = d.paneChatOf("a")
		catchUpInputs(pc, l)
		waitOpens(t, tui, 1)
	})

	// The user went back to the main prompt, and Codex waits on the banner
	// again: the card offers the questions instead of taking the terminal.
	t.Run("back to main prompt", func(t *testing.T) {
		old := queuedOpenWait.set(0)
		t.Cleanup(func() { queuedOpenWait.set(old) })
		d, f, pc, l := queuedChat(t, model.StateAwaitingInput)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Other"})
		catchUpInputs(pc, l)
		waitOpens(t, tui, 1)
		catchUpInputs(pc, l)
		f.pane(0).mu.Lock()
		tui.open = false
		f.pane(0).screen = tui.draw()
		f.pane(0).mu.Unlock()
		d.mu.Lock()
		d.st.Activities[0].UpdatedAt = time.Now().Add(time.Second)
		d.mu.Unlock()
		_, l, _ = d.paneChatOf("a")
		in := catchUpInputs(pc, l)
		if opens, _, open := tui.state(); opens != 1 || open || len(in) != 1 || !strings.HasPrefix(in[0].ID, queuedAsk) {
			t.Fatalf("Shift+Left sent %d times, open %v, cards %+v", opens, open, in)
		}
	})

	t.Run("stays collapsed", func(t *testing.T) {
		old, oldMenu := queuedOpenWait.set(0), menuWait.set(300*time.Millisecond)
		t.Cleanup(func() { queuedOpenWait.set(old); menuWait.set(oldMenu) })
		d, f, pc, l := queuedChat(t, model.StateAwaitingInput)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Other"})
		f.pane(0).mu.Lock()
		tui.stuck = true
		f.pane(0).mu.Unlock()
		catchUpInputs(pc, l)
		waitOpens(t, tui, 1)
		in := catchUpInputs(pc, l)
		if len(in) != 1 || !strings.HasPrefix(in[0].ID, queuedAsk) || len(in[0].Questions[0].Options) != 1 {
			t.Fatalf("fallback card: %+v", in)
		}
		q := in[0].Questions[0]
		if err := d.paneAnswer("a", l, proto.ChatAnswer{Chat: "a", Request: in[0].ID, Answers: map[string][]string{q.ID: {"Something else"}}}); err == nil {
			t.Fatal("took an answer the card does not offer")
		}
		f.pane(0).mu.Lock()
		tui.draft = "half a message"
		f.pane(0).screen = tui.draw()
		f.pane(0).mu.Unlock()
		pick := proto.ChatAnswer{Chat: "a", Request: in[0].ID, Answers: map[string][]string{q.ID: {q.Options[0].Label}}}
		if err := d.paneAnswer("a", l, pick); err == nil {
			t.Fatal("pressed Shift+Left over a draft")
		}
		if opens, _, _ := tui.state(); opens != 1 {
			t.Fatalf("Shift+Left sent %d times, want once", opens)
		}
		f.pane(0).mu.Lock()
		tui.draft = ""
		f.pane(0).screen = tui.draw()
		f.pane(0).mu.Unlock()
		in = catchUpInputs(pc, l)
		if len(in) != 1 || !strings.HasPrefix(in[0].ID, queuedAsk) {
			t.Fatalf("fallback card gone: %+v", in)
		}
		if err := d.paneAnswer("a", l, pick); err == nil {
			t.Fatal("no error while the questions stay collapsed")
		}
		f.pane(0).mu.Lock()
		tui.stuck = false
		f.pane(0).mu.Unlock()
		if err := d.paneAnswer("a", l, pick); err != nil {
			t.Fatal(err)
		}
		in = catchUpInputs(pc, l)
		if opens, _, open := tui.state(); opens != 3 || !open || len(in) != 1 || in[0].Questions[0].Prompt != "Favorite color?" {
			t.Fatalf("after Open questions: %d sends, open %v, %+v", opens, open, in)
		}
	})
}

// A batch keeps one Shift+Left and one fallback card however its pages and
// Codex's state change under it.
func TestPaneChatCodexQueuedBatch(t *testing.T) {
	setScreen := func(f *fakes, tui *fakeQueuedTUI, edit func()) {
		f.pane(0).mu.Lock()
		edit()
		f.pane(0).screen = tui.draw()
		f.pane(0).mu.Unlock()
	}
	setState := func(d *Daemon, s model.AgentState, at time.Time) paneLive {
		d.mu.Lock()
		d.st.Activities[0].State, d.st.Activities[0].UpdatedAt = s, at
		d.mu.Unlock()
		_, l, _ := d.paneChatOf("a")
		return l
	}

	// A page the reader cannot parse is open all the same: back on the
	// banner, the card offers it, and Shift+Left does not come again.
	t.Run("free text", func(t *testing.T) {
		old := queuedOpenWait.set(0)
		t.Cleanup(func() { queuedOpenWait.set(old) })
		d, f, pc, l := queuedChat(t, model.StateAwaitingInput)
		tui := newFakeQueuedTUI(f.pane(0), []string{"What should the release be called?"})
		catchUpInputs(pc, l)
		waitOpens(t, tui, 1)
		if in := catchUpInputs(pc, l); len(in) != 0 {
			t.Fatalf("cards over the free-text page: %+v", in)
		}
		setScreen(f, tui, func() { tui.open = false })
		for i := range 3 {
			l = setState(d, model.StateAwaitingInput, time.Now().Add(time.Duration(i+1)*time.Second))
			catchUpInputs(pc, l)
		}
		time.Sleep(50 * time.Millisecond)
		if opens, _, _ := tui.state(); opens != 1 {
			t.Fatalf("Shift+Left sent %d times, want once", opens)
		}
		if in := catchUpInputs(pc, l); len(in) != 1 || !strings.HasPrefix(in[0].ID, queuedAsk) {
			t.Fatalf("no Open questions card: %+v", in)
		}
	})

	// Codex runs tools under the banner, its hooks flipping the pane
	// between working and waiting: the card stays, under one id.
	t.Run("state flaps", func(t *testing.T) {
		d, f, pc, l := queuedChat(t, model.StateWorking)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Other"})
		in := catchUpInputs(pc, l)
		if len(in) != 1 || !strings.HasPrefix(in[0].ID, queuedAsk) {
			t.Fatalf("no card while Codex works: %+v", in)
		}
		id := in[0].ID
		d.mu.Lock()
		d.live.tuiKeyAt = map[string]time.Time{"a": time.Now()} // the user is typing: no Shift+Left
		d.mu.Unlock()
		for i, s := range []model.AgentState{model.StateAwaitingInput, model.StateWorking, model.StateAwaitingInput} {
			l = setState(d, s, time.Now().Add(time.Duration(i+1)*time.Second))
			if in := catchUpInputs(pc, l); len(in) != 1 || in[0].ID != id {
				t.Fatalf("%s: card %s became %+v", s, id, in)
			}
		}
		if opens, _, _ := tui.state(); opens != 0 {
			t.Fatalf("Shift+Left sent %d times", opens)
		}
	})

	// Shift+Left waits its turn behind a delivery typing into the pane.
	t.Run("input queue", func(t *testing.T) {
		d, f, pc, l := queuedChat(t, model.StateAwaitingInput)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Other"})
		d.sendMu.Lock()
		catchUpInputs(pc, l)
		time.Sleep(50 * time.Millisecond)
		opens, _, _ := tui.state()
		d.sendMu.Unlock()
		if opens != 0 {
			t.Fatalf("Shift+Left typed past a delivery holding the pane")
		}
		waitOpens(t, tui, 1)
	})

	// A delivery that typed into Codex's box while Shift+Left waited for it
	// keeps Shift+Left out: the screen is read again after the wait.
	t.Run("draft typed while waiting", func(t *testing.T) {
		d, f, pc, l := queuedChat(t, model.StateAwaitingInput)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Other"})
		d.sendMu.Lock()
		catchUpInputs(pc, l)
		setScreen(f, tui, func() { tui.draft = "half a message" })
		d.sendMu.Unlock()
		time.Sleep(100 * time.Millisecond)
		if opens, _, _ := tui.state(); opens != 0 {
			t.Fatalf("Shift+Left sent %d times over a draft", opens)
		}
	})

	// Opened from the terminal under the card, the page gets its own card
	// on the same read, the Open questions card gone.
	t.Run("opened under the card", func(t *testing.T) {
		_, f, pc, l := queuedChat(t, model.StateWorking)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Blue", "Other"})
		if in := catchUpInputs(pc, l); len(in) != 1 || !strings.HasPrefix(in[0].ID, queuedAsk) {
			t.Fatalf("no card: %+v", in)
		}
		setScreen(f, tui, func() { tui.open = true })
		if in := catchUpInputs(pc, l); len(in) != 1 || strings.HasPrefix(in[0].ID, queuedAsk) || in[0].Questions[0].Prompt != "Favorite color?" {
			t.Fatalf("cards after the page opened: %+v", in)
		}
	})
}
