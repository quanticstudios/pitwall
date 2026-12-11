package mobile

import (
	"context"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

type crewSpyAPI struct {
	chatAPI
	answers []struct {
		pane  string
		at    int64
		allow bool
	}
	presses []struct {
		pane  string
		at    int64
		label string
	}
	forms []struct {
		id, button string
		cancel     bool
	}
	sends     []struct{ pane, text string }
	peeks     []struct{ tab, pane string }
	asked     []struct{ tab, pane string }
	closed    []string
	sendRes   remote.SendResult
	peekLines []remote.PeekLine
}

func (s *crewSpyAPI) Answer(_ context.Context, pane string, at int64, allow bool) error {
	s.answers = append(s.answers, struct {
		pane  string
		at    int64
		allow bool
	}{pane, at, allow})
	return nil
}

func (s *crewSpyAPI) Press(_ context.Context, pane string, at int64, label string) error {
	s.presses = append(s.presses, struct {
		pane  string
		at    int64
		label string
	}{pane, at, label})
	return nil
}

func (s *crewSpyAPI) FormAnswer(_ context.Context, id, button string, cancel bool) error {
	s.forms = append(s.forms, struct {
		id, button string
		cancel     bool
	}{id, button, cancel})
	return nil
}

func (s *crewSpyAPI) AskStatus(_ context.Context, tab, pane string) error {
	s.asked = append(s.asked, struct{ tab, pane string }{tab, pane})
	return nil
}

func (s *crewSpyAPI) Send(_ context.Context, pane, text string) (uint64, error) {
	s.sends = append(s.sends, struct{ pane, text string }{pane, text})
	return 1, nil
}

func (s *crewSpyAPI) SendReport(_ context.Context, pane, text string) (remote.SendResult, error) {
	s.sends = append(s.sends, struct{ pane, text string }{pane, text})
	return s.sendRes, nil
}

func (s *crewSpyAPI) Peek(_ context.Context, tab, pane string) ([]remote.PeekLine, error) {
	s.peeks = append(s.peeks, struct{ tab, pane string }{tab, pane})
	return s.peekLines, nil
}

func (s *crewSpyAPI) CloseTab(_ context.Context, tab string) error {
	s.closed = append(s.closed, tab)
	return nil
}

func (s *crewSpyAPI) View(_ context.Context, _ string, _ bool) error { return nil }

func runCrewFrame(c *chatView, th *theme.Theme, env chatEnv) {
	var ops op.Ops
	gtx := layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(390, 844)),
		Now:         env.now(),
	}
	c.layout(gtx, th, env)
}

func TestCrewApprovalUsesAnswerNeverText(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	at := now.Add(-2 * time.Minute).UnixNano()

	spy := &crewSpyAPI{sendRes: remote.SendResult{ID: 1, Delivered: true}}
	c := newChat("lead")
	c.sheet.open = true
	env := chatEnv{
		Open:     true,
		Online:   true,
		CanPress: true,
		CanForm:  true,
		CanPeek:  true,
		CanClose: true,
		Now:      now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{
					Worker:        model.Worker{ID: "w-app", Name: "fix-auth", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-2 * time.Minute)},
					Pane:          "p-app",
					Agent:         "claude",
					State:         model.LaneNeedsYou,
					At:            at,
					ActivityState: string(model.StatePendingApproval),
					Command:       "go test ./internal/auth",
					Answer:        true,
				},
			},
		},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), spy))
		},
	}

	runCrewFrame(&c, th, env)
	lu := c.sheet.lane("w:w-app")
	if !lu.open {
		t.Fatal("needs-you approval lane did not auto-open")
	}
	if len(lu.optBtn) < 2 {
		t.Fatalf("approval buttons = %d, want 2 (Allow, Deny)", len(lu.optBtn))
	}

	// Clicking Allow routes through proto.Answer, never typed text.
	lu.optBtn[0].Click()
	runCrewFrame(&c, th, env)
	if len(spy.answers) != 1 || spy.answers[0].pane != "p-app" || spy.answers[0].at != at || !spy.answers[0].allow {
		t.Fatalf("Allow answers = %+v, want Answer(p-app, at, true)", spy.answers)
	}
	if len(spy.sends) != 0 {
		t.Fatalf("Allow sent text %+v, must NEVER send text for an approval", spy.sends)
	}
	if lu.feedback != "Delivered" {
		t.Fatalf("feedback = %q, want Delivered", lu.feedback)
	}

	// Clicking Deny routes through Answer(allow=false), never text.
	lu.optBtn[1].Click()
	runCrewFrame(&c, th, env)
	if len(spy.answers) != 2 || spy.answers[1].allow {
		t.Fatalf("Deny answers = %+v, want second Answer allow=false", spy.answers)
	}
	if len(spy.sends) != 0 {
		t.Fatalf("Deny sent text %+v, must NEVER send text for an approval", spy.sends)
	}

	// Attempting to submit free text on an approval lane is blocked.
	lu.ed.SetText("yes")
	lu.sendBtn.Click()
	runCrewFrame(&c, th, env)
	if len(spy.sends) != 0 {
		t.Fatalf("approval free-text send emitted %+v, must NEVER send text", spy.sends)
	}

	// AllowBlocked disables Allow while keeping Deny working.
	env.Tab.Workers[0].AllowBlocked = "cannot confirm prompt"
	runCrewFrame(&c, th, env)
	lu.optBtn[0].Click()
	runCrewFrame(&c, th, env)
	if len(spy.answers) != 2 {
		t.Fatalf("AllowBlocked click emitted %+v, want none", spy.answers)
	}

	// Unconfirmed screen (Answer=false) produces zero approval buttons and never sends text.
	env.Tab.Workers[0].Answer = false
	env.Tab.Workers[0].AllowBlocked = ""
	runCrewFrame(&c, th, env)
	if opts := workerOptions(c.crewItems[0].Worker, &env.Tab.Workers[0], env); len(opts) != 0 {
		t.Fatalf("unconfirmed approval options = %+v, want none", opts)
	}
}

