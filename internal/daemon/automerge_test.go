package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/web"
)

// greenAnswer is GitHub's answer to the fresh check for a pull request that
// may merge; edits replace text in it.
const greenAnswer = `{"data":{"repository":{"pullRequest":{
"state":"OPEN","isDraft":false,"headRefOid":"HEAD","baseRefName":"main","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN",
"reviewDecision":"APPROVED","viewerCanMergeAsAdmin":false,"isMergeQueueEnabled":false,
"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[]},
"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]},
"commits":{"nodes":[{"commit":{"oid":"HEAD",
"statusCheckRollup":{"contexts":{"pageInfo":{"hasNextPage":false},"nodes":[
{"__typename":"CheckRun","name":"ci","status":"COMPLETED","conclusion":"SUCCESS","checkSuite":{"app":{"databaseId":1}}}]}},
"checkSuites":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}]},
"baseRef":{"compare":{"behindBy":0},"refUpdateRule":null,"branchProtectionRule":null,
"rules":{"pageInfo":{"hasNextPage":false},"nodes":[
{"type":"PULL_REQUEST","repositoryRuleset":{"databaseId":7},"parameters":{"allowedMergeMethods":["SQUASH","REBASE"],"requiredReviewThreadResolution":true,"requiredApprovingReviewCount":1,"requireCodeOwnerReview":false,"requireLastPushApproval":false,"requiredReviewers":[]}},
{"type":"REQUIRED_STATUS_CHECKS","parameters":{"strictRequiredStatusChecksPolicy":false,"requiredStatusChecks":[{"context":"ci","integrationId":1}]}}]}}}}}}`

// greenHub is a daemon with tab w on branch fix and pull request 9, and a
// fake GitHub: pr is what the poll sees, edits change the fresh check's
// answer, and calls are the gh commands that ran.
type greenHub struct {
	t        *testing.T
	d        *Daemon
	f        *fakes
	now      time.Time
	pr       *model.PR
	prErr    error
	head     string // the head the fresh check answers with, "" for pr's
	edits    []string
	readErr  error
	can      string // current_user_can_bypass of the ruleset that asks for the approval
	canErr   error
	mergeErr error
	onMerge  func()
	branch   string
	calls    []string
	tab      string
	onRead   func() // before the fresh check answers; behind sets these two
	onSave   func(model.State)
	saveMu   sync.Mutex
	saved    model.State // behind's last save
}

func newGreenHub(t *testing.T, config string) *greenHub {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	must(t, os.MkdirAll(filepath.Join(dir, "pitwall"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "pitwall", "config.toml"), []byte(config), 0o600))
	h := &greenHub{t: t, tab: "w", f: &fakes{statsCalls: map[string]int{}}, now: time.Now(), branch: "fix", can: "pull_requests_only", pr: &model.PR{
		Number: 9, State: model.PROpen, Head: "aaaaaaaaaa", Base: "main", URL: "https://github.com/o/r/pull/9", Review: model.ReviewApproved,
		Checks: []model.Check{{Name: "ci", State: model.CheckPass}}}}
	h.d = newDaemon(t, h.options())
	h.d.st.Sessions = []model.Session{{ID: "s", Name: "s"}}
	h.d.st.Workspaces = []model.Workspace{{ID: "w", SessionID: "s", Branch: "fix", Path: "/r"}}
	return h
}

func (h *greenHub) options() Options {
	o := h.f.options()
	o.Branch = func(context.Context, string) (string, bool) { return h.branch, true }
	o.PR = func(context.Context, string) (*model.PR, error) {
		if h.pr == nil {
			return nil, h.prErr
		}
		pr := *h.pr
		return &pr, h.prErr
	}
	o.GH = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "pr" {
			h.calls = append(h.calls, strings.Join(args, " "))
			if h.onMerge != nil {
				h.onMerge()
			}
			return nil, h.mergeErr
		}
		if args[1] == "repos/o/r/rulesets/7" {
			h.calls = append(h.calls, "ruleset")
			return []byte(`{"current_user_can_bypass":"` + h.can + `"}`), h.canErr
		}
		h.calls = append(h.calls, "read")
		head := h.head
		if head == "" {
			head = h.pr.Head
		}
		text := strings.ReplaceAll(greenAnswer, "HEAD", head)
		for i := 0; i < len(h.edits); i += 2 {
			if !strings.Contains(text, h.edits[i]) {
				h.t.Errorf("the answer has no %s", h.edits[i])
			}
			text = strings.Replace(text, h.edits[i], h.edits[i+1], 1)
		}
		return []byte(text), h.readErr
	}
	return o
}

// tick polls and moves the switch one step, after time.
func (h *greenHub) tick(after time.Duration) model.AutoMerge {
	h.now = h.now.Add(after)
	h.d.pollPRs(context.Background(), h.now)
	h.d.mergeGreens(context.Background(), h.now)
	h.d.worktreeJobs.Wait()
	return h.auto()
}

func (h *greenHub) auto() model.AutoMerge {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	return h.d.workspace(h.tab).AutoMerge
}

