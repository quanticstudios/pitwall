package parliament

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// classify has the Convenor read the question, or falls back to a plain
// reading when it cannot.
func (e engine) classify() {
	j := e.last("router")
	if j == nil {
		if !e.afford(1) {
			e.fail("plan_conflict", "the smallest plan needs more turns than this run may take")
			return
		}
		e.dispatch("router", e.pick("router"))
		return
	}
	m := model.Motion{Domain: "general", Kind: "answer", Objective: e.Question, Complexity: 1, Consequence: 1, Uncertainty: 1}
	if j.State == model.JobDone {
		got := decode[model.Motion](j.Reply)
		if strings.TrimSpace(got.Objective) != "" {
			m = got
		}
	} else {
		e.limit("The question could not be classified, so it ran with the general settings.")
	}
	if m.Proposal != nil && strings.TrimSpace(*m.Proposal) == "" {
		m.Proposal = nil
	}
	m.HasProposal = m.Proposal != nil
	if m.Secondary != nil && *m.Secondary == m.Domain {
		m.Secondary = nil
	}
	for _, c := range m.Criteria {
		// A hard requirement needs the user's own words behind it.
		if c.Kind == "hard" && (c.SourceSpan == nil || !e.said(*c.SourceSpan)) {
			c.Kind, c.SourceSpan = "preference", nil
		}
		if strings.TrimSpace(c.Label) != "" {
			e.Criteria = append(e.Criteria, model.Criterion{ID: fmt.Sprintf("K%d", len(e.Criteria)+1), CriterionDraft: c})
		}
	}
	if len(e.Criteria) == 0 {
		e.Criteria = []model.Criterion{{ID: "K1", Host: true, CriterionDraft: model.CriterionDraft{Label: "Fulfils the objective", Kind: "preference", Check: "Compare the answer with the objective."}}}
	}
	e.Motion, e.Domain, e.Secondary = &m, m.Domain, ""
	if m.Secondary != nil {
		e.Secondary = *m.Secondary
	}
	e.State = model.ParlClassified
	e.event("motion.classified", m.Domain)
	// A few words that decide nothing are a question for the user, not a panel.
	if len(strings.Fields(e.Question)) <= 4 && e.Prior == nil && !m.HasProposal && m.Uncertainty == 2 && len(m.MissingInputs) > 0 {
		q := m.MissingInputs[0]
		e.Ruling = &model.Ruling{Verdict: "needs_input", Answer: "The question does not say what to decide.", Question: &q}
		e.complete()
	}
}

// said reports whether span is in the user's own words, whatever the spacing
// and case.
func (e engine) said(span string) bool {
	flat := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	in := e.Question
	if e.Prior != nil {
		in += " \n " + e.Prior.Question
	}
	return flat(span) != "" && strings.Contains(flat(in), flat(span))
}

// plan picks the depth, the roles and the seats, then opens.
func (e engine) plan() {
	for role, name := range e.Pins {
		if s := e.seat(name); s.Down != "" {
			e.fail("pin_conflict", fmt.Sprintf("%s is pinned to %s, which dropped out: %s", model.ParliamentRole(role), name, s.Down))
			return
		}
	}
	floor := 0
	if e.MinDepth == "deep" {
		floor = 2
	}
	at := func(depth string) plan { return route(*e.Motion, depth, e.Required, e.Pins, floor) }
	rank := func(depth string) int { return slices.Index(depths, depth) }
	p := at(e.Depth)
	if least := rank(e.MinDepth); least > rank(p.depth) {
		p = at(e.MinDepth)
	}
	fits := func(p plan) bool { return e.Calls+len(p.roles)+2 <= p.calls }
	for e.Depth == "auto" && !fits(p) && rank(p.depth) < len(depths)-1 {
		p = at(depths[rank(p.depth)+1])
	}
	if !fits(p) {
		e.fail("plan_conflict", fmt.Sprintf("%d opening roles need %d turns and a %s run may take %d; pick a deeper run or drop a required role",
			len(p.roles), e.Calls+len(p.roles)+2, p.depth, p.calls))
		return
	}
	first := p.depth
	var slate map[string]string
	for {
		if !e.FixedTime {
			e.Deadline = e.Started.Add(runTime[p.depth])
		}
		rows := map[string][]row{}
		for _, job := range append([]string{"speaker", "clerk"}, p.roles...) {
			for _, s := range e.Seats {
				if s.Down == "" && (e.Pins[job] == "" || e.Pins[job] == s.Name) {
					rows[job] = append(rows[job], row{s, neutral})
				}
			}
		}
		if slate = assign(p.roles, rows, e.inTime); slate != nil || floor == 2 || rank(p.depth) <= max(0, rank(e.MinDepth)) {
			break
		}
		lower := at(depths[rank(p.depth)-1])
		if !fits(lower) {
			break
		}
		p = lower
	}
	if slate == nil {
		e.fail("insufficient_capacity", "no seating keeps the Sponsor and the Opposition on different models within the time left")
		return
	}
	if p.depth != first {
		e.limit(fmt.Sprintf("The run was planned %s and went %s to fit the seats and the time.", first, p.depth))
	}
	e.Effective, e.Slate, e.Domain = p.depth, slate, p.domain
	e.CallCap, e.RoundCap, e.CheckCap = p.calls, p.rounds, p.checks
	e.State = model.ParlPlanned
	e.event("plan.ready", fmt.Sprintf("%s, %d roles", p.depth, len(p.roles)))
	e.State = model.ParlOpening
	for _, r := range p.roles {
		e.dispatch(r, slate[r])
	}
}

