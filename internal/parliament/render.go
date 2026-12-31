package parliament

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
)

// verdictWords are the verdicts on screen.
var verdictWords = map[string]string{"select": "Chose one option", "combine": "Combined options", "reject_all": "Rejected every option",
	"needs_input": "Needs your answer", "inconclusive": "No safe ruling"}

// Verdict is p's verdict in words, "" without a ruling.
func Verdict(p *model.Parliament) string {
	if p == nil || p.Ruling == nil {
		return ""
	}
	return verdictWords[p.Ruling.Verdict]
}

// StrongestObjection is the weightiest objection and what the ruling made of
// it, both "" when there was none.
func StrongestObjection(p *model.Parliament) (objection, handled string) {
	if p.Ruling == nil {
		return "", ""
	}
	for _, i := range p.Issues { // blocking ones come first
		if i.Severity == "minor" {
			break
		}
		for _, d := range p.Ruling.Disputes {
			if d.IssueID == i.ID && d.Resolution != "" {
				return firstOf(named(p, i), i.Question), strings.ToUpper(d.Resolution[:1]) + d.Resolution[1:] + ". " + plain(p, d.Reason)
			}
		}
	}
	for _, s := range p.Submissions {
		if s.Role == "opposition" && len(s.Objections) > 0 {
			return s.Objections[0].Target + ": " + s.Objections[0].Consequence, "It could not change the answer."
		}
	}
	return "", ""
}

// named is the weightiest objection issue i is about, "" when it names none.
func named(p *model.Parliament, i model.Issue) string {
	out, best := "", -1
	for _, s := range p.Submissions {
		for _, o := range s.Objections {
			if w := slices.Index([]string{"minor", "material", "blocking"}, o.Severity); w > best && slices.Contains(i.ObjectionIDs, o.ID) {
				out, best = strings.TrimSuffix(o.Target, ".")+": "+o.Consequence, w
			}
		}
	}
	return out
}

var proposalID = regexp.MustCompile(`\bP\d+\b`)

// plain is s with each proposal ID as whose proposal it is, unless the
// question has the same word, such as a P1 incident.
func plain(p *model.Parliament, s string) string {
	var b strings.Builder
	at := 0
	for _, m := range proposalID.FindAllStringIndex(s, -1) {
		id := s[m[0]:m[1]]
		who := proposer(p, id)
		if who == "" || slices.Contains(proposalID.FindAllString(p.Question, -1), id) {
			continue
		}
		the := "the "
		if before := strings.TrimSpace(s[:m[0]]); before == "" || strings.ContainsAny(before[len(before)-1:], ".!?") {
			the = "The "
		}
		b.WriteString(s[at:m[0]] + the + who)
		at = m[1]
	}
	return b.String() + s[at:]
}

// proposer is whose proposal id is, such as "Sponsor's revised proposal", ""
// for a combination or no proposal.
func proposer(p *model.Parliament, id string) string {
	kind := "'s proposal"
	for range len(p.Proposals) + 1 {
		for _, s := range p.Submissions {
			if s.ProposalID == id {
				return model.ParliamentRole(s.Role) + kind
			}
		}
		i := slices.IndexFunc(p.Proposals, func(x model.Proposal) bool { return x.ID == id })
		if i < 0 || p.Proposals[i].Parent == "" {
			break
		}
		id, kind = p.Proposals[i].Parent, "'s revised proposal"
	}
	return ""
}

func firstOf(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// Sources are evidence ids as readable references, without the IDs.
func Sources(p *model.Parliament, ids []string) []string {
	var out []string
	for _, id := range ids {
		for _, ev := range p.Evidence {
			if ev.ID != id || ev.Kind == "user" {
				continue
			}
			s := ev.Locator
			if ev.Result == "pass" || ev.Result == "fail" {
				s = "Check " + ev.Result + "ed: " + ev.Excerpt
			}
			out = union(out, []string{s})
		}
	}
	return out
}

// Details is everything about the ruling but its answer, as Markdown.
func Details(p *model.Parliament) string {
	r := p.Ruling
	if r == nil {
		return ""
	}
	var b strings.Builder
	section := func(title, text string) {
		if text = strings.TrimSpace(plain(p, text)); text != "" {
			fmt.Fprintf(&b, "**%s.** %s\n\n", title, text)
		}
	}
	items := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&b, "**%s**\n\n", title)
		for _, l := range lines {
			fmt.Fprintf(&b, "- %s\n", strings.Join(strings.Fields(plain(p, l)), " "))
		}
		b.WriteString("\n")
	}
	section("Question for you", deref(r.Question))
	section("Why", r.Rationale)
	if o, how := StrongestObjection(p); o != "" {
		section("Strongest objection", o+" "+how)
	}
	section("Dissent", deref(r.Dissent))
	var alts []string
	for _, a := range r.Alternatives {
		who := proposer(p, a.ProposalID)
		if who == "" {
			continue
		}
		line := "The " + who
		for _, s := range p.Submissions { // a long summary is in the record
			if s.ProposalID == a.ProposalID && len(s.Summary) <= 140 {
				line += ", " + strings.TrimSuffix(s.Summary, ".")
			}
		}
		alts = append(alts, line+": "+a.Reason)
	}
	items("Not chosen", alts)
	items("Evidence", Sources(p, r.EvidenceIDs))
	items("Still uncertain", r.Uncertainties)
	section("What would change this", deref(r.Reversal))
	section("Next step", deref(r.NextStep))
	items("Limits of this run", p.Limits)
	return strings.TrimSpace(b.String())
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Handoff is the message for the tab's agent.
func Handoff(p *model.Parliament) string {
	return fmt.Sprintf("A parliament of %d roles on %d models ruled on this question. Verdict: %s. Check each point against the code before you change anything, and say which you drop and why. The ruling allows no action by itself.\n\n%s\n\n%s",
		len(p.Openings())+2, p.Models(), strings.ToLower(Verdict(p)), strings.TrimSpace(p.Ruling.Answer), Details(p))
}