func (h *greenHub) set(on bool) {
	h.t.Helper()
	if err := h.d.setMergeWhenGreen(proto.MergeWhenGreen{WorkspaceID: h.tab, On: on}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *greenHub) want(calls ...string) {
	h.t.Helper()
	if !slices.Equal(h.calls, calls) {
		h.t.Fatalf("gh ran\n%q\nwant\n%q", h.calls, calls)
	}
	h.calls = nil
}

const mergeA = "pr merge 9 --repo o/r --squash --match-head-commit aaaaaaaaaa"

// next is longer than any poll interval.
const next = 6 * time.Minute

// TestMergeWhenGreen: the switch is off until the user turns it on, waits
// without a GitHub call while checks run, then reads once and merges the
// commit it read by [git] merge_method, and is off after.
func TestMergeWhenGreen(t *testing.T) {
	h := newGreenHub(t, "[git]\nmerge_method = \"rebase\"\n")
	if am := h.tick(0); am != (model.AutoMerge{}) {
		t.Fatalf("a new tab's switch: %+v", am)
	}
	h.want()
	h.pr.Checks[0].State = model.CheckPending
	h.tick(next)
	h.set(true)
	for range 5 {
		if am := h.tick(next); !am.On || am.Why != "checks are running" {
			t.Fatalf("while checks run: %+v", am)
		}
	}
	h.want()
	h.pr.Checks = []model.Check{{Name: "ci", State: model.CheckPass}}
	if am := h.tick(next); am != (model.AutoMerge{}) {
		t.Fatalf("after the merge: %+v", am)
	}
	h.want("read", "pr merge 9 --repo o/r --rebase --match-head-commit aaaaaaaaaa")
	h.pr.State = model.PRMerged
	h.tick(next)
	h.want()
}

// TestMergeWhenGreenPollWaits: each thing the poll already sees waits with
// no GitHub call at all.
func TestMergeWhenGreenPollWaits(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(*greenHub)
		why  string
	}{
		"running":           {func(h *greenHub) { h.pr.Checks[0].State = model.CheckPending }, "checks are running"},
		"failed":            {func(h *greenHub) { h.pr.Checks[0].State = model.CheckFail }, "checks failed"},
		"none":              {func(h *greenHub) { h.pr.Checks = nil }, "no checks yet"},
		"skipped only":      {func(h *greenHub) { h.pr.Checks[0].State = model.CheckSkip }, "no checks yet"},
		"draft":             {func(h *greenHub) { h.pr.Draft = true }, "draft"},
		"conflict":          {func(h *greenHub) { h.pr.Conflicts = true }, "conflicts with main"},
		"changes requested": {func(h *greenHub) { h.pr.Review = model.ReviewChanges }, "changes requested"},
		"a change request":  {func(h *greenHub) { h.pr.ChangeRequests = []string{"r1"} }, "changes requested"},
		"no approval":       {func(h *greenHub) { h.pr.Review = model.ReviewRequired }, "needs an approval"},
		"no head":           {func(h *greenHub) { h.pr.Head = "" }, "waiting for GitHub"},
		"poll failed":       {func(h *greenHub) { h.prErr = errors.New("HTTP 502") }, "waiting for GitHub"},
		"no answer":         {func(h *greenHub) { h.pr = nil }, "waiting for GitHub"},
		"rebasing":          {func(h *greenHub) { h.d.st.Workspaces[0].Branch = "" }, "waiting for GitHub"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newGreenHub(t, "")
			h.tick(0)
			h.set(true)
			c.edit(h)
			for range 3 {
				if am := h.tick(next); !am.On || am.Why != c.why {
					t.Fatalf("%+v, want on, waiting for %q", am, c.why)
				}
			}
			h.want()
		})
	}
}

// TestMergeWhenGreenFreshWaits: the fresh check stops a merge the poll was
// ready for. It is not asked again before the poll sees something new,
// except when its answer settles by itself; then the asks spread out.
func TestMergeWhenGreenFreshWaits(t *testing.T) {
	for name, c := range map[string]struct {
		edits   []string
		head    string
		readErr error
		why     string
		again   bool
	}{
		"unresolved thread": {edits: []string{`"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}`, `"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":false}]}`}, why: "unresolved review threads"},
		"required missing":  {edits: []string{`"context":"ci"`, `"context":"e2e"`}, why: "required checks missing: e2e"},
		"a rerun failed":    {edits: []string{`"conclusion":"SUCCESS"`, `"conclusion":"FAILURE"`}, why: "failed: ci"},
		"approval dropped":  {edits: []string{`"APPROVED"`, `"REVIEW_REQUIRED"`, `"CLEAN"`, `"BLOCKED"`}, why: "needs an approval"},
		"running":           {edits: []string{`"COMPLETED"`, `"QUEUED"`}, why: "running: ci", again: true},
		"mergeability":      {edits: []string{`"MERGEABLE"`, `"UNKNOWN"`}, why: "GitHub is still checking for conflicts", again: true},
		"pushed":            {head: "bbbbbbbbbb", why: "a new commit arrived", again: true},
		"gh failed":         {readErr: errors.New("HTTP 502"), why: "GitHub did not answer; asks again soon", again: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newGreenHub(t, "")
			h.edits, h.head, h.readErr = c.edits, c.head, c.readErr
			h.tick(0)
			h.set(true)
			if am := h.tick(time.Second); !am.On || am.Why != c.why || am.Tried != "" {
				t.Fatalf("%+v, want on, waiting for %q", am, c.why)
			}
			h.want("read")
			h.tick(30 * time.Second)
			h.want()
			for range 60 {
				h.tick(time.Minute)
			}
			switch n := len(h.calls); {
			case !c.again && n != 0:
				t.Fatalf("asked %d more times with nothing new", n)
			case c.again && (n < 2 || n > 7):
				t.Fatalf("asked %d more times in an hour", n)
			}
			h.calls = nil
			// The poll sees something new: one ask, and it merges.
			h.edits, h.head, h.readErr = nil, "", nil
			h.pr.Checks = append(h.pr.Checks, model.Check{Name: "e2e", State: model.CheckPass})
			if am := h.tick(next); am.On {
				t.Fatalf("after it cleared: %+v", am)
			}
			h.want("read", mergeA)
		})
	}
}

// TestMergeWhenGreenPoke: a gh command that ended in the tab, which may
// have resolved a thread, has the daemon ask again.
func TestMergeWhenGreenPoke(t *testing.T) {
	h := newGreenHub(t, "")
	h.edits = []string{`"context":"ci"`, `"context":"e2e"`}
	h.tick(0)
	h.set(true)
	h.tick(time.Second)
	h.want("read")
	h.edits = nil
	h.d.mu.Lock()
	h.d.pokePR("w")
	h.d.mu.Unlock()
	h.tick(time.Second)
	h.want("read", mergeA)
}

// TestMergeWhenGreenBypass: with a missing approval the only thing in the
// way, the setting decides, and only then does --admin run; an approved
// pull request never gets it, and a failed check stops it either way.
func TestMergeWhenGreenBypass(t *testing.T) {
	unapproved := []string{`"APPROVED"`, `"REVIEW_REQUIRED"`, `"CLEAN"`, `"BLOCKED"`}
	for _, c := range []struct {
		name, config string
		review       model.Review
		edits        []string
		calls        []string
	}{
		{"off by default", "", model.ReviewRequired, unapproved, nil},
		{"off", "[git]\nmerge_bypass_approval = false\n", model.ReviewRequired, unapproved, nil},
		{"on", "[git]\nmerge_bypass_approval = true\n", model.ReviewRequired, unapproved, []string{"read", "ruleset", mergeA + " --admin"}},
		{"on, approved", "[git]\nmerge_bypass_approval = true\n", model.ReviewApproved, nil, []string{"read", mergeA}},
		{"on, failed check", "[git]\nmerge_bypass_approval = true\n", model.ReviewRequired, append([]string{`"conclusion":"SUCCESS"`, `"conclusion":"FAILURE"`}, unapproved...), []string{"read"}},
		{"on, required check missing", "[git]\nmerge_bypass_approval = true\n", model.ReviewRequired, append([]string{`"context":"ci"`, `"context":"e2e"`}, unapproved...), []string{"read"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newGreenHub(t, c.config)
			h.pr.Review, h.edits = c.review, c.edits
			h.tick(0)
			h.set(true)
			h.tick(time.Second)
			h.want(c.calls...)
		})
	}
}

