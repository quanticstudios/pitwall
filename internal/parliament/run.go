// Package parliament runs a parliament on model.Parliament without I/O: which
// job runs next and in which seat, what its packet holds, what its reply may
// claim, and when the run is over. The daemon starts each queued job as a
// fresh read-only agent session and hands its reply back.
//
// The rules are pitwall's, never a model's: a reply cannot add a call, a
// source or a verdict its packet does not allow.
package parliament

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
)

// Times a run keeps to. An agent that reads code takes minutes a turn.
const (
	jobTime     = 12 * time.Minute
	speakerTime = 8 * time.Minute // kept free for the Speaker
	leastTime   = 2 * time.Minute // no job starts with less
)

// runTime is how long a run of each depth may take.
var runTime = map[string]time.Duration{"quick": 20 * time.Minute, "standard": 40 * time.Minute, "deep": time.Hour}

// Bounds on an opening. A longer one is refused, not cut.
const maxClaims, maxObjections = 12, 6

// Host is what the controller asks of the daemon.
type Host struct {
	Now time.Time
	// Cite reads "<path>:<first>-<last>" in the tab's folder.
	Cite func(ref string) (model.Evidence, error)
	// Check runs an authorized check of a hard criterion on a proposal, ok
	// false when there is none. nil for none but the built-in text checks.
	Check func(p model.Proposal, c model.Criterion) (e model.Evidence, ok bool)
	// Waiting reports whether the agent in pane waits for the user.
	Waiting func(pane string) bool
	// Alive reports whether pane still runs, for Resume; nil for none does.
	Alive func(pane string) bool
}

type engine struct {
	*model.Parliament
	h Host
}

// Options are what New starts a run from.
type Options struct {
	ID, Question, Depth, MinDepth string
	Notes, Required               []string
	Pins                          map[string]string
	Seats                         []model.ParliamentSeat
	TimeLimit                     time.Duration // 0 for the depth's
	Prior                         *model.ParliamentPrior
	Seed                          uint64
}

// Error is why no run can start or go on, with a code a caller can match.
type Error struct{ Code, Why string }

func (e *Error) Error() string { return e.Why }

// Canonical is the name presets on one model share: the roster's ID when it
// knows the model, else the model as written.
func Canonical(p model.Provider, name string) string {
	family := fleet.ProviderFamily(p)
	if id := fleet.MatchModelID(family, name); id != "" {
		return id
	}
	return cmp.Or(strings.ToLower(strings.TrimSpace(name)), string(p)+" default")
}

// New is a run ready for Begin, or why there can be none.
func New(o Options, now time.Time) (*model.Parliament, error) {
	depth := cmp.Or(o.Depth, "auto")
	if depth != "auto" && !slices.Contains(depths, depth) {
		return nil, &Error{"invalid", fmt.Sprintf("depth is auto, quick, standard or deep, not %q", depth)}
	}
	for _, r := range o.Required {
		if !model.IsOpening(r) {
			return nil, &Error{"invalid", fmt.Sprintf("%q is no opening role; the roles are %s", r, strings.Join(model.OpeningRoles, ", "))}
		}
	}
	models := map[string]bool{}
	for _, s := range o.Seats {
		models[s.Model] = true
	}
	for role, seat := range o.Pins {
		if schemaOf(role) == "Submission" && !model.IsOpening(role) {
			return nil, &Error{"invalid", fmt.Sprintf("no role %q to pin", role)}
		}
		if !slices.ContainsFunc(o.Seats, func(s model.ParliamentSeat) bool { return s.Name == seat }) {
			return nil, &Error{"pin_conflict", fmt.Sprintf("%s is pinned to %s, which cannot start; unpin it or free that seat", model.ParliamentRole(role), seat)}
		}
	}
	if len(models) < 2 {
		return nil, &Error{"insufficient_capacity", "a parliament needs seats on two different models that can start"}
	}
	p := &model.Parliament{ID: o.ID, State: model.ParlReceived, Question: o.Question, Notes: o.Notes, Prior: o.Prior, Prompts: PromptVersion,
		Depth: depth, MinDepth: o.MinDepth, Required: o.Required, Pins: o.Pins, Seed: o.Seed, Seats: o.Seats, Started: now, FixedTime: o.TimeLimit > 0}
	longest := depth
	if depth == "auto" || o.MinDepth == "deep" {
		longest = "deep"
	}
	p.CallCap, p.Deadline = limits[longest].calls, now.Add(cmp.Or(o.TimeLimit, runTime[longest]))
	e := engine{p, Host{Now: now}}
	e.event("run.created", "")
	e.mint(model.Evidence{Kind: "user", Origin: "request", SourceGroup: "request", Locator: "request", Excerpt: o.Question, Result: "observed", Shared: true})
	for _, n := range o.Notes {
		e.mint(model.Evidence{Kind: "artifact", Origin: "context", SourceGroup: n, Locator: n, Excerpt: "Picked by the user; read it in the folder.", Result: "observed", Shared: true})
	}
	if o.Prior != nil {
		for _, ev := range o.Prior.Evidence {
			ev.ID, ev.Shared = "", true
			e.mint(ev)
		}
	}
	if len(models) == 2 {
		e.limit("Only two different models could start, so some roles share one.")
	}
	return p, nil
}

