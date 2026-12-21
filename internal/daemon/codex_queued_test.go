package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

const shiftLeft = "\x1b[1;2D"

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
			ans := f.qs[0][1+f.cursor]
			if f.cursor == len(f.qs[0])-2 {
				ans = f.typed
			}
			f.answers = append(f.answers, ans)
			f.qs, f.cursor, f.typed = f.qs[1:], 0, ""
			f.open = len(f.qs) > 0
		default:
			if f.open && f.cursor == len(f.qs[0])-2 {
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
	in = catchUpInputs(pc, l)
	if len(in) != 1 || in[0].Questions[0].Prompt != "Favorite fruit?" || in[0].Done[0] {
		t.Fatalf("card for the second page: %+v", in)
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
		if opens, _, open := tui.state(); opens != 1 || !open {
			t.Fatalf("Shift+Left sent %d times once the user stopped, open %v", opens, open)
		}
	})

	// The user went back to the main prompt, and Codex waits on the banner
	// again: the card offers the questions instead of taking the terminal.
	t.Run("back to main prompt", func(t *testing.T) {
		old := queuedOpenWait.set(0)
		t.Cleanup(func() { queuedOpenWait.set(old) })
		d, f, pc, l := queuedChat(t, model.StateAwaitingInput)
		tui := newFakeQueuedTUI(f.pane(0), []string{"Favorite color?", "Red", "Other"})
		catchUpInputs(pc, l)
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
		in := catchUpInputs(pc, l)
		if opens, _, _ := tui.state(); opens != 1 {
			t.Fatalf("Shift+Left sent %d times, want once", opens)
		}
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