// TestMergeWhenGreenRuleset: a ruleset the account cannot bypass, or that
// GitHub does not give, waits and never merges. A plain no is not asked
// again; the others are, further and further apart, and a rate limit first
// pauses every GraphQL read.
func TestMergeWhenGreenRuleset(t *testing.T) {
	for name, c := range map[string]struct {
		can   string
		err   error
		why   string
		again bool
	}{
		"never":      {can: "never", why: "needs an approval, and your GitHub account cannot bypass it"},
		"unknown":    {can: "sometimes", why: "GitHub did not say whether your account can bypass the approval", again: true},
		"unreadable": {err: errors.New("HTTP 404"), why: "GitHub did not answer; asks again soon", again: true},
		"rate limit": {err: forge.ErrRateLimited, why: rateLimited, again: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newGreenHub(t, "[git]\nmerge_bypass_approval = true\n")
			h.pr.Review, h.edits, h.can, h.canErr = model.ReviewRequired, []string{`"APPROVED"`, `"REVIEW_REQUIRED"`, `"CLEAN"`, `"BLOCKED"`}, c.can, c.err
			h.tick(0)
			h.set(true)
			if am := h.tick(time.Second); !am.On || am.Why != c.why || am.Tried != "" {
				t.Fatalf("%+v, want on, waiting for %q", am, c.why)
			}
			h.want("read", "ruleset")
			if paused := h.d.prs.groupPause.After(h.now); paused != errors.Is(c.err, forge.ErrRateLimited) {
				t.Errorf("GraphQL paused: %v", paused)
			}
			for range 60 {
				h.tick(time.Minute)
			}
			if n := len(h.calls) / 2; c.again && (n < 2 || n > 7) || !c.again && n != 0 {
				t.Fatalf("asked %d more times in an hour: %q", n, h.calls)
			}
			if slices.ContainsFunc(h.calls, func(s string) bool { return strings.HasPrefix(s, "pr merge") }) {
				t.Fatalf("merged: %q", h.calls)
			}
		})
	}
}

// TestMergeWhenGreenPushDuringMerge: a commit pushed between the check and
// the merge fails the merge, keeps the switch on, and merges only after its
// own checks pass.
func TestMergeWhenGreenPushDuringMerge(t *testing.T) {
	h := newGreenHub(t, "")
	h.mergeErr = errors.New("gh pr merge: GraphQL: Head branch was modified. Review and try the merge again. (mergePullRequest): exit status 1")
	h.tick(0)
	h.set(true)
	if am := h.tick(time.Second); !am.On || am.Tried != "aaaaaaaaaa" || !strings.Contains(am.Why, "new commit") {
		t.Fatalf("after the push: %+v", am)
	}
	h.want("read", mergeA)
	for range 5 { // the poll still shows the old commit
		h.tick(next)
	}
	h.want()
	h.pr.Head, h.pr.Checks, h.mergeErr = "bbbbbbbbbb", []model.Check{{Name: "ci", State: model.CheckPending}}, nil
	if am := h.tick(next); !am.On || am.Why != "checks are running" {
		t.Fatalf("the new commit: %+v", am)
	}
	h.want()
	h.pr.Checks = []model.Check{{Name: "ci", State: model.CheckPass}}
	if am := h.tick(next); am.On {
		t.Fatalf("after its checks: %+v", am)
	}
	h.want("read", "pr merge 9 --repo o/r --squash --match-head-commit bbbbbbbbbb")
}

// TestMergeWhenGreenRefused: GitHub's no turns the switch off, says why, and
// is not asked again, not even after a new commit, until the user turns it on.
func TestMergeWhenGreenRefused(t *testing.T) {
	h := newGreenHub(t, "")
	h.mergeErr = errors.New("gh pr merge: Pull request o/r#9 is not mergeable: the base branch policy prohibits the merge.\nUse --admin: exit status 1")
	h.tick(0)
	h.set(true)
	am := h.tick(time.Second)
	if am.On || am.Why != "GitHub refused the merge: Pull request o/r#9 is not mergeable: the base branch policy prohibits the merge." {
		t.Fatalf("after the refusal: %+v", am)
	}
	h.want("read", mergeA)
	h.pr.Head = "bbbbbbbbbb"
	for range 5 {
		if got := h.tick(next); got != am {
			t.Fatalf("the reason went: %+v", got)
		}
	}
	h.want()
	h.mergeErr, h.pr.Head = nil, "aaaaaaaaaa"
	h.tick(next)
	h.set(true)
	h.tick(time.Second)
	h.want("read", mergeA)
}

// TestMergeWhenGreenTurnsOff: a closed or replaced pull request, another
// base branch and another branch in the tab turn the switch off, whether the
// poll or the fresh check sees it.
func TestMergeWhenGreenTurnsOff(t *testing.T) {
	for name, c := range map[string]struct {
		edit  func(*greenHub)
		why   string
		calls []string
	}{
		"closed":             {func(h *greenHub) { h.pr.State = model.PRClosed }, "the pull request was closed", nil},
		"merged":             {func(h *greenHub) { h.pr.State = model.PRMerged }, "", nil},
		"base":               {func(h *greenHub) { h.pr.Base = "dev" }, "the base branch changed from main to dev", nil},
		"another PR":         {func(h *greenHub) { h.pr.Number = 10 }, "the branch has pull request #10 now, not #9", nil},
		"another repository": {func(h *greenHub) { h.pr.URL = "https://github.com/o/other/pull/9" }, "the tab is in o/other now, not o/r", nil},
		"branch":             {func(h *greenHub) { h.d.st.Workspaces[0].Branch = "other" }, "the tab moved from fix to other", nil},
		"branch, fresh":      {func(h *greenHub) { h.branch = "other" }, "the tab moved from fix to other", nil},
		"closed, fresh":      {func(h *greenHub) { h.edits = []string{`"OPEN"`, `"CLOSED"`} }, "the pull request was closed", []string{"read"}},
		"merged, fresh":      {func(h *greenHub) { h.edits = []string{`"OPEN"`, `"MERGED"`} }, "", []string{"read"}},
		"base, fresh":        {func(h *greenHub) { h.edits = []string{`"baseRefName":"main"`, `"baseRefName":"dev"`} }, "the base branch changed from main to dev", []string{"read"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newGreenHub(t, "")
			h.tick(0)
			h.set(true)
			c.edit(h)
			if am := h.tick(next); am != (model.AutoMerge{Why: c.why}) {
				t.Fatalf("%+v, want off: %q", am, c.why)
			}
			h.want(c.calls...)
		})
	}
}