// Begin queues the first job.
func Begin(p *model.Parliament, h Host) { engine{p, h}.drive() }

// Started records that job id runs in pane.
func Started(p *model.Parliament, id, pane string, now time.Time) {
	e := engine{p, Host{Now: now}}
	if j := p.Job(id); j != nil && j.State == model.JobQueued {
		j.State, j.Pane, j.Started = model.JobRunning, pane, now
		e.event(jobEvent(j.Role)+".started", model.ParliamentRole(j.Role))
	}
}

// Done takes job id's reply; ran is the model its session reported, "" when
// it reported none. A reply of a job that is not running is stale.
func Done(p *model.Parliament, id, reply, ran string, h Host) {
	e := engine{p, h}
	j := p.Job(id)
	if j == nil || j.State != model.JobRunning {
		return
	}
	if s := e.seat(j.Seat); s != nil && ran != "" {
		j.Model = Canonical(s.Provider, ran)
	}
	e.done(j, reply)
	e.drive()
}

// Failed ends job id without a reply. down says its seat takes no more jobs:
// it could not start, or its provider refuses it work.
func Failed(p *model.Parliament, id, why string, down bool, h Host) {
	e := engine{p, h}
	j := p.Job(id)
	if j == nil || !j.Busy() {
		return
	}
	if s := e.seat(j.Seat); down && s != nil && s.Down == "" {
		s.Down = why
		e.limit(s.Name + " dropped out: " + why)
	}
	e.failed(j, why)
	e.drive()
}

// Cancel ends the run at the user's word.
func Cancel(p *model.Parliament, h Host) {
	if !p.State.Over() {
		engine{p, h}.end(model.ParlCancelled, "run.cancelled", "stopped by the user")
	}
}

// Tick ends jobs that are over their time and, near the deadline, the
// optional ones that would cost the Speaker its turn.
func Tick(p *model.Parliament, h Host) {
	e := engine{p, h}
	if p.State.Over() {
		return
	}
	for i := range p.Jobs {
		j := &p.Jobs[i]
		if j.State != model.JobRunning || h.Now.Before(j.Due) {
			continue
		}
		if most := e.latest(j.Role); h.Waiting != nil && h.Waiting(j.Pane) && h.Now.Before(most) {
			j.Due = earlier(h.Now.Add(jobTime), most) // why: the time it waits on the user is not the agent's
			continue
		}
		id := j.ID
		e.failed(j, "it took too long")
		_ = id
	}
	e.drive()
}

// Wake is when Tick next has something to do, zero when never.
func Wake(p *model.Parliament) time.Time {
	var at time.Time
	for _, j := range p.Jobs {
		if j.State == model.JobRunning && (at.IsZero() || j.Due.Before(at)) {
			at = j.Due
		}
	}
	return at
}

