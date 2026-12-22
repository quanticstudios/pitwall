package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// Merge when green (ENG-4031). The switch is Workspace.AutoMerge. Each poll
// tick reads what the pull request poll already knows; only when that looks
// ready does the daemon ask GitHub once more, and merge at the commit that
// answer was about. Anything unclear waits.

// mergeGate is what the daemon remembers between ticks about a tab whose
// switch is on: the polled answer the last fresh check was for, and when an
// answer that settles by itself may be asked again.
type mergeGate struct {
	pr      model.PR
	updated string
	method  string // [git] merge_method and merge_bypass_approval then
	bypass  bool
	asked   int       // fresh checks for this polled answer
	next    time.Time // zero: not before the polled answer changes
	busy    bool      // a fresh check or merge runs
	merging bool      // gh pr merge runs, past every check
}

// setMergeWhenGreen turns tab m.WorkspaceID's switch on or off. The caller
// has checked who asks. Turning it on again after a refusal is the user
// asking for another try, also at the same commit.
func (d *Daemon) setMergeWhenGreen(m proto.MergeWhenGreen) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		return fmt.Errorf("no tab %s", m.WorkspaceID)
	}
	if !m.On {
		if w.AutoMerge != (model.AutoMerge{}) {
			log.Printf("tab %s: merge when green off", w.ID)
			w.AutoMerge = model.AutoMerge{}
			d.changed()
		}
		return nil
	}
	pr, ok := d.st.PRs[w.ID]
	switch {
	case d.o.GH == nil || d.o.PR == nil && d.o.PRs == nil:
		return errors.New("merge when green: this pitwall cannot run gh")
	case w.AutoMerge.On:
		return nil
	case !ok || pr.State != model.PROpen || w.Branch == "":
		return errors.New("merge when green: the tab's branch has no open pull request")
	case pr.Base == "" || urlRepo(pr.URL) == "":
		return errors.New("merge when green: GitHub has not said where the pull request merges; try again in a minute")
	}
	log.Printf("tab %s: merge when green on for #%d into %s", w.ID, pr.Number, pr.Base)
	w.AutoMerge = model.AutoMerge{On: true, Repo: urlRepo(pr.URL), Number: pr.Number, Branch: w.Branch, Base: pr.Base, Why: waitsNext}
	if g := d.prs.gates[w.ID]; g != nil {
		g.asked = 0
	}
	d.changed()
	select {
	case d.prs.wake <- struct{}{}:
	default:
	}
	return nil
}

// polledMerge is am after the polled pull request pr, and whether pr looks
// ready for the fresh check. It never decides to merge.
func polledMerge(am model.AutoMerge, pr model.PR, bypass bool) (model.AutoMerge, bool) {
	off := func(why string) (model.AutoMerge, bool) { return model.AutoMerge{Why: why}, false }
	wait := func(why string) (model.AutoMerge, bool) { am.Why = why; return am, false }
	switch repo := urlRepo(pr.URL); {
	case repo == "":
		return wait("waiting for GitHub")
	case repo != am.Repo:
		return off("the tab is in " + repo + " now, not " + am.Repo)
	case pr.Number != am.Number:
		return off(fmt.Sprintf("the branch has pull request #%d now, not #%d", pr.Number, am.Number))
	case pr.State == model.PRMerged:
		return off("")
	case pr.State != model.PROpen:
		return off("the pull request was closed")
	case pr.Base != am.Base:
		return off("the base branch changed from " + am.Base + " to " + pr.Base)
	case pr.Head == "":
		return wait("waiting for GitHub")
	case slices.Contains(strings.Fields(am.Tried), pr.Head):
		return wait("already tried " + shortSHA(pr.Head) + "; waits for a new commit")
	case pr.Draft:
		return wait("draft")
	case pr.Conflicts:
		return wait("conflicts with " + pr.Base)
	case pr.Review == model.ReviewChanges || len(pr.ChangeRequests) > 0:
		return wait("changes requested")
	case pr.Review == model.ReviewRequired && !bypass:
		return wait("needs an approval")
	}
	switch pr.CI() {
	case model.CheckPass:
		return am, true
	case model.CheckFail:
		return wait("checks failed")
	case model.CheckPending:
		return wait("checks are running")
	}
	return wait("no checks yet")
}