func TestCrewMenuUsesPressAndFormUsesFormAnswer(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	at := now.Add(-1 * time.Minute).UnixNano()

	spy := &crewSpyAPI{sendRes: remote.SendResult{ID: 5, Queued: true, Reason: "claude is busy"}}
	c := newChat("lead")
	c.sheet.open = true
	env := chatEnv{
		Open:     true,
		Online:   true,
		CanPress: true,
		CanForm:  true,
		Now:      now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{
					Worker:        model.Worker{ID: "w-menu", Name: "menu-worker", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-1 * time.Minute)},
					Pane:          "p-menu",
					Agent:         "claude",
					State:         model.LaneNeedsYou,
					At:            at,
					ActivityState: string(model.StateAwaitingInput),
					Detail:        "Pick an option",
					Buttons:       []string{"Option A", "Option B"},
					Menu:          true,
				},
				{
					Worker:      model.Worker{ID: "w-form", Name: "form-worker", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-2 * time.Minute)},
					Pane:        "p-form",
					Agent:       "claude",
					State:       model.LaneNeedsYou,
					FormID:      "deploy-form",
					FormTitle:   "Deploy staging?",
					FormButtons: []remote.WorkerFormButton{{ID: "deploy", Label: "Deploy"}, {ID: "cancel", Label: "Cancel", Cancel: true}},
				},
				{
					Worker:        model.Worker{ID: "w-opt", Name: "opt-worker", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-3 * time.Minute)},
					Pane:          "p-opt",
					Agent:         "claude",
					State:         model.LaneNeedsYou,
					At:            at,
					ActivityState: string(model.StateAwaitingInput),
					Detail:        "Which layout?",
					Options:       []string{"Under Top CPU", "Replace swap"},
				},
			},
		},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), spy))
		},
	}

	runCrewFrame(&c, th, env)

	// Menu button uses proto.Press, never text.
	luMenu := c.sheet.lane("w:w-menu")
	luMenu.optBtn[1].Click()
	runCrewFrame(&c, th, env)
	if len(spy.presses) != 1 || spy.presses[0].pane != "p-menu" || spy.presses[0].at != at || spy.presses[0].label != "Option B" {
		t.Fatalf("menu press = %+v, want Press(p-menu, at, Option B)", spy.presses)
	}
	if len(spy.sends) != 0 {
		t.Fatalf("menu click sent text %+v, want none", spy.sends)
	}

	// Without CanPress, menu buttons stay disabled and emit nothing.
	env.CanPress = false
	runCrewFrame(&c, th, env)
	luMenu.optBtn[0].Click()
	runCrewFrame(&c, th, env)
	if len(spy.presses) != 1 || len(spy.sends) != 0 {
		t.Fatalf("disabled menu emitted presses=%+v sends=%+v", spy.presses, spy.sends)
	}

	// Button-only form uses FormAnswer, never text.
	luForm := c.sheet.lane("w:w-form")
	luForm.optBtn[0].Click()
	runCrewFrame(&c, th, env)
	if len(spy.forms) != 1 || spy.forms[0].id != "deploy-form" || spy.forms[0].button != "deploy" || spy.forms[0].cancel {
		t.Fatalf("form answer = %+v, want FormAnswer(deploy-form, deploy, false)", spy.forms)
	}
	if len(spy.sends) != 0 {
		t.Fatalf("form click sent text %+v, want none", spy.sends)
	}

	// Without CanForm, form buttons stay disabled and emit nothing.
	env.CanForm = false
	runCrewFrame(&c, th, env)
	luForm.optBtn[1].Click()
	runCrewFrame(&c, th, env)
	if len(spy.forms) != 1 {
		t.Fatalf("disabled form emitted %+v", spy.forms)
	}

	// Non-menu options send the 1-based digit via SendReport and report queued feedback.
	luOpt := c.sheet.lane("w:w-opt")
	luOpt.optBtn[1].Click()
	runCrewFrame(&c, th, env)
	if len(spy.sends) != 1 || spy.sends[0].pane != "p-opt" || spy.sends[0].text != "2" {
		t.Fatalf("non-menu option sends = %+v, want digit 2", spy.sends)
	}
	if luOpt.feedback != "Queued · claude is busy" {
		t.Fatalf("queued feedback = %q, want %q", luOpt.feedback, "Queued · claude is busy")
	}
}

