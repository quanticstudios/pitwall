package panel

import (
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/parliament"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// shotParliament is a standard run with its openings in and a dispute being
// checked.
func shotParliament() *Council {
	start := shotNow.Add(-196 * time.Second)
	at := func(s int) time.Time { return start.Add(time.Duration(s) * time.Second) }
	str := func(s string) *string { return &s }
	job := func(id, role, seat string, from, to int) model.ParliamentJob {
		j := model.ParliamentJob{ID: id, Role: role, Seat: seat, Model: seat, State: model.JobDone, Attempt: 1, Started: at(from), Ended: at(to)}
		if to == 0 {
			j.State, j.Pane, j.Ended = model.JobRunning, "s-"+id, time.Time{}
		}
		return j
	}
	run := &model.Parliament{
		ID: "run", State: model.ParlChecking, Question: shotLongQuestion, Depth: "auto", Effective: "standard",
		Calls: 7, CallCap: 12, Started: start, Deadline: at(2400),
		Motion: &model.Motion{Objective: "Choose where due webhook retries wait, given four workers and a Redis that is already deployed."},
		Criteria: []model.Criterion{
			{ID: "K1", CriterionDraft: model.CriterionDraft{Label: "A worker that dies loses no retry", Kind: "hard"}},
			{ID: "K2", CriterionDraft: model.CriterionDraft{Label: "The deploy stays simple", Kind: "preference"}},
		},
		Jobs: []model.ParliamentJob{
			job("J1", "router", "Fable", 0, 14), job("J2", "sponsor", "Fable", 15, 71), job("J3", "alternative", "Astra", 15, 88),
			job("J4", "opposition", "Neon", 15, 64), job("J5", "examiner", "Astra", 15, 93), job("J6", "clerk", "Neon", 94, 131), job("J7", "verifier", "Astra", 132, 0),
		},
		Submissions: []model.Submission{
			{ID: "S1", Role: "sponsor", ProposalID: "P1", SubmissionDraft: model.SubmissionDraft{Summary: "Keep retries on the delivery row.", Proposal: str("Add `next_attempt_at` and `attempts` to the delivery row and take due rows with `SKIP LOCKED`.")}},
			{ID: "S2", Role: "alternative", ProposalID: "P2", SubmissionDraft: model.SubmissionDraft{Summary: "Use a Redis stream.", Proposal: str("Write each retry to a stream with a consumer group, and reclaim with `XAUTOCLAIM`.")}},
			{ID: "S3", Role: "opposition", SubmissionDraft: model.SubmissionDraft{Summary: "A crash can send twice.", Objections: []model.Objection{
				{ID: "O1", Target: "The delivery row", Consequence: "A worker that dies after the send and before the commit sends the webhook again.", Severity: "blocking", EvidenceIDs: []string{"E2"}},
				{ID: "O2", Target: "The Redis stream", Consequence: "The row and the stream are two writes, so one can be lost.", Severity: "material"},
			}}},
		},
		Evidence: []model.Evidence{{ID: "E2", Kind: "source", Locator: "src/deliver.ts:48-61", Result: "observed", Shared: true}, {ID: "E3", Kind: "source", Locator: "db/schema.sql:12-30", Result: "observed"}},
		Issues: []model.Issue{{ID: "I1", IssueDraft: model.IssueDraft{
			Question:     "Can a crash between the send and the commit send a webhook twice?",
			Support:      "The row stays locked until the commit, so another worker takes it only after a crash.",
			Counter:      "Nothing marks the row before the send, so the next worker cannot know.",
			ObjectionIDs: []string{"O1"}, Severity: "blocking", Type: "fact", EvidenceIDs: []string{"E2"},
		}}},
		Docket: &model.Docket{},
	}
	c := &Council{Pane: "p", Mode: model.ModeParliament, Run: run, Question: shotLongQuestion, Rounds: 1, Phase: model.CouncilAnswers, Started: start}
	seatJobs(c)
	return c
}

// seatJobs makes c's seats its jobs, as the daemon does.
func seatJobs(c *Council) {
	c.Seats = nil
	for _, j := range c.Run.Jobs {
		pr := map[string]model.Provider{"Fable": model.ProviderClaude, "Astra": model.ProviderCodex, "Neon": model.ProviderAntigravity}[j.Seat]
		c.Seats = append(c.Seats, model.CouncilSeat{Name: j.ID, Provider: pr, Pane: j.Pane, State: model.SeatWriting})
	}
}

// shotRuled is shotParliament with its ruling, held.
func shotRuled() *Council {
	c := shotParliament()
	r, end := c.Run, shotNow.Add(-4*time.Second)
	v := &r.Jobs[6]
	v.State, v.Pane, v.Ended = model.JobDone, "", v.Started.Add(20*time.Second)
	again := v.Ended.Add(17 * time.Second)
	r.Jobs = append(r.Jobs, model.ParliamentJob{ID: "J8", Role: "speaker", Seat: "Astra", Model: "Astra", State: model.JobDone, Attempt: 1, Started: v.Ended, Ended: again, Why: "dispute D1 is not cleared"},
		model.ParliamentJob{ID: "J9", Role: "speaker", Seat: "Astra", Model: "Astra", State: model.JobDone, Attempt: 1, Started: again, Ended: end})
	i := &r.Issues[0]
	i.Checked, i.Stop, i.Outcome = true, "settled_by_evidence", "upheld"
	i.Finding = &model.Verification{Finding: "contradicts", Observation: "The send at line 52 comes before the commit at line 58.", EvidenceIDs: []string{"E2"}}
	next := "Add the idempotency key to the send in `src/deliver.ts`."
	r.Ruling = &model.Ruling{
		Verdict: "select", SelectedIDs: []string{"P1"}, NextStep: &next, EvidenceIDs: []string{"E2"},
		Answer:       "Keep due retries on the delivery row, and send an idempotency key with each webhook so a repeat after a crash is harmless.",
		Rationale:    "One write keeps a retry from getting lost, and the load is a few rows a minute.",
		Alternatives: []model.RulingAlternative{{ProposalID: "P2", Reason: "it adds a second write that can fail on its own."}},
		Disputes:     []model.RulingDispute{{IssueID: "I1", Resolution: "mitigated", Reason: "The idempotency key lets the receiver drop the second send."}},
	}
	r.State, r.Calls, r.Limits = model.ParlCompleted, 9, []string{"Astra took two roles, because only three models were free."}
	c.Phase, c.Ended, c.Hold = model.CouncilDone, end, true
	c.Verdict = &model.CouncilVerdict{Chair: "Speaker", Raw: r.Ruling.Answer + "\n\n" + parliament.Details(r)}
	seatJobs(c)
	return c
}

// Convene offers a parliament only when settings have it on, and sends the
// depth and the follow-up only for one.
func TestConveneParliament(t *testing.T) {
	th := theme.Dark()
	var r input.Router
	var ops op.Ops
	var p Panel
	in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: shotConvene()}
	in.Convene.Depth, in.Convene.MinDepth = "auto", "quick"
	frame := func() {
		ops.Reset()
		p.Layout(layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 900)), Now: shotNow}, th, in)
		r.Frame(&ops)
	}
	convene := func() CouncilAction {
		t.Helper()
		p.cn.convene.Click()
		frame()
		acts := p.CouncilActions()
		if len(acts) != 1 || acts[0].Kind != CouncilConvene {
			t.Fatalf("actions %+v", acts)
		}
		return acts[0]
	}
	p.SetView(ViewCouncil)
	frame()
	p.cn.parliament = true
	frame()
	if a := convene(); a.Parliament || a.Rounds != 2 {
		t.Errorf("settings off: %+v", a)
	}
	in.Convene.Parliament = true
	if a := convene(); !a.Parliament || a.Rounds != 0 || a.Depth != "" || a.FollowUp || !slices.Equal(a.Context, []string{"chat", "diff", "file:deliver.ts"}) {
		t.Errorf("the default depth: %+v", a)
	}
	clickOf(&p.cn.depths, "deep").Click()
	frame()
	if a := convene(); a.Depth != "deep" {
		t.Errorf("deep: %+v", a)
	}
	p.cn.asCouncil.Click()
	frame()
	if a := convene(); a.Parliament || a.Depth != "" {
		t.Errorf("back to a council: %+v", a)
	}
	// The last ruling is offered, off until picked.
	in.Council, p.cn.parliament = shotRuled(), true
	if ch := p.conveneChips(&in); len(ch) != 4 || p.cn.chipOn(followUpChip) || !p.cn.chipOn("diff") {
		t.Errorf("chips %+v", ch)
	}
	// A heading opens its part, and a working role peeks at its session.
	in.Council = shotParliament()
	frame()
	clickOf(&p.cn.more, "R:debate").Click()
	clickOf(&p.cn.peekSeat, "J7").Click()
	frame()
	if acts := p.CouncilActions(); !p.cn.open["R:debate"] || len(acts) != 1 || acts[0].Kind != CouncilPeek || acts[0].Pane != "s-J7" {
		t.Errorf("open %v, actions %+v", p.cn.open, acts)
	}
	// Answering a ruling that asks goes on from it.
	in.Council = shotRuled()
	in.Council.Run.Ruling.Verdict, p.cn.parliament = "needs_input", false
	frame()
	if s := councilFootLeftLabel(in.Council); s != "Answer it" {
		t.Errorf("button %q", s)
	}
	p.cn.closeB.Click()
	for range 2 {
		frame()
	}
	p.cn.q.SetText("Yes, once is enough.")
	if a := convene(); !a.Parliament || !a.FollowUp {
		t.Errorf("the answer: %+v", a)
	}
}