// TestMergeWhenGreenOffStops: turned off while the fresh check runs, nothing
// merges.
func TestMergeWhenGreenOffStops(t *testing.T) {
	h := newGreenHub(t, "")
	h.tick(0)
	h.set(true)
	gh := h.d.o.GH
	h.d.o.GH = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		h.set(false)
		return gh(ctx, dir, args...)
	}
	if am := h.tick(time.Second); am != (model.AutoMerge{}) {
		t.Fatalf("%+v", am)
	}
	h.want("read")
}

// TestMergeWhenGreenRestart: the switch is still on after a restart, and a
// commit the old daemon had started to merge is not tried again.
func TestMergeWhenGreenRestart(t *testing.T) {
	h := newGreenHub(t, "")
	h.pr.Checks[0].State = model.CheckPending
	h.tick(0)
	h.set(true)
	path := filepath.Join(t.TempDir(), "state.json")
	restart := func(st model.State) {
		t.Helper()
		must(t, store.Save(path, st))
		o := h.options()
		o.Load = func() (model.State, error) { return store.Load(path) }
		h.d = newDaemon(t, o)
	}
	restart(snapshot(h.d))
	if am := h.auto(); !am.On || am.Number != 9 || am.Base != "main" || am.Branch != "fix" {
		t.Fatalf("after a restart: %+v", am)
	}
	// It dies during the merge: what is on disk by then already names the commit.
	var during model.State
	h.onMerge = func() {
		h.f.mu.Lock()
		during = h.f.saved
		h.f.mu.Unlock()
	}
	h.pr.Checks = []model.Check{{Name: "ci", State: model.CheckPass}}
	h.tick(next)
	h.want("read", mergeA)
	restart(during)
	h.onMerge = nil
	for range 5 {
		if am := h.tick(next); !am.On || am.Why != "already tried aaaaaaa; waits for a new commit" {
			t.Fatalf("after dying in the merge: %+v", am)
		}
	}
	h.want()
}

// TestMergeWhenGreenSaveFails: a daemon that cannot write down its try does
// not merge.
func TestMergeWhenGreenSaveFails(t *testing.T) {
	h := newGreenHub(t, "")
	h.tick(0)
	h.set(true)
	h.d.o.Save = func(model.State) error { return errors.New("disk full") }
	if am := h.tick(time.Second); am.On || !strings.Contains(am.Why, "could not save") {
		t.Fatalf("%+v", am)
	}
	h.want("read")
}

// TestMergeWhenGreenNeedsPR: it cannot be turned on without an open pull
// request.
func TestMergeWhenGreenNeedsPR(t *testing.T) {
	h := newGreenHub(t, "")
	on := proto.MergeWhenGreen{WorkspaceID: "w", On: true}
	if err := h.d.setMergeWhenGreen(on); err == nil {
		t.Fatal("turned on before the poll found a pull request")
	}
	h.pr.State = model.PRClosed
	h.tick(0)
	if err := h.d.setMergeWhenGreen(on); err == nil {
		t.Fatal("turned on for a closed pull request")
	}
	if err := h.d.setMergeWhenGreen(proto.MergeWhenGreen{WorkspaceID: "nope", On: true}); err == nil {
		t.Fatal("turned on for no tab")
	}
}

// TestNotUser: a window outside every pane is the user's. One started from
// a pane, by a chat's agent, by the daemon, or by an agent whose pane
// another daemon owned is not, and neither is a caller pitwall cannot place
// or a client that is no window.
func TestNotUser(t *testing.T) {
	d, sys := serversDaemon(t)
	sys.table[70] = sys.table[60]
	for _, c := range []struct {
		name, kind string
		pid        int
		ok         bool
	}{
		{"a window", "gui", 60, true},
		{"this process's own window", "gui", os.Getpid(), true},
		{"a command in a shell pane", "gui", 12, false},
		{"the pane's shell", "gui", 10, false},
		{"a tool of a pane's agent", "gui", 21, false},
		{"a tool of a chat's agent", "gui", 31, false},
		{"a tool of a shared app-server", "gui", 47, false},
		{"a process that is gone", "gui", 99, false},
		{"no pid", "gui", 0, false},
		{"the CLI", "cli", 60, false},
		{"a hook", "hook", 60, false},
	} {
		if why := d.notUser(c.kind, c.pid); (why == "") != c.ok {
			t.Errorf("%s: %q, want ok %v", c.name, why, c.ok)
		}
	}
	// The shell died and left the app-server to init: its program still tells.
	p := sys.table[45]
	p.PPID = 1
	sys.table[45] = p
	if why := d.notUser("gui", 47); why == "" {
		t.Error("a tool of an orphaned agent passed as the user")
	}
}

// TestSocketPeer: the pid and parent notUser starts from, on every platform.
func TestSocketPeer(t *testing.T) {
	dir, err := os.MkdirTemp("", "pw")
	must(t, err)
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	must(t, err)
	defer ln.Close()
	c, err := net.Dial("unix", ln.Addr().String())
	must(t, err)
	defer c.Close()
	nc, err := ln.Accept()
	must(t, err)
	defer nc.Close()
	if got := socketPeer(nc); got != os.Getpid() {
		t.Fatalf("socketPeer = %d, want %d", got, os.Getpid())
	}
	if up, group := treeParent(os.Getpid()); up != os.Getppid() || group == 0 {
		t.Fatalf("treeParent = %d, %d, want %d", up, group, os.Getppid())
	}
}

// TestAgentHelper is the agent of TestMergeWhenGreenAgent: it says it is a
// window and turns the switch in its environment on or off.
func TestAgentHelper(t *testing.T) {
	sock := os.Getenv("PITWALL_TEST_AGENT")
	if sock == "" {
		t.Skip("run by TestMergeWhenGreenAgent")
	}
	c := dial(t, sock, "gui")
	if os.Getenv("PITWALL_TEST_ON") == "1" {
		c.send(proto.MergeWhenGreen{WorkspaceID: "w", On: true})
		os.Stdout.WriteString("REFUSED " + c.refusal() + "\n")
		return
	}
	c.send(proto.MergeWhenGreen{WorkspaceID: "w"})
	c.waitState("off", func(s model.State) bool { return !autoOf(s, "w").On })
}