func TestCrewChipCountEqualsDrawnLanesAndDropsStaleSubagents(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

	c := newChat("lead")
	c.feed = &flow.Feed{
		Turns: []flow.Turn{
			{Start: now.Add(-20 * time.Hour), End: now.Add(-19 * time.Hour), Subagents: []int{0}},
			{Start: now.Add(-25 * time.Minute), End: now.Add(-10 * time.Minute), Subagents: []int{1}},
			{Start: now.Add(-6 * time.Minute), End: now.Add(-2 * time.Minute), Subagents: []int{2}},
		},
		Subagents: []flow.Subagent{
			{ID: "stale-1", Name: "yesterday-1", Start: now.Add(-20 * time.Hour), End: now.Add(-19*time.Hour - 30*time.Minute)},
			{ID: "stale-grace", Name: "past-5m-grace", Start: now.Add(-20 * time.Minute), End: now.Add(-10 * time.Minute)},
			{ID: "recent-1", Name: "recent-recon", Start: now.Add(-5 * time.Minute), End: now.Add(-2 * time.Minute)},
			{ID: "running-1", Name: "live-audit", Start: now.Add(-4 * time.Minute)},
			{ID: "killed-running", Name: "orphaned", Start: now.Add(-10 * time.Hour)},
		},
	}
	env := chatEnv{
		Open:   true,
		Online: true,
		Now:    now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{Worker: model.Worker{ID: "w1", Name: "worker-1", Group: model.WorkMoving, Chip: "working"}, State: model.LaneWorking, StartedAt: now.Add(-15 * time.Minute)},
				{Worker: model.Worker{ID: "w2", Name: "worker-2", Group: model.WorkDone, Chip: "merged"}, State: model.LaneMerged, StartedAt: now.Add(-35 * time.Minute)},
			},
		},
	}

	runCrewFrame(&c, th, env)
	if !c.hasCrew(env) {
		t.Fatal("hasCrew = false, want true")
	}
	// 2 workers + 1 running subagent + 1 recent finished subagent = 4; stale-1, stale-2, killed-running left out.
	if len(c.crewItems) != 4 {
		t.Fatalf("drawn lanes = %d (%+v), want 4", len(c.crewItems), c.crewItems)
	}
	var keys []string
	for _, it := range c.crewItems {
		keys = append(keys, it.Key)
	}
	for _, want := range []string{"w:w1", "w:w2", "s:running-1", "s:recent-1"} {
		if !slices.Contains(keys, want) {
			t.Fatalf("missing lane %q in %v", want, keys)
		}
	}
	for _, stale := range []string{"s:stale-1", "s:stale-grace", "s:killed-running"} {
		if slices.Contains(keys, stale) {
			t.Fatalf("stale subagent %q was not left out: %v", stale, keys)
		}
	}

	// Only stale subagents with no workers hides the Crew chip completely.
	c2 := newChat("lead2")
	c2.feed = &flow.Feed{
		Turns: []flow.Turn{{Start: now.Add(-20 * time.Hour), End: now.Add(-19 * time.Hour), Subagents: []int{0}}},
		Subagents: []flow.Subagent{
			{ID: "stale-only", Name: "old", Start: now.Add(-20 * time.Hour), End: now.Add(-19*time.Hour - 30*time.Minute)},
		},
	}
	env2 := chatEnv{Open: true, Online: true, Now: now, Tab: remote.Tab{Item: remote.Item{Pane: "lead2", Tab: "Lead2"}, ID: "ws2"}}
	runCrewFrame(&c2, th, env2)
	if c2.hasCrew(env2) || len(c2.crewItems) != 0 {
		t.Fatalf("stale-only feed kept hasCrew=%v lanes=%d, want false/0", c2.hasCrew(env2), len(c2.crewItems))
	}
}

func TestCrewWorkerHistoryTapPeekSendOpenKill(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

	spy := &crewSpyAPI{
		sendRes: remote.SendResult{ID: 11, Delivered: true},
		peekLines: []remote.PeekLine{
			{Text: "Updated parser."},
			{Text: "Running go test ./...", Tone: "blue"},
		},
	}
	var openedTab string
	c := newChat("lead")
	c.sheet.open = true
	env := chatEnv{
		Open:     true,
		Online:   true,
		CanClose: true,
		CanPeek:  true,
		Now:      now,
		OpenTab:  func(id string) bool { openedTab = id; return true },
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{
					Worker:    model.Worker{ID: "w-ci", Name: "eng-3475-ci", Group: model.WorkMoving, Chip: "CI running", Since: now.Add(-3 * time.Minute)},
					Pane:      "p-ci",
					Agent:     "claude",
					State:     model.LaneCI,
					StartedAt: now.Add(-30 * time.Minute),
					PR: &remote.WorkerPR{
						Number: 617,
						State:  model.PROpen,
						Checks: []remote.WorkerCheck{{Name: "build", State: model.CheckPass}, {Name: "test", State: model.CheckPending}},
					},
					Queued: 1,
					Queue:  []remote.QueueRow{{ID: "q1", Text: "recheck flaky test"}},
					History: []remote.WorkerEvent{
						{State: model.LaneWorking, At: now.Add(-30 * time.Minute)},
						{State: model.LaneCI, At: now.Add(-5 * time.Minute)},
					},
				},
			},
		},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), spy))
		},
	}

	// Closed lane must NOT fetch peek.
	runCrewFrame(&c, th, env)
	if len(spy.peeks) != 0 {
		t.Fatalf("closed lane fetched peek: %+v", spy.peeks)
	}
	// History reaches crew.BuildSegments cleanly.
	segs, _, _ := crew.BuildSegments(c.crewItems[0].History, c.crewItems[0].State, c.crewItems[0].Start, now.Add(-time.Hour), now)
	if len(segs) != 2 || segs[0].State != model.LaneWorking || segs[1].State != model.LaneCI {
		t.Fatalf("worker history segments = %+v, want working + ci", segs)
	}

	// Tapping lane opens drawer and fetches peek on demand.
	lu := c.sheet.lane("w:w-ci")
	lu.btn.Click()
	runCrewFrame(&c, th, env)
	if !lu.open {
		t.Fatal("tapping lane did not open drawer")
	}
	if len(spy.peeks) != 1 || spy.peeks[0].tab != "w-ci" || len(lu.peek) != 2 || lu.peek[1].Tone != crew.ToneBlue {
		t.Fatalf("peek fetch = %+v, lines = %+v", spy.peeks, lu.peek)
	}

	// Send box sends message and reports Delivered.
	lu.ed.SetText("check the logs")
	lu.sendBtn.Click()
	runCrewFrame(&c, th, env)
	if len(spy.sends) != 1 || spy.sends[0].pane != "p-ci" || spy.sends[0].text != "check the logs" || lu.feedback != "Delivered" {
		t.Fatalf("worker send = %+v feedback=%q", spy.sends, lu.feedback)
	}

	// First Kill arms confirm; Cancel disarms without closing.
	lu.killBtn.Click()
	runCrewFrame(&c, th, env)
	if !lu.confirmKill || len(spy.closed) != 0 {
		t.Fatalf("first Kill click: confirmKill=%v closed=%v", lu.confirmKill, spy.closed)
	}
	lu.killNoBtn.Click()
	runCrewFrame(&c, th, env)
	if lu.confirmKill || len(spy.closed) != 0 {
		t.Fatalf("Cancel click: confirmKill=%v closed=%v", lu.confirmKill, spy.closed)
	}

	// Kill -> Confirm kill closes tab.
	lu.killBtn.Click()
	runCrewFrame(&c, th, env)
	lu.killYesBtn.Click()
	runCrewFrame(&c, th, env)
	if len(spy.closed) != 1 || spy.closed[0] != "w-ci" {
		t.Fatalf("Confirm kill closed = %v, want [w-ci]", spy.closed)
	}

	// Re-open and test Open chat.
	lu.open = true
	lu.openBtn.Click()
	runCrewFrame(&c, th, env)
	if openedTab != "w-ci" || c.sheet.open {
		t.Fatalf("Open chat: openedTab=%q sheet.open=%v", openedTab, c.sheet.open)
	}
}

