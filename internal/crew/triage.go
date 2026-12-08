package crew

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// TriageBucket is one of Crew Triage's four groups, in display order.
type TriageBucket uint8

const (
	BucketNeedsYou TriageBucket = iota
	BucketInFlight
	BucketQueued
	BucketLanded
)

// BucketNames name the Triage groups in TriageBucket order.
var BucketNames = [...]string{"Needs you", "In flight", "Queued", "Landed today"}

// TriageGroup is one non-empty Triage group and its items in display order.
type TriageGroup struct {
	Bucket TriageBucket
	Items  []Item
}

// StageLabels name the six stage segments drawn in List view.
var StageLabels = [6]string{"Claimed", "Working", "Pushed", "PR", "CI", "Merged"}

// WorkerStage returns w's stage, inferring it from State and PR when Stage was
// not filled by fleet.Build.
func WorkerStage(w *Worker) fleet.Stage {
	if w == nil {
		return fleet.StageWorking
	}
	if w.QueuedTask {
		return fleet.StageQueued
	}
	if w.Stage != fleet.StageQueued {
		return w.Stage
	}
	if w.State == model.LaneMerged {
		return fleet.StageMerged
	}
	if w.PR != nil && w.PR.State != model.PRClosed {
		if w.PR.State == model.PRMerged {
			return fleet.StageMerged
		}
		if w.PR.CI() != model.CheckNone || w.State == model.LaneCI {
			return fleet.StageCI
		}
		return fleet.StagePR
	}
	switch w.State {
	case model.LaneCI:
		return fleet.StageCI
	case model.LanePROpen:
		return fleet.StagePR
	case model.LaneIdle:
		if len(w.History) == 0 && w.Activity == nil {
			return fleet.StageClaimed
		}
		return fleet.StageWorking
	default:
		return fleet.StageWorking
	}
}

// StageIndex maps a fleet.Stage to its 0..5 index in StageLabels, or -1 for
// StageQueued.
func StageIndex(st fleet.Stage) int {
	if st < fleet.StageClaimed || st > fleet.StageMerged {
		return -1
	}
	return int(st - fleet.StageClaimed)
}

// WorkerStateDuration returns how long w has been in its current state at now.
func WorkerStateDuration(w *Worker, now time.Time) time.Duration {
	if w == nil || w.QueuedTask || now.IsZero() {
		return 0
	}
	since := w.StateSince
	if since.IsZero() && w.State == model.LaneNeedsYou && w.Activity != nil && !w.Activity.UpdatedAt.IsZero() {
		since = w.Activity.UpdatedAt
	}
	if since.IsZero() && len(w.History) > 0 {
		last := w.History[len(w.History)-1]
		if last.State == w.State && !last.At.IsZero() {
			i := len(w.History) - 1
			for i > 0 && w.History[i-1].State == w.State {
				i--
			}
			since = w.History[i].At
		}
	}
	if since.IsZero() {
		since = w.Since
	}
	if since.IsZero() && w.Activity != nil {
		since = w.Activity.UpdatedAt
	}
	if since.IsZero() {
		since = w.StartedAt
	}
	if since.IsZero() {
		return 0
	}
	return max(0, now.Sub(since))
}

// WorkerElapsed returns how long w has worked (frozen at its terminal event
// once done or merged).
func WorkerElapsed(w *Worker, now time.Time) time.Duration {
	if w == nil || w.QueuedTask {
		return 0
	}
	if w.Elapsed > 0 {
		return w.Elapsed
	}
	start := w.StartedAt
	if start.IsZero() && len(w.History) > 0 {
		start = w.History[0].At
	}
	if start.IsZero() || now.IsZero() {
		return 0
	}
	end := now
	if (w.State == model.LaneMerged || w.State == model.LaneDone) && len(w.History) > 0 {
		if last := w.History[len(w.History)-1].At; !last.IsZero() {
			end = last
		}
	}
	return max(0, end.Sub(start))
}

// IsFinished reports whether w is finished (merged or done without an active
// idle reason that keeps it in flight).
func IsFinished(w *Worker, now time.Time) bool {
	if w == nil || w.QueuedTask {
		return false
	}
	if w.State == model.LaneMerged {
		return true
	}
	return w.State == model.LaneDone && w.Idle == "" && !WorkerSilent(w, now)
}

