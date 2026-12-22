package forge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// gateJSON is GitHub's answer for a pull request into a branch with this
// repository's own two rulesets: 24424922 asks for an approval, resolved
// threads and two checks from GitHub Actions, and 24424921 for none of them.
// Nothing is wrong with it but the missing approval. testdata/merge-live.json
// is a real one.
const gateJSON = `{"data":{"repository":{"pullRequest":{
"state":"OPEN","isDraft":false,"headRefOid":"abc","baseRefName":"main","mergeable":"MERGEABLE","mergeStateStatus":"BLOCKED",
"reviewDecision":"REVIEW_REQUIRED","viewerCanMergeAsAdmin":false,"isMergeQueueEnabled":false,
"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]},
"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":true}]},
"commits":{"nodes":[{"commit":{"oid":"abc",
"statusCheckRollup":{"contexts":{"pageInfo":{"hasNextPage":false},"nodes":[
{"__typename":"CheckRun","name":"linux","status":"COMPLETED","conclusion":"SUCCESS","checkSuite":{"app":{"databaseId":15368}}},
{"__typename":"CheckRun","name":"mac","status":"COMPLETED","conclusion":"SKIPPED","checkSuite":{"app":{"databaseId":15368}}},
{"__typename":"StatusContext","context":"docs","state":"SUCCESS"}]}},
"checkSuites":{"pageInfo":{"hasNextPage":false},"nodes":[
{"status":"COMPLETED","conclusion":"SUCCESS","workflowRun":{"databaseId":1},"checkRuns":{"totalCount":2}},
{"status":"QUEUED","conclusion":null,"workflowRun":null,"checkRuns":{"totalCount":0}}]}}}]},
"baseRef":{"compare":{"behindBy":3},"refUpdateRule":null,"branchProtectionRule":null,
"rules":{"pageInfo":{"hasNextPage":false},"nodes":[
{"type":"PULL_REQUEST","repositoryRuleset":{"databaseId":24424922},"parameters":{"__typename":"PullRequestParameters","allowedMergeMethods":["SQUASH"],"requiredReviewThreadResolution":true,"requiredApprovingReviewCount":1,"requireCodeOwnerReview":true,"requireLastPushApproval":false,"requiredReviewers":[]}},
{"type":"REQUIRED_STATUS_CHECKS","parameters":{"__typename":"RequiredStatusChecksParameters","strictRequiredStatusChecksPolicy":false,"requiredStatusChecks":[{"context":"linux","integrationId":15368},{"context":"mac","integrationId":15368}]}},
{"type":"PULL_REQUEST","repositoryRuleset":{"databaseId":24424921},"parameters":{"__typename":"PullRequestParameters","allowedMergeMethods":["SQUASH"],"requiredReviewThreadResolution":false,"requiredApprovingReviewCount":0,"requireCodeOwnerReview":false,"requireLastPushApproval":false,"requiredReviewers":[]}},
{"type":"DELETION","parameters":null},{"type":"NON_FAST_FORWARD","parameters":null},{"type":"REQUIRED_LINEAR_HISTORY","parameters":null}]}}}}}}`

// approved is gateJSON with the approval in.
var approved = []string{`"REVIEW_REQUIRED"`, `"APPROVED"`, `"BLOCKED"`, `"CLEAN"`}

// rulesets is a gh that answers what this account may do to each ruleset,
// by its path, and fails for any other. asked collects the paths.
type rulesets struct {
	can   map[string]string
	asked []string
}

func (r *rulesets) run(args ...string) ([]byte, error) {
	path := args[len(args)-1]
	r.asked = append(r.asked, path)
	if can, ok := r.can[path]; ok {
		return []byte(`{"id":1,"enforcement":"active","current_user_can_bypass":` + can + `}`), nil
	}
	return nil, errors.New("gh api: gh: Not Found (HTTP 404): exit status 1")
}