func TestCrewPhoneWorkerRole(t *testing.T) {
	th := Theme()
	for _, tc := range []struct {
		role string
		want bool
	}{
		{role: "reviewer", want: true},
		{role: "", want: false},
	} {
		w := remote.Worker{Role: tc.role, Agent: "claude", State: model.LaneWorking}.ToCrew()
		it := crew.Item{Key: "w:1", Name: "eng-3705-crew-roles", State: w.State, Worker: &w}
		var r input.Router
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(362, 100)},
		}
		crewLaneBar(gtx, th, it, &crewLaneUI{}, th.Surface, nil, 0, false, laneBadges{}, gtx.Now)
		r.Frame(&ops)
		got := slices.ContainsFunc(r.AppendSemantics(nil), func(n input.SemanticNode) bool {
			return strings.Contains(n.Desc.Label, "Reviewer")
		})
		if got != tc.want {
			t.Errorf("worker role %q shows Reviewer = %t, want %t", tc.role, got, tc.want)
		}
	}
}

func TestCrewPhoneRoleModelStateAndIdleReasons(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }

	cases := []struct {
		name      string
		rw        remote.Worker
		wantRole  string
		wantState string
	}{
		{
			name: "working with role and model",
			rw: remote.Worker{
				Worker: model.Worker{ID: "w1", Name: "Show model"}, Role: "engineer", Agent: "claude",
				Model: "claude-opus-4-6", Effort: "high", State: model.LaneWorking, StateSince: ago(22),
			},
			wantRole: "Engineer · Opus high", wantState: "working 22m",
		},
		{
			name: "reported idle",
			rw: remote.Worker{
				Worker: model.Worker{ID: "w2", Name: "Picker"}, Role: "frontend", Agent: "antigravity",
				Model: "gemini-3-neon", Effort: "high", State: model.LaneIdle, Idle: "reported",
				ReportLine: "Picker drawn, keys next", StateSince: ago(1),
			},
			wantRole: "Frontend engineer · Neon high", wantState: "reported 1m: Picker drawn, keys next",
		},
		{
			name: "silent idle",
			rw: remote.Worker{
				Worker: model.Worker{ID: "w3", Name: "Fold"}, Role: "frontend", Agent: "claude",
				Model: "claude-opus-4-6", Effort: "medium", State: model.LaneIdle, Idle: "silent", StateSince: ago(6),
			},
			wantRole: "Frontend engineer · Opus medium", wantState: "stopped 6m, no report",
		},
		{
			name: "unpushed done",
			rw: remote.Worker{
				Worker: model.Worker{ID: "w4", Name: "Hold"}, Role: "engineer", Agent: "claude",
				Model: "claude-opus-4-6", Effort: "high", State: model.LaneDone, Idle: "unpushed", StateSince: ago(4),
			},
			wantRole: "Engineer · Opus high", wantState: "done 4m, not pushed",
		},
		{
			name: "background shell",
			rw: remote.Worker{
				Worker: model.Worker{ID: "w5", Name: "Shell"}, Role: "designer", Agent: "claude",
				Model: "claude-opus-4-6", Effort: "high", State: model.LaneIdle, Idle: "shell", StateSince: ago(2),
			},
			wantRole: "Designer · Opus high", wantState: "background shell 2m",
		},
	}

	for _, tc := range cases {
		cw := tc.rw.ToCrew()
		it := crew.Item{Key: "w:" + cw.ID, Name: cw.Name, State: cw.State, Worker: &cw}
		var r input.Router
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Now:         now,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(362, 160)},
		}
		crewLaneBar(gtx, th, it, &crewLaneUI{}, th.Surface, nil, 0, false, laneBadges{}, now)
		r.Frame(&ops)
		var labels []string
		var walk func([]input.SemanticNode)
		walk = func(ns []input.SemanticNode) {
			for _, n := range ns {
				if n.Desc.Label != "" {
					labels = append(labels, n.Desc.Label)
				}
				walk(n.Children)
			}
		}
		walk(r.AppendSemantics(nil))
		joined := strings.Join(labels, " | ")
		if !strings.Contains(joined, tc.wantRole) {
			t.Errorf("%s: missing role+model %q in %s", tc.name, tc.wantRole, joined)
		}
		if !strings.Contains(joined, tc.wantState) {
			t.Errorf("%s: missing state+reason %q in %s", tc.name, tc.wantState, joined)
		}
	}
}

