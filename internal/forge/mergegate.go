package forge

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// mergeQuery reads everything a merge depends on in one request. The poll's
// REST answers lack the review threads, the base branch's rules, and the
// workflow runs whose next job has no check yet.
const mergeQuery = `query($owner:String!,$name:String!,$number:Int!,$head:String!){repository(owner:$owner,name:$name){pullRequest(number:$number){
state isDraft headRefOid baseRefName mergeable mergeStateStatus reviewDecision viewerCanMergeAsAdmin isMergeQueueEnabled
latestOpinionatedReviews(first:100){pageInfo{hasNextPage} nodes{state}}
reviewThreads(first:100){pageInfo{hasNextPage} nodes{isResolved}}
commits(last:1){nodes{commit{oid
statusCheckRollup{contexts(first:100){pageInfo{hasNextPage} nodes{__typename
... on CheckRun{name status conclusion checkSuite{app{databaseId}}}
... on StatusContext{context state}}}}
checkSuites(first:100){pageInfo{hasNextPage} nodes{status conclusion workflowRun{databaseId} checkRuns(first:1){totalCount}}}}}}
baseRef{compare(headRef:$head){behindBy}
refUpdateRule{requiredStatusCheckContexts requiresConversationResolution}
branchProtectionRule{isAdminEnforced lockBranch requiresCommitSignatures requiresConversationResolution requiresDeployments requiresLinearHistory requiresStatusChecks requiresStrictStatusChecks restrictsPushes requiredStatusChecks{context app{databaseId}}}
rules(first:100){pageInfo{hasNextPage} nodes{type repositoryRuleset{databaseId} parameters{__typename
... on RequiredStatusChecksParameters{strictRequiredStatusChecksPolicy requiredStatusChecks{context integrationId}}
... on PullRequestParameters{allowedMergeMethods requiredReviewThreadResolution requiredApprovingReviewCount requireCodeOwnerReview requireLastPushApproval requiredReviewers{__typename}}}}}}
}}}`

// page is the first 100 of a GraphQL connection.
// shortcut: 100 checks, threads, reviews or rules; a pull request with more
// waits and says so. Follow the cursor when a repository needs it.
type page[T any] struct {
	PageInfo *struct{ HasNextPage bool }
	Nodes    []T
}

// sent reports whether GitHub answered with a list, which may be empty: a
// list it could not read is null.
func (p page[T]) sent() bool { return p.PageInfo != nil && p.Nodes != nil }

func (p page[T]) more() bool { return p.PageInfo.HasNextPage }

type appID struct{ DatabaseID int }

type gateCheck struct {
	Type           string `json:"__typename"`
	Name, Status   string
	Conclusion     string
	Context, State string
	CheckSuite     struct{ App *appID }
}

type gateSuite struct {
	Status, Conclusion string
	WorkflowRun        *struct{ DatabaseID int }
	CheckRuns          struct{ TotalCount int }
}

type gateRule struct {
	Type       string
	Ruleset    *struct{ DatabaseID int } `json:"repositoryRuleset"`
	Parameters *struct {
		Strict               *bool `json:"strictRequiredStatusChecksPolicy"`
		RequiredStatusChecks []struct {
			Context       string
			IntegrationID int
		}
		AllowedMergeMethods []string
		Threads             *bool      `json:"requiredReviewThreadResolution"`
		Approvals           *int       `json:"requiredApprovingReviewCount"`
		CodeOwner           *bool      `json:"requireCodeOwnerReview"`
		LastPush            *bool      `json:"requireLastPushApproval"`
		Reviewers           []struct{} `json:"requiredReviewers"`
	}
}

// gateProtection is a classic branch protection rule. GitHub shows it to an
// administrator, for whom refUpdateRule may leave it out.
type gateProtection struct {
	IsAdminEnforced, LockBranch, RequiresCommitSignatures, RequiresConversationResolution *bool
	RequiresDeployments, RequiresLinearHistory, RequiresStatusChecks                      *bool
	RequiresStrictStatusChecks, RestrictsPushes                                           *bool
	RequiredStatusChecks                                                                  []struct {
		Context string
		App     *appID
	}
}