// The view names who sat in a role only after the ruling, shows the strongest
// objection even when an option passes, and says what a run is doing.
func TestParliamentView(t *testing.T) {
	c := shotParliament()
	if s, on := CouncilNotice(c, "Claude", nil, nil, shotNow); !on || s != "Parliament · Checking a disputed fact · 3:16" {
		t.Errorf("notice %q", s)
	}
	labels, done, active, now, _ := councilStepInfo(c, "Claude", shotNow)
	if labels[active] != "Disputes" || done != 1 || !strings.Contains(now, "7 of at most 12 turns used") {
		t.Errorf("steps %q, %d done, %d active, %q", labels, done, active, now)
	}
	for _, s := range parliament.Record(c.Run) {
		for _, seat := range []string{"Fable", "Astra", "Neon"} {
			if strings.Contains(s.Text, seat) {
				t.Errorf("%s names %s before the ruling", s.Key, seat)
			}
		}
	}
	c = shotRuled()
	if o, how := parliament.StrongestObjection(c.Run); !strings.Contains(o, "sends the webhook again") || !strings.HasPrefix(how, "Mitigated.") {
		t.Errorf("objection %q, %q", o, how)
	}
	if s, _ := CouncilNotice(c, "Claude", nil, nil, shotNow); s != "Ruling ready for Claude · Chose one option" {
		t.Errorf("notice %q", s)
	}
	if got := councilHandoff(c); !strings.HasPrefix(got, "A parliament of") {
		t.Errorf("copied %q", got)
	}
}

