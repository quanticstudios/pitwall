package parliament

import (
	"encoding/json"
	"slices"

	"github.com/quanticstudios/pitwall/internal/model"
)

// packet is what one job may know, as data. The instructions never quote it.
type packet struct {
	Request         string            `json:"request"`
	Language        string            `json:"language"`
	RequestedFormat string            `json:"requestedFormat"`
	RelevantContext []string          `json:"relevantContext"`
	Motion          any               `json:"motion"`
	Criteria        []model.Criterion `json:"criteria"`
	Evidence        []model.Evidence  `json:"evidence"`
	StageData       any               `json:"stageData"`
}

type dict = map[string]any

// Files are job j's instruction file and its packet.
func Files(p *model.Parliament, j model.ParliamentJob) (text, data string) {
	e := engine{p, Host{}}
	if j.For != "" {
		// A repair sees the reply, what is wrong with it and the schema.
		t := p.Job(j.For)
		b, _ := json.MarshalIndent(packet{RelevantContext: []string{}, Criteria: []model.Criterion{}, Evidence: []model.Evidence{},
			StageData: dict{"original": t.Reply, "errors": t.Errors}}, "", " ")
		return instructions("repair", schemaOf(t.Role), nil), string(b)
	}
	k := packet{Request: p.Question, Language: "the language of the request", RequestedFormat: "as the request asks",
		RelevantContext: append([]string{}, p.Notes...), Criteria: []model.Criterion{}, Evidence: []model.Evidence{}}
	if p.Motion != nil {
		k.Motion = dict{"objective": p.Motion.Objective, "kind": p.Motion.Kind, "usersIdea": p.Motion.Proposal,
			"note": "usersIdea is an idea of the user's, not a requirement.", "missingInputs": p.Motion.MissingInputs}
		k.Criteria = p.Criteria
	}
	stage := dict{}
	if j.Role != "router" {
		for _, ev := range p.Evidence {
			// Another opening's finds stay out until every opening is sealed.
			if ev.Shared || !model.IsOpening(j.Role) {
				k.Evidence = append(k.Evidence, ev)
			}
		}
	}
	if j.Role != "router" && !model.IsOpening(j.Role) {
		stage = e.stageData(j)
	}
	if p.Prior != nil && (j.Role == "router" || j.Role == "speaker" || model.IsOpening(j.Role)) {
		stage["earlierDecision"] = dict{"question": p.Prior.Question, "verdict": p.Prior.Verdict, "answer": p.Prior.Answer,
			"note": "An earlier decision, not a requirement."}
	}
	k.StageData = stage
	if len(j.Labels) > 0 {
		back := map[string]string{}
		for l, id := range j.Labels {
			back[id] = l
		}
		k.StageData = json.RawMessage(relabel(encode(stage), back))
		for i := range k.Evidence {
			if l := back[k.Evidence[i].SubjectID]; l != "" {
				k.Evidence[i].SubjectID = l
			}
		}
	}
	b, _ := json.MarshalIndent(k, "", " ")
	return instructions(j.Role, schemaOf(j.Role), e.lenses(j.Role)), string(b)
}

// lenses are the domains role looks through: the main one, and the second
// for the Alternative and the second's own specialist.
func (e engine) lenses(role string) []string {
	if role == "router" {
		return nil
	}
	out := []string{e.Domain}
	if s := e.Secondary; s != "" && (role == "alternative" || role == specialists[s]) {
		out = append(out, s)
	}
	return out
}

// option is p as a packet shows it.
func option(p model.Proposal) dict {
	o := dict{"id": p.ID, "text": p.Text, "snapshot": p.Snapshot}
	if p.Parent != "" {
		o["revises"] = p.Parent
	}
	return o
}

func (e engine) options(ids []string) []dict {
	out := []dict{}
	for _, p := range e.Proposals {
		if slices.Contains(ids, p.ID) {
			out = append(out, option(p))
		}
	}
	return out
}

// stageData is the part of a packet only its stage has. No role, seat or
// model name is in it.
func (e engine) stageData(j model.ParliamentJob) dict {
	switch j.Role {
	case "clerk":
		subs := []dict{}
		for _, s := range e.Submissions {
			subs = append(subs, dict{"id": s.ID, "proposalId": s.ProposalID, "summary": s.Summary, "proposal": s.Proposal, "claims": s.Claims,
				"objections": s.Objections, "assumptions": s.Assumptions, "checks": s.Checks, "reversal": s.Reversal})
		}
		return dict{"submissions": subs}
	case "verifier":
		i := e.issue(j.Issue)
		return dict{"issueId": i.ID, "claim": firstOf(i.Counter, i.Question), "question": i.Question, "check": i.Check,
			"options": e.options(i.ProposalIDs), "note": "claim is what to check: supports means it holds."}
	case "defend", "challenge":
		i := e.issue(j.Issue)
		before := i.Rounds[:max(0, len(i.Rounds)-1)] // this round's own entry is empty until both replies are in
		return dict{"issueId": i.ID, "question": i.Question, "defended": firstOf(i.Support, i.Question), "objection": i.Counter,
			"impact": i.Impact, "check": i.Check, "finding": i.Finding, "options": e.options(i.ProposalIDs), "previousReplies": replies(before)}
	}
	// The Speaker.
	options, excluded, others := []dict{}, []dict{}, []string{}
	for _, p := range e.Proposals {
		if p.Components != nil {
			continue // made from a ruling that was refused
		}
		if !e.superseded(p) {
			others = append(others, p.ID)
		}
		if e.eligible(p) {
			options = append(options, option(p))
		} else {
			excluded = append(excluded, dict{"id": p.ID, "text": p.Text, "reason": "it failed a required check"})
		}
	}
	issues, disputes, hard := []dict{}, []string{}, []string{}
	for _, i := range e.Issues {
		issues = append(issues, dict{"id": i.ID, "question": i.Question, "severity": i.Severity, "type": i.Type, "options": i.ProposalIDs,
			"criterionIds": i.CriterionIDs, "support": i.Support, "counter": i.Counter, "impact": i.Impact, "evidenceIds": i.EvidenceIDs,
			"objectionSettledAs": i.Outcome, "stopped": i.Stop, "finding": i.Finding, "replies": replies(i.Rounds)})
		if i.Severity != "minor" {
			disputes = append(disputes, i.ID)
		}
	}
	for _, c := range e.Criteria {
		if c.Kind == "hard" {
			hard = append(hard, c.ID)
		}
	}
	d := dict{"excluded": excluded, "issues": issues, "commonGround": e.Docket.CommonGround, "uniqueFindings": e.Docket.UniqueFindings,
		"missingCoverage": e.Docket.MissingCover,
		"mustAddress":     dict{"hardCriterionIds": hard, "disputeIds": disputes, "everyOptionNotChosen": others}}
	if e.SpeakerNotes != nil {
		d["rulesAnEarlierRulingBroke"] = e.SpeakerNotes
	}
	if len(j.Labels) > 0 {
		slices.Reverse(options)
	}
	d["options"] = options
	return d
}

func replies(rounds []model.DebateRound) []dict {
	out := []dict{}
	for _, r := range rounds {
		out = append(out, dict{"defense": r.Defend, "challenge": r.Challenge, "incomplete": r.Incomplete})
	}
	return out
}

// relabel swaps every ID in text that is a key of to.
func relabel(text string, to map[string]string) string {
	return idPattern.ReplaceAllStringFunc(text, func(id string) string {
		if x := to[id]; x != "" {
			return x
		}
		return id
	})
}