// Resume goes on with a run a daemon restart cut off. The turns that ran are
// lost and stay counted; finished jobs are not run again.
func Resume(p *model.Parliament, h Host) {
	e := engine{p, h}
	if p.State.Over() {
		return
	}
	e.event("run.resumed", "")
	for i := range len(p.Jobs) {
		j := &p.Jobs[i]
		if j.State != model.JobRunning || h.Alive != nil && h.Alive(j.Pane) {
			continue
		}
		j.State, j.Pane, j.Why, j.Ended = model.JobFailed, "", "the pitwall daemon restarted", h.Now
		again := *j
		if e.afford(1) && e.time(j.Role) {
			n := e.dispatch(again.Role, again.Seat)
			n.Attempt, n.Round, n.Issue, n.For, n.Labels = again.Attempt+1, again.Round, again.Issue, again.For, again.Labels
		}
	}
	e.drive()
}

// drive moves the run on until a job is under way or it is over. Every stage
// is a barrier: nothing reads a reply before all of its stage have ended.
func (e engine) drive() {
	for !e.State.Over() && !slices.ContainsFunc(e.Jobs, model.ParliamentJob.Busy) {
		switch e.State {
		case model.ParlReceived:
			e.classify()
		case model.ParlClassified, model.ParlPlanned:
			e.plan()
		case model.ParlOpening:
			e.seal()
		case model.ParlDocket:
			e.docket()
		case model.ParlChecking:
			e.debate()
		case model.ParlDebating:
			e.closeRound()
		case model.ParlJudging:
			e.speak()
		case model.ParlValidating:
			e.validate()
		}
	}
}

func (e engine) end(s model.ParliamentState, kind, note string) {
	for i := range e.Jobs {
		if j := &e.Jobs[i]; j.Busy() || j.State == model.JobRepairing {
			j.State, j.Ended = model.JobCancelled, e.h.Now
		}
	}
	e.State = s
	e.event(kind, note)
}

func (e engine) fail(code, why string) {
	e.FailCode, e.FailWhy = code, why
	e.end(model.ParlFailed, "run.failed", code)
}

func (e engine) event(kind, note string) {
	e.Events = append(e.Events, model.ParliamentEvent{Seq: len(e.Events) + 1, At: e.h.Now, Kind: kind, Stage: e.State, Note: note})
}

// limit records something the reader of the ruling must know.
func (e engine) limit(s string) {
	if !slices.Contains(e.Limits, s) {
		e.Limits = append(e.Limits, s)
	}
}

func (e engine) seat(name string) *model.ParliamentSeat {
	i := slices.IndexFunc(e.Seats, func(s model.ParliamentSeat) bool { return s.Name == name })
	if i < 0 {
		return nil
	}
	return &e.Seats[i]
}

// last is the newest job of role, nil for none.
func (e engine) last(role string) *model.ParliamentJob {
	for i := len(e.Jobs) - 1; i >= 0; i-- {
		if e.Jobs[i].Role == role {
			return &e.Jobs[i]
		}
	}
	return nil
}

// --- the budget: a call is one agent turn, counted when it is queued ---

// owed is how many mandatory calls are still to come.
func (e engine) owed() int {
	if e.Slate == nil {
		return 4 // two openings, the Clerk and the Speaker, the least a plan has
	}
	n := 0
	for _, r := range []string{"clerk", "speaker"} {
		if e.last(r) == nil {
			n++
		}
	}
	return n
}

// afford reports whether n more calls leave the mandatory ones paid. Every
// call goes through the daemon's lock, so two cannot take the last one.
func (e engine) afford(n int) bool { return e.Calls+e.owed()+n <= e.CallCap }

// latest is when a job of role must be done for the Speaker to have its turn.
func (e engine) latest(role string) time.Time {
	at := e.Deadline
	if !(role == "speaker" || role == "repair" && e.last("speaker") != nil) {
		at = at.Add(-speakerTime)
	}
	return at
}

func (e engine) time(role string) bool { return e.h.Now.Add(leastTime).Before(e.latest(role)) }

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// dispatch queues one call of role in seat.
func (e engine) dispatch(role, seat string) *model.ParliamentJob {
	e.Calls++
	e.Jobs = append(e.Jobs, model.ParliamentJob{ID: fmt.Sprintf("j%d", len(e.Jobs)+1), Role: role, Seat: seat, Model: e.seat(seat).Model,
		State: model.JobQueued, Attempt: 1, Due: earlier(e.h.Now.Add(jobTime), e.latest(role))})
	return &e.Jobs[len(e.Jobs)-1]
}