// inTime reports whether slate can finish by the deadline, going by the
// longest turn each seat has taken in this run.
func (e engine) inTime(slate map[string]model.ParliamentSeat) bool {
	took := func(seat string) (d time.Duration) {
		for _, j := range e.Jobs {
			if j.Seat == seat && !j.Started.IsZero() && !j.Ended.IsZero() {
				d = max(d, j.Ended.Sub(j.Started))
			}
		}
		return d
	}
	var open time.Duration
	for role, s := range slate {
		if model.IsOpening(role) {
			open = max(open, took(s.Name))
		}
	}
	return !e.h.Now.Add(open + took(slate["clerk"].Name) + took(slate["speaker"].Name)).After(e.Deadline)
}

// seal closes the openings, labels them in a shuffled order and hands them
// to the Clerk.
func (e engine) seal() {
	var in []model.ParliamentJob
	for _, role := range e.Openings() {
		j := *e.last(role)
		if j.State == model.JobDone {
			in = append(in, j)
			continue
		}
		name := model.ParliamentRole(role)
		if role == "sponsor" || role == "opposition" || slices.Contains(e.Required, role) || e.Pins[role] != "" {
			e.fail("opening_failed", fmt.Sprintf("the %s could not finish: %s", name, j.Why))
			return
		}
		e.limit(fmt.Sprintf("The %s is missing: %s.", name, j.Why))
	}
	e.rand(1).Shuffle(len(in), func(i, j int) { in[i], in[j] = in[j], in[i] })
	objections := 0
	for i, j := range in {
		s := model.Submission{ID: fmt.Sprintf("S%d", i+1), Role: j.Role, Seat: j.Seat, SubmissionDraft: decode[model.SubmissionDraft](j.Reply)}
		for k := range s.Objections {
			objections++
			s.Objections[k].ID = fmt.Sprintf("O%d", objections)
		}
		e.Submissions = append(e.Submissions, s)
	}
	for _, i := range e.rand(2).Perm(len(e.Submissions)) { // why: a proposal's number says nothing about its opening's
		if s := &e.Submissions[i]; s.Proposal != nil {
			s.ProposalID = e.addProposal(model.Proposal{Submission: s.ID, Text: *s.Proposal})
		}
	}
	e.State = model.ParlDocket
	e.dispatch("clerk", e.planned("clerk"))
}

var severities = []string{"minor", "material", "blocking"}

// weigh is severity as the host allows it: only a hard requirement can be
// blocked.
func (e engine) weigh(severity string, criteria []string) string {
	if severity == "blocking" && !e.hard(criteria) {
		return "material"
	}
	return severity
}