// TestParliamentShots draws Convene and both views into $PITWALL_RENDER_DIR.
func TestParliamentShots(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	themes := map[string]*theme.Theme{"dark": theme.Dark()}
	if lc, ok := config.Builtin("aide-light"); ok {
		lt, err := theme.New(lc, config.Font{})
		if err != nil {
			t.Fatal(err)
		}
		themes["light"] = lt
	}
	pane := &model.Pane{ID: "p", Provider: model.ProviderClaude}
	cv := shotConvene()
	cv.Parliament, cv.Depth, cv.MinDepth = true, "auto", "quick"
	for tn, th := range themes {
		for _, sc := range []struct {
			name string
			c    *Council
			parl bool
			open []string
		}{
			{name: "convene-council"}, {name: "convene", parl: true}, {name: "running", c: shotParliament()},
			{name: "ruled", c: shotRuled()}, {name: "ruled-open", c: shotRuled(), open: []string{"V"}}, {name: "disputes", c: shotParliament(), open: []string{"R:proposals", "R:debate"}},
		} {
			var p Panel
			p.SetView(ViewCouncil)
			in := Input{Now: shotNow, Pane: pane, Convene: cv, Council: sc.c}
			shotPanel(t, &p, th, in, false, nil, filepath.Join(dir, "tmp.png"), image.Pt(432, 860), 2)
			p.cn.parliament = sc.parl
			shotPanel(t, &p, th, in, false, sc.open, filepath.Join(dir, "parliament-"+sc.name+"-"+tn+".png"), image.Pt(432, 860), 2)
		}
	}
}
