package parliament

import (
	"fmt"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
)

// speak queues the Speaker. The second look at a close call goes to the same
// seat, with the options in reverse order and under new labels.
func (e engine) speak() {
	seat := e.planned("speaker")
	if e.First != nil {
		seat = e.last("speaker").Seat
	}
	if seat == "" || e.seat(seat).Down != "" {
		if e.First != nil {
			e.limit("The ruling was close and could not be checked in another order.")
			e.finish(*e.First)
			return
		}
		e.fail("speaker_failed", "no seat is left to rule")
		return
	}
	e.State = model.ParlValidating
	labels := map[string]string{}
	if e.First != nil {
		perm := e.rand(3).Perm(len(e.Proposals))
		for i, p := range e.Proposals {
			labels[fmt.Sprintf("P%d", len(e.Proposals)+1+perm[i])] = p.ID
		}
	}
	e.dispatch("speaker", seat).Labels = labels
	e.event("speaker.started", "")
}

// validate takes the Speaker's ruling, sends it back once when it breaks a
// rule, and rules inconclusive itself rather than pass on one that does.
func (e engine) validate() {
	j := e.last("speaker")
	if j.State != model.JobDone {
		if e.First != nil {
			e.limit("The ruling was close and could not be checked in another order.")
			e.finish(*e.First)
			return
		}
		e.fail("speaker_failed", "the Speaker could not finish: "+j.Why)
		return
	}
	body := j.Reply
	if len(j.Labels) > 0 {
		body = relabel(body, j.Labels)
	}
	r := decode[model.Ruling](body)
	errs := e.checkRuling(&r)
	if e.First != nil {
		first := *e.First
		switch {
		case len(errs) > 0:
			e.limit("The ruling was close, and the check in another order gave no valid ruling.")
			e.finish(first)
		case r.Verdict == first.Verdict && sameIDs(r.SelectedIDs, first.SelectedIDs):
			e.event("ruling.order_checked", "same")
			e.finish(first)
		default:
			e.event("ruling.order_checked", "changed")
			e.finish(e.flipped(first, r))
		}
		return
	}
	if len(errs) > 0 {
		e.event("ruling.refused", strings.Join(errs, "; "))
		e.last("speaker").Why = strings.Join(errs, "; ")
		if e.SpeakerNotes == nil && e.afford(1) && e.time("speaker") {
			e.SpeakerNotes = errs
			e.State = model.ParlJudging
			return
		}
		e.limit("The Speaker's ruling broke a rule and was not used: " + strings.Join(errs, "; ") + ".")
		e.finish(e.undecided("Parliament reached no ruling that its evidence supports."))
		return
	}
	options := 0
	for _, p := range e.Proposals {
		if e.eligible(p) && !e.superseded(p) && p.Components == nil {
			options++
		}
	}
	if r.CloseCall && (r.Verdict == "select" || r.Verdict == "combine") && options > 1 {
		if e.afford(1) && e.time("speaker") {
			e.First = &r
			e.State = model.ParlJudging
			return
		}
		e.limit("This was a close call, and there was no turn left to check it in another order.")
	}
	e.finish(r)
}

