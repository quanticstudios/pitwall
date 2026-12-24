package daemon

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Report card limits: cards an orchestrator keeps, and the runes of a
// card's line and of the report it opens to.
const (
	maxReports    = 30
	reportLineCut = 240
	reportBodyCut = 1500
)

// prRef finds a pull request a report names: "PR #566", "PR 566", ".../pull/566".
var prRef = regexp.MustCompile(`(?i)\bPR #?(\d+)\b|/pull/(\d+)\b`)

// parseReport reads how a worker's final reply ended: its last non-empty
// line is DONE, BLOCKED or BLOCKED: <why>, with any markdown emphasis
// around it; anything else is in progress. line is the reason a blocked
// worker gave, else what the report says first past its status opener (see
// reportHeadline); body is the report without the status line.
func parseReport(msg string) (status model.ReportStatus, line, body string) {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	last := strings.Trim(lines[len(lines)-1], " \t\r*_`>")
	status = model.ReportProgress
	why, blocked := strings.CutPrefix(last, "BLOCKED")
	why = strings.TrimSpace(why)
	switch {
	case strings.TrimSuffix(last, ".") == "DONE":
		status = model.ReportDone
	case blocked && (why == "" || strings.HasPrefix(why, ":")):
		status = model.ReportBlocked
		line = strings.Trim(strings.TrimSpace(strings.TrimPrefix(why, ":")), "*_`")
	}
	if status != model.ReportProgress {
		lines = lines[:len(lines)-1]
	}
	body = strings.TrimSpace(strings.Join(lines, "\n"))
	if line == "" {
		line = reportHeadline(body)
	}
	return status, cut(line, reportLineCut), cut(body, reportBodyCut)
}

// reportText is msg without its closing DONE or BLOCKED line, uncut.
func reportText(msg string) string {
	msg = strings.TrimSpace(msg)
	if s, _, _ := parseReport(msg); s == model.ReportProgress {
		return msg
	}
	i := strings.LastIndexByte(msg, '\n')
	return strings.TrimSpace(msg[:max(i, 0)])
}

var (
	statusLabel = regexp.MustCompile(`(?i)^status\s*:\s*`)
	// sectionTitle is a heading that names a part of the report. Any other
	// heading can be the news itself: "Do not merge: CI failed".
	sectionTitle = regexp.MustCompile(`(?i)^(?:status|summary|overview|report|results?|changes|what changed|what i did|final report):?$`)
	sentenceEnd  = regexp.MustCompile(`[.!?]\s+`)
	reportWord   = regexp.MustCompile(`[\pL\pN'’]+`)
	// notWords are the branch a report names, commit hashes, and "nothing was
	// pushed": the only negation that says no more than the card does.
	notWords = regexp.MustCompile("(?i)\\b(?:on|in|to|branch|worktree) `[^`\\s]+`|\\b[0-9a-f]{7,40}\\b|\\b(?:nothing|not|haven['’]t|hasn['’]t)(?: (?:was|is|has|been|yet))* pushed\\b")
)

// openerWords are the words of a sentence that only says the work is
// finished and committed, which the card's status already shows. A sentence
// with any other word stays, "not finished" included.
var openerWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields("status done complete completed finished ready committed commit commits " +
		"pushed locally local branch worktree everything all work is are was it it's now and with the a on in as at to") {
		m[w] = true
	}
	return m
}()

// onlyOpener reports whether sentence s says no more than that the work is
// finished and committed.
func onlyOpener(s string) bool {
	for _, w := range reportWord.FindAllString(notWords.ReplaceAllString(s, " "), -1) {
		if !openerWords[strings.ToLower(w)] {
			return false
		}
	}
	return true
}