// loadConfig is config.Load; tests count its calls.
var loadConfig = config.Load

// mergeConfig is the settings a merge goes by, and why they cannot be
// trusted: a key pitwall could not read falls back to its default.
func mergeConfig() (s config.Settings, why string) {
	s, probs := loadConfig()
	for _, p := range probs {
		if p.File == "config.toml" {
			return s, "fix config.toml first: " + p.String()
		}
	}
	return s, ""
}

func shortSHA(sha string) string { return sha[:min(7, len(sha))] }

// mergeGreens moves every tab whose switch is on one step, at each tick of
// the pull request poll.
func (d *Daemon) mergeGreens(ctx context.Context, now time.Time) {
	d.mu.Lock()
	on := slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.AutoMerge.On })
	d.mu.Unlock()
	if !on {
		return
	}
	s, badConfig := mergeConfig()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.frozen {
		return
	}
	changed := false
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		g := d.prs.gates[w.ID]
		if g != nil && g.busy {
			continue
		}
		if !w.AutoMerge.On {
			delete(d.prs.gates, w.ID)
			continue
		}
		if g == nil {
			g = &mergeGate{}
			if d.prs.gates == nil {
				d.prs.gates = map[string]*mergeGate{}
			}
			d.prs.gates[w.ID] = g
		}
		was := w.AutoMerge
		dir := d.st.LivePath(*w)
		seen := d.prs.seen[prKey(dir, w.Branch)]
		ready := false
		switch {
		case w.Branch != "" && w.Branch != was.Branch:
			w.AutoMerge = model.AutoMerge{Why: "the tab moved from " + was.Branch + " to " + w.Branch}
		case w.Branch == "", seen == nil, seen.err != nil, seen.pr == nil: // a rebase has no branch for a while
			w.AutoMerge.Why = "waiting for GitHub"
		default:
			w.AutoMerge, ready = polledMerge(was, *seen.pr, s.MergeBypassApproval)
			if ready && badConfig != "" {
				w.AutoMerge.Why, ready = badConfig, false
			}
			if ready && d.githubPaused(now) {
				w.AutoMerge.Why, ready = rateLimited, false
			}
			if why := mergeHold(*w); why != "" && w.AutoMerge.On {
				w.AutoMerge.Why, ready, g.asked = why, false, 0
			}
		}
		if ready {
			if g.updated != seen.updated || g.method != s.MergeMethod || g.bypass != s.MergeBypassApproval || !reflect.DeepEqual(g.pr, *seen.pr) {
				g.pr, g.updated, g.method, g.bypass, g.asked = *seen.pr, seen.updated, s.MergeMethod, s.MergeBypassApproval, 0
			}
			if g.asked == 0 || !g.next.IsZero() && !now.Before(g.next) {
				g.busy, g.next = true, time.Time{}
				g.asked++
				id, am, pr := w.ID, w.AutoMerge, g.pr
				d.worktreeJobs.Go(func() { d.tryMerge(ctx, id, dir, am, pr, now) })
			}
		}
		if w.AutoMerge != was {
			if !w.AutoMerge.On {
				log.Printf("tab %s: merge when green off: %s", w.ID, cmp.Or(w.AutoMerge.Why, "merged"))
			}
			changed = true
		}
	}
	if changed {
		d.changed()
	}
}

const (
	sentBack  = "a review sent this back; waits for a review to pass"
	waitsNext = "waiting for the next check"
)

// mergeHold is why nothing may merge from tab w now, whatever its last
// commit: a review sent the work back, or a stage still runs. "" when it may.
func mergeHold(w model.Workspace) string {
	switch {
	case w.AutoMerge.Hold:
		return sentBack
	case w.Lane.StageIndex < len(w.Lane.Stages):
		return "waits for the " + w.Lane.CurrentStage() + " stage to finish"
	}
	return ""
}