func TestCrewPhoneSizingAxisAndHitTargets(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

	// Axis caps to at most 3 ticks and places them without overlap even when
	// called with full-width Min constraints (as layout.List passes).
	_, ticks := crew.AxisSpanMax(now.Add(-90*time.Minute), now, crewMaxTicks)
	if len(ticks) > 3 {
		t.Fatalf("ticks = %v, want <= 3", ticks)
	}
	var axisOps op.Ops
	axisGtx := layout.Context{
		Ops:         &axisOps,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Min: image.Pt(362, 0), Max: image.Pt(362, 844)},
		Now:         now,
	}
	mg := axisGtx
	mg.Constraints.Min = image.Point{}
	tickDims := make([]D, len(ticks))
	for i, lbl := range ticks {
		tickDims[i] = label(mg, th, th.MonoFont, 11, th.TextQuiet, 1, lbl)
	}
	chosen, xs := placeAxisTicks(tickDims, 338, 16)
	if len(chosen) != 3 || xs[0] != 0 || xs[1] <= tickDims[0].Size.X || xs[2] <= xs[1]+tickDims[1].Size.X {
		t.Fatalf("axis tick placement = chosen %v xs %v dims %+v, want 3 non-overlapping ticks", chosen, xs, tickDims)
	}

	// Measure key touch targets at 390dp width (1px == 1dp) and verify >= 44dp height.
	measure := func(w layout.Widget) image.Point {
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(362, 844)},
			Now:         now,
		}
		return w(gtx).Size
	}

	var b widget.Clickable
	var ed widget.Editor
	var edBox widget.Clickable
	if sz := measure(func(gtx C) D { return crewAnswerButton(gtx, th, &b, "1", "Under Top CPU", false, false, false) }); sz.Y < 44 {
		t.Errorf("crewAnswerButton height = %ddp, want >= 44dp", sz.Y)
	}
	if sz := measure(func(gtx C) D { return crewActionButton(gtx, th, &b, "Open chat", crewBtnPlain, false) }); sz.Y < 44 {
		t.Errorf("crewActionButton height = %ddp, want >= 44dp", sz.Y)
	}
	if sz := measure(func(gtx C) D { return crewIconButton(gtx, th, &b, "x", 18, th.Muted) }); sz.X < 44 || sz.Y < 44 {
		t.Errorf("crewIconButton size = %v, want >= 44x44dp", sz)
	}
	if sz := measure(func(gtx C) D { return crewTextField(gtx, th, &ed, &edBox, "Or type a reply…") }); sz.Y < 44 {
		t.Errorf("crewTextField height = %ddp, want >= 44dp", sz.Y)
	}
	lu := &crewLaneUI{}
	it := crew.Item{Key: "w:1", Name: "eng-3473-very-long-worker-name", State: model.LaneWorking}
	if sz := measure(func(gtx C) D {
		return crewLaneBar(gtx, th, it, lu, th.Surface, []crew.Seg{{Start: 0.2, End: 1, State: model.LaneWorking}}, 0, false, laneBadges{}, gtx.Now)
	}); sz.Y < 44 {
		t.Errorf("crewLaneBar height = %ddp, want >= 44dp", sz.Y)
	}
}

func TestCrewLegacySendReportsSent(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

	// Older daemon answers /api/send with only {"id": 7} (neither Delivered nor Queued set).
	spy := &crewSpyAPI{sendRes: remote.SendResult{ID: 7}}
	c := newChat("lead")
	c.sheet.open = true
	env := chatEnv{
		Open:   true,
		Online: true,
		Now:    now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{Worker: model.Worker{ID: "w1", Name: "worker-1", Group: model.WorkMoving, Chip: "working"}, Pane: "p1", State: model.LaneWorking},
			},
		},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), spy))
		},
	}

	runCrewFrame(&c, th, env)
	lu := c.sheet.lane("w:w1")
	lu.btn.Click()
	runCrewFrame(&c, th, env)
	lu.ed.SetText("status")
	lu.sendBtn.Click()
	runCrewFrame(&c, th, env)
	if lu.feedback != "Sent" || lu.feedbackErr {
		t.Fatalf("legacy send feedback = (%q, err=%v), want (Sent, false)", lu.feedback, lu.feedbackErr)
	}
}

func TestCrewPeekRefreshKeyedToWorker(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	at1 := now.Add(-5 * time.Minute).UnixNano()
	at2 := now.Add(-1 * time.Minute).UnixNano()

	spy := &crewSpyAPI{peekLines: []remote.PeekLine{{Text: "hello"}}}
	c := newChat("lead")
	c.sheet.open = true
	env := chatEnv{
		Open:    true,
		Online:  true,
		CanPeek: true,
		Now:     now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{Worker: model.Worker{ID: "w1", Name: "worker-1", Group: model.WorkMoving, Chip: "working"}, Pane: "p1", State: model.LaneWorking, At: at1},
			},
		},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), spy))
		},
	}

	runCrewFrame(&c, th, env)
	lu := c.sheet.lane("w:w1")
	lu.btn.Click()
	runCrewFrame(&c, th, env)
	if len(spy.peeks) != 1 {
		t.Fatalf("initial open peeks = %d, want 1", len(spy.peeks))
	}

	// Unrelated tabs updates (e.g. another tab's spinner) must NOT re-fetch peek.
	c.tabUpdates += 5
	runCrewFrame(&c, th, env)
	if len(spy.peeks) != 1 {
		t.Fatalf("unrelated tabs update re-fetched peek: %d calls, want 1", len(spy.peeks))
	}

	// Changing worker's At, State, or Queued DOES trigger a refresh.
	env.Tab.Workers[0].At = at2
	runCrewFrame(&c, th, env)
	if len(spy.peeks) != 2 {
		t.Fatalf("worker At change peeks = %d, want 2", len(spy.peeks))
	}
	env.Tab.Workers[0].State = model.LaneCI
	runCrewFrame(&c, th, env)
	if len(spy.peeks) != 3 {
		t.Fatalf("worker State change peeks = %d, want 3", len(spy.peeks))
	}
	env.Tab.Workers[0].Queued = 1
	runCrewFrame(&c, th, env)
	if len(spy.peeks) != 4 {
		t.Fatalf("worker Queued change peeks = %d, want 4", len(spy.peeks))
	}
}