// refusal is the next error the daemon sends.
func (c *testClient) refusal() string {
	c.t.Helper()
	for timeout := time.After(5 * time.Second); ; {
		select {
		case m, open := <-c.in:
			if e, ok := m.(proto.Error); ok {
				return e.Message
			}
			if !open {
				c.t.Fatal("connection closed")
			}
		case <-timeout:
			c.t.Fatal("no refusal")
		}
	}
}

func autoOf(s model.State, id string) model.AutoMerge {
	for _, w := range s.Workspaces {
		if w.ID == id {
			return w.AutoMerge
		}
	}
	return model.AutoMerge{}
}

// TestMergeWhenGreenAgent: over the real socket, a process below the daemon,
// as every agent is, cannot turn the switch on for any tab, even when it says
// it is a window. The user's window can, and the agent may turn it off.
func TestMergeWhenGreenAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the daemon's socket tests run on Unix")
	}
	// The test process is the daemon and the user's window both, and may
	// itself run below an agent: end its tree at itself.
	old := parentOf
	t.Cleanup(func() { parentOf = old })
	parentOf = func(pid int) (int, int) {
		if pid == os.Getpid() {
			return 1, pid
		}
		return old(pid)
	}
	d, sock, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		o.GH = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no gh here") }
		o.PR = func(context.Context, string) (*model.PR, error) {
			return &model.PR{Number: 9, State: model.PROpen, Head: "a", Base: "main", URL: "https://github.com/o/r/pull/9"}, nil
		}
		o.Branch = func(context.Context, string) (string, bool) { return "fix", true }
		o.PRTick = time.Hour
	})
	defer stop()
	gui := dial(t, sock, "gui")
	gui.waitState("first session", func(s model.State) bool { return len(s.Workspaces) == 1 })
	d.mu.Lock()
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "w", SessionID: d.st.Workspaces[0].SessionID, Branch: "fix", Path: "/r"})
	d.st.PRs["w"] = model.PR{Number: 9, State: model.PROpen, Head: "a", Base: "main", URL: "https://github.com/o/r/pull/9"}
	d.mu.Unlock()
	on := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.workspace("w").AutoMerge.On
	}
	agent := func(turn string) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestAgentHelper$")
		cmd.Env = append(os.Environ(), "PITWALL_TEST_AGENT="+sock, "PITWALL_TEST_ON="+turn)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("agent: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := agent("1"); !strings.Contains(out, "REFUSED merge when green: only you can do that") || on() {
		t.Fatalf("an agent turned it on: %v\n%s", on(), out)
	}
	cli := dial(t, sock, "cli")
	cli.send(proto.MergeWhenGreen{WorkspaceID: "w", On: true})
	if cli.refusal(); on() {
		t.Fatal("the CLI turned it on")
	}
	gui.send(proto.MergeWhenGreen{WorkspaceID: "w", On: true})
	gui.waitState("on", func(s model.State) bool { return autoOf(s, "w").On })
	if out := agent("0"); on() {
		t.Fatalf("an agent turning it off: on %v\n%s", on(), out)
	}
}

// TestMergeWhenGreenBadConfig: a config.toml pitwall cannot read in full may
// ask for another merge method, so it waits instead of using the default.
func TestMergeWhenGreenBadConfig(t *testing.T) {
	for _, config := range []string{"[git]\nmerge_method = \"rebse\"\n", "[git\nmerge_method = \"rebase\"\n"} {
		h := newGreenHub(t, config)
		h.tick(0)
		h.set(true)
		if am := h.tick(time.Second); !am.On || !strings.HasPrefix(am.Why, "fix config.toml") {
			t.Fatalf("%q: %+v", config, am)
		}
		h.want()
	}
}

// TestMergeWhenGreenOffWhileSaving: turned off after the fresh check said yes
// but before gh starts, nothing merges.
func TestMergeWhenGreenOffWhileSaving(t *testing.T) {
	h := newGreenHub(t, "")
	h.tick(0)
	h.set(true)
	save := h.d.o.Save
	h.d.o.Save = func(s model.State) error {
		h.set(false)
		return save(s)
	}
	if am := h.tick(time.Second); am != (model.AutoMerge{}) {
		t.Fatalf("%+v", am)
	}
	h.want("read")
}

// TestMergeWhenGreenBackToTried: commits pushed during two merges are both
// remembered, so a push back to the first one is not a second try at it.
func TestMergeWhenGreenBackToTried(t *testing.T) {
	h := newGreenHub(t, "")
	h.mergeErr = errors.New("gh pr merge: Head branch was modified: exit status 1")
	h.tick(0)
	h.set(true)
	h.tick(time.Second)
	h.pr.Head = "bbbbbbbbbb"
	h.tick(next)
	h.calls = nil
	h.pr.Head = "aaaaaaaaaa"
	if am := h.tick(next); !am.On || !strings.HasPrefix(am.Why, "already tried aaaaaaa") {
		t.Fatalf("%+v", am)
	}
	h.want()
}

// TestMergeWhenGreenConfigChange: a merge the settings stood in the way of is
// looked at again once they change, though the pull request did not.
func TestMergeWhenGreenConfigChange(t *testing.T) {
	h := newGreenHub(t, "[git]\nmerge_bypass_approval = true\nmerge_method = \"merge\"\n")
	h.pr.Review = model.ReviewRequired
	h.edits = []string{`"APPROVED"`, `"REVIEW_REQUIRED"`, `"CLEAN"`, `"BLOCKED"`}
	h.tick(0)
	h.set(true)
	if am := h.tick(time.Second); am.Why != "main does not allow merge commits" {
		t.Fatalf("%+v", am)
	}
	h.want("read")
	must(t, os.WriteFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "pitwall", "config.toml"), []byte("[git]\nmerge_bypass_approval = true\n"), 0o600))
	h.tick(time.Second)
	h.want("read", "ruleset", mergeA+" --admin")
}

// TestMergeWhenGreenHandoff: a daemon does not hand over during a merge, so
// the one that started it is there to record how it ended.
func TestMergeWhenGreenHandoff(t *testing.T) {
	h := newGreenHub(t, "")
	h.tick(0)
	h.set(true)
	var during, after error
	h.onMerge = func() {
		h.d.mu.Lock()
		during = h.d.mergeRunning()
		h.d.mu.Unlock()
	}
	h.tick(time.Second)
	h.d.mu.Lock()
	after = h.d.mergeRunning()
	h.d.mu.Unlock()
	if during == nil || after != nil {
		t.Fatalf("during %v, after %v", during, after)
	}
}

