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
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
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

func workerStateSince(w *Worker) time.Time {
	if w == nil {
		return time.Time{}
	}
	if w.State == model.LaneMerged && w.PR != nil && !w.PR.MergedAt.IsZero() {
		return w.PR.MergedAt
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
	return since
}

// WorkerStateDuration returns how long w has been in its current state at now.
func WorkerStateDuration(w *Worker, now time.Time) time.Duration {
	if w == nil || now.IsZero() {
		return 0
	}
	since := workerStateSince(w)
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
	return w.State == model.LaneDone && (w.Idle == "" || saidDone(w)) && !WorkerSilent(w, now)
}

// saidDone reports whether w's last turn ended with DONE and a report, and
// left nothing to push.
func saidDone(w *Worker) bool {
	return w.State == model.LaneDone && w.Idle == fleet.IdleReported && w.Activity != nil && w.Activity.ReportStatus == model.ReportDone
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
// silentDeadline returns when an idle-silent worker before PR crosses
// fleet.SilentAfter, or zero when it is not eligible for silence escalation.
func silentDeadline(w *Worker) time.Time {
	if w == nil || w.QueuedTask || w.Idle != fleet.IdleSilent || WorkerStage(w) >= fleet.StagePR {
		return time.Time{}
	}
	since := workerStateSince(w)
	if since.IsZero() {
		return time.Time{}
	}
	return since.Add(fleet.SilentAfter)
}

// WorkerSilent reports whether w is already silent or has sat idle past
// fleet.SilentAfter before PR, so it joins Needs you.
func WorkerSilent(w *Worker, now time.Time) bool {
	if w == nil || w.QueuedTask {
		return false
	}
	if w.Silent {
		return true
	}
	at := silentDeadline(w)
	return !at.IsZero() && !now.Before(at)
}

// workerSilentAt returns when an idle-silent worker crosses fleet.SilentAfter,
// or zero when it is not waiting on that threshold at now.
func workerSilentAt(w *Worker, now time.Time) time.Time {
	if w == nil || w.Silent {
		return time.Time{}
	}
	at := silentDeadline(w)
	if at.IsZero() || !at.After(now) {
		return time.Time{}
	}
	return at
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

// LandedAt returns when a finished item landed (merged or done), or zero when
// no timestamp is recorded.
func LandedAt(it Item) time.Time {
	if it.Worker != nil {
		w := it.Worker
		if w.PR != nil && w.PR.State == model.PRMerged && !w.PR.MergedAt.IsZero() {
			return w.PR.MergedAt
		}
		for i := len(w.History) - 1; i >= 0; i-- {
			if w.History[i].State == w.State && !w.History[i].At.IsZero() {
				return w.History[i].At
			}
		}
		return w.StateSince
	}
	if it.Subagent != nil {
		return it.Subagent.End
	}
	return time.Time{}
}

// LandedToday reports whether it landed on now's local calendar date.
func LandedToday(it Item, now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	at := LandedAt(it)
	if at.IsZero() {
		return false
	}
	return sameDay(at, now)
}

// sameDay reports whether a and b are on one local calendar date.
func sameDay(a, b time.Time) bool {
	y1, m1, d1 := a.Local().Date()
	y2, m2, d2 := b.Local().Date()
	return y1 == y2 && m1 == m2 && d1 == d2
}

// TriageGroups groups items into Needs you, In flight, Queued and Landed today,
// leaving out empty groups and sorting each group by urgency. Finished items
// that landed before today (in local time) are excluded from Landed today.
func TriageGroups(items []Item, now time.Time) []TriageGroup {
	if now.IsZero() {
		now = time.Now()
	}
	var by [len(BucketNames)][]Item
	for _, it := range items {
		b := BucketOf(it, now)
		if b == BucketLanded && !LandedToday(it, now) {
			continue
		}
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

// RosterModelName expands a shipped roster model ID (such as "neon" or "sol")
// to its display label for Crew rows, leaving other model IDs unchanged.
func RosterModelName(id string) string {
	if m, ok := roster.ModelByID(strings.ToLower(strings.TrimSpace(id))); ok && m.Label != "" {
		return m.Label
	}
	return id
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

func formatTruncDuration(d time.Duration) string {
	d = max(0, d)
	if d >= time.Minute {
		d = d.Truncate(time.Minute)
	}
	return FormatDuration(d)
}

// formatStateDur formats a positive state duration for inline state labels
// ("45s", "1m", "22m", "1h 12m", "2d 4h"), truncating sub-minute remainders
// so a duration under a threshold does not round up past it.
func formatStateDur(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return formatTruncDuration(d)
}

func withDurSuffix(word, d string) string {
	if d == "" {
		return word
	}
	return word + " " + d
}

// IdleReasonText formats the human reason why a worker stopped:
//   - IdleReported: "reported 1m: Picker drawn, keys next"
//   - IdleSilent:   "stopped 3m, no report"
//   - IdleUnpushed: "done 4m, not pushed"
//   - IdleShell:    "background shell 2m"
func IdleReasonText(kind fleet.IdleKind, reportLine string, dur time.Duration) string {
	d := formatStateDur(dur)
	switch kind {
	case fleet.IdleReported:
		head := withDurSuffix("reported", d)
		if line := firstLine(reportLine); line != "" {
			return head + ": " + line
		}
		return head
	case fleet.IdleSilent:
		return withDurSuffix("stopped", d) + ", no report"
	case fleet.IdleUnpushed:
		return withDurSuffix("done", d) + ", not pushed"
	case fleet.IdleShell:
		return withDurSuffix("background shell", d)
	default:
		return withDurSuffix("idle", d)
	}
}

// StateSummary returns the concise state, time and reason text for w at now,
// shared by desktop Crew (Triage and List) and the phone Crew sheet.
func StateSummary(w *Worker, now time.Time) string {
	lead, tail := StateSummaryParts(w, now)
	if tail == "" {
		return lead
	}
	return lead + " " + tail
}

// StateSummaryParts splits a state summary when a variable-length prefix (such
// as a failed check name) should truncate separately from its status, duration
// and PR tail so time in state stays visible on narrow rows.
func StateSummaryParts(w *Worker, now time.Time) (lead, tail string) {
	if w == nil {
		return "", ""
	}
	dur := WorkerStateDuration(w, now)
	d := formatStateDur(dur)
	if w.QueuedTask {
		if w.Ended != "" {
			return w.Ended + ", " + withDurSuffix("tab closed", d), ""
		}
		if w.WaitsFor != "" {
			if d != "" {
				return "after " + w.WaitsFor + " · " + d, ""
			}
			return "after " + w.WaitsFor, ""
		}
		return withDurSuffix("queued", d), ""
	}
	prNum := ""
	if w.PR != nil && w.PR.Number > 0 {
		prNum = fmt.Sprintf("#%d", w.PR.Number)
	}
	if w.State == model.LaneNeedsYou {
		return withDurSuffix("asks", d), ""
	}
	if WorkerSilent(w, now) {
		return IdleReasonText(fleet.IdleSilent, "", dur), ""
	}
	if w.State == model.LaneFailed {
		raw := w.FailedChecks
		if len(raw) == 0 && w.PR != nil {
			raw = w.PR.Failed()
		}
		var failed []string
		for _, name := range raw {
			if name = strings.TrimSpace(name); name != "" {
				failed = append(failed, name)
			}
		}
		if len(failed) > 0 {
			suffix := "failed"
			if len(failed) > 1 {
				suffix = "+" + strconv.Itoa(len(failed)-1) + " failed"
			}
			suffix = withDurSuffix(suffix, d)
			if prNum != "" {
				suffix += " · " + prNum
			}
			return failed[0], suffix
		}
		if w.PR != nil && w.PR.CI() == model.CheckFail {
			s := withDurSuffix("CI failed", d)
			if prNum != "" {
				return s + " · " + prNum, ""
			}
			return s, ""
		}
		return withDurSuffix("failed", d), ""
	}
	if (w.State == model.LaneIdle || w.State == model.LaneDone) && w.Idle != "" && !saidDone(w) {
		return IdleReasonText(w.Idle, w.ReportLine, dur), ""
	}
	withPR := func(word string) string {
		head := withDurSuffix(word, d)
		if prNum == "" {
			return head
		}
		if d != "" {
			return head + " · " + prNum
		}
		return word + " " + prNum
	}
	switch w.State {
	case model.LaneWorking:
		return withDurSuffix("working", d), ""
	case model.LaneCI:
		head := withDurSuffix("CI running", d)
		if w.PR != nil {
			pass, total := prCheckCounts(w.PR)
			if total > 0 {
				head += fmt.Sprintf(" · %d of %d checks", pass, total)
			}
		}
		if prNum != "" {
			head += " · " + prNum
		}
		return head, ""
	case model.LanePROpen:
		head := withDurSuffix("PR open", d)
		if w.PR != nil && w.PR.CI() == model.CheckPass {
			head = withDurSuffix("green", d)
		}
		if prNum != "" {
			return head + " · " + prNum, ""
		}
		return head, ""
	case model.LaneMerged:
		return withPR("merged"), ""
	case model.LaneDone:
		return withPR("done"), ""
	default:
		return withDurSuffix("idle", d), ""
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
	return formatTruncDuration(elapsed) + " / " + formatTruncDuration(box)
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

// QueuedSummary formats the single folded line for Queued, such as
// "15 waiting to start, 1 stopped early".
func QueuedSummary(items []Item) string {
	stopped := 0
	for _, it := range items {
		if it.Worker != nil && it.Worker.Ended != "" {
			stopped++
		}
	}
	var parts []string
	if n := len(items) - stopped; n > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting to start", n))
	}
	if stopped > 0 {
		parts = append(parts, fmt.Sprintf("%d stopped early", stopped))
	}
	return strings.Join(parts, ", ")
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

// RoleOfLane returns the active named agent role for l, preferring an active
// stage over the lane's initial agent.
func RoleOfLane(l *fleet.Lane) string {
	if l == nil {
		return ""
	}
	if l.CurrentStage != "" && l.CurrentStage != "done" {
		return l.CurrentStage
	}
	return l.Agent
}

// FaceOfLane returns the face matching RoleOfLane(l), preferring the active
// stage's face over the lane's initial agent face.
func FaceOfLane(l *fleet.Lane) *model.AgentFace {
	if l == nil {
		return nil
	}
	if l.CurrentStage != "" && l.CurrentStage != "done" && l.StageIndex >= 0 && l.StageIndex < len(l.Stages) {
		if f := l.Stages[l.StageIndex].Face; f != nil {
			return f
		}
	}
	return l.Face
}

// ApplyFleetLane overlays l's Fleet metadata onto w when present, shared by
// desktop Crew and the daemon's phone Crew builder.
func ApplyFleetLane(w *Worker, l *fleet.Lane) { projectFleetLane(w, l, true) }

// FillFromFleetLane fills only missing metadata on w from l, used on the phone
// when talking to an older daemon that omitted Crew metadata fields.
func FillFromFleetLane(w *Worker, l *fleet.Lane) { projectFleetLane(w, l, false) }

func projectFleetLane(w *Worker, l *fleet.Lane, overwrite bool) {
	if w == nil || l == nil {
		return
	}
	pickStr := func(dst *string, src string) {
		if src != "" && (overwrite || *dst == "") {
			*dst = src
		}
	}
	pickStr(&w.Title, l.Title)
	pickStr(&w.Ticket, l.Ticket)
	pickStr(&w.Agent, RoleOfLane(l))
	if face := FaceOfLane(l); face != nil && (overwrite || w.Face == nil) {
		w.Face = face
	}
	if l.Driver.Provider != "" && (overwrite || w.Provider == "") {
		w.Provider = l.Driver.Provider
	}
	pickStr(&w.Model, l.Driver.Model)
	pickStr(&w.Effort, l.Driver.Effort)
	pickStr(&w.Driver, l.Driver.Preset)
	if l.Stage != fleet.StageQueued && (overwrite || w.Stage == fleet.StageQueued) {
		w.Stage = l.Stage
	}
	if l.Timebox > 0 && (overwrite || w.Timebox == 0) {
		w.Timebox = l.Timebox
	}
	if l.Elapsed > 0 && (overwrite || w.Elapsed == 0) {
		w.Elapsed = l.Elapsed
	}
	if !l.StateSince.IsZero() && (overwrite || w.StateSince.IsZero()) {
		w.StateSince = l.StateSince
	}
	if overwrite {
		w.Idle = l.Idle
		w.ReportLine = l.ReportLine
		w.Silent = l.Silent
		w.Additions, w.Deletions = l.Additions, l.Deletions
	} else {
		if w.Idle == "" {
			w.Idle = l.Idle
		}
		if w.ReportLine == "" {
			w.ReportLine = l.ReportLine
		}
		w.Silent = w.Silent || l.Silent
		if w.Additions == 0 && w.Deletions == 0 {
			w.Additions, w.Deletions = l.Additions, l.Deletions
		}
	}
	if len(l.FailedChecks) > 0 && (overwrite || len(w.FailedChecks) == 0) {
		w.FailedChecks = slices.Clone(l.FailedChecks)
	}
}

// QueuedWorker projects a queued Fleet lane into a Crew worker row.
func QueuedWorker(l *fleet.Lane) Worker {
	var waits string
	if len(l.WaitsFor) > 0 {
		waits = cmp.Or(l.WaitsFor[0].Ticket, l.WaitsFor[0].Task)
	}
	return Worker{
		Worker: model.Worker{
			ID:    l.ID,
			Name:  cmp.Or(l.Title, l.Ticket, l.Task),
			Group: model.WorkDone,
		},
		Title:      l.Title,
		Ticket:     l.Ticket,
		Agent:      RoleOfLane(l),
		Face:       l.Face,
		Provider:   l.Driver.Provider,
		Model:      l.Driver.Model,
		Effort:     l.Driver.Effort,
		Driver:     l.Driver.Preset,
		Stage:      fleet.StageQueued,
		StateSince: l.StateSince,
		QueuedTask: true,
		WaitsFor:   waits,
	}
}

// SubagentStatus formats a subagent's concise state and time in state.
func SubagentStatus(s *flow.Subagent, now time.Time) (text string, state model.LaneState, ticking bool) {
	if s == nil {
		return "", model.LaneIdle, false
	}
	if s.Running() {
		if !s.Start.IsZero() && !now.IsZero() {
			return "working " + FormatDuration(max(0, now.Sub(s.Start))), model.LaneWorking, true
		}
		return "working", model.LaneWorking, true
	}
	var dur string
	if !s.End.IsZero() && !now.IsZero() {
		dur = formatStateDur(max(0, now.Sub(s.End)))
	}
	word := "done"
	state = model.LaneDone
	if s.Failed {
		word = "failed"
		state = model.LaneFailed
	}
	if dur != "" {
		return word + " " + dur, state, false
	}
	return word, state, false
}
