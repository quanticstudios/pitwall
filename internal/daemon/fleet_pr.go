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

// groupBudget bounds one round of group PR polling; the stacks it leaves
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
	round, cancel := context.WithTimeout(ctx, groupBudget)
	defer cancel()
	d.learnCommonDirs(round, now)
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
	for _, j := range jobs {
		if round.Err() != nil {
			break
		}
		cctx, cancel := context.WithTimeout(round, prTimeout)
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

const commonDirRetry = time.Minute

type commonDirSeen struct {
	dir   string
	retry time.Time
}

// learnCommonDirs resolves uncached repository identities outside d.mu and
// publishes them on tabs. An empty result delays the next lookup.
func (d *Daemon) learnCommonDirs(ctx context.Context, now time.Time) {
	if d.o.CommonDir == nil {
		return
	}
	d.mu.Lock()
	var roots []string
	if len(d.st.Fleet) > 0 || slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool {
		return w.Parent != "" && !w.Detached
	}) {
		for _, w := range d.st.Workspaces {
			root := planRepo(w)
			seen := d.prs.common[root]
			if root != "" && seen.dir == "" && !now.Before(seen.retry) && !slices.Contains(roots, root) {
				roots = append(roots, root)
			}
		}
	}
	d.mu.Unlock()
	found := map[string]commonDirSeen{}
	for _, r := range roots {
		if ctx.Err() != nil {
			break
		}
		dir := d.o.CommonDir(ctx, r)
		seen := commonDirSeen{dir: dir}
		if dir == "" {
			seen.retry = now.Add(commonDirRetry)
		}
		found[r] = seen
	}
	d.mu.Lock()
	if d.prs.common == nil {
		d.prs.common = map[string]commonDirSeen{}
	}
	maps.Copy(d.prs.common, found)
	changed := false
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		if seen, ok := d.prs.common[planRepo(*w)]; ok && w.RepoCommonDir != seen.dir {
			w.RepoCommonDir = seen.dir
			changed = true
		}
	}
	if changed {
		d.changed()
	}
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

// stackTabPR reuses a tab's poll when the lookup ran in the plan's
// repository and used the stack's branch or found its PR number.
// Callers hold d.mu.
func (d *Daemon) stackTabPR(o model.Workspace, s model.FleetStack) (pull *model.PR, ok bool) {
	repo := d.repoOf(planRepo(o))
	if s.Branch == "" || repo == "" {
		return nil, false
	}
	for _, w := range d.st.Workspaces {
		if w.Branch != s.Branch {
			continue
		}
		dir := d.st.LivePath(w)
		root := dir
		if dir == w.Path {
			root = planRepo(w)
		}
		if d.repoOf(root) != repo {
			continue
		}
		seen := d.prs.seen[prKey(dir, w.Branch)]
		if seen != nil && (s.PR == 0 && seen.ref == s.Branch || s.PR > 0 && seen.pr != nil && seen.pr.Number == s.PR) {
			return seen.pr, true
		}
	}
	return nil, false
}

// repoOf identifies a directory by its git common directory when known.
// Callers hold d.mu.
func (d *Daemon) repoOf(dir string) string {
	return cmp.Or(d.prs.common[dir].dir, dir)
}