// TestMergeWhenGreenClosedWhileSaving: a tab closed after the fresh check
// said yes but before gh starts merges nothing.
func TestMergeWhenGreenClosedWhileSaving(t *testing.T) {
	h := newGreenHub(t, "")
	h.tick(0)
	h.set(true)
	h.d.o.Save = func(model.State) error {
		h.d.mu.Lock()
		h.d.st.Workspaces = nil
		h.d.mu.Unlock()
		return nil
	}
	h.d.mergeGreens(context.Background(), h.now)
	h.d.worktreeJobs.Wait()
	h.want("read")
}

// TestMergeWhenGreenReopened: a tab closed with the switch on comes back with
// it off.
func TestMergeWhenGreenReopened(t *testing.T) {
	d, _, ws := closedDaemon(t, t.TempDir())
	d.mu.Lock()
	d.workspace(ws).AutoMerge = model.AutoMerge{On: true, Repo: "o/r", Number: 9, Branch: "fix", Base: "main"}
	d.mu.Unlock()
	must(t, d.handle(context.Background(), proto.ClosePane{Pane: d.st.Panes[0].ID}))
	c := d.st.Closed[0]
	if !c.Tab.AutoMerge.On {
		t.Fatal("the closed tab's record lost the switch, so this proves nothing")
	}
	must(t, d.handle(context.Background(), proto.ReopenTab{ID: c.ID}))
	if w := d.st.Workspace(c.ID); w == nil || w.AutoMerge != (model.AutoMerge{}) {
		t.Fatalf("reopened as %+v", w)
	}
}

// TestMergeWhenGreenFixRound: a fix round never turns the switch on. It keeps
// it, held, in an open tab, and in a closed one says that it is off.
func TestMergeWhenGreenFixRound(t *testing.T) {
	on := model.AutoMerge{On: true, Repo: "o/r", Number: 9, Branch: "fix-login", Base: "main", Tried: "aaaaaaaaaa"}
	held := on
	held.Hold, held.Why = true, sentBack
	for _, c := range []struct {
		closed    bool
		was, want model.AutoMerge
	}{
		{false, on, held},
		{false, model.AutoMerge{}, model.AutoMerge{}},
		{true, on, model.AutoMerge{Why: "the tab was closed"}},
		{true, model.AutoMerge{}, model.AutoMerge{}},
	} {
		d, _, _ := fixDaemon(t)
		d.mu.Lock()
		d.workspace("w").AutoMerge = c.was
		d.mu.Unlock()
		if c.closed {
			closeWorker(d, "w")
		}
		tab, _ := fix(t, d, web.FleetFix{Target: "DEMO-1", From: "pa", Review: "r"})
		st := snapshot(d)
		if got := st.Workspace(tab).AutoMerge; got != c.want {
			t.Errorf("closed %v, was %+v: %+v, want %+v", c.closed, c.was, got, c.want)
		}
	}
}

// behind is an edit that puts a daemon behind h's fake GitHub from its start.
func (h *greenHub) behind(o *Options) {
	g := h.options()
	save := o.Save
	o.PR, o.Branch = g.PR, g.Branch
	o.GH = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		if args[0] != "pr" && h.onRead != nil {
			h.onRead()
		}
		return g.GH(ctx, dir, args...)
	}
	o.Save = func(s model.State) error {
		if h.onSave != nil {
			h.onSave(s)
		}
		h.saveMu.Lock()
		h.saved = s
		h.saveMu.Unlock()
		return save(s)
	}
}

// wantWhy ticks past the poll twice, and wants the switch on and no gh call.
func (h *greenHub) wantWhy(when, why string) {
	h.t.Helper()
	for range 2 {
		if am := h.tick(next); !am.On || am.Why != why {
			h.t.Fatalf("%s: %+v, want %q", when, am, why)
		}
	}
	h.want()
}

// wantSaved wants the hold on disk with no periodic save, which no test runs.
func (h *greenHub) wantSaved() {
	h.t.Helper()
	h.d.worktreeJobs.Wait()
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	if w := h.saved.Workspace(h.tab); w == nil || !w.AutoMerge.Hold {
		h.t.Fatalf("saved without the hold: %+v", w)
	}
}

// fixHub is a hub whose tab is fixDaemon's worker.
func fixHub(t *testing.T) *greenHub {
	h := newGreenHub(t, "")
	h.branch = "fix-login"
	h.d, _, _ = fixDaemon(t, h.behind)
	return h
}

// TestMergeWhenGreenHeld: once a fix round started, nothing merges, not even a
// new commit, also after a restart. Turning the switch off and on ends that.
func TestMergeWhenGreenHeld(t *testing.T) {
	h := fixHub(t)
	h.pr.Checks[0].State = model.CheckPending
	h.tick(0)
	h.set(true)
	fix(t, h.d, web.FleetFix{Target: "DEMO-1", Review: "r"})
	if am := h.auto(); !am.Hold || am.Why != sentBack {
		t.Fatalf("as the round starts: %+v", am)
	}
	h.wantSaved()
	h.pr.Checks = []model.Check{{Name: "ci", State: model.CheckPass}}
	h.wantWhy("before the push", sentBack)
	h.pr.Head = "bbbbbbbbbb"
	h.wantWhy("after the push", sentBack)

	path := filepath.Join(t.TempDir(), "state.json")
	must(t, store.Save(path, snapshot(h.d)))
	o := h.options()
	o.Load = func() (model.State, error) { return store.Load(path) }
	h.d = newDaemon(t, o)
	h.wantWhy("after a restart", sentBack)
	h.set(true) // on already, so not a new start
	h.wantWhy("turned on while on", sentBack)
	h.set(false)
	h.set(true)
	if am := h.tick(next); am != (model.AutoMerge{}) {
		t.Fatalf("turned off and on: %+v", am)
	}
	h.want("read", strings.ReplaceAll(mergeA, "aaaaaaaaaa", "bbbbbbbbbb"))
}

