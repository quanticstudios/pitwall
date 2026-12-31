package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// ModeParliament is Council.Mode of a parliament: a council whose seats get
// separate jobs instead of the same question. "" is the plain council.
const ModeParliament = "parliament"

// Parliament is one run: who does which job, what they filed, what was
// disputed and the ruling. internal/parliament moves it on; the daemon
// replaces Council.Run with a changed copy at each step, so a Parliament that
// is in a State never changes.
type Parliament struct {
	ID       string
	State    ParliamentState
	Question string
	Notes    []string // the picked context, one line each: files to read, diff commands, the transcript
	Prior    *ParliamentPrior
	Prompts  string // the prompt and schema version

	Depth     string // what was asked: auto, quick, standard or deep
	Effective string // what runs, "" before the plan
	MinDepth  string // [parliament] min_depth when it started
	FixedTime bool   // Deadline is [parliament] time_limit, not the depth's
	Required  []string
	Pins      map[string]string // role to seat name
	Seed      uint64            // orders and labels what the roles see

	Domain, Secondary                  string
	Calls, CallCap                     int // agent turns started, and the most there may be
	Rounds, RoundCap, Checks, CheckCap int
	Started, Deadline                  time.Time
	Seats                              []ParliamentSeat
	Slate                              map[string]string // role to seat name, from the plan
	Motion                             *Motion
	Criteria                           []Criterion
	Jobs                               []ParliamentJob
	Submissions                        []Submission
	Proposals                          []Proposal
	Evidence                           []Evidence
	Issues                             []Issue
	Docket                             *Docket
	Ruling                             *Ruling
	First                              *Ruling // the ruling before the reversed-order check, nil without one
	Limits                             []string
	FailCode, FailWhy                  string
	Events                             []ParliamentEvent
	SpeakerNotes                       []string // what a refused ruling got wrong, for the fresh one
}

// ParliamentState is where a run is.
type ParliamentState string

const (
	ParlReceived   ParliamentState = "received"
	ParlClassified ParliamentState = "classified"
	ParlPlanned    ParliamentState = "planned"
	ParlOpening    ParliamentState = "opening"
	ParlDocket     ParliamentState = "docket"
	ParlChecking   ParliamentState = "checking"
	ParlDebating   ParliamentState = "debating"
	ParlJudging    ParliamentState = "judging"
	ParlValidating ParliamentState = "validating"
	ParlCompleted  ParliamentState = "completed"
	ParlCancelled  ParliamentState = "cancelled"
	ParlFailed     ParliamentState = "failed"
)

// Over reports whether the run has ended.
func (s ParliamentState) Over() bool {
	return s == ParlCompleted || s == ParlCancelled || s == ParlFailed
}

// ParliamentPrior is the run a follow-up starts from.
type ParliamentPrior struct {
	Run, Question, Verdict, Answer string
	Evidence                       []Evidence // file passages that still read the same
}

// ParliamentSeat is an agent preset that takes jobs.
type ParliamentSeat struct {
	Name     string // the [[agents.preset]] name
	Provider Provider
	Model    string // canonical: two presets on one model share it
	Family   string // the model's maker, "" when unknown
	Effort   string
	Down     string // why it takes no more jobs, "" while it does
}

// JobState is a job's state.
type JobState string

const (
	JobQueued    JobState = "queued"
	JobRunning   JobState = "running"
	JobRepairing JobState = "repairing" // a repair job rewrites its reply
	JobDone      JobState = "done"
	JobFailed    JobState = "failed"
	JobCancelled JobState = "cancelled"
)

// ParliamentJob is one agent turn in its own fresh session.
type ParliamentJob struct {
	ID      string
	Role    string
	Seat    string
	Model   string // the model its session reported, else the seat's
	Pane    string // "" once it has ended
	State   JobState
	Attempt int
	Round   int               // of a debate job
	Issue   string            // of a debate or verifier job
	For     string            // the job a repair rewrites
	Labels  map[string]string // the proposal labels its packet used, to the real IDs
	Started time.Time
	Due     time.Time
	Ended   time.Time
	Reply   string // its reply, checked against its schema once it is done
	Why     string // why it failed, or why a done Speaker's ruling was refused
	Errors  []string
}