// pick is the best seat for role that is up and not on a model in not, ""
// for none. A pinned role has only its seat. Among equals the one with the
// fewest jobs so far goes first.
func (e engine) pick(role string, not ...string) string {
	jobs := map[string]int{}
	for _, j := range e.Jobs {
		jobs[j.Seat]++
	}
	best := ""
	for _, s := range e.Seats {
		if s.Down != "" || slices.Contains(not, s.Model) || e.Pins[role] != "" && e.Pins[role] != s.Name {
			continue
		}
		if best == "" || jobs[s.Name] < jobs[best] {
			best = s.Name
		}
	}
	return best
}

// planned is the slate's seat for role while it is up, else pick's.
func (e engine) planned(role string) string {
	if s := e.seat(e.Slate[role]); s != nil && s.Down == "" {
		return s.Name
	}
	return e.pick(role)
}

// --- a job's end ---

func (e engine) done(j *model.ParliamentJob, reply string) {
	target := j
	if j.For != "" {
		target = e.Job(j.For)
	}
	j.Ended = e.h.Now
	name := schemaOf(target.Role)
	body, errs := parse(reply, name)
	if len(errs) == 0 && j.For != "" {
		errs = unfaithful(target.Reply, body)
	}
	if len(errs) > 0 {
		j.Errors = errs
		if j.For != "" {
			j.State, j.Reply, j.Why = model.JobFailed, reply, "the repair is not valid either"
			e.failed(target, "its reply did not fit the form")
			return
		}
		j.Reply = reply
		if seat := e.pick("repair"); seat != "" && e.afford(1) && e.time("repair") {
			j.State = model.JobRepairing
			id := j.ID
			e.dispatch("repair", seat).For = id
			return
		}
		e.failed(j, "its reply did not fit the form")
		return
	}
	j.State, j.Reply = model.JobDone, body
	target.State, target.Reply, target.Ended = model.JobDone, body, e.h.Now
	if why := e.accept(target, body); why != "" {
		e.failed(target, why)
		return
	}
	e.event(jobEvent(target.Role)+".completed", model.ParliamentRole(target.Role))
}

// failed ends j's slot, or gives it one more try in another seat.
func (e engine) failed(j *model.ParliamentJob, why string) {
	j.State, j.Why, j.Ended = model.JobFailed, why, e.h.Now
	if j.For != "" {
		if t := e.Job(j.For); t.State == model.JobRepairing {
			e.failed(t, "its reply did not fit the form")
		}
		return
	}
	e.event("job.failed", model.ParliamentRole(j.Role)+": "+why)
	// A debate side is not tried again: the pair is incomplete. Nor is a
	// refusal: another provider is no way around it.
	if j.Attempt > 1 || refusal(why) || j.Role == "verifier" || j.Role == "defend" || j.Role == "challenge" || !e.afford(1) || !e.time(j.Role) {
		return
	}
	var not []string
	if e.Pins[j.Role] == "" {
		not = append(not, j.Model)
	}
	if o := e.last(opposite(j.Role)); o != nil {
		not = append(not, o.Model)
	}
	seat := e.pick(j.Role, not...)
	if seat == "" && !slices.Contains(not[min(1, len(not)):], j.Model) {
		seat = e.pick(j.Role, not[min(1, len(not)):]...) // nobody else is up: the same seat, afresh
	}
	if seat == "" {
		return
	}
	attempt, labels := j.Attempt+1, j.Labels
	n := e.dispatch(j.Role, seat) // j may point into the old slice from here on
	n.Attempt, n.Labels = attempt, labels
	e.limit(fmt.Sprintf("%s was started again after a failed turn.", model.ParliamentRole(n.Role)))
}

func opposite(role string) string {
	switch role {
	case "sponsor":
		return "opposition"
	case "opposition":
		return "sponsor"
	}
	return ""
}

func refusal(why string) bool {
	w := strings.ToLower(why)
	return strings.Contains(w, "usage policy") || strings.Contains(w, "content policy") || strings.Contains(w, "refus")
}