func TestCrewNeedsYouReopensOnNewAskAndClearsFeedback(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	at1 := now.Add(-3 * time.Minute).UnixNano()
	at2 := now.Add(-1 * time.Minute).UnixNano()

	spy := &crewSpyAPI{sendRes: remote.SendResult{ID: 1, Delivered: true}}
	c := newChat("lead")
	c.sheet.open = true
	env := chatEnv{
		Open:   true,
		Online: true,
		Now:    now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{
					Worker:        model.Worker{ID: "w1", Name: "worker-1", Group: model.WorkNeedsYou, Chip: "1 for you"},
					Pane:          "p1",
					Agent:         "claude",
					State:         model.LaneNeedsYou,
					At:            at1,
					ActivityState: string(model.StateAwaitingInput),
					Detail:        "First question?",
					Options:       []string{"Yes", "No"},
				},
			},
		},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), spy))
		},
	}

	// First question auto-opens, answer leaves Delivered feedback, user collapses lane.
	runCrewFrame(&c, th, env)
	lu := c.sheet.lane("w:w1")
	if !lu.open {
		t.Fatal("first needs-you did not auto-open")
	}
	lu.optBtn[0].Click()
	runCrewFrame(&c, th, env)
	if lu.feedback != "Delivered" {
		t.Fatalf("feedback = %q, want Delivered", lu.feedback)
	}
	lu.btn.Click()
	runCrewFrame(&c, th, env)
	if lu.open {
		t.Fatal("clicking lane did not close it")
	}

	// Same askAt keeps it closed.
	runCrewFrame(&c, th, env)
	if lu.open {
		t.Fatal("same askAt unexpectedly re-opened closed lane")
	}

	// New askAt re-opens the lane and clears stale Delivered feedback.
	env.Tab.Workers[0].At = at2
	env.Tab.Workers[0].Detail = "Second question?"
	runCrewFrame(&c, th, env)
	lu = c.sheet.lane("w:w1")
	if !lu.open {
		t.Fatal("new askAt did not re-open needs-you lane")
	}
	if lu.feedback != "" {
		t.Fatalf("stale feedback %q was not cleared on new askAt", lu.feedback)
	}
}

func TestCrewSheetSectionsOrderAndOneKind(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)

	c := newChat("lead")
	c.sheet.open = true
	c.feed = &flow.Feed{
		Subagents: []flow.Subagent{{ID: "s1", Name: "audit", Start: now.Add(-3 * time.Minute)}},
	}
	env := chatEnv{
		Open:   true,
		Online: true,
		Now:    now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				{Worker: model.Worker{ID: "w-merged", Name: "merged", Group: model.WorkDone, Chip: "merged", Since: now.Add(-20 * time.Minute)}, State: model.LaneMerged},
				{Worker: model.Worker{ID: "w-ask", Name: "asking", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-2 * time.Minute)}, State: model.LaneNeedsYou},
			},
		},
	}

	// Both workers and subagents: all workers precede subagents (needs-you first)
	// and chip count stays equal to drawn lanes (3).
	runCrewFrame(&c, th, env)
	if len(c.crewItems) != 3 {
		t.Fatalf("drawn lanes = %d, want 3", len(c.crewItems))
	}
	if c.crewItems[0].Key != "w:w-ask" || c.crewItems[1].Key != "w:w-merged" || c.crewItems[2].Key != "s:s1" {
		t.Fatalf("phone crew order = %+v, want [w:w-ask, w:w-merged, s:s1]", c.crewItems)
	}
	ws, subs := crew.SplitSections(c.crewItems)
	if len(ws) != 2 || len(subs) != 1 {
		t.Fatalf("SplitSections = (%d, %d), want (2, 1)", len(ws), len(subs))
	}

	// Measure total sheet content height with both sections vs single kind to
	// verify headers render cleanly without panicking and omit when one kind only.
	var ops op.Ops
	hdr := crewSectionHeader(layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(362, 844)},
		Now:         now,
	}, th, "Workers", 2, false)
	if hdr.Size.X != 362 || hdr.Size.Y <= 0 {
		t.Fatalf("crewSectionHeader size = %v, want full width >0 height", hdr.Size)
	}

	// Workers-only case leaves subagent section empty (no headers).
	c.feed = nil
	runCrewFrame(&c, th, env)
	if ws, subs := crew.SplitSections(c.crewItems); len(ws) != 2 || len(subs) != 0 || len(c.crewItems) != 2 {
		t.Fatalf("workers-only = (%d workers, %d subagents, %d total), want (2, 0, 2)", len(ws), len(subs), len(c.crewItems))
	}

	// Subagents-only case leaves worker section empty (no headers).
	env.Tab.Workers = nil
	c.feed = &flow.Feed{Subagents: []flow.Subagent{{ID: "s1", Name: "audit", Start: now.Add(-3 * time.Minute)}}}
	runCrewFrame(&c, th, env)
	if ws, subs := crew.SplitSections(c.crewItems); len(ws) != 0 || len(subs) != 1 || len(c.crewItems) != 1 {
		t.Fatalf("subagents-only = (%d workers, %d subagents, %d total), want (0, 1, 1)", len(ws), len(subs), len(c.crewItems))
	}
}

