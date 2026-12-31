package parliament

import (
	"fmt"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Progress says in a few words what p is doing.
func Progress(p *model.Parliament) string {
	switch p.State {
	case model.ParlOpening:
		return fmt.Sprintf("Collecting %d independent views", len(p.Openings()))
	case model.ParlDocket:
		return "Comparing the views"
	case model.ParlChecking:
		return "Checking a disputed fact"
	case model.ParlDebating:
		return "Debating what is still open"
	case model.ParlJudging, model.ParlValidating:
		if p.First != nil {
			return "Reading a close call again in another order"
		}
		return "The Speaker is deciding"
	case model.ParlCompleted:
		return Verdict(p)
	case model.ParlCancelled:
		return "Stopped"
	case model.ParlFailed:
		return "Failed"
	}
	return "Reading the question"
}

// Section is a part of the record to read on its own, as Markdown.
type Section struct {
	Key, Title string
	Count      int // 0 for none to show
	Text       string
}

// Record is what p has gathered so far, sealed openings only: a role that
// still writes shows nothing.
func Record(p *model.Parliament) []Section {
	var out []Section
	add := func(key, title string, lines []string, sep string) {
		if len(lines) > 0 {
			out = append(out, Section{key, title, len(lines), strings.Join(lines, sep)})
		}
	}
	flat := func(s string) string { return strings.Join(strings.Fields(plain(p, s)), " ") }
	sources := func(ids []string) string {
		if s := Sources(p, ids); len(s) > 0 {
			return " (" + strings.Join(s, "; ") + ")"
		}
		return ""
	}
	if m := p.Motion; m != nil {
		text := m.Objective + "\n"
		for _, c := range p.Criteria {
			kind := "Preferred"
			if c.Kind == "hard" {
				kind = "Required"
			}
			text += fmt.Sprintf("\n- **%s.** %s", kind, flat(c.Label))
		}
		out = append(out, Section{"motion", "Question as read", 0, text})
	}
	var proposals, against []string
	for _, s := range p.Submissions {
		role := model.ParliamentRole(s.Role)
		if s.Proposal != nil {
			proposals = append(proposals, fmt.Sprintf("**%s.** %s\n\n%s", role, flat(s.Summary), *s.Proposal))
		}
		for _, o := range s.Objections {
			against = append(against, fmt.Sprintf("- **%s, %s.** %s: %s%s", role, o.Severity, flat(o.Target), flat(o.Consequence), sources(o.EvidenceIDs)))
		}
	}
	for _, r := range p.Proposals {
		if r.Parent != "" {
			proposals = append(proposals, "**Revised in the debate.** "+r.Text)
		}
	}
	add("proposals", "Proposals", proposals, "\n\n")
	add("opposition", "Objections", against, "\n")
	var disputes []string
	for _, i := range p.Issues {
		disputes = append(disputes, disputeText(i, flat, sources))
	}
	add("debate", "Disputes", disputes, "\n\n")
	var evidence []string
	for _, ev := range p.Evidence {
		switch {
		case ev.Kind == "user" || ev.Origin == "context":
		case ev.Result == "pass" || ev.Result == "fail":
			evidence = append(evidence, fmt.Sprintf("- Check %sed: %s", ev.Result, flat(ev.Excerpt)))
		default:
			evidence = append(evidence, "- `"+ev.Locator+"`")
		}
	}
	add("evidence", "Evidence", evidence, "\n")
	if len(p.Limits) > 0 {
		out = append(out, Section{"limits", "Limits of this run", len(p.Limits), "- " + strings.Join(p.Limits, "\n- ")})
	}
	return out
}

func disputeText(i model.Issue, flat func(string) string, sources func([]string) string) string {
	const nothing = "Nothing was said."
	t := fmt.Sprintf("**%s**\n\nFor: %s\n\nAgainst: %s", flat(i.Question), flat(firstOf(i.Support, nothing)), flat(firstOf(i.Counter, nothing)))
	if f := i.Finding; f != nil {
		t += "\n\nChecked: " + flat(f.Observation) + sources(f.EvidenceIDs)
	}
	for _, r := range i.Rounds {
		if r.Defend != nil {
			t += fmt.Sprintf("\n\nDefense, round %d: %s", r.Round, flat(r.Defend.Response))
		}
		if r.Challenge != nil {
			t += fmt.Sprintf("\n\nChallenge, round %d: %s", r.Round, flat(r.Challenge.Response))
		}
	}
	if w := stopWords[i.Stop]; w != "" {
		t += "\n\n" + w
	}
	return t
}

// stopWords are why the work on a dispute ended.
var stopWords = map[string]string{
	"settled_by_check":    "A check settled it.",
	"settled_by_evidence": "The file it is about settled it.",
	"conceded":            "One side gave way.",
	"missing_input":       "Only you can answer it.",
	"no_novelty":          "The debate ended when neither side had anything new.",
	"round_limit":         "It stayed open when the debate rounds ran out.",
	"budget":              "It stayed open: no turns were left to debate it.",
	"deadline":            "It stayed open: no time was left to debate it.",
	"incomplete_pair":     "One side did not finish, so the debate counts for neither.",
	"no_useful_challenge": "It stayed open: no two seats could debate it.",
}
