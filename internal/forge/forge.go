// Package forge reads GitHub pull requests through conditional REST requests
// authenticated by gh, and fetches issue and review prompts on demand.
package forge

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/nowindow"
)

var (
	// ErrNoGH is gh missing, logged out, or the repo not on GitHub: there
	// is nothing to show.
	ErrNoGH = errors.New("gh cannot answer: missing, logged out, or no GitHub remote")
	// ErrRateLimited is GitHub refusing for its rate limit.
	ErrRateLimited = errors.New("GitHub rate limit")
)

// Fields describes the sidebar fields accepted by Parse.
const Fields = "number,state,isDraft,url,reviewDecision,mergeable,statusCheckRollup,mergeStateStatus,latestReviews,headRefOid,baseRefName,commits,mergedAt"

// View is the pull request of the branch checked out at dir, nil when it
// has none.
func View(ctx context.Context, dir string) (*model.PR, error) {
	return NewPoller().View(ctx, dir)
}

// ViewRef is pull request ref, a number or a head branch, of the repository
// at dir; nil when it has none.
func ViewRef(ctx context.Context, dir, ref string) (*model.PR, error) {
	out, err := gh(ctx, dir, "pr", "view", ref, "--json", Fields)
	if err != nil || out == nil {
		return nil, err
	}
	pr, err := Parse(out)
	if err != nil {
		return nil, err
	}
	return &pr, nil
}

// Base is the branch pull request number of the repository at dir merges
// into, such as "main".
func Base(ctx context.Context, dir string, number int) (string, error) {
	out, err := gh(ctx, dir, "pr", "view", strconv.Itoa(number), "--json", "baseRefName", "--jq", ".baseRefName")
	return strings.TrimSpace(string(out)), err
}

// Run is gh: it runs gh with args in dir and returns its stdout.
func Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return gh(ctx, dir, args...)
}

// gh runs gh with args in dir and returns its stdout, nil when gh found
// nothing. A failed gh's stdout comes with the error: gh api prints an
// answer that has errors in it. gh never prompts: it runs without a terminal and with prompts
// disabled.
func gh(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath("gh"); err != nil {
		return nil, ErrNoGH
	}
	cmd := ghCmd(ctx, dir, args...)
	// why: a credential helper gh's git starts can hold the output pipe past the deadline.
	childproc.Bound(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if err = failed(args, stderr.Bytes(), err); err == nil {
			return nil, nil
		}
		return out, err
	}
	return out, nil
}

// ghCmd is gh with args in dir, with no terminal, prompt or color, and with
// the git gh runs itself as guarded as pitwall's own.
func ghCmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return ghCmdEnv(ctx, dir, nil, args...)
}

func ghCmdEnv(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	nowindow.Set(cmd)
	if env == nil {
		env = os.Environ()
	}
	// why: GH_REPO would point every gh command at another repository than dir's.
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, "GH_REPO=") })
	env, err := gitstat.Env(ctx, dir, append(env, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1",
		"GIT_ASKPASS=", "SSH_ASKPASS_REQUIRE=never", "GCM_INTERACTIVE=never"))
	cmd.Env = env
	// why: with no git there is none to guard, and gh answers much without it.
	if err != nil && !errors.Is(err, exec.ErrNotFound) {
		cmd.Err = err
	}
	return cmd
}

// failed is what gh args failing with stderr and err means: nil when it
// found nothing.
func failed(args []string, stderr []byte, err error) error {
	msg := strings.ToLower(string(stderr))
	var exit *exec.ExitError
	switch {
	case strings.Contains(msg, "no pull requests found"):
		return nil
	case strings.Contains(msg, "rate limit"):
		return ErrRateLimited
	case errors.As(err, &exit) && exit.ExitCode() == 4, // gh's "authentication required"
		strings.Contains(msg, "gh auth login"),
		strings.Contains(msg, "none of the git remotes"),
		strings.Contains(msg, "not a git repository"),
		strings.Contains(msg, "has disabled issues"):
		return ErrNoGH
	}
	return fmt.Errorf("gh %s: %s: %w", strings.Join(args[:min(2, len(args))], " "), strings.TrimSpace(string(stderr)), err)
}

// ghPR is gh pr view --json Fields.
type ghPR struct {
	Number         int        `json:"number"`
	State          string     `json:"state"`
	IsDraft        bool       `json:"isDraft"`
	URL            string     `json:"url"`
	ReviewDecision string     `json:"reviewDecision"`
	Mergeable      string     `json:"mergeable"`
	MergeState     string     `json:"mergeStateStatus"` // CLEAN, BEHIND, BLOCKED, DIRTY, DRAFT, UNKNOWN, UNSTABLE...
	Head           string     `json:"headRefOid"`
	Base           string     `json:"baseRefName"`
	MergedAt       time.Time  `json:"mergedAt"`
	Reviews        []ghReview `json:"latestReviews"`
	Commits        []ghCommit `json:"commits"`
	Checks         []ghCheck  `json:"statusCheckRollup"`
}