// sent reports whether GitHub sent the whole rule.
func (p gateProtection) sent() bool {
	return !slices.Contains([]*bool{p.IsAdminEnforced, p.LockBranch, p.RequiresCommitSignatures, p.RequiresConversationResolution,
		p.RequiresDeployments, p.RequiresLinearHistory, p.RequiresStatusChecks, p.RequiresStrictStatusChecks, p.RestrictsPushes}, nil) &&
		(!*p.RequiresStatusChecks || p.RequiredStatusChecks != nil)
}

// MergeView is a pull request as GitHub sees it right before a merge.
type MergeView struct {
	State   string
	Draft   *bool                           `json:"isDraft"`
	Head    string                          `json:"headRefOid"`
	Base    string                          `json:"baseRefName"`
	Reviews page[struct{ State string }]    `json:"latestOpinionatedReviews"`
	Threads page[struct{ IsResolved bool }] `json:"reviewThreads"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				OID    string
				Rollup *struct{ Contexts page[gateCheck] } `json:"statusCheckRollup"`
				Suites page[gateSuite]                     `json:"checkSuites"`
			}
		}
	}
	Mergeable      string
	MergeState     string `json:"mergeStateStatus"`
	ReviewDecision string
	// CanBypass speaks for classic branch protection only: it is false for
	// an owner whom a ruleset lets bypass it.
	CanBypass bool  `json:"viewerCanMergeAsAdmin"`
	Queue     *bool `json:"isMergeQueueEnabled"`
	BaseRef   *struct {
		Compare *struct{ BehindBy *int }
		Update  *struct {
			Contexts []string `json:"requiredStatusCheckContexts"`
			Threads  *bool    `json:"requiresConversationResolution"`
		} `json:"refUpdateRule"`
		Protection *gateProtection `json:"branchProtectionRule"`
		Rules      page[gateRule]
	}
}

// gateError is an error GitHub put in its answer, about the field at Path.
type gateError struct {
	Message string
	Path    []any
}

// ReadMerge reads pull request number of repo, owner/name, through run,
// which runs gh. head is the commit the caller means to merge. An answer
// that only lacks the distance to the base branch is still good, as only a
// strict base needs it; any other error in the answer fails the read.
func ReadMerge(run func(args ...string) ([]byte, error), repo string, number int, head string) (MergeView, error) {
	owner, name, _ := strings.Cut(repo, "/")
	out, err := run("api", "graphql", "-f", "query="+mergeQuery, "-f", "owner="+owner, "-f", "name="+name,
		"-F", "number="+strconv.Itoa(number), "-f", "head="+head)
	var got struct {
		Data struct {
			Repository struct{ PullRequest *MergeView }
		}
		Errors []gateError
	}
	jsonErr := json.Unmarshal(out, &got)
	fatal := slices.IndexFunc(got.Errors, func(e gateError) bool { return !slices.Contains(e.Path, any("compare")) })
	switch {
	case errors.Is(err, ErrRateLimited), err != nil && (jsonErr != nil || len(got.Errors) == 0 || fatal >= 0):
		return MergeView{}, err
	case jsonErr != nil:
		return MergeView{}, jsonErr
	case fatal >= 0:
		return MergeView{}, errors.New(got.Errors[fatal].Message)
	}
	if got.Data.Repository.PullRequest == nil {
		return MergeView{}, errors.New("GitHub answered without the pull request")
	}
	return *got.Data.Repository.PullRequest, nil
}

// MergeDecision is whether a pull request may merge with nobody watching.
type MergeDecision struct {
	// Why is the reason to wait, "" to merge.
	Why string
	// Admin says the merge bypasses a missing approval, the only thing
	// against it.
	Admin bool
	// Unsettled marks a Why that can pass without the poll seeing anything
	// new, so the caller asks again later.
	Unsettled bool
}

type requiredCheck struct {
	name string
	app  int // 0 for any
}

// Decide is whether v may merge at head by method (squash, merge or
// rebase). bypass lets a missing approval through, and only when pitwall
// has read every rule of the base branch and found the rest met. Only then
// does it read more, through run, which runs gh: whether the account may
// bypass the rulesets of repo, owner/name, that want the approval. A failed
// read is the error. Anything it cannot read is a reason to wait.
func (v MergeView) Decide(run func(args ...string) ([]byte, error), repo, head, method string, bypass bool) (MergeDecision, error) {
	wait := func(why string) (MergeDecision, error) { return MergeDecision{Why: why}, nil }
	unsettled := func(why string) (MergeDecision, error) { return MergeDecision{Why: why, Unsettled: true}, nil }
	switch {
	case v.State != "OPEN":
		return wait("the pull request is not open")
	case head == "" || v.Head != head:
		return unsettled("a new commit arrived")
	case v.Draft == nil || v.Queue == nil:
		return unsettled("GitHub did not send everything")
	case *v.Draft || v.MergeState == "DRAFT":
		return wait("draft")
	case v.Mergeable == "CONFLICTING" || v.MergeState == "DIRTY":
		return wait("conflicts with " + v.Base)
	case v.Mergeable != "MERGEABLE":
		return unsettled("GitHub is still checking for conflicts")
	case *v.Queue:
		return wait(v.Base + " merges through a merge queue")
	case v.BaseRef == nil || len(v.Commits.Nodes) != 1:
		return unsettled("GitHub's answer is incomplete")
	}
	commit := v.Commits.Nodes[0].Commit
	if commit.OID != head {
		return unsettled("a new commit arrived")
	}
	if commit.Rollup == nil || len(commit.Rollup.Contexts.Nodes) == 0 {
		return unsettled("no checks yet")
	}
	checks := commit.Rollup.Contexts
	if !checks.sent() || !commit.Suites.sent() || !v.Reviews.sent() || !v.Threads.sent() || !v.BaseRef.Rules.sent() ||
		slices.ContainsFunc(v.Reviews.Nodes, func(r struct{ State string }) bool { return r.State == "" }) {
		return unsettled("GitHub did not send everything")
	}
	if checks.more() || commit.Suites.more() || v.Reviews.more() || v.Threads.more() || v.BaseRef.Rules.more() {
		return wait("more than 100 checks, reviews, threads or rules, which pitwall does not read")
	}
	if v.ReviewDecision == "CHANGES_REQUESTED" || slices.ContainsFunc(v.Reviews.Nodes, func(r struct{ State string }) bool { return r.State == "CHANGES_REQUESTED" }) {
		return wait("changes requested")
	}

	var failed, pending []string
	for _, c := range checks.Nodes {
		switch c.outcome() {
		case "pass":
		case "fail":
			failed = append(failed, c.name())
		default:
			pending = append(pending, c.name())
		}
	}
	if len(failed) > 0 {
		return wait("failed: " + listText(failed))
	}
	if len(pending) > 0 {
		return unsettled("running: " + listText(pending))
	}
	for _, s := range commit.Suites.Nodes {
		// why: an app that never reports leaves an empty queued suite on every
		// commit; an Actions run without its next job's check looks the same
		// but has a workflow run.
		if s.WorkflowRun == nil && s.CheckRuns.TotalCount == 0 && s.Status != "" {
			continue
		}
		switch {
		case s.Status != "COMPLETED":
			return unsettled("a workflow is still running")
		case s.Conclusion != "SUCCESS" && s.Conclusion != "NEUTRAL" && s.Conclusion != "SKIPPED":
			return wait("a workflow did not pass") // it may have no check to say so
		}
	}

	required, threads, ok := v.rules()
	if !ok {
		return unsettled("the rules of " + v.Base + " are unreadable")
	}
	needsApproval := v.ReviewDecision == "REVIEW_REQUIRED"
	admin := bypass && needsApproval && v.MergeState == "BLOCKED"
	var missing []string
	for _, r := range required {
		if !slices.ContainsFunc(checks.Nodes, func(c gateCheck) bool { return c.meets(r, admin) }) {
			missing = append(missing, r.name)
		}
	}
	if len(missing) > 0 {
		return wait("required checks missing: " + listText(missing))
	}
	if threads && slices.ContainsFunc(v.Threads.Nodes, func(t struct{ IsResolved bool }) bool { return !t.IsResolved }) {
		return wait("unresolved review threads")
	}
	switch {
	case admin:
		if why := v.onlyApproval(method); why != "" {
			return wait(why)
		}
		return v.bypassApproval(run, repo)
	case needsApproval:
		return wait("needs an approval")
	case v.ReviewDecision != "" && v.ReviewDecision != "APPROVED":
		return unsettled("GitHub's answer is incomplete")
	}
	switch v.MergeState {
	case "CLEAN", "HAS_HOOKS":
		return MergeDecision{}, nil
	case "BLOCKED":
		return wait("the rules of " + v.Base + " block it")
	case "BEHIND":
		return wait("behind " + v.Base)
	}
	return unsettled("GitHub is still working out whether it can merge")
}

func (c gateCheck) name() string {
	if c.Type == "StatusContext" {
		return c.Context
	}
	return c.Name
}

// outcome is "pass", "fail" or "" for a check still to finish or unreadable.
func (c gateCheck) outcome() string {
	switch s := (ghCheck{Type: c.Type, Status: c.Status, Conclusion: c.Conclusion, State: c.State}).status(); {
	case c.Type != "CheckRun" && c.Type != "StatusContext", s == "pending", c.Type == "CheckRun" && c.Conclusion == "", c.Type == "StatusContext" && c.State == "":
		return ""
	case s == "success", s == "skipped", s == "neutral":
		return "pass"
	}
	return "fail" // cancelled too: it did not pass
}

// meets reports whether c is required check r. strict wants proof of the
// app r names, which a commit status does not carry; without it GitHub's
// own merge state has checked the app.
func (c gateCheck) meets(r requiredCheck, strict bool) bool {
	if c.name() != r.name {
		return false
	}
	if r.app == 0 || !strict {
		return true
	}
	return c.CheckSuite.App != nil && c.CheckSuite.App.DatabaseID == r.app
}

// rules are the base branch's required checks and whether its review
// threads must be resolved; ok is false when a rule cannot be read.
func (v MergeView) rules() (required []requiredCheck, threads, ok bool) {
	if u := v.BaseRef.Update; u != nil {
		if u.Threads == nil {
			return nil, false, false
		}
		threads = *u.Threads
		for _, c := range u.Contexts {
			required = append(required, requiredCheck{name: c})
		}
	}
	if p := v.BaseRef.Protection; p != nil {
		if !p.sent() {
			return nil, false, false
		}
		threads = threads || *p.RequiresConversationResolution
		for _, c := range p.RequiredStatusChecks {
			r := requiredCheck{name: c.Context}
			if c.App != nil {
				r.app = c.App.DatabaseID
			}
			required = append(required, r)
		}
	}
	for _, r := range v.BaseRef.Rules.Nodes {
		switch r.Type {
		case "":
			return nil, false, false
		case "REQUIRED_REVIEW_THREAD_RESOLUTION":
			threads = true
		case "PULL_REQUEST", "REQUIRED_STATUS_CHECKS":
			p := r.Parameters
			if p == nil || r.Type == "PULL_REQUEST" && p.Threads == nil || r.Type == "REQUIRED_STATUS_CHECKS" && (p.RequiredStatusChecks == nil || p.Strict == nil) {
				return nil, false, false
			}
			threads = threads || p.Threads != nil && *p.Threads
			for _, c := range p.RequiredStatusChecks {
				required = append(required, requiredCheck{c.Context, c.IntegrationID})
			}
		}
	}
	return required, threads, true
}

// methods names the merges by method.
var methods = map[string]string{"squash": "squash merges", "merge": "merge commits", "rebase": "rebase merges"}

// onlyApproval is what besides a missing approval stops a merge by method,
// "" for nothing. gh pr merge --admin skips every rule at once, so each
// rule must be one pitwall has checked itself. The caller has had rules
// find them all readable.
func (v MergeView) onlyApproval(method string) string {
	unknown := "a rule of " + v.Base + " that pitwall cannot check: "
	strict := false
	if v.BaseRef.Update != nil && v.BaseRef.Protection == nil {
		return "the rules of " + v.Base + " are unreadable"
	}
	if p := v.BaseRef.Protection; p != nil {
		switch {
		case *p.IsAdminEnforced, *p.LockBranch, *p.RequiresCommitSignatures, *p.RequiresDeployments, *p.RestrictsPushes:
			return unknown + "branch protection"
		case *p.RequiresLinearHistory && method == "merge":
			return v.Base + " does not allow merge commits"
		}
		strict = *p.RequiresStrictStatusChecks
	}
	for _, r := range v.BaseRef.Rules.Nodes {
		switch r.Type {
		case "DELETION", "NON_FAST_FORWARD", "CREATION", "REQUIRED_REVIEW_THREAD_RESOLUTION":
		case "REQUIRED_LINEAR_HISTORY":
			if method == "merge" {
				return v.Base + " does not allow merge commits"
			}
		case "PULL_REQUEST":
			if !slices.Contains(r.Parameters.AllowedMergeMethods, strings.ToUpper(method)) {
				return v.Base + " does not allow " + methods[method]
			}
		case "REQUIRED_STATUS_CHECKS":
			strict = strict || *r.Parameters.Strict
		default:
			return unknown + strings.ToLower(strings.ReplaceAll(r.Type, "_", " "))
		}
	}
	switch c := v.BaseRef.Compare; {
	case !strict:
	case c == nil || c.BehindBy == nil:
		return "GitHub did not say whether it is behind " + v.Base
	case *c.BehindBy != 0:
		return "behind " + v.Base
	}
	return ""
}

// bypassApproval decides on a merge that lacks only the approval: --admin
// when the account may bypass everything that asks for one. A ruleset that
// asks for none may be one it cannot bypass, as onlyApproval found it met.
func (v MergeView) bypassApproval(run func(args ...string) ([]byte, error), repo string) (MergeDecision, error) {
	refused := MergeDecision{Why: "needs an approval, and your GitHub account cannot bypass it"}
	unreadable := MergeDecision{Why: "the rules of " + v.Base + " are unreadable", Unsettled: true}
	if v.BaseRef.Protection != nil && !v.CanBypass {
		return refused, nil
	}
	var ids []int
	for _, r := range v.BaseRef.Rules.Nodes {
		if r.Type != "PULL_REQUEST" {
			continue
		}
		p := r.Parameters
		if r.Ruleset == nil || r.Ruleset.DatabaseID == 0 || p.Approvals == nil || p.CodeOwner == nil || p.LastPush == nil || p.Reviewers == nil {
			return unreadable, nil
		}
		if (*p.Approvals > 0 || *p.CodeOwner || *p.LastPush || len(p.Reviewers) > 0) && !slices.Contains(ids, r.Ruleset.DatabaseID) {
			ids = append(ids, r.Ruleset.DatabaseID)
		}
	}
	if len(ids) == 0 && v.BaseRef.Protection == nil {
		return unreadable, nil // GitHub wants an approval, and no rule says why
	}
	for _, id := range ids {
		out, err := run("api", "repos/"+repo+"/rulesets/"+strconv.Itoa(id))
		if err != nil {
			return unreadable, err
		}
		var ruleset struct {
			Can string `json:"current_user_can_bypass"`
		}
		if err := json.Unmarshal(out, &ruleset); err != nil {
			return unreadable, err
		}
		switch ruleset.Can {
		case "always", "pull_requests_only":
		case "never":
			return refused, nil
		default:
			return MergeDecision{Why: "GitHub did not say whether your account can bypass the approval", Unsettled: true}, nil
		}
	}
	return MergeDecision{Admin: true}, nil
}

// HeadMoved reports whether gh pr merge --match-head-commit failed because
// the branch has another commit now.
func HeadMoved(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "head branch was modified") || strings.Contains(msg, "expected head")
}
