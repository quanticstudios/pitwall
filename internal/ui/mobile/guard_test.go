package mobile

import (
	"context"
	"errors"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// answerRig draws a chat whose calls end only when the test says so.
type answerRig struct {
	*dockShow
	api  denyAPI
	ends []func(error)
}

func newAnswerRig() *answerRig {
	g := &answerRig{dockShow: newDockShow()}
	g.env.Do = func(call func(context.Context, chatAPI) error, done func(error)) {
		call(context.Background(), &g.api)
		g.ends = append(g.ends, done)
	}
	return g
}

func (g *answerRig) requests(ids ...string) {
	g.env.Tab.Chat, g.env.Tab.State, g.env.Tab.Requests = true, "pending-approval", nil
	for _, id := range ids {
		g.env.Tab.Requests = append(g.env.Tab.Requests, remote.Request{ID: id, Kind: "approval", Tool: "Bash", Command: "run " + id})
	}
}

// A tap meant for Send does not allow a command whose card has just come.
func TestTapAsCardArrives(t *testing.T) {
	g := newAnswerRig()
	g.frame(0, nil)
	g.requests("r1")
	g.frame(0, nil)
	for _, after := range []time.Duration{60 * time.Millisecond, 300 * time.Millisecond} {
		g.c.card.reqs[0].allow.Click()
		g.c.card.reqs[0].session.Click()
		g.frame(after, nil)
	}
	if len(g.api.calls) != 0 {
		t.Fatalf("a tap as the card arrived sent %q", g.api.calls)
	}
	g.frame(tapGuard, nil)
	g.c.card.reqs[0].allow.Click()
	g.frame(0, nil)
	if len(g.api.calls) != 1 {
		t.Fatalf("a tap on the settled card sent %q, want one", g.api.calls)
	}
}

// A second request keeps the reason typed for the first, and neither a tap
// in flight nor the first one's result lands on it.
func TestSecondRequestKeepsReason(t *testing.T) {
	g := newAnswerRig()
	g.requests("r1")
	g.frame(0, nil)
	rs := g.c.card.reqs[0]
	rs.no.why.Click()
	g.frame(100*time.Millisecond, nil)
	if rs.no.open {
		t.Fatal("the tap that opened the chat reached its card")
	}
	g.frame(tapGuard, nil)
	rs.no.why.Click()
	g.frame(0, nil)
	if !rs.no.open {
		t.Fatal("the reason's field did not open")
	}
	rs.no.text.SetText("use rg")
	g.frame(tapGuard, nil)
	g.requests("r1", "r2")
	g.frame(0, nil)
	if k := &g.c.card; len(k.reqs) != 2 || k.reqs[0] != rs || rs.no.reason() != "use rg" {
		t.Fatalf("the reason is lost: %q", rs.no.reason())
	}
	g.c.card.reqs[1].session.Click()
	g.frame(100*time.Millisecond, nil)
	if len(g.api.calls) != 0 {
		t.Fatalf("a tap in flight sent %q", g.api.calls)
	}
	g.frame(tapGuard, nil)
	rs.deny.Click()
	g.frame(0, nil)
	if want := []string{g.env.Tab.Pane + "|r1|deny|use rg"}; !slices.Equal(g.api.calls, want) {
		t.Fatalf("sent %q, want %q", g.api.calls, want)
	}
	g.requests("r1", "r2", "r3")
	g.frame(0, nil)
	if !g.c.card.busy {
		t.Error("r1's call runs, but the card takes another answer")
	}
	g.requests("r2")
	g.frame(0, nil)
	g.ends[0](errors.New("late"))
	if k := &g.c.card; k.busy || k.note != "" {
		t.Errorf("r1's end shows on r2: %q", k.note)
	}
}

// A double tap on Cancel does not reach the button that comes back under it.
func TestDoubleTapCancel(t *testing.T) {
	g := newAnswerRig()
	g.requests("r1")
	g.frame(0, nil)
	rs := g.c.card.reqs[0]
	rs.no.why.Click()
	g.frame(100*time.Millisecond, nil)
	if rs.no.open {
		t.Fatal("the tap that opened the chat reached its card")
	}
	g.frame(tapGuard, nil)
	rs.no.why.Click()
	g.frame(0, nil)
	if !rs.no.open {
		t.Fatal("the reason's field did not open")
	}
	g.frame(tapGuard, nil)
	rs.no.cancel.Click()
	g.frame(0, nil)
	rs.session.Click()
	g.frame(200*time.Millisecond, nil)
	if rs.no.open || len(g.api.calls) != 0 {
		t.Fatalf("open %v, sent %q", rs.no.open, g.api.calls)
	}
}

// A prompt the phone cannot answer leaves the message box.
func TestUnanswerableKeepsComposer(t *testing.T) {
	_, env := chatShotBase()
	env.Tab.State, env.Tab.Answer, env.Tab.Requests, env.Tab.Question = "pending-approval", false, nil, nil
	if docks(env) {
		t.Fatal("the card took the composer's place")
	}
}

// A double tap on Allow allows one request, not the one that moves up.
func TestDoubleTapAllow(t *testing.T) {
	g := newFeedRig(t)
	two := g.a.fleet.TabsOf("d")[0]
	two.ID, two.Pane, two.Tab, two.At = "ship", "p-ship", "ship", two.At+1
	g.a.fleet.Set("d", append([]remote.Tab{two}, g.a.fleet.TabsOf("d")...))
	g.a.refresh()
	g.frame(0)
	g.frame(0)
	one, next := g.a.triage.card(phone.NS("d", "p-billing")), g.a.triage.card(phone.NS("d", "p-ship"))
	one.allow.Click()
	g.frame(0)
	g.frame(400 * time.Millisecond)
	next.allow.Click()
	g.frame(0)
	if !one.sent || next.sent {
		t.Fatalf("sent %v and %v, want only the first", one.sent, next.sent)
	}
	g.frame(tapGuard)
	next.allow.Click()
	g.frame(0)
	if !next.sent {
		t.Fatal("the next request takes no tap")
	}
}

// A drag toward Later that turns and flicks right allows nothing.
func TestDragBackDoesNotAllow(t *testing.T) {
	g := newFeedRig(t)
	g.frame(0)
	g.frame(0)
	c := g.a.triage.card(phone.NS("d", "p-billing"))
	y := float32(g.node(t, "Allow").Min.Y - 40)
	var at time.Duration
	g.finger(pointer.Press, f32.Pt(200, y), at)
	for _, x := range []float32{120, 60, 60, 150, 240, 255} {
		at += 8 * time.Millisecond
		g.finger(pointer.Move, f32.Pt(x, y), at)
	}
	g.finger(pointer.Release, f32.Pt(255, y), at)
	g.frame(0)
	if c.sent || c.drag.v <= 0 {
		t.Fatalf("sent %v at %v px/s, want nothing sent by a flick right", c.sent, c.drag.v)
	}
}

// A double tap on an option does not answer the next question.
func TestDoubleTapOption(t *testing.T) {
	api := &inputAPI{}
	_, env := chatShotBase()
	env.Open, env.Online, env.Tab = true, true, askTab(askReq("i", colorQ("a", false), colorQ("b", false)))
	env.Do = func(call func(context.Context, chatAPI) error, done func(error)) {
		done(call(context.Background(), api))
	}
	c := newChat("c")
	s := &dockShow{c: &c, env: env, scale: 1, text: 1}
	s.frame(0, nil)
	s.frame(tapGuard, nil)
	rs := c.card.reqs[0]
	rs.opts[0][0].Click()
	s.frame(0, nil)
	rs.opts[1][0].Click()
	s.frame(150*time.Millisecond, nil)
	if rs.step != 1 || len(rs.picked[1]) != 0 || len(api.inputs) != 0 {
		t.Fatalf("step %d, picked %v, sent %v", rs.step, rs.picked, api.inputs)
	}
}

// Two messages on their way settle: the newest rises once, also when the
// older one reaches the transcript.
func TestTwoMessagesSettle(t *testing.T) {
	g := newMoveRig(moveEntries(1)...)
	g.frame(0)
	g.c.data.Send("one").Sent = true
	g.c.data.Send("two").Sent = true
	g.frame(0)
	g.frame(time.Second)
	g.frame(time.Second)
	if _, moving := g.c.rise.Eval(g.now); moving || g.c.rose.Text != "two" {
		t.Fatalf("still moving %v, on %q", moving, g.c.rose.Text)
	}
	sent := slices.Clone(g.c.data.Pending)
	g.c.data.Drop(sent[0])
	g.c.riseSettled(sent)
	g.frame(0)
	if _, moving := g.c.rise.Eval(g.now); moving || g.c.rose.Text != "two" {
		t.Fatalf("the older one settled: moving %v, on %q", moving, g.c.rose.Text)
	}
}

// New tab closed while it starts reopens on that start, says so when it
// fails, and one closed before that keeps its picks and takes the keyboard
// from the list's search.
func TestNewTabReopens(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := newTabApp(now)
	o := a.form.opts
	o.Folders = append(o.Folders, remote.Folder{Path: "/src/docs", Name: "docs", Git: true})
	a.form.setOptions(o)
	a.form.folder, a.form.agent, a.form.worktree = 1, 1, true
	a.form.on = false
	a.openNew()
	a.form.setOptions(o)
	a.form.pickLast()
	if f := &a.form; f.folder != 1 || f.agent != 1 || !f.worktree {
		t.Errorf("reopened on folder %d, agent %d, worktree %v", f.folder, f.agent, f.worktree)
	}

	a.form.on, a.form.sheet = false, sheet{}
	a.list.searching = true
	var r input.Router
	searching := func(focus bool) bool {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 760))}
		if focus {
			gtx.Execute(key.FocusCmd{Tag: &a.list.search})
		}
		a.layoutFrame(gtx)
		r.Frame(&ops)
		return gtx.Focused(&a.list.search)
	}
	searching(false)
	searching(true)
	if !searching(false) {
		t.Fatal("the search did not take the focus")
	}
	a.openNew()
	searching(false)
	if searching(false) {
		t.Error("typing in New tab goes to the list's search")
	}

	a.form.setOptions(o)
	for len(a.ui) > 0 {
		<-a.ui
	}
	a.startNew()
	gen := a.form.gen
	a.form.on = false
	a.openNew()
	if f := &a.form; !f.on || !f.sending || f.gen != gen {
		t.Fatalf("reopened during a start: on %v, sending %v", f.on, f.sending)
	}
	a.form.on = false
	for a.form.sending {
		select {
		case f := <-a.ui:
			f()
		case <-time.After(3 * time.Second):
			t.Fatal("the start did not end")
		}
	}
	if !strings.Contains(a.toast, "did not start") {
		t.Errorf("a failed start behind the closed sheet says %q", a.toast)
	}
}

// Tabs keeps its start button while one machine of two is offline.
func TestEmptyTabsOneOffline(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.fleet.Set("b", nil)
	a.fleet.Set("l", nil)
	a.links["b"].online, a.links["b"].offline = false, "no answer"
	a.refresh()
	var r input.Router
	runShellFrame(a, &r, now)
	if got := runShellFrame(a, &r, now); !slices.Contains(got, "Start an agent") {
		t.Fatalf("no way to start an agent in %q", got)
	}
}