// TestMergeWhenGreenFixMeanwhile: a fix round that starts during the fresh
// check, or while the daemon saves before the merge, stops it, and the commit
// does not count as tried. Once gh merges, the round is refused.
func TestMergeWhenGreenFixMeanwhile(t *testing.T) {
	for _, at := range []string{"check", "save", "merge"} {
		t.Run(at, func(t *testing.T) {
			h := fixHub(t)
			h.tick(0)
			h.set(true)
			var fixErr error
			started := false
			start := func() {
				if !started {
					started = true
					_, _, fixErr = h.d.fixFleet(context.Background(), web.FleetFix{Target: "DEMO-1", Review: "r"})
				}
			}
			switch at {
			case "check":
				h.onRead = start
				h.onSave = func(s model.State) {
					if s.Workspace("w").AutoMerge.Tried != "" {
						t.Error("saved the commit as tried")
					}
				}
			case "save":
				h.onSave = func(model.State) { start() }
			case "merge":
				h.onMerge = start
			}
			h.tick(time.Second)
			h.onSave = nil
			if !started {
				t.Fatal("the fix round never ran")
			}
			if at == "merge" {
				if fixErr == nil || !strings.Contains(fixErr.Error(), "is merging") {
					t.Fatalf("a round during the merge: %v", fixErr)
				}
				h.want("read", mergeA)
				return
			}
			must(t, fixErr)
			h.want("read")
			if am := h.auto(); !am.On || !am.Hold || am.Tried != "" || am.Why != sentBack {
				t.Fatalf("after the stopped merge: %+v", am)
			}
			h.wantWhy("the next ticks", sentBack)
		})
	}
}

// stageHub is a hub whose tab is a worker started as role. The returned
// function ends its running stage's turn with reply, and waits for stage.
func stageHub(t *testing.T, role string) (h *greenHub, turn func(reply string, stage int), restart func()) {
	t.Helper()
	senv := setupStageSkills(t)
	s := stageSettings()
	clis := map[string]bool{"claude": true, "codex": true, "agy": true}
	h = newGreenHub(t, "")
	h.tab, h.branch = "00000000000000aa", "chain"
	d, _, repo := newStageDaemon(t, &s, clis, senv, h.behind)
	h.d = d
	must(t, d.newWorkspace(t.Context(), proto.NewWorkspace{ID: h.tab, Root: repo, ParentPane: "po", Name: "chain", Agent: role, LaneBrief: "Add cache."}))
	turn = func(reply string, stage int) {
		t.Helper()
		w, _ := workspaceByName(snapshot(h.d), "chain")
		prov := fleet.FamilyProvider(modelFamilyForDriver(t, s, w.Lane.Driver, w.Lane.Model))
		sendStopHook(t, h.d, h.d.agentPane(w), prov, reply)
		waitWorkspaceStage(t, h.d, "chain", stage)
	}
	restart = func() {
		t.Helper()
		path := filepath.Join(t.TempDir(), "state.json")
		must(t, store.Save(path, snapshot(h.d)))
		h.d = newDaemonFromSavedState(t, path, &s, clis, senv, h.behind)
	}
	h.tick(0)
	h.set(true)
	return h, turn, restart
}

// TestMergeWhenGreenStages: the switch waits for each stage of a chain, and
// after a reviewer's FIX for its SHIP, whatever gets pushed in between.
func TestMergeWhenGreenStages(t *testing.T) {
	h, turn, restart := stageHub(t, "engineer")
	h.wantWhy("the first stage", "waits for the engineer stage to finish")
	turn("Added cache.\nDONE", 1)
	h.wantWhy("the review", "waits for the reviewer stage to finish")
	turn("FIX: 1 finding\n- cache.go:42: missing mutex\nDONE", 0)
	h.wantWhy("after FIX", sentBack)
	h.pr.Head = "bbbbbbbbbb"
	h.wantWhy("after a push", sentBack)

	first := h.d
	restart()
	h.wantWhy("after a restart", sentBack)
	h.set(false)
	h.set(true)
	h.wantWhy("off and on in a running chain", "waits for the engineer stage to finish")
	h.d = first

	turn("Added mutex. SHIP it.\nDONE", 1)
	h.wantWhy("the second review", sentBack)
	turn("SHIP: looks right.\nDONE", 2)
	if am := h.tick(next); am != (model.AutoMerge{}) {
		t.Fatalf("after SHIP: %+v", am)
	}
	h.want("read", strings.ReplaceAll(mergeA, "aaaaaaaaaa", "bbbbbbbbbb"))
}

// TestMergeWhenGreenNoVerdict: a reviewer that ends without a readable
// verdict is held in its stage and clears no hold. Asked again, its SHIP does.
func TestMergeWhenGreenNoVerdict(t *testing.T) {
	h, turn, _ := stageHub(t, "engineer")
	turn("Added cache.\nDONE", 1)
	turn("FIX: 1 finding\nDONE", 0)
	turn("Added mutex.\nDONE", 1)
	turn("Looks fine to me, I would SHIP this.\nDONE", 1)
	h.wantWhy("no verdict", sentBack)
	turn("SHIP", 1)
	h.wantWhy("SHIP in a turn that did not end with DONE", sentBack)
	turn("SHIP\nDONE", 2)
	if am := h.tick(next); am != (model.AutoMerge{}) {
		t.Fatalf("after SHIP: %+v", am)
	}
	h.want("read", mergeA)
}

// TestMergeWhenGreenSplitVerdict: an agent split beside the reviewer cannot
// release the hold, whether or not the reviewer has reported yet, but its FIX
// holds. The reviewer's own SHIP still counts.
func TestMergeWhenGreenSplitVerdict(t *testing.T) {
	h, turn, _ := stageHub(t, "engineer")
	turn("Added cache.\nDONE", 1)
	turn("FIX: 1 finding\nDONE", 0)
	turn("Added mutex.\nDONE", 1)
	st := snapshot(h.d)
	reviewer := st.Workspace(h.tab).Lane.Stages[1].Pane
	must(t, h.d.handle(t.Context(), proto.OpenPane{WorkspaceID: h.tab, Target: reviewer, Dir: layout.Horizontal, Cmd: []string{"claude"}}))
	st = snapshot(h.d)
	split := st.Panes[len(st.Panes)-1].ID
	say := func(pane, reply string) {
		t.Helper()
		st := snapshot(h.d)
		i := slices.IndexFunc(st.Panes, func(p model.Pane) bool { return p.ID == pane })
		sendStopHook(t, h.d, pane, agent.Identify("", st.Panes[i].Cmd[0]), reply)
		h.d.worktreeJobs.Wait()
	}
	say(split, "SHIP\nDONE")
	h.d.mu.Lock()
	first := h.d.agentPane(*h.d.workspace(h.tab))
	h.d.mu.Unlock()
	if split == reviewer || first != split {
		t.Fatalf("split %s, reviewer %s, agent pane %s: this proves nothing", split, reviewer, first)
	}
	h.wantWhy("the split's SHIP", sentBack)
	say(split, "SHIP\nDONE")
	h.wantWhy("the split's second SHIP", sentBack)
	say(reviewer, "SHIP\nDONE")
	if am := h.auto(); !am.On || am.Hold {
		t.Fatalf("after the reviewer's SHIP: %+v", am)
	}
	say(split, "FIX: 1 finding")
	h.wantWhy("the split's FIX", sentBack)
	h.wantSaved()
}