// holdMerge stops tab w's Merge when green, if it is on, after a review sent
// the work back, and releaseMerge lets it go on after one passed. Callers
// hold d.mu. A hold is written once they let go of it, not with the next
// periodic save: a daemon killed before that would forget it, and merge.
func (d *Daemon) holdMerge(w *model.Workspace) {
	if w.AutoMerge.On {
		w.AutoMerge.Hold, w.AutoMerge.Why = true, sentBack
		d.changed()
		d.worktreeJobs.Go(d.save)
	}
}

func (d *Daemon) releaseMerge(w *model.Workspace) {
	if w.AutoMerge.Hold {
		w.AutoMerge.Hold, w.AutoMerge.Why = false, waitsNext
		if g := d.prs.gates[w.ID]; g != nil {
			g.asked = 0
		}
		d.changed()
	}
}

// rateLimited is what a ready merge waits for while githubPaused.
const rateLimited = "GitHub's rate limit is used up; asks again later"

// githubPaused reports whether a rate limit stops the poll or the GraphQL
// reads at now. Callers hold d.mu.
func (d *Daemon) githubPaused(now time.Time) bool {
	return now.Before(d.prs.pause) || now.Before(d.prs.groupPause) || d.o.PRWait != nil && d.o.PRWait(now, 0) > 0
}