func sameIDs(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// flipped settles two rulings that changed with the options' order: a check
// that only one of the choices passed decides, else nothing does.
func (e engine) flipped(a, b model.Ruling) model.Ruling {
	passed := func(r model.Ruling) bool {
		return len(r.SelectedIDs) == 1 && slices.ContainsFunc(e.Criteria, func(c model.Criterion) bool {
			return c.Kind == "hard" && e.gate(*e.proposal(r.SelectedIDs[0]), c) == "pass"
		})
	}
	if pa, pb := passed(a), passed(b); pa != pb {
		e.limit("The ruling changed with the order of the options; the option a check confirmed was kept.")
		if pa {
			return a
		}
		return b
	}
	e.limit("The ruling changed when the options were shown in another order, so neither is safe to follow as it stands.")
	return e.undecided("Two answers are defensible, and which one won depended on the order they were read in.\n\nFirst: " + a.Answer + "\n\nSecond: " + b.Answer)
}

// undecided is the ruling pitwall writes when no valid one came.
func (e engine) undecided(answer string) model.Ruling {
	r := model.Ruling{Verdict: "inconclusive", Answer: answer, Rationale: "pitwall wrote this from the record; no model's ruling stands behind it."}
	for _, i := range e.Issues {
		if i.Severity != "minor" && i.Outcome == "" {
			r.Uncertainties = append(r.Uncertainties, i.Question)
			r.Disputes = append(r.Disputes, model.RulingDispute{IssueID: i.ID, Resolution: "open", Reason: "Not settled in this run."})
		}
	}
	if len(r.Uncertainties) > 0 {
		next := "Settle this first: " + r.Uncertainties[0]
		r.NextStep = &next
	}
	return r
}

func (e engine) finish(r model.Ruling) {
	e.Ruling = &r
	e.complete()
}

func (e engine) complete() {
	e.event("ruling.validated", e.Ruling.Verdict)
	e.end(model.ParlCompleted, "run.completed", e.Ruling.Verdict)
}

func (e engine) superseded(p model.Proposal) bool {
	return slices.ContainsFunc(e.Proposals, func(q model.Proposal) bool { return q.Parent == p.ID })
}

// checkRuling lists the rules r breaks, and leaves only real evidence in it.
func (e engine) checkRuling(r *model.Ruling) []string {
	var errs []string
	bad := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }
	verified := func(ids []string) []string {
		out := e.cite(ids)
		if len(out) < len(union([]string{}, ids)) {
			bad("it cites evidence that does not exist")
		}
		return out
	}
	r.EvidenceIDs = verified(r.EvidenceIDs)
	for i := range r.Criteria {
		r.Criteria[i].EvidenceIDs = verified(r.Criteria[i].EvidenceIDs)
	}
	for i := range r.Disputes {
		r.Disputes[i].EvidenceIDs = verified(r.Disputes[i].EvidenceIDs)
	}
	if strings.TrimSpace(r.Answer) == "" {
		bad("the answer is empty")
	}
	r.SelectedIDs = union([]string{}, r.SelectedIDs)
	positive := r.Verdict == "select" || r.Verdict == "combine"
	switch n := len(r.SelectedIDs); {
	case r.Verdict == "select" && n != 1:
		bad("select takes exactly one option, not %d", n)
	case r.Verdict == "combine" && n < 2:
		bad("combine takes at least two options")
	case !positive && n > 0:
		bad("%s selects nothing", r.Verdict)
	}
	if (r.Question != nil && strings.TrimSpace(*r.Question) != "") != (r.Verdict == "needs_input") {
		bad("a question goes with needs_input and nothing else")
	}

	why := map[string]bool{}
	for _, a := range r.Alternatives {
		if e.proposal(a.ProposalID) == nil {
			bad("option %s does not exist", a.ProposalID)
		}
		why[a.ProposalID] = strings.TrimSpace(a.Reason) != ""
	}
	if positive || r.Verdict == "reject_all" {
		for _, p := range e.Proposals {
			if !slices.Contains(r.SelectedIDs, p.ID) && !why[p.ID] && !e.superseded(p) && p.Components == nil {
				bad("option %s is not chosen and has no reason", p.ID)
			}
		}
	}

	status := map[string]string{}
	for _, c := range r.Criteria {
		if e.criterion(c.CriterionID) == nil {
			bad("criterion %s does not exist", c.CriterionID)
		} else if status[c.CriterionID] != "" {
			bad("criterion %s is there twice", c.CriterionID)
		}
		status[c.CriterionID] = c.Status
	}
	for _, c := range e.Criteria {
		s := status[c.ID]
		switch {
		case c.Kind != "hard":
		case s == "":
			bad("the hard criterion %s is not answered", c.ID)
		case positive && (s == "failed" || s == "tradeoff"):
			bad("the choice does not meet the hard criterion %s", c.ID)
		case positive && s == "unknown":
			e.limit("Not verified: " + c.Label)
		}
	}

	resolved := map[string]model.RulingDispute{}
	for _, d := range r.Disputes {
		if e.issue(d.IssueID) == nil {
			bad("dispute %s does not exist", d.IssueID)
		} else if _, twice := resolved[d.IssueID]; twice {
			bad("dispute %s is there twice", d.IssueID)
		}
		resolved[d.IssueID] = d
	}
	open := false
	for _, i := range e.Issues {
		d, ok := resolved[i.ID]
		if i.Severity == "minor" {
			continue
		}
		if !ok {
			bad("dispute %s is not answered", i.ID)
			continue
		}
		open = open || d.Resolution == "open"
		if d.Resolution == "dismissed" && i.Outcome == "upheld" {
			bad("dispute %s was settled the other way", i.ID)
		}
	}
	if open && (r.Dissent == nil || strings.TrimSpace(*r.Dissent) == "") {
		bad("a dispute stays open and the dissent is empty")
	}
	if !positive || len(errs) > 0 {
		return errs
	}

	var chosen []model.Proposal
	for _, id := range r.SelectedIDs {
		p := e.proposal(id)
		if p == nil {
			bad("option %s does not exist", id)
			return errs
		}
		if !e.eligible(*p) {
			bad("option %s failed a required check", id)
		}
		chosen = append(chosen, *p)
	}
	// What is judged is the text the user gets: a combination, or a finished
	// text the Speaker changed, is an option of its own and inherits no pass.
	final := chosen[0]
	if r.Verdict == "combine" {
		final = *e.proposal(e.addProposal(model.Proposal{Components: r.SelectedIDs, Text: r.Answer}))
	} else if e.Motion.Kind == "produce" && r.Answer != final.Text {
		final = *e.proposal(e.addProposal(model.Proposal{Components: []string{final.ID}, Text: r.Answer}))
	}
	for _, c := range e.Criteria {
		if c.Kind != "hard" {
			continue
		}
		switch g := e.gate(final, c); {
		case g == "fail":
			bad("the answer fails the required check of %s: %s", c.ID, e.failure(final, c))
		case g == "unknown" && e.gated(c):
			bad("the required check of %s did not run on exactly this answer", c.ID)
		}
	}
	for _, i := range e.Issues {
		if i.Severity != "blocking" {
			continue
		}
		for _, p := range chosen {
			if len(i.ProposalIDs) > 0 && !slices.Contains(i.ProposalIDs, p.ID) {
				continue
			}
			if why := e.blocked(i, p, resolved[i.ID]); why != "" {
				bad("dispute %s blocks the choice: %s", i.ID, why)
			}
		}
	}
	return errs
}