// TestMergeWhenGreenRestartedReviewer: after a restart the reviewer's own
// SHIP still releases the hold, also asked again once its chain ended, and
// its FIX still holds. A split's SHIP does not release it.
func TestMergeWhenGreenRestartedReviewer(t *testing.T) {
	h, turn, restart := stageHub(t, "engineer")
	turn("Added cache.\nDONE", 1)
	turn("FIX: 1 finding\nDONE", 0)
	turn("Added mutex.\nDONE", 1)
	restart()
	h.wantWhy("after a restart", sentBack)
	split := addSplit(t, h.d, h.tab)
	sendStopHook(t, h.d, split, model.ProviderClaude, "SHIP\nDONE")
	h.wantWhy("the split's SHIP", sentBack)
	h.d.mu.Lock()
	closing := h.d.removePane(split)
	h.d.mu.Unlock()
	closeAll(closing)
	turn("SHIP\nDONE", 2)
	if am := h.auto(); !am.On || am.Hold {
		t.Fatalf("after the reviewer's SHIP: %+v", am)
	}
	turn("FIX: 1 finding\nDONE", 2)
	h.wantWhy("FIX after the chain", sentBack)
	restart()
	turn("SHIP\nDONE", 2)
	if am := h.auto(); !am.On || am.Hold {
		t.Fatalf("after another restart: %+v", am)
	}

	h, turn, restart = stageHub(t, "engineer")
	turn("Added cache.\nDONE", 1)
	restart()
	turn("FIX: 1 finding\nDONE", 0)
	h.wantWhy("FIX after a restart", sentBack)
}

// TestMergeWhenGreenReviewerAlone: a FIX with no author stage to go back to
// ends the chain and holds the merge, and one without DONE holds it too.
func TestMergeWhenGreenReviewerAlone(t *testing.T) {
	for reply, stage := range map[string]int{"FIX: 1 finding\nDONE": 1, "FIX: 1 finding": 0} {
		h, turn, _ := stageHub(t, "reviewer")
		turn(reply, stage)
		if am := h.auto(); !am.Hold {
			t.Errorf("%q: %+v", reply, am)
		}
		h.wantSaved()
		h.pr.Head = "bbbbbbbbbb"
		h.wantWhy(reply, sentBack)
	}
}

// TestMergeWhenGreenLocalOnly: a local-only worker has no pull request, so
// the switch stays off until its branch gets one.
func TestMergeWhenGreenLocalOnly(t *testing.T) {
	h := newGreenHub(t, "")
	h.d.st.Workspaces[0].Lane.Local = true
	pr := h.pr
	h.pr = nil
	h.tick(0)
	if err := h.d.setMergeWhenGreen(proto.MergeWhenGreen{WorkspaceID: "w", On: true}); err == nil || h.auto() != (model.AutoMerge{}) {
		t.Fatalf("turned on without a pull request: %v, %+v", err, h.auto())
	}
	h.want()
	h.pr = pr
	h.tick(forge.HiddenTimes * forge.QuietEvery) // no window has focus
	h.set(true)
	h.tick(time.Second)
	h.want("read", mergeA)
}

// TestMergeWhenGreenRateLimit: a fresh check GitHub refuses for its rate
// limit pauses every tab's for as long as the poll's own pause, also when the
// user turns the switch off and on, and a paused poll pauses them too.
func TestMergeWhenGreenRateLimit(t *testing.T) {
	h := newGreenHub(t, "")
	h.tick(0)
	h.set(true)
	h.readErr = forge.ErrRateLimited
	if am := h.tick(time.Second); !am.On || am.Why != rateLimited {
		t.Fatalf("after the rate limit: %+v", am)
	}
	h.want("read")
	h.readErr = nil
	h.set(false)
	h.set(true)
	for range 2 {
		if am := h.tick(forge.RateLimitPause/2 - time.Second); !am.On || am.Why != rateLimited {
			t.Fatalf("during the pause: %+v", am)
		}
	}
	h.want()
	h.tick(2 * time.Second)
	h.want("read", mergeA)

	h = newGreenHub(t, "")
	h.mergeErr = forge.ErrRateLimited
	h.tick(0)
	h.set(true)
	if am := h.tick(time.Second); am.On || !strings.Contains(am.Why, "rate limit") {
		t.Fatalf("a merge refused for the rate limit: %+v", am)
	}
	h.want("read", mergeA)
	h.set(true)
	h.tick(time.Second)
	h.want() // turned on again, it still waits the pause out

	for name, pause := range map[string]func(*greenHub){
		"the poll's pause": func(h *greenHub) { h.d.prs.pause = h.now.Add(time.Hour) },
		"no REST budget":   func(h *greenHub) { h.d.o.PRWait = func(time.Time, time.Duration) time.Duration { return time.Hour } },
	} {
		h := newGreenHub(t, "")
		h.tick(0)
		h.set(true)
		pause(h)
		if am := h.tick(time.Second); !am.On || am.Why != rateLimited {
			t.Errorf("%s: %+v", name, am)
		}
		h.want()
	}
}

// TestMergeWhenGreenIdleConfig: config.toml is read only while some tab has
// the switch on.
func TestMergeWhenGreenIdleConfig(t *testing.T) {
	h := newGreenHub(t, "")
	reads, load := 0, loadConfig
	t.Cleanup(func() { loadConfig = load })
	loadConfig = func() (config.Settings, []config.Problem) { reads++; return load() }
	h.tick(0)
	if h.tick(next); reads != 0 {
		t.Fatalf("%d reads with every switch off", reads)
	}
	h.pr.Checks[0].State = model.CheckPending
	h.set(true)
	if h.tick(next); reads != 1 {
		t.Fatalf("%d reads with one on, want 1", reads)
	}
}

// TestPolledMergeTried: only a whole commit id counts as tried.
func TestPolledMergeTried(t *testing.T) {
	pr := model.PR{Number: 9, State: model.PROpen, Head: "aaaa", Base: "main", URL: "https://github.com/o/r/pull/9", Checks: []model.Check{{Name: "ci", State: model.CheckPass}}}
	for tried, want := range map[string]bool{"": true, "aaaab": true, "baaaa aaaac": true, "aaaa": false, "bbbb aaaa": false} {
		if _, ready := polledMerge(model.AutoMerge{On: true, Repo: "o/r", Number: 9, Base: "main", Tried: tried}, pr, false); ready != want {
			t.Errorf("tried %q: ready %t, want %t", tried, ready, want)
		}
	}
}