// The two rulesets of this repository, and what its owner may do to them.
const approvalSet, plainSet = "repos/o/r/rulesets/24424922", "repos/o/r/rulesets/24424921"

func ownRulesets() *rulesets {
	return &rulesets{can: map[string]string{approvalSet: `"pull_requests_only"`, plainSet: `"never"`}}
}

// decide edits gateJSON by from, to pairs and decides on it.
func decide(t *testing.T, bypass bool, method string, edits ...string) MergeDecision {
	t.Helper()
	got, err := decideWith(t, ownRulesets(), bypass, method, edits...)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func decideWith(t *testing.T, sets *rulesets, bypass bool, method string, edits ...string) (MergeDecision, error) {
	t.Helper()
	text := gateJSON
	for i := 0; i < len(edits); i += 2 {
		if !strings.Contains(text, edits[i]) {
			t.Fatalf("the answer has no %s to replace", edits[i])
		}
		text = strings.Replace(text, edits[i], edits[i+1], 1)
	}
	v, err := ReadMerge(func(...string) ([]byte, error) { return []byte(text), nil }, "o/r", 9, "abc")
	if err != nil {
		t.Fatal(err)
	}
	return v.Decide(sets.run, "o/r", "abc", method, bypass)
}

// TestDecideMerges: an approved, green pull request merges without a
// bypass, whatever the setting, and one that lacks only the approval merges
// with --admin when the setting is on and waits when it is off.
func TestDecideMerges(t *testing.T) {
	for _, bypass := range []bool{false, true} {
		if got := decide(t, bypass, "squash", approved...); got != (MergeDecision{}) {
			t.Errorf("approved, bypass %v: %+v", bypass, got)
		}
	}
	if got := decide(t, false, "squash"); got.Why != "needs an approval" || got.Admin {
		t.Errorf("no approval, bypass off: %+v", got)
	}
	if got := decide(t, true, "squash"); got != (MergeDecision{Admin: true}) {
		t.Errorf("no approval, bypass on: %+v", got)
	}
}

// TestDecideWaits: each thing that stops a merge does, approved with the
// bypass off and unapproved with it on alike: the bypass forgives nothing
// but the approval.
func TestDecideWaits(t *testing.T) {
	run := `"name":"linux","status":"COMPLETED","conclusion":"SUCCESS"`
	for _, c := range []struct {
		name, from, to, why string
		unsettled           bool
	}{
		{"closed", `"OPEN"`, `"CLOSED"`, "not open", false},
		{"merged", `"OPEN"`, `"MERGED"`, "not open", false},
		{"draft", `"isDraft":false`, `"isDraft":true`, "draft", false},
		{"pushed", `"headRefOid":"abc"`, `"headRefOid":"def"`, "new commit", true},
		{"pushed, commits first", `"oid":"abc"`, `"oid":"def"`, "new commit", true},
		{"conflict", `"MERGEABLE"`, `"CONFLICTING"`, "conflicts with main", false},
		{"mergeability unknown", `"MERGEABLE"`, `"UNKNOWN"`, "checking for conflicts", true},
		{"mergeability missing", `"mergeable":"MERGEABLE",`, ``, "checking for conflicts", true},
		{"queue", `"isMergeQueueEnabled":false`, `"isMergeQueueEnabled":true`, "merge queue", false},
		{"changes requested", `"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}`, `"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[{"state":"CHANGES_REQUESTED"}]}`, "changes requested", false},
		{"failed", run, `"name":"linux","status":"COMPLETED","conclusion":"FAILURE"`, "failed: linux", false},
		{"cancelled", run, `"name":"linux","status":"COMPLETED","conclusion":"CANCELLED"`, "failed: linux", false},
		{"running", run, `"name":"linux","status":"IN_PROGRESS","conclusion":null`, "running: linux", true},
		{"no conclusion", run, `"name":"linux","status":"COMPLETED","conclusion":null`, "running: linux", true},
		{"a check of a kind pitwall does not know", `{"__typename":"StatusContext","context":"docs"`, `{"__typename":"Other","name":"docs"`, "running: docs", true},
		{"status failed", `"state":"SUCCESS"`, `"state":"ERROR"`, "failed: docs", false},
		{"status expected", `"state":"SUCCESS"`, `"state":"EXPECTED"`, "running: docs", true},
		{"required missing", `"name":"linux"`, `"name":"lint"`, "required checks missing: linux", false},
		{"next job not created yet", `{"status":"COMPLETED","conclusion":"SUCCESS","workflowRun"`, `{"status":"IN_PROGRESS","conclusion":null,"workflowRun"`, "workflow is still running", true},
		{"workflow waits for approval", `"conclusion":"SUCCESS","workflowRun"`, `"conclusion":"ACTION_REQUIRED","workflowRun"`, "did not pass", false},
		{"workflow failed without a failed check", `"conclusion":"SUCCESS","workflowRun"`, `"conclusion":"FAILURE","workflowRun"`, "did not pass", false},
		{"workflow cancelled without a check", `"conclusion":"SUCCESS","workflowRun"`, `"conclusion":"CANCELLED","workflowRun"`, "did not pass", false},
		{"workflow timed out", `"conclusion":"SUCCESS","workflowRun"`, `"conclusion":"TIMED_OUT","workflowRun"`, "did not pass", false},
		{"rules unreadable", `"rules":{"pageInfo":{"hasNextPage":false},"nodes":[`, `"rules":{"pageInfo":{"hasNextPage":false},"nodes":null,"x":[`, "did not send", true},
		{"reviews unreadable", `"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}`, `"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":null}`, "did not send", true},
		{"a review unreadable", `"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]}`, `"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[null]}`, "did not send", true},
		{"thread list unreadable", `"nodes":[{"isResolved":true}]`, `"nodes":null`, "did not send", true},
		{"suites unreadable", `"checkSuites":{`, `"x":{`, "did not send", true},
		{"required checks unreadable", `"requiredStatusChecks":[`, `"requiredStatusChecks":null,"x":[`, "unreadable", true},
		{"draft missing", `"isDraft":false,`, ``, "did not send", true},
		{"queue missing", `,"isMergeQueueEnabled":false`, ``, "did not send", true},
		{"no rollup", `"statusCheckRollup":{`, `"statusCheckRollup":null,"x":{`, "no checks", true},
		{"unresolved thread", `"isResolved":true`, `"isResolved":false`, "unresolved review threads", false},
		{"threads unreadable", `"reviewThreads":{`, `"x":{`, "did not send", true},
		{"more checks than read", `"contexts":{"pageInfo":{"hasNextPage":false}`, `"contexts":{"pageInfo":{"hasNextPage":true}`, "more than 100", false},
		{"no base branch", `"baseRef":{`, `"baseRef":null,"x":{`, "incomplete", true},
		{"a rule with no type", `"type":"DELETION"`, `"type":null`, "unreadable", true},
		{"a rule with no parameters", `"parameters":{"__typename":"RequiredStatusChecksParameters"`, `"parameters":null,"x":{"__typename":"RequiredStatusChecksParameters"`, "unreadable", true},
	} {
		for _, bypass := range []bool{false, true} {
			edits := []string{c.from, c.to}
			if !bypass {
				edits = append(edits, approved...)
			}
			got := decide(t, bypass, "squash", edits...)
			if !strings.Contains(got.Why, c.why) || got.Admin || got.Unsettled != c.unsettled {
				t.Errorf("%s, bypass %v: %+v, want %q", c.name, bypass, got, c.why)
			}
		}
	}
	if got := decide(t, true, "squash", `"REVIEW_REQUIRED"`, `"CHANGES_REQUESTED"`); got.Why != "changes requested" {
		t.Errorf("changes requested by the decision: %+v", got)
	}
}

// TestDecideMergeState: with the approval in, GitHub's own verdict still
// has to be clean.
func TestDecideMergeState(t *testing.T) {
	for state, why := range map[string]string{"BLOCKED": "block it", "BEHIND": "behind main", "DIRTY": "conflicts", "UNSTABLE": "still working out", "UNKNOWN": "still working out", "NEW": "still working out"} {
		if got := decide(t, true, "squash", `"REVIEW_REQUIRED"`, `"APPROVED"`, `"BLOCKED"`, `"`+state+`"`); !strings.Contains(got.Why, why) || got.Admin {
			t.Errorf("%s: %+v, want %q", state, got, why)
		}
	}
	// why: with no approval but no block either, there is nothing to bypass.
	if got := decide(t, true, "squash", `"BLOCKED"`, `"CLEAN"`); got.Why == "" {
		t.Errorf("review required but clean: %+v", got)
	}
}

// TestDecideBypassOnlyApproval: gh pr merge --admin skips every rule, so
// the bypass stops at any rule pitwall has not checked itself.
func TestDecideBypassOnlyApproval(t *testing.T) {
	classic := func(update, protection string) []string {
		return []string{`"viewerCanMergeAsAdmin":false`, `"viewerCanMergeAsAdmin":true`,
			`"refUpdateRule":null,"branchProtectionRule":null`, `"refUpdateRule":` + update + `,"branchProtectionRule":` + protection}
	}
	const update = `{"requiredStatusCheckContexts":["linux"],"requiresConversationResolution":false}`
	// protection is a rule that asks for nothing, but for what edits set.
	protection := func(edits ...string) string {
		text := `{"isAdminEnforced":false,"lockBranch":false,"requiresCommitSignatures":false,"requiresConversationResolution":false,"requiresDeployments":false,"requiresLinearHistory":false,"requiresStatusChecks":false,"requiresStrictStatusChecks":false,"restrictsPushes":false,"requiredStatusChecks":null}`
		for i := 0; i < len(edits); i += 2 {
			if !strings.Contains(text, edits[i]) {
				t.Fatalf("the protection has no %s", edits[i])
			}
			text = strings.Replace(text, edits[i], edits[i+1], 1)
		}
		return text
	}
	on := func(field string) string { return protection(`"`+field+`":false`, `"`+field+`":true`) }
	open := []string{`"isResolved":true`, `"isResolved":false`, `"requiredReviewThreadResolution":true`, `"requiredReviewThreadResolution":false`}
	for _, c := range []struct {
		name, method, why string
		edits             []string
	}{
		{"no right to bypass protection", "squash", "cannot bypass", classic(`null`, protection())[2:]},
		{"another rule", "squash", "cannot check: required deployments", []string{`"DELETION"`, `"REQUIRED_DEPLOYMENTS"`}},
		{"a new rule", "squash", "cannot check: something new", []string{`"DELETION"`, `"SOMETHING_NEW"`}},
		{"method", "rebase", "does not allow rebase merges", nil},
		{"merge commits", "merge", "main does not allow merge commits", nil},
		{"behind a strict base", "squash", "behind main", []string{`"strictRequiredStatusChecksPolicy":false`, `"strictRequiredStatusChecksPolicy":true`}},
		{"a strict base, distance unknown", "squash", "did not say whether it is behind main", []string{`"strictRequiredStatusChecksPolicy":false`, `"strictRequiredStatusChecksPolicy":true`, `"compare":{"behindBy":3}`, `"compare":null`}},
		{"a base that is not strict, distance unknown", "squash", "", []string{`"compare":{"behindBy":3}`, `"compare":null`}},
		{"a strict base, up to date", "squash", "", []string{`"strictRequiredStatusChecksPolicy":false`, `"strictRequiredStatusChecksPolicy":true`, `"behindBy":3`, `"behindBy":0`}},
		{"a required check from another app", "squash", "required checks missing: linux", []string{`"databaseId":15368`, `"databaseId":7`}},
		{"protection unreadable", "squash", "unreadable", classic(update, `null`)},
		{"protection for admins too", "squash", "branch protection", classic(update, on("isAdminEnforced"))},
		{"protection that wants deployments", "squash", "branch protection", classic(update, on("requiresDeployments"))},
		{"protection pitwall can check", "squash", "", classic(update, protection(`"requiredStatusChecks":null`, `"requiredStatusChecks":[{"context":"linux","app":{"databaseId":15368}},{"context":"docs","app":null}]`))},
		{"a check protection wants", "squash", "required checks missing: e2e", classic(update, protection(`"requiredStatusChecks":null`, `"requiredStatusChecks":[{"context":"e2e","app":null}]`))},
		{"protection for others only, a thread open", "squash", "unresolved review threads", append(classic(`null`, on("requiresConversationResolution")), open...)},
		{"protection that does not ask about threads, one open", "squash", "", append(classic(`null`, protection()), open...)},
		{"protection silent about threads", "squash", "unreadable", classic(`null`, protection(`"requiresConversationResolution":false,`, ``))},
		{"protection silent about its checks", "squash", "unreadable", classic(`null`, on("requiresStatusChecks"))},
		{"protection silent about admins", "squash", "unreadable", classic(`null`, protection(`"isAdminEnforced":false,`, ``))},
		{"a rule silent about threads", "squash", "unreadable", []string{`,"requiredReviewThreadResolution":true`, ``}},
		{"a rule silent about a strict base", "squash", "unreadable", []string{`"strictRequiredStatusChecksPolicy":false,`, ``}},
	} {
		got := decide(t, true, c.method, c.edits...)
		if c.why == "" && got != (MergeDecision{Admin: true}) || c.why != "" && (got.Admin || !strings.Contains(got.Why, c.why)) {
			t.Errorf("%s: %+v, want %q", c.name, got, c.why)
		}
	}
}

// TestDecideLive: the owner's bypass on the answer GitHub gave for this
// repository's #855 on 22 December 2026, when all it lacked was an approval.
// viewerCanMergeAsAdmin is false there, and the ruleset the owner cannot
// bypass asks for no approval, so it is not read and does not stop the merge.
func TestDecideLive(t *testing.T) {
	out, err := os.ReadFile(filepath.Join("testdata", "merge-live.json"))
	if err != nil {
		t.Fatal(err)
	}
	const head = "d01dd5220c549c6cd05358d0cd518a7fab8f9c95"
	v, err := ReadMerge(func(...string) ([]byte, error) { return out, nil }, "o/r", 855, head)
	if err != nil {
		t.Fatal(err)
	}
	if v.CanBypass {
		t.Error("viewerCanMergeAsAdmin is true, so this no longer tests the rulesets")
	}
	sets := ownRulesets()
	if got, err := v.Decide(sets.run, "o/r", head, "squash", true); err != nil || got != (MergeDecision{Admin: true}) || !slices.Equal(sets.asked, []string{approvalSet}) {
		t.Errorf("bypass on: %+v, %v, asked %q", got, err, sets.asked)
	}
	sets = ownRulesets()
	if got, err := v.Decide(sets.run, "o/r", head, "squash", false); err != nil || got.Why != "needs an approval" || got.Admin || sets.asked != nil {
		t.Errorf("bypass off: %+v, %v, asked %q", got, err, sets.asked)
	}
}

// TestDecideRulesets: the bypass needs the right to skip every ruleset that
// asks for an approval, asks about no other, and waits when it cannot tell.
func TestDecideRulesets(t *testing.T) {
	// asks has ruleset 24424921 ask for an approval too, by field.
	asks := func(from, to string) []string {
		return []string{`"requiredReviewThreadResolution":false,"requiredApprovingReviewCount":0,"requireCodeOwnerReview":false,"requireLastPushApproval":false,"requiredReviewers":[]`,
			strings.Replace(`"requiredReviewThreadResolution":false,"requiredApprovingReviewCount":0,"requireCodeOwnerReview":false,"requireLastPushApproval":false,"requiredReviewers":[]`, from, to, 1)}
	}
	both, one := []string{approvalSet, plainSet}, []string{approvalSet}
	for _, c := range []struct {
		name, approval, plain string // what the account may do to each ruleset, "" for unreadable
		edits                 []string
		why                   string
		unsettled             bool
		asked                 []string
	}{
		{"pull requests only", `"pull_requests_only"`, `"never"`, nil, "", false, one},
		{"always", `"always"`, `"never"`, nil, "", false, one},
		{"never", `"never"`, `"always"`, nil, "cannot bypass", false, one},
		{"a value pitwall does not know", `"sometimes"`, `"always"`, nil, "did not say whether", true, one},
		{"no value", `null`, `"always"`, nil, "did not say whether", true, one},
		{"two that ask, both bypassed", `"always"`, `"pull_requests_only"`, asks(`Count":0`, `Count":2`), "", false, both},
		{"two that ask, one never", `"always"`, `"never"`, asks(`Count":0`, `Count":2`), "cannot bypass", false, both},
		{"a code owner", `"always"`, `"never"`, asks(`OwnerReview":false`, `OwnerReview":true`), "cannot bypass", false, both},
		{"approval of the last push", `"always"`, `"never"`, asks(`PushApproval":false`, `PushApproval":true`), "cannot bypass", false, both},
		{"a required reviewer", `"always"`, `"never"`, asks(`Reviewers":[]`, `Reviewers":[{"__typename":"X"}]`), "cannot bypass", false, both},
		{"one ruleset with two rules", `"always"`, `"never"`, append(asks(`Count":0`, `Count":2`), `"databaseId":24424921`, `"databaseId":24424922`), "", false, one},
		{"silent about approvals", `"always"`, `"always"`, []string{`"requiredApprovingReviewCount":1,`, ``}, "unreadable", true, nil},
		{"silent about reviewers", `"always"`, `"always"`, []string{`"requiredReviewers":[]`, `"requiredReviewers":null`}, "unreadable", true, nil},
		{"no ruleset named", `"always"`, `"always"`, []string{`"repositoryRuleset":{"databaseId":24424922}`, `"repositoryRuleset":null`}, "unreadable", true, nil},
		{"nothing asks for the approval", `"always"`, `"always"`, []string{`"requiredApprovingReviewCount":1,"requireCodeOwnerReview":true`, `"requiredApprovingReviewCount":0,"requireCodeOwnerReview":false`}, "unreadable", true, nil},
		{"a failed check", `"always"`, `"always"`, []string{`"conclusion":"SUCCESS"`, `"conclusion":"FAILURE"`}, "failed: linux", false, nil},
		{"approved", `"always"`, `"always"`, approved, "", false, nil},
	} {
		sets := &rulesets{can: map[string]string{approvalSet: c.approval, plainSet: c.plain}}
		got, err := decideWith(t, sets, true, "squash", c.edits...)
		if err != nil || !slices.Equal(sets.asked, c.asked) || got.Unsettled != c.unsettled || got.Admin != (c.why == "" && c.asked != nil) ||
			(c.why == "") != (got.Why == "") || !strings.Contains(got.Why, c.why) {
			t.Errorf("%s: %+v, %v, asked %q; want %q, asked %q", c.name, got, err, sets.asked, c.why, c.asked)
		}
	}
	// An unreadable ruleset is an error, and never a decision to merge.
	for name, run := range map[string]func(...string) ([]byte, error){
		"not found":  func(...string) ([]byte, error) { return nil, errors.New("HTTP 404") },
		"rate limit": func(...string) ([]byte, error) { return nil, ErrRateLimited },
		"no answer":  func(...string) ([]byte, error) { return nil, nil },
		"text":       func(...string) ([]byte, error) { return []byte("<html>"), nil },
	} {
		v, err := ReadMerge(func(...string) ([]byte, error) { return []byte(gateJSON), nil }, "o/r", 9, "abc")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := v.Decide(run, "o/r", "abc", "squash", true); err == nil || got.Admin || got.Why == "" || errors.Is(err, ErrRateLimited) != (name == "rate limit") {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// TestReadMergeErrors: a failed gh, an answer with errors and one without
// the pull request are errors, never an empty view.
func TestReadMergeErrors(t *testing.T) {
	for name, out := range map[string]string{
		"errors": `{"data":{"repository":{"pullRequest":{"state":"OPEN"}}},"errors":[{"message":"nope"}]}`,
		"null":   `{"data":{"repository":{"pullRequest":null}}}`,
		"text":   `<html>`,
	} {
		if _, err := ReadMerge(func(...string) ([]byte, error) { return []byte(out), nil }, "o/r", 9, "abc"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := ReadMerge(func(...string) ([]byte, error) { return nil, ErrRateLimited }, "o/r", 9, "abc"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("rate limit: %v", err)
	}
	if !json.Valid([]byte(gateJSON)) {
		t.Error("the fixture is not JSON")
	}
}

// TestReadMergeCompareFails: GitHub failing to compare the branches costs only
// the distance, though gh exits with an error for it. Any other error in the
// same answer, or a rate limit, still fails the read.
func TestReadMergeCompareFails(t *testing.T) {
	const compare = `{"message":"no such ref","path":["repository","pullRequest","baseRef","compare"]}`
	body := strings.Replace(gateJSON, `"compare":{"behindBy":3}`, `"compare":null`, 1)
	answer := func(errs string) []byte { return []byte(strings.TrimSuffix(body, "}") + `,"errors":[` + errs + `]}`) }
	exit := errors.New("gh api: gh: no such ref: exit status 1")
	read := func(out []byte, err error) (MergeView, error) {
		return ReadMerge(func(...string) ([]byte, error) { return out, err }, "o/r", 9, "abc")
	}
	v, err := read(answer(compare), exit)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v.Decide(ownRulesets().run, "o/r", "abc", "squash", true); err != nil || got != (MergeDecision{Admin: true}) {
		t.Errorf("a base that is not strict: %+v", got)
	}
	strict := true
	v.BaseRef.Rules.Nodes[1].Parameters.Strict = &strict
	if got, err := v.Decide(ownRulesets().run, "o/r", "abc", "squash", true); err != nil || got.Admin || !strings.Contains(got.Why, "did not say whether it is behind main") {
		t.Errorf("a strict base: %+v", got)
	}
	for name, c := range map[string]struct {
		out []byte
		err error
	}{
		"another error too": {answer(compare + `,{"message":"nope","path":["repository","pullRequest","reviewThreads"]}`), exit},
		"no path":           {answer(`{"message":"nope"}`), exit},
		"rate limit":        {answer(compare), ErrRateLimited},
		"gh failed alone":   {[]byte(body), exit},
		"no answer":         {nil, exit},
	} {
		if _, err := read(c.out, c.err); !errors.Is(err, c.err) {
			t.Errorf("%s: %v, want %v", name, err, c.err)
		}
	}
}

// TestRunKeepsFailedAnswer: gh api graphql prints an answer with errors in it
// and exits 1, and Run gives both.
func TestRunKeepsFailedAnswer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake gh is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho '{\"errors\":[]}'\necho 'gh: nope' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := Run(t.Context(), dir, "api", "graphql")
	if err == nil || strings.TrimSpace(string(out)) != `{"errors":[]}` {
		t.Fatalf("%q, %v", out, err)
	}
}

func TestHeadMoved(t *testing.T) {
	if !HeadMoved(errors.New("gh pr merge: GraphQL: Head branch was modified. Review and try the merge again. (mergePullRequest): exit status 1")) || HeadMoved(errors.New("gh pr merge: not mergeable")) || HeadMoved(nil) {
		t.Error("HeadMoved misreads gh's answer")
	}
}