func jobEvent(role string) string {
	switch {
	case model.IsOpening(role):
		return "opening"
	case role == "verifier":
		return "check"
	case role == "defend" || role == "challenge":
		return "reply"
	}
	return role
}

// accept checks what the schema cannot, and puts j's reply on the record
// with only real evidence in it. It returns why the reply does not count.
func (e engine) accept(j *model.ParliamentJob, body string) string {
	switch schemaOf(j.Role) {
	case "Submission":
		if o := e.last(opposite(j.Role)); o != nil && (o.State == model.JobDone || o.State == model.JobRunning) && o.Model == j.Model {
			return "it ran on the same model as the " + model.ParliamentRole(o.Role)
		}
		d := decode[model.SubmissionDraft](body)
		if d.Proposal != nil && strings.TrimSpace(*d.Proposal) == "" {
			d.Proposal = nil
		}
		switch {
		case d.Proposal == nil && (j.Role == "sponsor" || j.Role == "alternative"):
			return "it made no proposal"
		case strings.TrimSpace(d.Summary) == "":
			return "its summary is empty"
		case len(d.Claims) > maxClaims || len(d.Objections) > maxObjections:
			return fmt.Sprintf("it has %d claims and %d objections; %d and %d are the most", len(d.Claims), len(d.Objections), maxClaims, maxObjections)
		}
		e.claims(d.Claims)
		for i := range d.Objections {
			o := &d.Objections[i]
			o.EvidenceIDs, o.CriterionIDs = e.cite(o.EvidenceIDs), e.criteria(o.CriterionIDs)
		}
		j.Reply = encode(d)
	case "Verification":
		v := decode[model.Verification](body)
		v.EvidenceIDs = e.cite(v.EvidenceIDs)
		if (v.Finding == "supports" || v.Finding == "contradicts") && !e.solid(v.EvidenceIDs) {
			v.Finding = "unknown"
			v.Limits = append(v.Limits, "pitwall found no passage behind the finding, so it counts as unknown.")
		}
		i := e.issue(j.Issue)
		if v.IssueID != i.ID {
			return "it answered another issue"
		}
		i.Finding = &v
		i.EvidenceIDs = union(i.EvidenceIDs, v.EvidenceIDs)
		j.Reply = encode(v)
	case "Reply":
		r := decode[model.DebateReply](body)
		if r.IssueID != j.Issue {
			return "it answered another issue"
		}
		if r.Position == "revise" != (r.Revision != nil) {
			return "it revises without the revised proposal"
		}
		if r.Revision != nil && (e.proposal(r.Revision.ParentProposalID) == nil || strings.TrimSpace(r.Revision.Proposal) == "") {
			return "it revises a proposal that does not exist"
		}
		e.claims(r.NewClaims)
		r.EvidenceIDs = e.cite(r.EvidenceIDs)
		j.Reply = encode(r)
	}
	return ""
}

// unfaithful lists what a repair says that the reply it repairs did not: an
// ID or a verdict it made up.
func unfaithful(before, after string) []string {
	var out []string
	for _, id := range idPattern.FindAllString(after, -1) {
		if !strings.Contains(before, id) {
			out = append(out, "the repair added "+id)
		}
	}
	if r := decode[model.Ruling](after); r.Verdict != "" && !strings.Contains(before, `"`+r.Verdict+`"`) {
		out = append(out, "the repair changed the verdict")
	}
	return out
}

func (e engine) rand(salt uint64) *rand.Rand { return rand.New(rand.NewPCG(e.Seed, salt)) }

func (e engine) issue(id string) *model.Issue {
	i := slices.IndexFunc(e.Issues, func(i model.Issue) bool { return i.ID == id })
	if i < 0 {
		return nil
	}
	return &e.Issues[i]
}

func (e engine) proposal(id string) *model.Proposal {
	i := slices.IndexFunc(e.Proposals, func(p model.Proposal) bool { return p.ID == id })
	if i < 0 {
		return nil
	}
	return &e.Proposals[i]
}

func union(a, b []string) []string {
	for _, x := range b {
		if !slices.Contains(a, x) {
			a = append(a, x)
		}
	}
	return a
}
