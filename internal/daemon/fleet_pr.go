package daemon

import (
	"context"
	"errors"
	"log"
	"maps"
	"reflect"
	"strconv"
	"time"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
)

// pollGroupPRs keeps each fleet stack's Pull current: the PR of the tab on
// its branch when one is, else its group PR polled through o.GroupPR, on
// forge.Next's schedule. A closed orchestrator's stacks are not polled.
func (d *Daemon) pollGroupPRs(ctx context.Context, now time.Time) {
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
		dir := d.st.LivePath(*o)
		for _, s := range p.Stacks {
			ref := groupRef(s)
			if ref == "" || d.stackTab(*o, s.Branch) != nil {
				continue
			}
			k := dir + "\x00" + ref
			if live[k] {
				continue
			}
			live[k] = true
			seen := d.prs.groups[k]
			if seen == nil {
				d.prs.groups[k] = &prSeen{at: now} // not due again before it answers
			} else if now.Before(seen.at.Add(forge.Next(seen.pr, seen.err, seen.fails, hidden))) {
				continue
			}
			if now.Before(d.prs.pause) {
				continue
			}
			jobs = append(jobs, job{k, dir, ref})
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
			d.prs.pause = now.Add(forge.RateLimitPause)
		default:
			if s.fails == 0 {
				log.Printf("group pull request: %q", logs.Redact(a.err.Error()))
			}
			s.fails++
		}
	}
	var next map[string]model.FleetPlan
	for owner, p := range d.st.Fleet {
		o := d.workspace(owner)
		if o == nil {
			continue
		}
		dir := d.st.LivePath(*o)
		var q *model.FleetPlan
		for i, s := range p.Stacks {
			var pull *model.PR
			if w := d.stackTab(*o, s.Branch); w != nil {
				if pr, ok := d.st.PRs[w.ID]; ok {
					pull = &pr
				}
			} else if seen := d.prs.groups[dir+"\x00"+groupRef(s)]; seen != nil {
				pull = seen.pr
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

// groupRef is what gh pr view takes for s's group PR: its number, else its
// branch; "" for neither.
func groupRef(s model.FleetStack) string {
	if s.PR > 0 {
		return strconv.Itoa(s.PR)
	}
	return s.Branch
}

// stackTab is the open tab in orchestrator o's repository on branch, or
// nil. Callers hold d.mu.
func (d *Daemon) stackTab(o model.Workspace, branch string) *model.Workspace {
	if branch == "" {
		return nil
	}
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Branch == branch && w.RepoRoot == o.RepoRoot {
			return w
		}
	}
	return nil
}