type ghReview struct {
	ID     string `json:"id"`
	Author struct {
		Login string `json:"login"`
	} `json:"author"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submittedAt"`
}
type ghCommit struct {
	CommittedDate time.Time `json:"committedDate"`
}
type ghCheck struct {
	Type        string    `json:"__typename"`
	Name        string    `json:"name"`
	Context     string    `json:"context"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	State       string    `json:"state"`
	DetailsURL  string    `json:"detailsUrl"`
	TargetURL   string    `json:"targetUrl"`
	Workflow    string    `json:"workflowName"`
	StartedAt   time.Time `json:"startedAt"`
	CompletedAt time.Time `json:"completedAt"`
}

// status is c's outcome as model.Check.Status names it.
func (c ghCheck) status() string {
	if c.Type == "StatusContext" {
		switch c.State {
		case "SUCCESS":
			return "success"
		case "PENDING", "EXPECTED":
			return "pending"
		}
		return "failure"
	}
	if c.Status != "COMPLETED" {
		return "pending"
	}
	switch c.Conclusion {
	case "SUCCESS", "CANCELLED", "SKIPPED", "NEUTRAL":
		return strings.ToLower(c.Conclusion)
	case "ACTION_REQUIRED":
		return "action-required"
	}
	return "failure" // FAILURE, TIMED_OUT, STARTUP_FAILURE, STALE
}

// Parse reads gh pr view --json Fields.
func Parse(data []byte) (model.PR, error) {
	var g ghPR
	if err := json.Unmarshal(data, &g); err != nil {
		return model.PR{}, err
	}
	return parse(g), nil
}

func parse(g ghPR) model.PR {
	pr := model.PR{Number: g.Number, State: model.PRState(strings.ToLower(g.State)), Draft: g.IsDraft, URL: g.URL, Conflicts: g.Mergeable == "CONFLICTING"}
	switch g.ReviewDecision {
	case "APPROVED":
		pr.Review = model.ReviewApproved
	case "CHANGES_REQUESTED":
		pr.Review = model.ReviewChanges
	case "REVIEW_REQUIRED":
		pr.Review = model.ReviewRequired
	}
	for _, c := range g.Checks {
		ch := model.Check{Name: c.Name, Status: c.status(), URL: cmp.Or(c.DetailsURL, c.TargetURL), Workflow: c.Workflow, Started: c.StartedAt, Finished: c.CompletedAt}
		if c.Type == "StatusContext" {
			ch.Name = c.Context
			switch c.State {
			case "SUCCESS":
				ch.State = model.CheckPass
			case "PENDING", "EXPECTED":
				ch.State = model.CheckPending
			default: // FAILURE, ERROR
				ch.State = model.CheckFail
			}
		} else {
			// As gh pr checks buckets them, but cancelled counts as failed:
			// it did not pass, and gh run rerun --failed runs it again.
			switch {
			case c.Status != "COMPLETED":
				ch.State = model.CheckPending
			case c.Conclusion == "SUCCESS":
				ch.State = model.CheckPass
			case c.Conclusion == "NEUTRAL" || c.Conclusion == "SKIPPED":
				ch.State = model.CheckSkip
			default: // FAILURE, CANCELLED, TIMED_OUT, ACTION_REQUIRED, STARTUP_FAILURE, STALE
				ch.State = model.CheckFail
			}
		}
		pr.Checks = append(pr.Checks, ch)
	}
	for _, r := range g.Reviews {
		if r.State == "CHANGES_REQUESTED" {
			id := r.ID
			if id == "" && !r.SubmittedAt.IsZero() {
				id = r.Author.Login + ":" + r.SubmittedAt.UTC().Format(time.RFC3339Nano)
			}
			if id != "" {
				pr.ChangeRequests = append(pr.ChangeRequests, id)
			}
		}
	}
	pr.Head, pr.Base, pr.MergedAt = g.Head, g.Base, g.MergedAt
	pr.Reason, pr.Detail = readiness(g, pr)
	return pr
}

// Adapted from forge (MIT): internal/land/pr.go (PRState)

// readiness is the one reason pr, parsed from g, is not ready to merge. The
// first rule that matches wins: merged or closed; conflicting; a check
// failed; changes requested, awaiting re-review when the review is older
// than the last commit; a check runs or GitHub has not worked out
// mergeability yet; a draft, no approval, or blocked by branch protection;
// else ready.
func readiness(g ghPR, pr model.PR) (model.Reason, string) {
	switch pr.State {
	case model.PRMerged:
		return model.ReasonMerged, "merged"
	case model.PRClosed:
		return model.ReasonClosed, "closed without merging"
	}
	if g.Mergeable == "CONFLICTING" || g.MergeState == "DIRTY" {
		base := g.Base
		if base == "" {
			base = "the base branch"
		}
		return model.ReasonConflicting, "conflicts with " + base
	}
	if failed := pr.Failed(); len(failed) > 0 {
		return model.ReasonChecksFailing, listText(failed)
	}
	// ponytail: the last commit's date stands in for the last push, which
	// gh does not report; a review between a commit and its push counts as
	// newer.
	var pushed time.Time
	if n := len(g.Commits); n > 0 {
		pushed = g.Commits[n-1].CommittedDate
	}
	var requested []string
	approved, fresh := false, false
	for _, r := range g.Reviews {
		switch r.State {
		case "CHANGES_REQUESTED":
			requested = append(requested, r.Author.Login)
			fresh = fresh || r.SubmittedAt.After(pushed)
		case "APPROVED":
			approved = true
		}
	}
	if g.ReviewDecision == "CHANGES_REQUESTED" || g.ReviewDecision == "" && len(requested) > 0 {
		switch {
		case len(requested) == 0:
			return model.ReasonChangesRequested, "changes requested"
		case !fresh:
			return model.ReasonChangesRequested, "by " + strings.Join(requested, ", ") + ", awaiting re-review"
		}
		return model.ReasonChangesRequested, "by " + strings.Join(requested, ", ")
	}
	var pending []string
	for _, c := range pr.Checks {
		if c.State == model.CheckPending {
			pending = append(pending, c.Name)
		}
	}
	if g.Mergeable == "UNKNOWN" || g.Mergeable == "" || g.MergeState == "UNKNOWN" {
		pending = append(pending, "mergeability")
	}
	if len(pending) > 0 {
		return model.ReasonChecksPending, listText(pending)
	}
	switch {
	case g.IsDraft || g.MergeState == "DRAFT":
		return model.ReasonReviewRequired, "draft"
	case g.ReviewDecision != "APPROVED" && (g.ReviewDecision != "" || !approved):
		return model.ReasonReviewRequired, "no approving review"
	case g.MergeState == "BLOCKED":
		return model.ReasonReviewRequired, "merge blocked by branch protection"
	}
	return model.ReasonReady, "approved, checks green, mergeable"
}

// listText joins items, at most three, with "+n more".
func listText(items []string) string {
	if len(items) <= 3 {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:3], ", ") + fmt.Sprintf(" +%d more", len(items)-3)
}

// Polling intervals for branches sharing a repository REST snapshot.
const (
	OpenEvery  = time.Minute      // an open PR, whose checks and review move
	QuietEvery = 5 * time.Minute  // no PR, or a closed one
	NoGHEvery  = 15 * time.Minute // gh missing, logged out, or no GitHub remote
	// MergedEvery is for a merged PR, which is final: only a change of
	// branch, or a gh command ending in one of its tabs, asks sooner.
	MergedEvery = 24 * time.Hour
	// RateLimitPause is the fallback for PR readers without budget headers.
	RateLimitPause = 15 * time.Minute
	// MaxBackoff caps the wait after errors in a row, which doubles from a
	// minute.
	MaxBackoff = 30 * time.Minute
	// HiddenTimes stretches the open, quiet, no-gh and error waits while no
	// window has focus.
	HiddenTimes = 5
)

// Next is how long after View answered pr and err to run it again for the
// same branch. fails is how many answers in a row, this one included, were
// errors other than ErrNoGH and ErrRateLimited; hidden is whether no window
// has focus.
func Next(pr *model.PR, err error, fails int, hidden bool) time.Duration {
	var d time.Duration
	switch {
	case errors.Is(err, ErrRateLimited):
		return RateLimitPause
	case errors.Is(err, ErrNoGH):
		d = NoGHEvery
	case err != nil:
		d = min(time.Minute<<min(max(fails-1, 0), 5), MaxBackoff)
	case pr != nil && pr.State == model.PRMerged:
		return MergedEvery
	case pr != nil && pr.State == model.PROpen:
		d = OpenEvery
	default:
		d = QuietEvery
	}
	if hidden {
		d *= HiddenTimes
	}
	return d
}