// tryMerge asks GitHub once more about tab id's pull request pr, polled as
// ready, and merges it at that same head when the answer still says so.
func (d *Daemon) tryMerge(ctx context.Context, id, dir string, am model.AutoMerge, pr model.PR, now time.Time) {
	// settle ends this step with the switch at next, unless the user or a
	// closed tab changed it meanwhile. from is the switch as this step left it.
	settle := func(from, next model.AutoMerge) {
		if w := d.workspace(id); w != nil && w.AutoMerge == from && next != from {
			if !next.On {
				log.Printf("tab %s: merge when green off: %q", id, cmp.Or(next.Why, "merged"))
			}
			w.AutoMerge = next
			d.changed()
		}
	}
	defer func() {
		d.mu.Lock()
		if g := d.prs.gates[id]; g != nil {
			g.busy, g.merging = false, false
		}
		d.mu.Unlock()
	}()
	next, admin, unsettled := am, false, false
	retry := errUnsettled
	cfg, badConfig := mergeConfig()
	method := cmp.Or(cfg.MergeMethod, config.DefaultMergeMethod)
	func() {
		ctx, cancel := context.WithTimeout(ctx, prTimeout)
		defer cancel()
		branch, ok := d.o.Branch(ctx, dir)
		switch {
		case badConfig != "":
			next.Why, unsettled = badConfig, true
			return
		case !ok || branch == "":
			next.Why, unsettled = "waiting for the tab's branch", true
			return
		case branch != am.Branch:
			next = model.AutoMerge{Why: "the tab moved from " + am.Branch + " to " + branch}
			return
		}
		gh := func(args ...string) ([]byte, error) { return d.o.GH(ctx, dir, args...) }
		v, err := forge.ReadMerge(gh, am.Repo, pr.Number, pr.Head)
		var dec forge.MergeDecision
		if err == nil {
			dec, err = v.Decide(gh, am.Repo, pr.Head, method, cfg.MergeBypassApproval)
		}
		switch {
		case errors.Is(err, forge.ErrRateLimited):
			next.Why, unsettled, retry = rateLimited, true, err
		case err != nil:
			log.Printf("merge when green: #%d: %q", pr.Number, logs.Redact(err.Error()))
			next.Why, unsettled = "GitHub did not answer; asks again soon", true
		case v.State == "MERGED":
			next = model.AutoMerge{}
		case v.State == "CLOSED":
			next = model.AutoMerge{Why: "the pull request was closed"}
		case v.Base != "" && v.Base != am.Base:
			next = model.AutoMerge{Why: "the base branch changed from " + am.Base + " to " + v.Base}
		default:
			next.Why, admin, unsettled = dec.Why, dec.Admin, dec.Unsettled
		}
	}()

	d.mu.Lock()
	w := d.workspace(id)
	if !next.On || next.Why != "" {
		settle(am, next)
		if errors.Is(retry, forge.ErrRateLimited) {
			d.prs.groupPause = now.Add(forge.RateLimitPause) // for every tab: they share the quota
		}
		if g := d.prs.gates[id]; g != nil && unsettled {
			g.next = now.Add(forge.Next(nil, retry, g.asked, false))
		}
		d.mu.Unlock()
		return
	}
	// Off, closed, moved, held or handing over since the check began: no merge.
	if ctx.Err() != nil || d.closing || d.frozen || w == nil || w.AutoMerge != am || w.Branch != am.Branch || mergeHold(*w) != "" {
		d.mu.Unlock()
		return
	}
	tried := am
	tried.Tried, tried.Why = strings.TrimSpace(am.Tried+" "+pr.Head), "merging "+shortSHA(pr.Head)
	w.AutoMerge = tried
	d.prs.merging++
	d.changed()
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.prs.merging--
		d.mu.Unlock()
	}()
	// why: on disk before the merge, so a daemon that dies during it does
	// not try the same commit again.
	saveErr := d.saveState(false)
	d.mu.Lock()
	// Asked again: the user may have turned it off or closed the tab, or a fix
	// round may have started, meanwhile.
	w = d.workspace(id)
	merge := saveErr == nil && !d.closing && !d.frozen && w != nil && w.AutoMerge == tried && w.Branch == am.Branch && mergeHold(*w) == ""
	if saveErr != nil {
		settle(tried, model.AutoMerge{Why: "pitwall could not save its state, so it did not merge"})
	}
	if g := d.prs.gates[id]; g != nil {
		g.merging = merge
	}
	if !merge && w != nil && w.AutoMerge.Tried == tried.Tried { // nothing was tried, but a hold set meanwhile stays
		w.AutoMerge.Tried = am.Tried
		if w.AutoMerge.Why == tried.Why {
			w.AutoMerge.Why = am.Why
		}
		d.changed()
	}
	d.mu.Unlock()
	if !merge {
		return
	}

	args := []string{"pr", "merge", fmt.Sprint(pr.Number), "--repo", am.Repo, "--" + method, "--match-head-commit", pr.Head}
	if admin {
		args = append(args, "--admin")
	}
	log.Printf("tab %s: merge when green: gh %s", id, strings.Join(args, " "))
	// why: a merge once started runs to its end, so a stopping daemon never leaves its outcome unknown.
	mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mergeTimeout)
	defer cancel()
	_, err := d.o.GH(mctx, dir, args...)

	d.mu.Lock()
	defer d.mu.Unlock()
	if errors.Is(err, forge.ErrRateLimited) {
		d.prs.groupPause = now.Add(forge.RateLimitPause)
	}
	switch {
	case err == nil:
		settle(tried, model.AutoMerge{})
	case forge.HeadMoved(err):
		waiting := tried
		waiting.Why = "a new commit arrived during the merge; waits for its checks"
		settle(tried, waiting)
	default:
		settle(tried, model.AutoMerge{Why: refusal(err)})
	}
	d.pokePR(id)
}

// mergeRunning is why the daemon may not hand over now: the merge's outcome
// would be lost with this process. Callers hold d.mu.
func (d *Daemon) mergeRunning() error {
	if d.prs.merging > 0 {
		return errors.New("a pull request is being merged; try again when it is done")
	}
	return nil
}

// errUnsettled has forge.Next space the fresh checks out as it does polls
// that fail: a minute, doubling to half an hour.
var errUnsettled = errors.New("not settled yet")

// refusal is gh's reason for not merging, in one short line.
func refusal(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "gh did not finish the merge in time; look at the pull request"
	}
	msg := strings.TrimPrefix(logs.Redact(err.Error()), "gh pr merge: ")
	msg, _, _ = strings.Cut(strings.TrimSpace(msg), "\n")
	msg = strings.TrimSuffix(msg, ": exit status 1")
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200]) + "…"
	}
	return "GitHub refused the merge: " + msg
}
