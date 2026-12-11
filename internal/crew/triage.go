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

// workerSilentAt returns when an idle-silent worker crosses fleet.SilentAfter,
// or zero when it is not waiting on that threshold at now.
func workerSilentAt(w *Worker, now time.Time) time.Time {
	if w == nil || w.QueuedTask || w.Silent || w.Idle != fleet.IdleSilent || WorkerStage(w) >= fleet.StagePR {
		return time.Time{}
	}
	since := workerStateSince(w)
	if since.IsZero() {
		return time.Time{}
	}
	at := since.Add(fleet.SilentAfter)
	if !at.After(now) {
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
		for i := len(w.History) - 1; i >= 0; i-- {
			if w.History[i].State == w.State && !w.History[i].At.IsZero() {
				return w.History[i].At
			}
		}
		if !w.StateSince.IsZero() {
			return w.StateSince
		}
		if !w.Since.IsZero() {
			return w.Since
		}
		if !it.Updated.IsZero() {
			return it.Updated
		}
		return w.StartedAt
	}
	if it.Subagent != nil && !it.Subagent.End.IsZero() {
		return it.Subagent.End
	}
	return it.Updated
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
	y1, m1, d1 := at.Local().Date()
	y2, m2, d2 := now.Local().Date()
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
	dur := WorkerStateDuration(w, now)
	d := formatStateDur(dur)
	withDur := func(word string) string {
		if d == "" {
			return word
		}
		return word + " " + d
	}
	if w.QueuedTask {
		if w.WaitsFor != "" {
			if d != "" {
				return "after " + w.WaitsFor + " · " + d
			}
			return "after " + w.WaitsFor
		}
		return withDur("queued")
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
			s := failed[0]
			if len(failed) > 1 {
				s += " +" + strconv.Itoa(len(failed)-1)
			}
			s = withDur(s + " failed")
			if prNum != "" {
				return s + " · " + prNum
			}
			return s
		}
		if w.PR != nil && w.PR.CI() == model.CheckFail {
			s := withDur("CI failed")
			if prNum != "" {
				return s + " · " + prNum
			}
			return s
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
			head = withDur("green")
		}
		if prNum != "" {
			return head + " · " + prNum
		}
		return head
	case model.LaneMerged:
		head := withDur("merged")
		if prNum != "" {
			if d != "" {
				return head + " · " + prNum
			}
			return "merged " + prNum
		}
		return head
	case model.LaneDone:
		head := withDur("done")
		if prNum != "" {
			if d != "" {
				return head + " · " + prNum
			}
			return "done " + prNum
		}
		return head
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
func ApplyFleetLane(w *Worker, l *fleet.Lane) {
	if w == nil || l == nil {
		return
	}
	if l.Title != "" {
		w.Title = l.Title
	}
	if l.Ticket != "" {
		w.Ticket = l.Ticket
	}
	if role := RoleOfLane(l); role != "" {
		w.Agent = role
	}
	if face := FaceOfLane(l); face != nil {
		w.Face = face
	}
	w.Provider = cmp.Or(l.Driver.Provider, w.Provider)
	w.Model = cmp.Or(l.Driver.Model, w.Model)
	w.Effort = cmp.Or(l.Driver.Effort, w.Effort)
	w.Driver = cmp.Or(l.Driver.Preset, w.Driver)
	if l.Stage != fleet.StageQueued {
		w.Stage = l.Stage
	}
	if l.Timebox > 0 {
		w.Timebox = l.Timebox
	}
	if l.Elapsed > 0 {
		w.Elapsed = l.Elapsed
	}
	if !l.StateSince.IsZero() {
		w.StateSince = l.StateSince
	}
	w.Idle = l.Idle
	w.ReportLine = l.ReportLine
	w.Silent = l.Silent
	if len(l.FailedChecks) > 0 {
		w.FailedChecks = slices.Clone(l.FailedChecks)
	}
	w.Additions, w.Deletions = l.Additions, l.Deletions
}

// FillFromFleetLane fills only missing metadata on w from l, used on the phone
// when talking to an older daemon that omitted Crew metadata fields.
func FillFromFleetLane(w *Worker, l *fleet.Lane) {
	if w == nil || l == nil {
		return
	}
	w.Title = cmp.Or(w.Title, l.Title)
	w.Ticket = cmp.Or(w.Ticket, l.Ticket)
	w.Agent = cmp.Or(w.Agent, RoleOfLane(l))
	if w.Face == nil {
		w.Face = FaceOfLane(l)
	}
	w.Provider = cmp.Or(w.Provider, l.Driver.Provider)
	w.Model = cmp.Or(w.Model, l.Driver.Model)
	w.Effort = cmp.Or(w.Effort, l.Driver.Effort)
	w.Driver = cmp.Or(w.Driver, l.Driver.Preset)
	if w.Stage == fleet.StageQueued && l.Stage != fleet.StageQueued {
		w.Stage = l.Stage
	}
	if w.Timebox == 0 {
		w.Timebox = l.Timebox
	}
	if w.Elapsed == 0 {
		w.Elapsed = l.Elapsed
	}
	if w.StateSince.IsZero() {
		w.StateSince = l.StateSince
	}
	if w.Idle == "" {
		w.Idle = l.Idle
	}
	if w.ReportLine == "" {
		w.ReportLine = l.ReportLine
	}
	w.Silent = w.Silent || l.Silent
	if len(w.FailedChecks) == 0 && len(l.FailedChecks) > 0 {
		w.FailedChecks = slices.Clone(l.FailedChecks)
	}
	if w.Additions == 0 && w.Deletions == 0 {
		w.Additions, w.Deletions = l.Additions, l.Deletions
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