// TimeboxOver reports whether w exceeded its timebox while still active. A
// finished row (merged or done) is never over timebox so its bar is never red.
func TimeboxOver(w *Worker, now time.Time) bool {
	if w == nil || w.QueuedTask || w.Timebox <= 0 {
		return false
	}
	if w.State == model.LaneMerged || w.State == model.LaneDone {
		return false
	}
	return WorkerElapsed(w, now) > w.Timebox
}

// WorkerSilent reports whether w stopped without a report past
// fleet.SilentAfter before PR, so it joins Needs you.
func WorkerSilent(w *Worker, now time.Time) bool {
	if w == nil || w.QueuedTask {
		return false
	}
	if w.Silent {
		return true
	}
	return w.Idle == fleet.IdleSilent && WorkerStage(w) < fleet.StagePR && WorkerStateDuration(w, now) >= fleet.SilentAfter
}

// NeedsAttention reports whether it belongs in Needs you (asking for input,
// approval, form, or silent past fleet.SilentAfter).
func NeedsAttention(it Item, now time.Time) bool {
	if it.Worker == nil || it.Worker.QueuedTask {
		return false
	}
	return it.State == model.LaneNeedsYou || WorkerSilent(it.Worker, now)
}

// AnyNeedsYou reports whether any item in items needs the user's attention.
func AnyNeedsYou(items []Item, now time.Time) bool {
	return slices.ContainsFunc(items, func(it Item) bool {
		return NeedsAttention(it, now)
	})
}

// BucketOf returns the Triage group that it belongs in at now.
func BucketOf(it Item, now time.Time) TriageBucket {
	if it.Worker != nil {
		w := it.Worker
		switch {
		case w.QueuedTask:
			return BucketQueued
		case NeedsAttention(it, now):
			return BucketNeedsYou
		case IsFinished(w, now):
			return BucketLanded
		default:
			return BucketInFlight
		}
	}
	if it.Subagent != nil && !it.Subagent.Running() && !it.Subagent.Failed {
		return BucketLanded
	}
	return BucketInFlight
}

// TriageGroups groups items into Needs you, In flight, Queued and Landed today,
// leaving out empty groups and sorting each group by urgency.
func TriageGroups(items []Item, now time.Time) []TriageGroup {
	if now.IsZero() {
		now = time.Now()
	}
	var by [len(BucketNames)][]Item
	for _, it := range items {
		b := BucketOf(it, now)
		by[b] = append(by[b], it)
	}
	// Needs you: direct questions/approvals first, then silent workers.
	slices.SortStableFunc(by[BucketNeedsYou], func(a, b Item) int {
		ra, rb := 1, 1
		if a.State == model.LaneNeedsYou {
			ra = 0
		}
		if b.State == model.LaneNeedsYou {
			rb = 0
		}
		return cmp.Or(cmp.Compare(ra, rb), b.Updated.Compare(a.Updated))
	})
	// In flight: failed first, then working, CI, PR open, idle reasons, subagents.
	flightRank := func(it Item) int {
		if it.Subagent != nil {
			if it.Subagent.Failed {
				return 1
			}
			return 8
		}
		w := it.Worker
		switch it.State {
		case model.LaneFailed:
			return 0
		case model.LaneWorking:
			return 2
		case model.LaneCI:
			return 3
		case model.LanePROpen:
			return 4
		}
		if w != nil {
			switch w.Idle {
			case fleet.IdleSilent:
				return 1
			case fleet.IdleReported:
				return 5
			case fleet.IdleUnpushed:
				return 6
			case fleet.IdleShell:
				return 7
			}
		}
		return 7
	}
	slices.SortStableFunc(by[BucketInFlight], func(a, b Item) int {
		return cmp.Or(cmp.Compare(flightRank(a), flightRank(b)), b.Updated.Compare(a.Updated))
	})
	slices.SortStableFunc(by[BucketLanded], func(a, b Item) int {
		return b.Updated.Compare(a.Updated)
	})
	var out []TriageGroup
	for b, xs := range by {
		if len(xs) > 0 {
			out = append(out, TriageGroup{Bucket: TriageBucket(b), Items: xs})
		}
	}
	return out
}