// Busy reports whether the run waits for the job.
func (j ParliamentJob) Busy() bool { return j.State == JobQueued || j.State == JobRunning }

// Motion is the Convenor's reading of the question.
type Motion struct {
	Domain         string           `json:"domain"`
	Secondary      *string          `json:"secondary"`
	Kind           string           `json:"kind"`
	Objective      string           `json:"objective"`
	Proposal       *string          `json:"proposal"`
	HasProposal    bool             `json:"hasProposal"`
	Criteria       []CriterionDraft `json:"criteria"`
	Complexity     int              `json:"complexity"`
	Consequence    int              `json:"consequence"`
	Uncertainty    int              `json:"uncertainty"`
	EvidenceNeeded bool             `json:"evidenceNeeded"`
	Testable       bool             `json:"testable"`
	MissingInputs  []string         `json:"missingInputs"`
}

// CriterionDraft is a criterion as the Convenor writes it.
type CriterionDraft struct {
	Label      string  `json:"label"`
	Kind       string  `json:"kind"` // hard or preference
	SourceSpan *string `json:"sourceSpan"`
	Check      string  `json:"check"`
}

// Criterion is a CriterionDraft the host took and labelled.
type Criterion struct {
	ID   string `json:"id"`
	Host bool   `json:"hostDerived"` // pitwall added it; the user did not say it
	CriterionDraft
}

// Claim is one claim of an opening or a reply.
type Claim struct {
	Text         string   `json:"text"`
	Basis        string   `json:"basis"` // given, observed, inferred, assumed or proposed
	EvidenceIDs  []string `json:"evidenceIds"`
	CriterionIDs []string `json:"criterionIds"`
}

// Objection is one objection of an opening; pitwall sets ID.
type Objection struct {
	ID           string   `json:"id,omitempty"`
	Target       string   `json:"target"`
	Consequence  string   `json:"consequence"`
	Check        string   `json:"check"`
	CriterionIDs []string `json:"criterionIds"`
	EvidenceIDs  []string `json:"evidenceIds"`
	Severity     string   `json:"severity"` // minor, material or blocking
}

// SubmissionDraft is an opening as its role writes it.
type SubmissionDraft struct {
	Summary     string      `json:"summary"`
	Proposal    *string     `json:"proposal"`
	Claims      []Claim     `json:"claims"`
	Objections  []Objection `json:"objections"`
	Assumptions []string    `json:"assumptions"`
	Checks      []string    `json:"checks"`
	Reversal    string      `json:"reversal"`
}

// Submission is a sealed opening.
type Submission struct {
	ID         string
	Role, Seat string // never in a packet
	ProposalID string // "" when it proposes nothing
	SubmissionDraft
}

// Proposal is one option, fixed: a revision is another proposal.
type Proposal struct {
	ID         string
	Submission string   // the opening it came from, "" for a revision or a combination
	Parent     string   // the proposal it revises
	Components []string // the proposals it combines
	Text       string
	Snapshot   string // hash of Text; a check counts only for the snapshot it ran on
}

// Evidence is one entry only pitwall can make.
type Evidence struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"` // user, source, artifact, test or calculation
	Origin      string    `json:"origin"`
	SourceGroup string    `json:"sourceGroup"` // entries of one group are one source
	Locator     string    `json:"locator"`
	ObservedAt  time.Time `json:"observedAt"`
	SubjectID   string    `json:"subjectId,omitempty"`
	CriterionID string    `json:"criterionId,omitempty"`
	Snapshot    string    `json:"snapshot"`
	Excerpt     string    `json:"excerpt"`
	Result      string    `json:"result"`           // pass, fail, observed or unknown
	Shared      bool      `json:"shared,omitempty"` // every opening may see it
}

