package parliament

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
)

// idPattern is an ID the host issues.
var idPattern = regexp.MustCompile(`\b[EPSODK]\d+\b`)

// Snapshot names a text, so a check of one version never counts for another.
func Snapshot(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:6])
}

// mint puts ev in the ledger and returns its ID. The same passage of the same
// source is one entry however many roles cite it.
func (e engine) mint(ev model.Evidence) string {
	for _, have := range e.Evidence {
		if have.SourceGroup == ev.SourceGroup && have.Locator == ev.Locator && have.Snapshot == ev.Snapshot && have.SubjectID == ev.SubjectID && have.CriterionID == ev.CriterionID {
			return have.ID
		}
	}
	ev.ID = fmt.Sprintf("E%d", len(e.Evidence)+1)
	if ev.ObservedAt.IsZero() {
		ev.ObservedAt = e.h.Now
	}
	e.Evidence = append(e.Evidence, ev)
	return ev.ID
}

func (e engine) evidence(id string) *model.Evidence {
	i := slices.IndexFunc(e.Evidence, func(ev model.Evidence) bool { return ev.ID == id })
	if i < 0 {
		return nil
	}
	return &e.Evidence[i]
}

// cite keeps the refs that name real evidence: an ID in the ledger, or lines
// of a file, which pitwall reads itself and enters. The rest is dropped, so a
// made-up source never shows.
func (e engine) cite(refs []string) []string {
	out := []string{}
	for _, r := range refs {
		id := strings.TrimSpace(r)
		if path, ok := strings.CutPrefix(id, "file:"); ok {
			id = ""
			if e.h.Cite != nil {
				if ev, err := e.h.Cite(path); err == nil {
					id = e.mint(ev)
				}
			}
		}
		if e.evidence(id) == nil {
			e.limit("A role cited a source pitwall could not find; the citation was dropped.")
			continue
		}
		out = union(out, []string{id})
	}
	return out
}

// claims cleans the claims' references. A claim that says it was seen or
// given, with nothing left to show it, is an assumption.
func (e engine) claims(cs []model.Claim) {
	for i := range cs {
		c := &cs[i]
		c.EvidenceIDs, c.CriterionIDs = e.cite(c.EvidenceIDs), e.criteria(c.CriterionIDs)
		if (c.Basis == "observed" || c.Basis == "given") && len(c.EvidenceIDs) == 0 {
			c.Basis = "assumed"
		}
	}
}

func (e engine) criteria(ids []string) []string {
	out := []string{}
	for _, id := range ids {
		if e.criterion(id) != nil {
			out = union(out, []string{id})
		}
	}
	return out
}

func (e engine) criterion(id string) *model.Criterion {
	i := slices.IndexFunc(e.Criteria, func(c model.Criterion) bool { return c.ID == id })
	if i < 0 {
		return nil
	}
	return &e.Criteria[i]
}

func (e engine) hard(ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool { c := e.criterion(id); return c != nil && c.Kind == "hard" })
}

// solid reports whether ids hold something besides what the user said or
// pointed at: a passage pitwall read or a check that ran.
func (e engine) solid(ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool {
		ev := e.evidence(id)
		return ev != nil && ev.Kind != "user" && ev.Origin != "context"
	})
}

// gate is how proposal p stands on criterion c by a check of exactly this
// text: pass, fail or unknown.
func (e engine) gate(p model.Proposal, c model.Criterion) string {
	res := "unknown"
	for _, ev := range e.Evidence {
		if ev.SubjectID == p.ID && ev.CriterionID == c.ID && ev.Snapshot == p.Snapshot && (ev.Result == "fail" || ev.Result == "pass" && res == "unknown") {
			res = ev.Result
		}
	}
	return res
}

// gated reports whether c has a check at all: one that ran on any option.
func (e engine) gated(c model.Criterion) bool {
	return slices.ContainsFunc(e.Evidence, func(ev model.Evidence) bool {
		return ev.CriterionID == c.ID && (ev.Result == "pass" || ev.Result == "fail")
	})
}

// runGates runs the checks there are of every hard criterion on p.
func (e engine) runGates(p model.Proposal) {
	for _, c := range e.Criteria {
		if c.Kind != "hard" || e.gate(p, c) != "unknown" {
			continue
		}
		ev, ok := model.Evidence{}, false
		if e.h.Check != nil {
			ev, ok = e.h.Check(p, c)
		}
		if !ok && e.Motion.Kind == "produce" {
			ev, ok = textCheck(p.Text, c, e.Question)
		}
		if !ok {
			continue
		}
		ev.SubjectID, ev.CriterionID = p.ID, c.ID
		if ev.Snapshot == "" {
			ev.Snapshot = p.Snapshot
		}
		e.mint(ev)
		e.event("check.completed", ev.Result)
	}
}

// eligible reports whether p failed no check of a hard criterion.
func (e engine) eligible(p model.Proposal) bool {
	return !slices.ContainsFunc(e.Criteria, func(c model.Criterion) bool { return c.Kind == "hard" && e.gate(p, c) == "fail" })
}

// addProposal enters text as an option of its own and runs its checks.
func (e engine) addProposal(p model.Proposal) string {
	p.ID, p.Snapshot = fmt.Sprintf("P%d", len(e.Proposals)+1), Snapshot(p.Text)
	e.Proposals = append(e.Proposals, p)
	e.runGates(p)
	return p.ID
}

var (
	wordLimit = regexp.MustCompile(`(?i)\b(to|within|at most|no more than|maximum of|max|up to|under|below|less than|fewer than)\s+(\d+)\s+words?\b`)
	keepsVer  = regexp.MustCompile(`(?i)\b(keep|preserve|retain|include)\b.*\bversions?\b`)
	version   = regexp.MustCompile(`\bv?\d+\.\d+(?:\.\d+)*\b`)
)

// textCheck checks what pitwall can count in a text the user asked for: a
// word limit, and that every version number of the request is still there.
func textCheck(text string, c model.Criterion, question string) (model.Evidence, bool) {
	span := c.Label
	if c.SourceSpan != nil {
		span = *c.SourceSpan
	}
	ev := model.Evidence{Kind: "calculation", Origin: "pitwall", SourceGroup: "text check", Locator: c.ID, Result: "pass"}
	known := false
	if m := wordLimit.FindStringSubmatch(span); m != nil {
		most, _ := strconv.Atoi(m[2])
		if slices.Contains([]string{"under", "below", "less than", "fewer than"}, strings.ToLower(m[1])) {
			most--
		}
		n := len(strings.Fields(text))
		known, ev.Excerpt = true, fmt.Sprintf("%d words; %d are allowed.", n, most)
		if n > most {
			ev.Result = "fail"
		}
	}
	if keepsVer.MatchString(span) {
		var lost []string
		has := version.FindAllString(text, -1)
		for _, v := range version.FindAllString(question, -1) {
			if !slices.Contains(has, v) {
				lost = union(lost, []string{v})
			}
		}
		known = true
		if len(lost) > 0 {
			ev.Result = "fail"
			ev.Excerpt = strings.TrimSpace(ev.Excerpt + " Missing versions: " + strings.Join(lost, ", ") + ".")
		} else {
			ev.Excerpt = strings.TrimSpace(ev.Excerpt + " Every version number is there.")
		}
	}
	return ev, known
}
