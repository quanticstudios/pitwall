package forge

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// gateJSON is GitHub's answer for a pull request into a branch with this
// repository's own rules: an approval, resolved threads and two checks from
// GitHub Actions. Nothing is wrong with it but the missing approval.
const gateJSON = `{"data":{"repository":{"pullRequest":{
"state":"OPEN","isDraft":false,"headRefOid":"abc","baseRefName":"main","mergeable":"MERGEABLE","mergeStateStatus":"BLOCKED",
"reviewDecision":"REVIEW_REQUIRED","viewerCanMergeAsAdmin":true,"isMergeQueueEnabled":false,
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
{"type":"PULL_REQUEST","parameters":{"__typename":"PullRequestParameters","allowedMergeMethods":["SQUASH"],"requiredReviewThreadResolution":true}},
{"type":"REQUIRED_STATUS_CHECKS","parameters":{"__typename":"RequiredStatusChecksParameters","strictRequiredStatusChecksPolicy":false,"requiredStatusChecks":[{"context":"linux","integrationId":15368},{"context":"mac","integrationId":15368}]}},
{"type":"DELETION","parameters":null},{"type":"NON_FAST_FORWARD","parameters":null},{"type":"REQUIRED_LINEAR_HISTORY","parameters":null}]}}}}}}`

// approved is gateJSON with the approval in.
var approved = []string{`"REVIEW_REQUIRED"`, `"APPROVED"`, `"BLOCKED"`, `"CLEAN"`}

// decide edits gateJSON by from, to pairs and decides on it.
func decide(t *testing.T, bypass bool, method string, edits ...string) MergeDecision {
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
	return v.Decide("abc", method, bypass)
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
		return []string{`"refUpdateRule":null,"branchProtectionRule":null`, `"refUpdateRule":` + update + `,"branchProtectionRule":` + protection}
	}
	const update = `{"requiredStatusCheckContexts":["linux"],"requiresConversationResolution":false}`
	for _, c := range []struct {
		name, method, why string
		edits             []string
	}{
		{"no right to bypass", "squash", "cannot bypass", []string{`"viewerCanMergeAsAdmin":true`, `"viewerCanMergeAsAdmin":false`}},
		{"another rule", "squash", "cannot check: required deployments", []string{`"DELETION"`, `"REQUIRED_DEPLOYMENTS"`}},
		{"a new rule", "squash", "cannot check: something new", []string{`"DELETION"`, `"SOMETHING_NEW"`}},
		{"method", "rebase", "does not allow a rebase merge", nil},
		{"merge commits", "merge", "does not allow", nil},
		{"behind a strict base", "squash", "behind main", []string{`"strictRequiredStatusChecksPolicy":false`, `"strictRequiredStatusChecksPolicy":true`}},
		{"a strict base, distance unknown", "squash", "behind main", []string{`"strictRequiredStatusChecksPolicy":false`, `"strictRequiredStatusChecksPolicy":true`, `"compare":{"behindBy":3}`, `"compare":null`}},
		{"a strict base, up to date", "squash", "", []string{`"strictRequiredStatusChecksPolicy":false`, `"strictRequiredStatusChecksPolicy":true`, `"behindBy":3`, `"behindBy":0`}},
		{"a required check from another app", "squash", "required checks missing: linux", []string{`"databaseId":15368`, `"databaseId":7`}},
		{"protection unreadable", "squash", "unreadable", classic(update, `null`)},
		{"protection for admins too", "squash", "branch protection", classic(update, `{"isAdminEnforced":true}`)},
		{"protection that wants deployments", "squash", "branch protection", classic(update, `{"requiresDeployments":true}`)},
		{"protection pitwall can check", "squash", "", classic(update, `{"requiredStatusChecks":[{"context":"linux","app":{"databaseId":15368}},{"context":"docs","app":null}]}`)},
		{"a check protection wants", "squash", "required checks missing: e2e", classic(update, `{"requiredStatusChecks":[{"context":"e2e","app":null}]}`)},
	} {
		got := decide(t, true, c.method, c.edits...)
		if c.why == "" && got != (MergeDecision{Admin: true}) || c.why != "" && (got.Admin || !strings.Contains(got.Why, c.why)) {
			t.Errorf("%s: %+v, want %q", c.name, got, c.why)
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

func TestHeadMoved(t *testing.T) {
	if !HeadMoved(errors.New("gh pr merge: GraphQL: Head branch was modified. Review and try the merge again. (mergePullRequest): exit status 1")) || HeadMoved(errors.New("gh pr merge: not mergeable")) || HeadMoved(nil) {
		t.Error("HeadMoved misreads gh's answer")
	}
}