// failure is what the check of c found wrong with p.
func (e engine) failure(p model.Proposal, c model.Criterion) string {
	for _, ev := range e.Evidence {
		if ev.SubjectID == p.ID && ev.CriterionID == c.ID && ev.Snapshot == p.Snapshot && ev.Result == "fail" {
			return ev.Excerpt
		}
	}
	return ""
}

// blocked is why blocking dispute i stops option p, "" when the ruling d
// clears it with something real: a check p passed, a side that conceded, a
// passage, or a revision that came out of the dispute.
func (e engine) blocked(i model.Issue, p model.Proposal, d model.RulingDispute) string {
	passes := false
	for _, k := range i.CriterionIDs {
		if c := e.criterion(k); c.Kind == "hard" && e.gated(*c) {
			passes = e.gate(p, *c) == "pass"
		}
	}
	revised := p.Parent != "" && slices.Contains(i.ProposalIDs, p.Parent)
	switch {
	case passes || revised && d.Resolution == "mitigated":
		return ""
	case i.Outcome == "upheld":
		return "the objection was confirmed"
	case d.Resolution != "dismissed" && d.Resolution != "mitigated":
		return "it is not cleared"
	case i.Outcome == "dismissed" || e.solid(d.EvidenceIDs):
		return ""
	}
	return "nothing pitwall could verify clears it"
}