// IssueDraft is a dispute as the Clerk writes it.
type IssueDraft struct {
	Question      string   `json:"question"`
	ProposalIDs   []string `json:"proposalIds"`
	SubmissionIDs []string `json:"submissionIds"`
	ObjectionIDs  []string `json:"objectionIds"`
	CriterionIDs  []string `json:"criterionIds"`
	Support       string   `json:"support"`
	Counter       string   `json:"counter"`
	EvidenceIDs   []string `json:"evidenceIds"`
	Impact        string   `json:"impact"`
	Check         string   `json:"check"`
	Severity      string   `json:"severity"`
	Type          string   `json:"type"` // fact, constraint, tradeoff, preference or missing_input
}

// Issue is a dispute on the docket.
type Issue struct {
	ID string
	IssueDraft
	Host    bool   // pitwall kept it; the Clerk left it out
	Stop    string // why work on it ended, "" while it is pending
	Outcome string // upheld or dismissed once settled, "" while open
	Checked bool   // its Verifier turn is spent
	Finding *Verification
	Rounds  []DebateRound
}

// DebateRound is one pair of replies on an issue.
type DebateRound struct {
	Round, Before      int          // Before is how many evidence entries there were when it started
	Defend, Challenge  *DebateReply // nil when that side failed
	NewEvidence        []string
	Incomplete, Closed bool
}

// Docket is the Clerk's cross-review.
type Docket struct {
	Issues         []IssueDraft    `json:"issues"`
	Dispositions   []Disposition   `json:"dispositions"`
	CommonGround   []Claim         `json:"commonGround"`
	UniqueFindings []UniqueFinding `json:"uniqueFindings"`
	MissingCover   []string        `json:"missingCoverage"`
}

// Disposition says why an objection is on no issue.
type Disposition struct {
	ObjectionID string  `json:"objectionId"`
	Status      string  `json:"status"` // duplicate, minor or out_of_scope
	DuplicateOf *string `json:"duplicateOf"`
	Reason      string  `json:"reason"`
}

// UniqueFinding is something one opening alone found.
type UniqueFinding struct {
	SubmissionID string   `json:"submissionId"`
	Finding      string   `json:"finding"`
	EvidenceIDs  []string `json:"evidenceIds"`
}

// Verification is the Verifier's finding on one claim.
type Verification struct {
	IssueID      string   `json:"issueId"`
	Finding      string   `json:"finding"` // supports, contradicts, mixed or unknown
	ClaimChecked string   `json:"claimChecked"`
	Observation  string   `json:"observation"`
	EvidenceIDs  []string `json:"evidenceIds"`
	Limits       []string `json:"limits"`
	NextCheck    *string  `json:"nextCheck"`
}

// DebateReply is one side's reply in a round.
type DebateReply struct {
	IssueID             string    `json:"issueId"`
	Position            string    `json:"position"` // maintain, revise, concede or undetermined
	StrongestOtherPoint string    `json:"strongestOtherPoint"`
	Response            string    `json:"response"`
	NewClaims           []Claim   `json:"newClaims"`
	EvidenceIDs         []string  `json:"evidenceIds"`
	Concession          *string   `json:"concession"`
	RemainingGap        *string   `json:"remainingGap"`
	Revision            *Revision `json:"revision"`
}

// Revision replaces a proposal.
type Revision struct {
	ParentProposalID string `json:"parentProposalId"`
	Proposal         string `json:"proposal"`
}

// Ruling is the Speaker's decision.
type Ruling struct {
	Verdict       string              `json:"verdict"` // select, combine, reject_all, needs_input or inconclusive
	SelectedIDs   []string            `json:"selectedIds"`
	Answer        string              `json:"answer"`
	Rationale     string              `json:"rationale"`
	Alternatives  []RulingAlternative `json:"alternatives"`
	Criteria      []RulingCriterion   `json:"criteria"`
	Disputes      []RulingDispute     `json:"disputes"`
	Dissent       *string             `json:"dissent"`
	Reversal      *string             `json:"reversal"`
	Uncertainties []string            `json:"uncertainties"`
	EvidenceIDs   []string            `json:"evidenceIds"`
	NextStep      *string             `json:"nextStep"`
	Question      *string             `json:"question"`
	CloseCall     bool                `json:"closeCall"`
}

