package daemon

import (
	"cmp"
	"context"
	"errors"
	"log"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
)

// groupBudget bounds one round of group PR calls; the stacks it leaves
// stay due for the next round. Tests shorten it.
var groupBudget = prTimeout

// groupPRLoop polls fleet stacks' group PRs while the daemon runs, when
// o.GroupPR is set. It runs apart from prLoop, so slow or rate limited
// group calls never hold back tabs' PRs or lane checks.
func (d *Daemon) groupPRLoop(ctx context.Context) {
	if d.o.GroupPR == nil {
		return
	}
	t := time.NewTicker(prTick)
	defer t.Stop()
	for {
		d.pollGroupPRs(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pollGroupPRs keeps each fleet stack's Pull current: the PR of the tab on
// its branch when that answers the stack's lookup, else its group PR
// polled through o.GroupPR in the orchestrator's repository, on
// forge.Next's schedule. A closed orchestrator's stacks are not polled.
func (d *Daemon) pollGroupPRs(ctx context.Context, now time.Time) {
	d.learnCommonDirs(ctx)
	type job struct{ key, dir, ref string }
	var jobs []job
	d.mu.Lock()
	if d.prs.groups == nil {
		d.prs.groups = map[string]*prSeen{}
	}
	live := map[string]bool{}
	hidden := d.hidden()
	for owner, p := range d.st.Fleet {
		o := d.workspace(owner)
		if o == nil || d.o.GroupPR == nil {
			continue
		}
		for _, s := range p.Stacks {
			if groupRef(s) == "" {
				continue
			}
			if _, ok := d.stackTabPR(*o, s); ok {
				continue
			}
			k := groupKey(*o, s)
			if live[k] {
				continue
			}
			live[k] = true
			seen := d.prs.groups[k]
			if seen == nil {
				seen = &prSeen{} // due until it answers
				d.prs.groups[k] = seen
			}
			if now.Before(seen.at.Add(forge.Next(seen.pr, seen.err, seen.fails, hidden))) || now.Before(d.prs.groupPause) {
				continue
			}
			jobs = append(jobs, job{k, planRepo(*o), groupRef(s)})
		}
	}
	for k := range d.prs.groups {
		if !live[k] {
			delete(d.prs.groups, k)
		}
	}
	d.mu.Unlock()

	type got struct {
		pr  *model.PR
		err error
	}
	answers := map[string]got{}
	start := time.Now()
	for _, j := range jobs {
		if time.Since(start) > groupBudget {
			break
		}
		cctx, cancel := context.WithTimeout(ctx, prTimeout)
		pr, err := d.o.GroupPR(cctx, j.dir, j.ref)
		cancel()
		if ctx.Err() != nil {
			return
		}
		answers[j.key] = got{pr, err}
		if errors.Is(err, forge.ErrRateLimited) {
			break
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	for k, a := range answers {
		s := d.prs.groups[k]
		if s == nil {
			continue // its stack went while gh ran
		}
		s.at, s.err = now, a.err
		switch {
		case a.err == nil:
			s.pr, s.fails = a.pr, 0
		case errors.Is(a.err, forge.ErrNoGH):
			s.pr, s.fails = nil, 0
		case errors.Is(a.err, forge.ErrRateLimited):
			d.prs.groupPause = now.Add(forge.RateLimitPause)
		default:
			if s.fails == 0 {
				log.Printf("group pull request: %q", logs.Redact(a.err.Error()))
			}
			s.fails++
		}
	}
	d.syncStackPulls()
}

// learnCommonDirs records the git common directory of each tab's
// repository toplevel not seen yet, outside d.mu.
func (d *Daemon) learnCommonDirs(ctx context.Context) {
	if d.o.CommonDir == nil {
		return
	}
	d.mu.Lock()
	var roots []string
	if len(d.st.Fleet) > 0 {
		for _, w := range d.st.Workspaces {
			if _, ok := d.prs.common[w.RepoRoot]; !ok && w.RepoRoot != "" && !slices.Contains(roots, w.RepoRoot) {
				roots = append(roots, w.RepoRoot)
			}
		}
	}
	d.mu.Unlock()
	if len(roots) == 0 {
		return
	}
	found := map[string]string{}
	for _, r := range roots {
		cctx, cancel := context.WithTimeout(ctx, prTimeout)
		found[r] = d.o.CommonDir(cctx, r)
		cancel()
		if ctx.Err() != nil {
			return
		}
	}
	d.mu.Lock()
	if d.prs.common == nil {
		d.prs.common = map[string]string{}
	}
	maps.Copy(d.prs.common, found)
	d.mu.Unlock()
}

// syncStackPulls sets each stack's Pull from the tab on its branch or its
// polled group PR. Callers hold d.mu.
func (d *Daemon) syncStackPulls() {
	var next map[string]model.FleetPlan
	for owner, p := range d.st.Fleet {
		o := d.workspace(owner)
		if o == nil {
			continue
		}
		var q *model.FleetPlan
		for i, s := range p.Stacks {
			pull, ok := d.stackTabPR(*o, s)
			if !ok {
				if seen := d.prs.groups[groupKey(*o, s)]; seen != nil {
					pull = seen.pr
				}
			}
			if reflect.DeepEqual(pull, s.Pull) {
				continue
			}
			if q == nil {
				c := p.Clone()
				q = &c
			}
			q.Stacks[i].Pull = pull
		}
		if q != nil {
			if next == nil {
				next = maps.Clone(d.st.Fleet) // replaced whole: snapshots share the old map
			}
			next[owner] = *q
		}
	}
	if next != nil {
		d.st.Fleet = next
		d.changed()
	}
}

// planRepo is the repository orchestrator o's plan belongs to: the
// toplevel its tab opened in, which a cd in its shell leaves alone.
func planRepo(o model.Workspace) string { return cmp.Or(o.RepoRoot, o.Path) }

// groupKey names stack s of orchestrator o's plan in prPoll.groups.
func groupKey(o model.Workspace, s model.FleetStack) string {
	return planRepo(o) + "\x00" + groupRef(s)
}

// groupRef is what gh pr view takes for s's group PR: its number, else its
// branch; "" for neither.
func groupRef(s model.FleetStack) string {
	if s.PR > 0 {
		return strconv.Itoa(s.PR)
	}
	return s.Branch
}

// stackTabPR is the PR of the open tab on stack s's branch in orchestrator
// o's repository, linked worktrees included, when that answers s's lookup:
// a tab on the branch for a lookup by branch, its PR's number for one by
// number. ok is false when no tab answers. Callers hold d.mu.
func (d *Daemon) stackTabPR(o model.Workspace, s model.FleetStack) (pull *model.PR, ok bool) {
	w := d.stackTab(o, s.Branch)
	if w == nil {
		return nil, false
	}
	pr, has := d.st.PRs[w.ID]
	switch {
	case has && (s.PR == 0 || pr.Number == s.PR):
		return &pr, true
	case s.PR == 0:
		return nil, true // the tab's own poll answers for the branch
	}
	return nil, false
}

// stackTab is the open tab in orchestrator o's repository on branch, or
// nil. Callers hold d.mu.
func (d *Daemon) stackTab(o model.Workspace, branch string) *model.Workspace {
	if branch == "" {
		return nil
	}
	repo := d.repoOf(o)
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Branch == branch && d.repoOf(*w) == repo {
			return w
		}
	}
	return nil
}

// repoOf is w's repository: its git common directory when known, else its
// toplevel. Callers hold d.mu.
func (d *Daemon) repoOf(w model.Workspace) string {
	if c := d.prs.common[w.RepoRoot]; c != "" {
		return c
	}
	return w.RepoRoot
}