// reportHeadline is the first line of body that says what the worker did,
// from its first such sentence on, its markdown marks taken off. With none
// it is body's first line with words in it.
func reportHeadline(body string) string {
	first := ""
	for l := range strings.SplitSeq(body, "\n") {
		heading := strings.HasPrefix(strings.TrimSpace(l), "#")
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>-*| "))
		l = strings.ReplaceAll(l, "**", "")
		if l == "" || strings.HasPrefix(l, "```") || strings.Trim(l, "-=_*") == "" {
			continue
		}
		if first == "" {
			first = l
		}
		if heading && sectionTitle.MatchString(l) { // the text under it says what happened
			continue
		}
		l = statusLabel.ReplaceAllString(l, "")
		for l != "" {
			end := len(l)
			if at := sentenceEnd.FindStringIndex(l); at != nil {
				end = at[1]
			}
			if !onlyOpener(l[:end]) {
				return plainLine(l)
			}
			l = l[end:]
		}
	}
	return plainLine(first)
}

// plainLine is l without code marks, its first letter a capital when it
// starts with a plain word.
func plainLine(l string) string {
	r, n := utf8.DecodeRuneInString(l)
	if w := reportWord.FindString(l); w != "" && strings.HasPrefix(l, w) && strings.ToLower(w) == w && (len(l) == len(w) || strings.IndexByte(" ,;:", l[len(w)]) >= 0) {
		l = string(unicode.ToUpper(r)) + l[n:]
	}
	return strings.ReplaceAll(l, "`", "")
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

// noteReport posts the card of the turn pane p's agent just ended, its
// last message msg, into the chat of p's orchestrator: the tab that
// started p's tab. One card per turn: a turn already posted stays as it
// is, unless held, why the turn's DONE does not count (holdStage), is set.
// Callers hold d.mu, after keepReply counted the turn.
func (d *Daemon) noteReport(p model.Pane, msg, held string, at time.Time) {
	i := slices.IndexFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.ID == p.WorkspaceID })
	if i < 0 || d.st.Workspaces[i].Parent == "" || d.st.Workspaces[i].RemoteParent {
		return
	}
	w := d.st.Workspaces[i]
	j := slices.IndexFunc(d.st.Workspaces, func(o model.Workspace) bool { return o.ID == w.Parent })
	if j < 0 {
		return
	}
	chat := reportChat(&d.st, d.st.Workspaces[j])
	if chat == "" {
		return
	}
	name := w.Name // the sidebar's title: a chosen name, else the label
	if !w.NameSet {
		name = cmp.Or(w.Label, w.Name)
	}
	r := model.Report{Tab: w.ID, Pane: p.ID, Name: name, PR: d.st.PRs[w.ID].Number, Turn: d.turnCount[p.ID], At: at}
	r.Status, r.Line, r.Body = parseReport(msg)
	if held != "" {
		r.Status, r.Line = model.ReportBlocked, held
	}
	if m := prRef.FindStringSubmatch(msg); r.PR == 0 && m != nil {
		r.PR, _ = strconv.Atoi(cmp.Or(m[1], m[2]))
	}
	old := d.st.Reports[chat]
	if i := slices.IndexFunc(old, func(o model.Report) bool { return o.Key() == r.Key() }); i >= 0 {
		if held == "" {
			return
		}
		old = slices.Delete(slices.Clone(old), i, i+1) // why: the hold can come after the card, once a subagent ends
	}
	if d.st.Reports == nil {
		d.st.Reports = map[string][]model.Report{}
	}
	// Cards are replaced, never changed in place: clients hold the old slice.
	next := append(slices.Clone(old[max(0, len(old)-maxReports+1):]), r)
	d.st.Reports[chat] = next
	for id := range d.st.Reports { // an orchestrator that closed takes its cards along
		if !slices.ContainsFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }) &&
			!slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.Chat == id }) {
			delete(d.st.Reports, id)
		}
	}
}

// reportChat is the chat id of orchestrator tab o: its chat, else its
// first agent pane; "" for none.
func reportChat(st *model.State, o model.Workspace) string {
	if o.Chat != "" {
		return o.Chat
	}
	for _, ap := range st.AgentPanes(o) {
		if model.IsAgent(ap.Pane.Provider) {
			return ap.Pane.ID
		}
	}
	return ""
}