// docket turns the Clerk's cross-review into the list of disputes. Every
// objection is on it or has a reason not to be; without a Clerk all are.
func (e engine) docket() {
	d := model.Docket{}
	if j := e.last("clerk"); j.State == model.JobDone {
		d = decode[model.Docket](j.Reply)
	} else {
		e.limit("The Clerk could not finish, so pitwall listed every objection itself.")
	}
	objections := map[string]model.Objection{}
	var order []string
	for _, s := range e.Submissions {
		for _, o := range s.Objections {
			objections[o.ID], order = o, append(order, o.ID)
		}
	}
	keep := func(ids []string, ok func(string) bool) []string {
		return slices.DeleteFunc(union([]string{}, ids), func(id string) bool { return !ok(id) })
	}
	placed := map[string]bool{}
	for _, i := range d.Issues {
		if strings.TrimSpace(i.Question) == "" {
			continue
		}
		i.ProposalIDs = keep(i.ProposalIDs, func(id string) bool { return e.proposal(id) != nil })
		i.SubmissionIDs = keep(i.SubmissionIDs, func(id string) bool {
			return slices.ContainsFunc(e.Submissions, func(s model.Submission) bool { return s.ID == id })
		})
		i.ObjectionIDs = keep(i.ObjectionIDs, func(id string) bool { _, ok := objections[id]; return ok && !placed[id] })
		i.CriterionIDs, i.EvidenceIDs = e.criteria(i.CriterionIDs), e.cite(i.EvidenceIDs)
		i.Severity = e.weigh(i.Severity, i.CriterionIDs)
		for _, id := range i.ObjectionIDs {
			placed[id] = true
			if o := objections[id]; e.weigh(o.Severity, o.CriterionIDs) == "blocking" && i.Severity == "minor" {
				i.Severity = "material"
			}
		}
		e.Issues = append(e.Issues, model.Issue{IssueDraft: i})
	}
	settled := map[string]bool{}
	for _, x := range d.Dispositions {
		o, ok := objections[x.ObjectionID]
		if !ok || placed[x.ObjectionID] {
			continue
		}
		sev := e.weigh(o.Severity, o.CriterionIDs)
		switch x.Status {
		case "duplicate":
			settled[o.ID] = x.DuplicateOf != nil && placed[*x.DuplicateOf]
		default:
			settled[o.ID] = sev == "minor" || sev == "material" && strings.TrimSpace(x.Reason) != ""
		}
	}
	for _, id := range order {
		o := objections[id]
		if sev := e.weigh(o.Severity, o.CriterionIDs); !placed[id] && !settled[id] && sev != "minor" {
			typ := "fact"
			if e.hard(o.CriterionIDs) {
				typ = "constraint"
			}
			e.Issues = append(e.Issues, model.Issue{Host: true, IssueDraft: model.IssueDraft{Question: "Does this objection hold: " + o.Target + "?", ObjectionIDs: []string{id},
				ProposalIDs: []string{}, SubmissionIDs: []string{}, CriterionIDs: o.CriterionIDs, EvidenceIDs: o.EvidenceIDs, Counter: o.Consequence, Check: o.Check, Severity: sev, Type: typ}})
		}
	}
	slices.SortStableFunc(e.Issues, func(a, b model.Issue) int {
		return cmp.Compare(slices.Index(severities, b.Severity), slices.Index(severities, a.Severity))
	})
	for i := range e.Issues {
		e.Issues[i].ID = fmt.Sprintf("D%d", i+1)
	}
	for i := range d.UniqueFindings {
		d.UniqueFindings[i].EvidenceIDs = e.cite(d.UniqueFindings[i].EvidenceIDs)
	}
	e.claims(d.CommonGround)
	d.Issues = nil // e.Issues has them
	e.Docket = &d
	e.State = model.ParlChecking
	e.event("docket.ready", fmt.Sprintf("%d disputes", len(e.Issues)))
}

// debate works through the disputes: a check first, then the Verifier, then
// a paired round, each only while it can still change the answer.
func (e engine) debate() {
	for {
		var i *model.Issue
		for k := range e.Issues { // those not debated yet go before a second round
			if x := &e.Issues[k]; x.Stop == "" && (i == nil || len(x.Rounds) < len(i.Rounds)) {
				i = x
			}
		}
		if i == nil {
			e.State = model.ParlJudging
			return
		}
		switch {
		case i.Severity == "minor":
			i.Stop = "minor"
			continue
		case i.Type == "missing_input" || i.Type == "preference":
			i.Stop = "missing_input" // why: only the user has it; two agents would make it up
			continue
		}
		if res := e.byReceipt(*i); res != "" {
			i.Stop, i.Outcome = "settled_by_check", res
			continue
		}
		factual := i.Type == "fact" || i.Type == "constraint"
		if factual && !i.Checked && e.Checks < e.CheckCap && e.afford(1) && e.time("verifier") {
			if seat := e.pick("verifier", e.authors(*i)...); cmp.Or(seat, e.pick("verifier")) != "" {
				i.Checked = true
				e.Checks++
				e.dispatch("verifier", cmp.Or(seat, e.pick("verifier"))).Issue = i.ID
				return
			}
		}
		if f := i.Finding; factual && f != nil && (f.Finding == "supports" || f.Finding == "contradicts") {
			i.Stop, i.Outcome = "settled_by_evidence", "upheld" // the claim it checks is the objection
			if f.Finding == "contradicts" {
				i.Outcome = "dismissed"
			}
			continue
		}
		a, b := e.pair()
		switch {
		case e.Rounds >= e.RoundCap:
			i.Stop = "round_limit"
		case !e.afford(2):
			i.Stop = "budget"
		case !e.time("defend"):
			i.Stop = "deadline"
		case a == "":
			i.Stop = "no_useful_challenge"
		default:
			e.Rounds++
			i.Rounds = append(i.Rounds, model.DebateRound{Round: e.Rounds, Before: len(e.Evidence)})
			e.State = model.ParlDebating
			for role, seat := range map[string]string{"defend": a, "challenge": b} {
				j := e.dispatch(role, seat)
				j.Round, j.Issue = e.Rounds, i.ID
			}
			e.event("round.started", i.Question)
			return
		}
	}
}