// RulingAlternative is an option the ruling did not take.
type RulingAlternative struct {
	ProposalID string `json:"proposalId"`
	Reason     string `json:"reason"`
}

// RulingCriterion is how the ruling meets one criterion.
type RulingCriterion struct {
	CriterionID string   `json:"criterionId"`
	Status      string   `json:"status"` // met, failed, unknown or tradeoff
	Reason      string   `json:"reason"`
	EvidenceIDs []string `json:"evidenceIds"`
}

// RulingDispute is how the ruling settles one dispute.
type RulingDispute struct {
	IssueID     string   `json:"issueId"`
	Resolution  string   `json:"resolution"` // upheld, dismissed, mitigated or open
	Reason      string   `json:"reason"`
	EvidenceIDs []string `json:"evidenceIds"`
}

// ParliamentEvent is one step of a run, numbered from 1.
type ParliamentEvent struct {
	Seq   int
	At    time.Time
	Kind  string // such as motion.classified; exactly one run.completed, run.failed or run.cancelled ends a run
	Stage ParliamentState
	Note  string
}

// Clone is a deep copy of p, nil for nil. The record is plain data, so JSON
// carries all of it.
func (p *Parliament) Clone() *Parliament {
	if p == nil {
		return nil
	}
	b, err := json.Marshal(p)
	if err != nil {
		panic(fmt.Sprintf("parliament %s: %v", p.ID, err)) // why: every field marshals
	}
	out := new(Parliament)
	if err := json.Unmarshal(b, out); err != nil {
		panic(fmt.Sprintf("parliament %s: %v", p.ID, err))
	}
	return out
}

// Followable reports whether a follow-up has a ruling to go on from: p's own,
// or, when p gave none, the one p itself followed.
func (p *Parliament) Followable() bool { return p != nil && (p.Ruling != nil || p.Prior != nil) }

// Job is the job with id, nil for none.
func (p *Parliament) Job(id string) *ParliamentJob {
	i := slices.IndexFunc(p.Jobs, func(j ParliamentJob) bool { return j.ID == id })
	if i < 0 {
		return nil
	}
	return &p.Jobs[i]
}

// Models is how many different models have worked on p.
func (p *Parliament) Models() int {
	seen := map[string]bool{}
	for _, j := range p.Jobs {
		seen[j.Model] = true
	}
	return len(seen)
}

// Openings are the roles p's plan opens with, in the order they were started.
func (p *Parliament) Openings() []string {
	var out []string
	for _, j := range p.Jobs {
		if IsOpening(j.Role) && !slices.Contains(out, j.Role) {
			out = append(out, j.Role)
		}
	}
	return out
}

// OpeningRoles are the roles that write an opening.
var OpeningRoles = []string{"sponsor", "alternative", "opposition", "examiner", "researcher", "pragmatist"}

// IsOpening reports whether role writes an opening.
func IsOpening(role string) bool { return slices.Contains(OpeningRoles, role) }

// ParliamentRole is role's name on screen.
func ParliamentRole(role string) string {
	switch role {
	case "router":
		return "Convenor"
	case "sponsor":
		return "Sponsor"
	case "alternative":
		return "Alternative"
	case "opposition":
		return "Opposition"
	case "examiner":
		return "Failure analyst"
	case "researcher":
		return "Researcher"
	case "pragmatist":
		return "Pragmatist"
	case "clerk":
		return "Clerk"
	case "verifier":
		return "Verifier"
	case "defend":
		return "Defense"
	case "challenge":
		return "Challenge"
	case "speaker":
		return "Speaker"
	case "repair":
		return "Format repair"
	}
	return role
}