func TestCrewButtonVisibilityCountAndIndicators(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)

	newCtx := func(ops *op.Ops, w, h int) layout.Context {
		return layout.Context{
			Ops:         ops,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(w, h)},
			Now:         now,
		}
	}

	// No lanes: hidden in composer tool row and button returns zero size.
	c := newChat("lead")
	env := chatEnv{
		Open:   true,
		Online: true,
		Now:    now,
		Tab:    remote.Tab{Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"}, ID: "ws-lead", Send: true},
	}
	runCrewFrame(&c, th, env)
	if c.hasCrew(env) {
		t.Fatal("hasCrew = true with no lanes, want false")
	}
	var ops op.Ops
	if d := c.crewButton(newCtx(&ops, 390, 844), th, env); d.Size != (image.Point{}) {
		t.Fatalf("crewButton size without lanes = %v, want zero", d.Size)
	}
	if d := c.composerToolRow(newCtx(&ops, 390, 844), th, env, true); d.Size != (image.Point{}) {
		t.Fatalf("composerToolRow size without attach or lanes = %v, want zero", d.Size)
	}

	// Only merged/done worker: shown, count=1, no dot or spinner, >=44dp target, full-width tool row.
	env.Tab.Workers = []remote.Worker{
		{Worker: model.Worker{ID: "w-done", Name: "done", Group: model.WorkDone, Chip: "merged"}, State: model.LaneMerged, StartedAt: now.Add(-20 * time.Minute)},
	}
	runCrewFrame(&c, th, env)
	if count, needs, badge := crewStatus(c.crewItems); count != 1 || needs != 0 || badge != crewBadgeNone {
		t.Fatalf("idle crewStatus = (%d, %d, %v), want (1, 0, none)", count, needs, badge)
	}
	ops.Reset()
	btnD := c.crewButton(newCtx(&ops, 390, 844), th, env)
	if btnD.Size.X < 44 || btnD.Size.Y < 44 {
		t.Fatalf("crewButton touch target = %v, want >= 44x44", btnD.Size)
	}
	ops.Reset()
	rowD := c.composerToolRow(newCtx(&ops, 390, 844), th, env, true)
	if rowD.Size.X != 390 || rowD.Size.Y < 44 {
		t.Fatalf("composerToolRow without attach = %v, want width 390 and height >= 44", rowD.Size)
	}
	envWithAttach := env
	envWithAttach.Attach = true
	ops.Reset()
	rowAttachD := c.composerToolRow(newCtx(&ops, 390, 844), th, envWithAttach, true)
	if rowAttachD.Size.X != 390 || rowAttachD.Size.Y < 44 {
		t.Fatalf("composerToolRow with attach = %v, want width 390 and height >= 44", rowAttachD.Size)
	}

	// Working worker (or CI / running subagent) without needs-you: blue spinner.
	env.Tab.Workers = append(env.Tab.Workers, remote.Worker{
		Worker: model.Worker{ID: "w-work", Name: "working", Group: model.WorkMoving, Chip: "working"}, State: model.LaneWorking, StartedAt: now.Add(-10 * time.Minute),
	})
	c.feed = &flow.Feed{
		Subagents: []flow.Subagent{{ID: "s1", Name: "audit", Start: now.Add(-3 * time.Minute)}},
	}
	runCrewFrame(&c, th, env)
	if count, needs, badge := crewStatus(c.crewItems); count != 3 || needs != 0 || badge != crewBadgeWorking {
		t.Fatalf("working crewStatus = (%d, %d, %v), want (3, 0, working)", count, needs, badge)
	}

	// Subagent-only running also shows blue spinner.
	cSub := newChat("lead-sub")
	cSub.feed = &flow.Feed{
		Subagents: []flow.Subagent{{ID: "s1", Name: "audit", Start: now.Add(-2 * time.Minute)}},
	}
	envSub := chatEnv{Open: true, Online: true, Now: now, Tab: remote.Tab{Item: remote.Item{Pane: "lead-sub", Tab: "Lead"}, ID: "ws-sub", Send: true}}
	runCrewFrame(&cSub, th, envSub)
	if count, needs, badge := crewStatus(cSub.crewItems); count != 1 || needs != 0 || badge != crewBadgeWorking {
		t.Fatalf("subagent-only crewStatus = (%d, %d, %v), want (1, 0, working)", count, needs, badge)
	}

	// Needs-you wins over working: amber dot with total lane count = 4.
	env.Tab.Workers = append(env.Tab.Workers, remote.Worker{
		Worker: model.Worker{ID: "w-ask", Name: "asking", Group: model.WorkNeedsYou, Chip: "1 for you"}, State: model.LaneNeedsYou, StartedAt: now.Add(-5 * time.Minute),
	})
	runCrewFrame(&c, th, env)
	if count, needs, badge := crewStatus(c.crewItems); count != 4 || needs != 1 || badge != crewBadgeNeedsYou {
		t.Fatalf("needs-you+working crewStatus = (%d, %d, %v), want (4, 1, needs-you)", count, needs, badge)
	}
}