// byReceipt settles i when checks answer it for every option it names.
func (e engine) byReceipt(i model.Issue) string {
	res := ""
	for _, id := range i.ProposalIDs {
		for _, k := range i.CriterionIDs {
			c := *e.criterion(k)
			if c.Kind != "hard" {
				continue
			}
			switch e.gate(*e.proposal(id), c) {
			case "unknown":
				return ""
			case "fail":
				res = "upheld"
			case "pass":
				res = cmp.Or(res, "dismissed")
			}
		}
	}
	return res
}

// authors are the models that wrote the openings i is about.
func (e engine) authors(i model.Issue) []string {
	var out []string
	for _, s := range e.Submissions {
		if slices.Contains(i.SubmissionIDs, s.ID) {
			out = append(out, e.seat(s.Seat).Model)
		}
	}
	return out
}

// pair seats the two sides of a round on different models, "" when it cannot.
func (e engine) pair() (defend, challenge string) {
	defend = e.pick("defend")
	if s := e.seat(defend); s != nil {
		challenge = e.pick("challenge", s.Model)
	}
	if challenge == "" { // a pin may hold the seat the other side took
		if challenge = e.pick("challenge"); challenge != "" {
			defend = e.pick("defend", e.seat(challenge).Model)
		}
	}
	if defend == "" || challenge == "" {
		return "", ""
	}
	return defend, challenge
}

// closeRound takes both replies of a round together, or neither.
func (e engine) closeRound() {
	e.State = model.ParlChecking
	var i *model.Issue
	var sides [2]*model.DebateReply
	for k := range e.Jobs {
		j := &e.Jobs[k]
		if j.Round != e.Rounds || j.Role != "defend" && j.Role != "challenge" {
			continue
		}
		i = e.issue(j.Issue)
		if j.State == model.JobDone {
			r := decode[model.DebateReply](j.Reply)
			sides[btoi(j.Role == "challenge")] = &r
		}
	}
	r := &i.Rounds[len(i.Rounds)-1]
	r.Defend, r.Challenge = sides[0], sides[1]
	for _, ev := range e.Evidence[r.Before:] {
		r.NewEvidence = append(r.NewEvidence, ev.ID)
	}
	i.EvidenceIDs = union(i.EvidenceIDs, r.NewEvidence)
	defer e.event("round.completed", i.Question)
	if r.Defend == nil || r.Challenge == nil {
		r.Incomplete, i.Stop = true, "incomplete_pair" // a missing reply concedes nothing
		return
	}
	revised := false
	for _, s := range sides {
		if s.Revision == nil {
			continue
		}
		parent := e.proposal(s.Revision.ParentProposalID)
		if Snapshot(strings.Join(strings.Fields(s.Revision.Proposal), " ")) == Snapshot(strings.Join(strings.Fields(parent.Text), " ")) {
			continue
		}
		revised = true
		i.ProposalIDs = append(i.ProposalIDs, e.addProposal(model.Proposal{Parent: parent.ID, Text: s.Revision.Proposal}))
	}
	d, c := r.Defend.Position == "concede", r.Challenge.Position == "concede"
	switch {
	case c && !d:
		r.Closed, i.Stop, i.Outcome = true, "conceded", "dismissed"
	case d && !c:
		r.Closed, i.Stop, i.Outcome = true, "conceded", "upheld"
	case len(r.NewEvidence) == 0 && !revised:
		i.Stop = "no_novelty"
	case e.Rounds >= e.RoundCap && len(r.NewEvidence) == 0:
		i.Stop = "round_limit"
	default:
		i.Checked = i.Checked && len(r.NewEvidence) == 0 // new evidence may be worth a check
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
