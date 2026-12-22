package model

import "time"

// PRState is a pull request's state on its forge.
type PRState string

const (
	PROpen   PRState = "open"
	PRMerged PRState = "merged"
	PRClosed PRState = "closed"
)

// CheckState is one CI check's state, or the rollup of all of them.
type CheckState string

const (
	CheckNone    CheckState = "" // no checks
	CheckPending CheckState = "pending"
	CheckPass    CheckState = "pass"
	CheckFail    CheckState = "fail"
	CheckSkip    CheckState = "skip" // skipped, neutral or cancelled: counts for nothing
)

// Review is a pull request's review decision.
type Review string

const (
	ReviewNone     Review = ""
	ReviewRequired Review = "required"
	ReviewApproved Review = "approved"
	ReviewChanges  Review = "changes" // changes requested
)

// Reason is the one reason a pull request is not ready to merge yet, or
// ReasonReady, ReasonMerged or ReasonClosed.
type Reason string

const (
	ReasonConflicting      Reason = "conflicting"
	ReasonChecksFailing    Reason = "checks_failing"
	ReasonChangesRequested Reason = "changes_requested"
	ReasonChecksPending    Reason = "checks_pending"
	ReasonReviewRequired   Reason = "review_required"
	ReasonReady            Reason = "ready"
	ReasonMerged           Reason = "merged"
	ReasonClosed           Reason = "closed"
)

// PR is the pull request of a tab's branch, as gh reports it.
type PR struct {
	Number int
	State  PRState
	Draft  bool
	URL    string
	Review Review
	// ChangeRequests identifies outstanding reviews requesting changes.
	ChangeRequests []string
	// Conflicts is true when GitHub says the branch cannot merge cleanly.
	Conflicts bool
	Checks    []Check
	// Head is the commit GitHub sees at the tip of the branch.
	Head string
	// Base is the branch the pull request targets.
	Base string
	// Reason is why it is not ready to merge, with Detail in a few words:
	// "conflicting", "conflicts with main".
	Reason   Reason
	Detail   string
	MergedAt time.Time `json:",omitzero"`
}

// AutoMerge is a tab's Merge when green: the daemon merges the tab's pull
// request once its checks pass. Only the user turns it on. The zero value
// is off.
type AutoMerge struct {
	On bool
	// Number, Branch and Base are what the user turned it on for; another
	// pull request, branch or base branch turns it off.
	Repo         string // owner/name
	Number       int
	Branch, Base string
	// Tried are the head commits a merge was tried at, a space between
	// them. A commit is saved here before its merge runs, so none is tried
	// twice.
	Tried string
	// Hold is set once a review sent the work back, and nothing merges while
	// it is: pitwall fleet fix started a round, or a reviewer stage said FIX.
	// A push does not clear it, only a reviewer stage's SHIP, or the user
	// turning the switch off and on.
	Hold bool
	// Why is what it waits for while On, and while off why pitwall turned it
	// off, "" when the user did or the pull request merged.
	Why string
}

// Check is one CI check of a PR: a check run or a commit status.
type Check struct {
	Name  string
	State CheckState
	// Status is GitHub's own outcome, finer than State: pending,
	// action-required, success, failure, cancelled, skipped or neutral.
	Status   string
	URL      string // the check's page on GitHub, "" when unknown
	Workflow string // the Actions workflow, "" when unknown or not Actions
	Started  time.Time
	Finished time.Time
}

// CI rolls the checks up: fail when any failed, else pending when any
// runs, else pass when any passed, else CheckNone.
func (p PR) CI() CheckState {
	out := CheckNone
	for _, c := range p.Checks {
		switch {
		case c.State == CheckFail:
			return CheckFail
		case c.State == CheckPending:
			out = CheckPending
		case c.State == CheckPass && out == CheckNone:
			out = CheckPass
		}
	}
	return out
}

// Failed is the names of the checks that failed.
func (p PR) Failed() []string {
	var out []string
	for _, c := range p.Checks {
		if c.State == CheckFail {
			out = append(out, c.Name)
		}
	}
	return out
}