// RoleTitle returns the human-readable role title for a worker (e.g. "Engineer").
func RoleTitle(agent string, face *model.AgentFace) string {
	if face != nil {
		if s := strings.TrimSpace(face.Title); s != "" {
			return s
		}
		if s := strings.TrimSpace(face.Name); s != "" {
			return titleCase(s)
		}
	}
	return titleCase(strings.TrimSpace(agent))
}

func titleCase(s string) string {
	if s == "" {
		return ""
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// ProviderTitle returns the display name of p when no role or model is set.
func ProviderTitle(p model.Provider) string {
	switch p {
	case model.ProviderClaude:
		return "Claude"
	case model.ProviderCodex:
		return "Codex"
	case model.ProviderAntigravity:
		return "Antigravity"
	case model.ProviderGemini:
		return "Gemini"
	case model.ProviderPi:
		return "Pi"
	case model.ProviderOmp:
		return "OMP"
	case model.ProviderOpenCode:
		return "OpenCode"
	case model.ProviderCursor:
		return "Cursor"
	case model.ProviderAmp:
		return "Amp"
	case model.ProviderAider:
		return "Aider"
	default:
		return titleCase(string(p))
	}
}

// RoleModelText formats a worker's role and model words, such as
// "Engineer · Opus high", falling back cleanly when either is absent.
func RoleModelText(role, modelLabel string, prov model.Provider) string {
	role = strings.TrimSpace(role)
	modelLabel = strings.TrimSpace(modelLabel)
	switch {
	case role != "" && modelLabel != "":
		return role + " · " + modelLabel
	case role != "":
		return role
	case modelLabel != "":
		return modelLabel
	default:
		return ProviderTitle(prov)
	}
}

// formatStateMins formats a state duration for inline state labels ("1m", "22m",
// "1h 12m"), clamping sub-minute non-zero durations to "<1m" or "0m" only when
// zero.
func formatStateDur(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < time.Minute {
		return FormatDuration(d)
	}
	mins := int(d / time.Minute)
	if mins < 60 {
		return strconv.Itoa(mins) + "m"
	}
	hrs := mins / 60
	rem := mins % 60
	if rem == 0 {
		return strconv.Itoa(hrs) + "h"
	}
	return fmt.Sprintf("%dh %dm", hrs, rem)
}

// IdleReasonText formats the human reason why a worker stopped:
//   - IdleReported: "reported 1m: Picker drawn, keys next"
//   - IdleSilent:   "stopped 3m, no report"
//   - IdleUnpushed: "done 4m, not pushed"
//   - IdleShell:    "background shell 2m"
func IdleReasonText(kind fleet.IdleKind, reportLine string, dur time.Duration) string {
	d := formatStateDur(dur)
	withDur := func(prefix string) string {
		if d == "" {
			return prefix
		}
		return prefix + " " + d
	}
	switch kind {
	case fleet.IdleReported:
		head := withDur("reported")
		if line := firstLine(reportLine); line != "" {
			return head + ": " + line
		}
		return head
	case fleet.IdleSilent:
		return withDur("stopped") + ", no report"
	case fleet.IdleUnpushed:
		return withDur("done") + ", not pushed"
	case fleet.IdleShell:
		return withDur("background shell")
	default:
		return withDur("idle")
	}
}

// StateSummary returns the concise state, time and reason text for w at now,
// shared by desktop Crew (Triage and List) and the phone Crew sheet.
func StateSummary(w *Worker, now time.Time) string {
	if w == nil {
		return ""
	}
	if w.QueuedTask {
		if w.WaitsFor != "" {
			return "after " + w.WaitsFor
		}
		return "queued"
	}
	dur := WorkerStateDuration(w, now)
	d := formatStateDur(dur)
	withDur := func(word string) string {
		if d == "" {
			return word
		}
		return word + " " + d
	}
	prNum := ""
	if w.PR != nil && w.PR.Number > 0 {
		prNum = fmt.Sprintf("#%d", w.PR.Number)
	}
	if w.State == model.LaneNeedsYou {
		return withDur("asks")
	}
	if WorkerSilent(w, now) {
		return IdleReasonText(fleet.IdleSilent, "", dur)
	}
	if w.State == model.LaneFailed {
		failed := w.FailedChecks
		if len(failed) == 0 && w.PR != nil {
			failed = w.PR.Failed()
		}
		if len(failed) > 0 {
			s := failed[0]
			if len(failed) > 1 {
				s += " +" + strconv.Itoa(len(failed)-1)
			}
			s += " failed"
			if prNum != "" {
				return s + " · " + prNum
			}
			return s
		}
		if w.PR != nil && w.PR.CI() == model.CheckFail {
			if prNum != "" {
				return "CI failed · " + prNum
			}
			return "CI failed"
		}
		return withDur("failed")
	}
	if (w.State == model.LaneIdle || w.State == model.LaneDone) && w.Idle != "" {
		return IdleReasonText(w.Idle, w.ReportLine, dur)
	}
	switch w.State {
	case model.LaneWorking:
		return withDur("working")
	case model.LaneCI:
		head := withDur("CI running")
		if w.PR != nil {
			pass, total := prCheckCounts(w.PR)
			if total > 0 {
				head += fmt.Sprintf(" · %d of %d checks", pass, total)
			}
		}
		if prNum != "" {
			head += " · " + prNum
		}
		return head
	case model.LanePROpen:
		head := withDur("PR open")
		if w.PR != nil && w.PR.CI() == model.CheckPass {
			head = "green"
		}
		if prNum != "" {
			return head + " · " + prNum
		}
		return head
	case model.LaneMerged:
		if prNum != "" {
			return "merged " + prNum
		}
		return "merged"
	case model.LaneDone:
		if prNum != "" {
			return "done " + prNum
		}
		return withDur("done")
	default:
		return withDur("idle")
	}
}

func prCheckCounts(pr *model.PR) (pass, total int) {
	if pr == nil {
		return 0, 0
	}
	for _, c := range pr.Checks {
		if c.State == model.CheckSkip {
			continue
		}
		total++
		if c.State == model.CheckPass {
			pass++
		}
	}
	return pass, total
}

// FormatTimebox formats elapsed / timebox concisely, such as "31m / 45m".
func FormatTimebox(elapsed, box time.Duration) string {
	if box <= 0 {
		return ""
	}
	fmtOne := func(d time.Duration) string {
		if d < time.Minute {
			return FormatDuration(d)
		}
		mins := int(d / time.Minute)
		if mins < 60 {
			return strconv.Itoa(mins) + "m"
		}
		hrs := mins / 60
		rem := mins % 60
		if rem == 0 {
			return strconv.Itoa(hrs) + "h"
		}
		return fmt.Sprintf("%dh %dm", hrs, rem)
	}
	return fmtOne(max(0, elapsed)) + " / " + fmtOne(box)
}

// StageTooltip returns the hover label for stage segment idx (0..5) of w.
func StageTooltip(w *Worker, idx int, now time.Time) string {
	if idx < 0 || idx >= len(StageLabels) {
		return ""
	}
	name := StageLabels[idx]
	if w == nil || w.QueuedTask {
		return name + " · queued"
	}
	st := WorkerStage(w)
	cur := StageIndex(st)
	switch {
	case st == fleet.StageMerged || idx < cur:
		if idx == 5 && w.PR != nil && w.PR.Number > 0 {
			return fmt.Sprintf("%s · #%d", name, w.PR.Number)
		}
		return name + " · passed"
	case idx == cur:
		detail := StateSummary(w, now)
		if detail != "" {
			return name + " · " + detail
		}
		return name + " · current"
	default:
		return name + " · upcoming"
	}
}

// LandedSummary formats the single folded line for Landed today, such as
// "2 landed today: #709, #707".
func LandedSummary(items []Item) string {
	n := len(items)
	if n == 0 {
		return ""
	}
	var refs []string
	for _, it := range items {
		if len(refs) == 3 {
			break
		}
		switch {
		case it.Worker != nil && it.Worker.PR != nil && it.Worker.PR.Number > 0:
			refs = append(refs, fmt.Sprintf("#%d", it.Worker.PR.Number))
		case it.Worker != nil && it.Worker.Ticket != "":
			refs = append(refs, it.Worker.Ticket)
		case it.Name != "":
			refs = append(refs, it.Name)
		}
	}
	head := fmt.Sprintf("%d landed today", n)
	if len(refs) == 0 {
		return head
	}
	tail := strings.Join(refs, ", ")
	if n > len(refs) {
		tail += ", …"
	}
	return head + ": " + tail
}