func TestCrewButtonAndTabMenuOpenSheet(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 1, 18, 30, 0, 0, time.UTC)

	c := newChat("lead")
	env := chatEnv{
		Open:   true,
		Online: true,
		Now:    now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Send: true,
			Chat: true, // no Screen, no Restart, no Close: Crew is the only menu item
		},
	}

	// Measure titleBar without Crew lanes.
	runCrewFrame(&c, th, env)
	var ops op.Ops
	tbNoCrew := c.titleBar(layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(390, 844)),
		Now:         now,
	}, th, env)

	// Without Crew lanes and no other tab actions, menu stays closed and crew click does nothing.
	cEmpty := newChat("lead-empty")
	cEmpty.menu.open = true
	cEmpty.menu.crew.Click()
	runCrewFrame(&cEmpty, th, env)
	if cEmpty.menu.open || cEmpty.sheet.open {
		t.Fatalf("without lanes: menu.open=%v sheet.open=%v, want false/false", cEmpty.menu.open, cEmpty.sheet.open)
	}

	// Add Crew lanes: titleBar height stays identical (no floating row under the title pill).
	env.Tab.Workers = []remote.Worker{
		{Worker: model.Worker{ID: "w-ask", Name: "asking", Group: model.WorkNeedsYou, Chip: "1 for you"}, State: model.LaneNeedsYou, StartedAt: now.Add(-4 * time.Minute)},
		{Worker: model.Worker{ID: "w-work", Name: "working", Group: model.WorkMoving, Chip: "working"}, State: model.LaneWorking, StartedAt: now.Add(-8 * time.Minute)},
	}
	runCrewFrame(&c, th, env)
	ops.Reset()
	tbWithCrew := c.titleBar(layout.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(390, 844)),
		Now:         now,
	}, th, env)
	if tbWithCrew.Size.Y != tbNoCrew.Size.Y {
		t.Fatalf("titleBar height with Crew = %d, without Crew = %d; floating Crew row must be removed", tbWithCrew.Size.Y, tbNoCrew.Size.Y)
	}

	// 1. Tapping the composer Crew button opens the Crew sheet.
	c.sheet.chip.Click()
	runCrewFrame(&c, th, env)
	if !c.sheet.open {
		t.Fatal("composer Crew button click did not open Crew sheet")
	}

	// Close sheet, then open through the title pill's tab menu.
	c.sheet.open = false
	runCrewFrame(&c, th, env)

	// 2. Tapping the title pill opens the tab menu even when Crew is its only item.
	c.menu.more.Click()
	runCrewFrame(&c, th, env)
	if !c.menu.open {
		t.Fatal("title pill click did not open tab menu when tab has Crew lanes")
	}

	// 3. Tapping Crew in the tab menu closes the menu and opens the Crew sheet.
	c.menu.crew.Click()
	runCrewFrame(&c, th, env)
	if c.menu.open {
		t.Fatal("tab menu stayed open after clicking Crew")
	}
	if !c.sheet.open {
		t.Fatal("tab menu Crew item did not open Crew sheet")
	}
}

func TestCrewSheetFleetFallbackAndQueuedTasks(t *testing.T) {
	th := Theme()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	c := newChat("lead")
	c.sheet.open = true
	c.feed = &flow.Feed{
		Provider: model.ProviderAntigravity,
		Subagents: []flow.Subagent{
			{ID: "sa-agy", Name: "Codebase Researcher", Type: "research", Model: "neon", Start: now.Add(-3 * time.Minute)},
		},
	}
	env := chatEnv{
		Open:   true,
		Online: true,
		Now:    now,
		Tab: remote.Tab{
			Item: remote.Item{Pane: "lead", Tab: "Lead", Agent: "claude"},
			ID:   "ws-lead",
			Workers: []remote.Worker{
				// Older daemon payload: no Role, Model, Effort, Idle, ReportLine, Title, or StateSince.
				{
					Worker: model.Worker{ID: "w-old", Name: "w-old", Group: model.WorkDone, Chip: "idle"},
					State:  model.LaneIdle,
				},
				// Queued plan task delivered on Tab.Workers.
				{
					Worker:     model.Worker{ID: "ws-lead/q1", Name: "Docs: phone pairing", Group: model.WorkDone},
					Title:      "Docs: phone pairing",
					Ticket:     "ENG-3749",
					Role:       "docs",
					Agent:      string(model.ProviderClaude),
					Model:      "sonnet",
					Effort:     "high",
					Stage:      graph.StageQueued,
					StateSince: now.Add(-6 * time.Minute),
					QueuedTask: true,
					WaitsFor:   "ENG-3744",
				},
			},
		},
		FleetLane: func(wsID string) *graph.Lane {
			if wsID != "w-old" {
				return nil
			}
			return &graph.Lane{
				ID:           "w-old",
				Workspace:    "w-old",
				Title:        "Harden retry backoff",
				Ticket:       "ENG-3820",
				Agent:        "engineer",
				CurrentStage: "reviewer",
				Driver:       graph.Driver{Provider: model.ProviderCodex, Model: "gpt-6-2-sol", Effort: "high"},
				Stage:        graph.StageWorking,
				StateSince:   now.Add(-2 * time.Minute),
				Idle:         graph.IdleReported,
				ReportLine:   "Tests pass",
			}
		},
	}

	var r input.Router
	var ops op.Ops
	frame := func() string {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(390, 844)),
			Now:         now,
		}
		c.refreshCrew(gtx, env)
		c.crewSheetLayout(gtx, th, env)
		r.Frame(&ops)
		var labels []string
		var walk func([]input.SemanticNode)
		walk = func(ns []input.SemanticNode) {
			for _, n := range ns {
				if n.Desc.Label != "" {
					labels = append(labels, n.Desc.Label)
				}
				walk(n.Children)
			}
		}
		walk(r.AppendSemantics(nil))
		return strings.Join(labels, " | ")
	}

	got := frame()
	for _, want := range []string{
		"Harden retry backoff",
		"Reviewer · Sol high",
		"reported 2m: Tests pass",
		"Docs: phone pairing",
		"Docs writer · Sonnet high",
		"after ENG-3744 · 6m",
		"research · Gemini 4 Neon",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("phone Crew sheet missing %q in: %s", want, got)
		}
	}

	// Clicking a queued task row must not open a worker drawer.
	qlu := c.sheet.lane("q:ws-lead/q1")
	qlu.btn.Click()
	frame()
	if qlu.open {
		t.Fatal("clicking queued task opened a worker drawer on phone Crew sheet")
	}
}
