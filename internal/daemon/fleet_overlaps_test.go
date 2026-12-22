package daemon

import (
	"bytes"
	"context"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/race"
)

// overlapRig is a daemon with orchestrators "p" and "q" and the workers
// tabs names, all in one repository, whose branches' files are radar's.
type overlapRig struct {
	t        *testing.T
	d        *Daemon
	f        *fakes
	radar    *fakeRadar
	settings config.Settings
	on       bool   // [git] conflict_radar
	told     string // Options.FleetConflicts
}

// newOverlapRig has a tab per worker, by its orchestrator.
func newOverlapRig(t *testing.T, workers map[string]string) *overlapRig {
	t.Helper()
	r := &overlapRig{t: t, on: true, told: filepath.Join(t.TempDir(), "told.json"), settings: fleetSettings(),
		radar: &fakeRadar{changes: map[string]gitstat.Changes{}}, f: &fakes{statsCalls: map[string]int{}}}
	r.settings.Fleet.ConflictExclude = []string{"CHANGELOG.md"}
	add := func(w model.Workspace) {
		w.SessionID, w.NameSet, w.ActiveTab = "s", true, w.ID+"t"
		w.Tabs = []model.Tab{{ID: w.ID + "t", Layout: &layout.Node{Pane: w.ID + "a"}}}
		r.f.saved.Workspaces = append(r.f.saved.Workspaces, w)
		r.f.saved.Panes = append(r.f.saved.Panes, model.Pane{ID: w.ID + "a", WorkspaceID: w.ID})
	}
	r.f.saved.Sessions = []model.Session{{ID: "s", Name: "work"}}
	add(model.Workspace{ID: "p", Name: "lead"})
	add(model.Workspace{ID: "q", Name: "other lead"})
	for i, id := range []string{"w1", "w2", "w3"} {
		if parent, ok := workers[id]; ok {
			add(model.Workspace{ID: id, Name: "job-" + id, Branch: "b-" + id, Path: "/wt/" + id, Parent: parent,
				FleetMeta: model.FleetMeta{Ticket: []string{"DEMO-1", "DEMO-2", "DEMO-3"}[i]}})
		}
	}
	r.start()
	return r
}

// start makes the daemon from what the last one saved, as a restart does.
func (r *overlapRig) start() {
	r.t.Helper()
	o := r.f.options()
	o.Derive = agent.Derive
	o.Fleet = func() config.Settings { return r.settings }
	o.Radar = func() bool { return r.on }
	o.Changes, o.Conflicts = r.radar.Changes, r.radar.Conflicts
	o.FleetConflicts = r.told
	d, err := NewWith(o)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, p := range r.f.saved.Panes {
		claudeHook(r.t, d, p.ID, `{"hook_event_name":"SessionStart","source":"startup"}`)
	}
	d.sendMu.Lock() // hold delivery: notes stay queued for lines to read
	r.t.Cleanup(d.sendMu.Unlock)
	r.d = d
}

// commit gives worker id's branch committed files, at a new head.
func (r *overlapRig) commit(id string, files ...string) {
	r.radar.mu.Lock()
	defer r.radar.mu.Unlock()
	r.radar.changes["/wt/"+id] = gitstat.Changes{Head: id + strings.Join(files, "+"), Committed: files}
}

// scan runs the radar as after a change and returns what waits for each
// orchestrator, then empties their queues.
func (r *overlapRig) scan() (p, q []string) {
	r.t.Helper()
	r.d.radar.last = ""
	return r.rescan()
}

// rescan is scan with nothing changed since the last one.
func (r *overlapRig) rescan() (p, q []string) {
	r.t.Helper()
	r.d.scanRadar(context.Background())
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	take := func(pane string) (out []string) {
		for _, l := range r.d.mail.queue[pane] {
			out = append(out, l.text)
		}
		delete(r.d.mail.queue, pane)
		return out
	}
	return take("pa"), take("qa")
}

func (r *overlapRig) want(name string, got []string, want ...string) {
	r.t.Helper()
	if !slices.Equal(got, want) {
		r.t.Fatalf("%s: lines %q\nwant %q", name, got, want)
	}
}

// TestFleetConflictWarning: two workers with no pull request whose commits
// conflict put one line in their orchestrator's queue, naming both, their
// tickets and the file. Sharing a file does not.
func TestFleetConflictWarning(t *testing.T) {
	r := newOverlapRig(t, map[string]string{"w1": "p", "w2": "p"})
	r.commit("w1", "proto.go", "README.md")
	r.commit("w2", "proto.go", "README.md")
	p, _ := r.scan()
	r.want("a shared file", p)

	r.radar.conflicts = []string{"proto.go"}
	r.commit("w2", "proto.go", "README.md", "x.go") // a new head, so a new merge
	p, q := r.scan()
	r.want("a conflict", p, "pitwall: worker #2.1 job-w1 (DEMO-1) and worker #3.1 job-w2 (DEMO-2) would conflict in proto.go. "+
		"Stack one branch on the other, or rebase the upper one if they are stacked already, or give one worker the file.")
	r.want("the other orchestrator", q)
	if n := snapshot(r.d).Notice; n != "" {
		t.Fatalf("window notice %q with no pull request open", n)
	}
}

const oneFile = ". Stack one branch on the other, or rebase the upper one if they are stacked already, or give one worker the file."

// conflictRig makes a rig whose workers' commits all conflict in files.
func conflictRig(t *testing.T, workers map[string]string, files ...string) *overlapRig {
	t.Helper()
	r := newOverlapRig(t, workers)
	r.radar.conflicts = files
	for id := range workers {
		r.commit(id, files...)
	}
	return r
}

// TestFleetConflictOnce: a pair and file is told once, across later scans
// and a daemon restart, and a new file of the pair is told on its own.
func TestFleetConflictOnce(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
	first := "pitwall: worker #2.1 job-w1 (DEMO-1) and worker #3.1 job-w2 (DEMO-2) would conflict in "
	p, _ := r.scan()
	r.want("first scan", p, first+"a.go"+oneFile)
	p, _ = r.scan()
	r.want("second scan", p)

	r.start()
	p, _ = r.scan()
	r.want("after a restart", p)

	r.radar.conflicts = []string{"a.go", "b.go"}
	r.commit("w1", "a.go", "b.go")
	r.commit("w2", "a.go", "b.go")
	p, _ = r.scan()
	r.want("a new file", p, first+"b.go"+oneFile)
	r.start()
	p, _ = r.scan()
	r.want("after a second restart", p)
}

// TestFleetConflictReopened: a worker or an orchestrator that closed and
// reopened, under a new tab id, brings no repeat, in memory or on disk.
func TestFleetConflictReopened(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
	if p, _ := r.scan(); len(p) != 1 {
		t.Fatalf("lines %q, want one", p)
	}
	for _, c := range [][2]string{{"w1", "z1"}, {"p", "z0"}} {
		r.d.mu.Lock()
		r.d.workspace(c[0]).ID = c[1]
		r.d.repoint(c[0], c[1])
		r.d.mu.Unlock()
	}
	p, _ := r.scan()
	r.want("reopened", p)
	var c conflictsTold
	c.open(r.told)
	if len(c.files) != 1 || !c.files[toldConflict{"z0", "w2", "z1", "a.go"}] {
		t.Fatalf("on disk %v, want the pair under its new ids", c.files)
	}
}

// TestFleetConflictBatched: one scan that finds several conflicts sends one
// line, and a pair with many files names the first ten.
func TestFleetConflictBatched(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p", "w3": "p"}, "a.go")
	p, _ := r.scan()
	r.want("three pairs", p, "pitwall: worker #2.1 job-w1 (DEMO-1) and worker #3.1 job-w2 (DEMO-2) would conflict in a.go; "+
		"worker #2.1 job-w1 (DEMO-1) and worker #4.1 job-w3 (DEMO-3) would conflict in a.go; "+
		"worker #3.1 job-w2 (DEMO-2) and worker #4.1 job-w3 (DEMO-3) would conflict in a.go. "+
		"For each pair, stack one branch on the other, or rebase the upper one if they are stacked already, or give one worker the files.")

	var files []string
	for _, c := range "abcdefghijkl" {
		files = append(files, string(c)+"\n.go")
	}
	r = conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, files...)
	p, _ = r.scan()
	r.want("twelve files", p, "pitwall: worker #2.1 job-w1 (DEMO-1) and worker #3.1 job-w2 (DEMO-2) would conflict in "+
		"a .go, b .go, c .go, d .go, e .go, f .go, g .go, h .go, i .go, j .go and 2 more (pitwall fleet ls). "+
		"Stack one branch on the other, or rebase the upper one if they are stacked already, or give one worker the files.")
}

// TestFleetConflictExcluded: conflict_exclude keeps a file out of the
// warning only: the window's marks still have it, and dropping the glob
// tells about it with no change to a branch.
func TestFleetConflictExcluded(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "CHANGELOG.md")
	p, _ := r.scan()
	r.want("excluded", p)
	if o := snapshot(r.d).Overlaps["w1"]; len(o) != 1 || o[0].Conflicts != 1 {
		t.Fatalf("Overlaps %+v, want the conflict", o)
	}
	reads := r.radar.calls.Load()
	r.settings.Fleet.ConflictExclude = nil
	if p, _ = r.rescan(); len(p) != 1 || !strings.Contains(p[0], "CHANGELOG.md") {
		t.Fatalf("lines %q, want the file once nothing excludes it", p)
	}
	if n := r.radar.calls.Load(); n != reads {
		t.Fatalf("%d git reads for an unchanged scan", n-reads)
	}
}

// TestFleetConflictSilent: no line for uncommitted work, a closed or merged
// worker, workers of two orchestrators, tabs outside a fleet, or with the
// radar or fleet mode off.
func TestFleetConflictSilent(t *testing.T) {
	pair := map[string]string{"w1": "p", "w2": "p"}
	for _, c := range []struct {
		name    string
		workers map[string]string
		do      func(r *overlapRig)
	}{
		{"uncommitted", pair, func(r *overlapRig) {
			r.radar.changes["/wt/w2"] = gitstat.Changes{Head: "x", Uncommitted: []string{"a.go"}}
		}},
		{"closed worker", pair, func(r *overlapRig) {
			r.d.mu.Lock()
			defer r.d.mu.Unlock()
			r.d.st.Workspaces = slices.DeleteFunc(r.d.st.Workspaces, func(w model.Workspace) bool { return w.ID == "w2" })
		}},
		{"merged worker", pair, func(r *overlapRig) {
			r.d.mu.Lock()
			defer r.d.mu.Unlock()
			r.d.st.PRs["w2"] = model.PR{Number: 3, State: model.PRMerged}
		}},
		{"merged before a restart", pair, func(r *overlapRig) {
			r.d.mu.Lock()
			defer r.d.mu.Unlock()
			r.d.workspace("w2").Lane.Outcome = &model.FleetOutcome{Result: model.PRMerged}
		}},
		{"detached worker", pair, func(r *overlapRig) {
			r.d.mu.Lock()
			defer r.d.mu.Unlock()
			r.d.workspace("w2").Detached = true
		}},
		{"two orchestrators", map[string]string{"w1": "p", "w2": "q"}, func(*overlapRig) {}},
		{"unrelated tabs", map[string]string{"w1": "", "w2": ""}, func(*overlapRig) {}},
		{"radar off", pair, func(r *overlapRig) { r.on = false }},
		{"fleet mode off", pair, func(r *overlapRig) { r.settings.Fleet.On = false }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := conflictRig(t, c.workers, "a.go")
			c.do(r)
			p, q := r.scan()
			r.want("p", p)
			r.want("q", q)
			if n := snapshot(r.d).Notice; n != "" {
				t.Fatalf("window notice %q with no pull request open", n)
			}
		})
	}
}

// TestFleetConflictTwoOrchestrators: each orchestrator in one repository
// hears of its own workers only, by the plan that holds a worker's task
// before the tab that started it.
func TestFleetConflictTwoOrchestrators(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "q", "w3": "q"}, "a.go")
	p, q := r.scan()
	r.want("p", p)
	if len(q) != 1 || !strings.Contains(q[0], "job-w2") || !strings.Contains(q[0], "job-w3") || strings.Contains(q[0], "job-w1") {
		t.Fatalf("q's lines %q, want w2 and w3", q)
	}
	if err := r.d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "t", Ticket: "PLAN-1", Workspace: "w2"}}}); err != nil {
		t.Fatal(err)
	}
	p, q = r.scan()
	r.want("q, told already", q)
	if len(p) != 1 || !strings.Contains(p[0], "job-w1 (DEMO-1)") || !strings.Contains(p[0], "job-w2 (PLAN-1)") {
		t.Fatalf("p's lines %q, want w1 and w2", p)
	}
}

// TestFleetConflictWaits: a conflict found while the orchestrator has no
// pane to tell goes out at a later scan, though no branch changed.
func TestFleetConflictWaits(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
	exited := func(v bool) {
		r.d.mu.Lock()
		defer r.d.mu.Unlock()
		for i := range r.d.st.Panes {
			if p := &r.d.st.Panes[i]; p.ID == "pa" {
				p.Exited = v
			}
		}
	}
	exited(true)
	p, _ := r.scan()
	r.want("no pane", p)
	exited(false)
	if p, _ = r.rescan(); len(p) != 1 {
		t.Fatalf("lines %q, want the one that waited", p)
	}
}

// TestFleetConflictReusedWorker: a worker whose first pull request merged
// and that moved to a new branch is warned about again once GitHub answers
// for it, with a pull request on the new branch or none, and not before.
func TestFleetConflictReusedWorker(t *testing.T) {
	for name, pr := range map[string]*model.PR{"no pull request": nil, "new pull request": {Number: 9, State: model.PROpen}} {
		t.Run(name, func(t *testing.T) {
			r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
			r.d.mu.Lock()
			w := r.d.workspace("w2")
			w.Lane.Name, w.Lane.Outcome = "small", &model.FleetOutcome{Result: model.PRMerged}
			w.Branch = "next"
			r.d.mu.Unlock()
			p, _ := r.scan()
			r.want("before the first poll", p)
			r.d.o.PR = func(_ context.Context, dir string) (*model.PR, error) {
				if dir == "/wt/w2" {
					return pr, nil
				}
				return nil, nil
			}
			r.d.pollPRs(context.Background(), time.Now())
			if p, _ = r.scan(); len(p) != 1 || !strings.Contains(p[0], "job-w2") {
				t.Fatalf("lines %q, want one about the reused worker", p)
			}
		})
	}
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
	r.d.o.PR = func(_ context.Context, dir string) (*model.PR, error) {
		if dir == "/wt/w2" {
			return &model.PR{Number: 3, State: model.PRMerged}, nil
		}
		return nil, nil
	}
	r.d.pollPRs(context.Background(), time.Now())
	p, _ := r.scan()
	r.want("merged, as polled", p)
}

// TestFleetConflictStacked: a pair the plan or a pull request stacks is told
// which branch to rebase, and only the other pairs to stack.
func TestFleetConflictStacked(t *testing.T) {
	plan := func(r *overlapRig, onto string) {
		t.Helper()
		if err := r.d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "t", Ticket: "DEMO-1", Workspace: "w1", Onto: onto}}}); err != nil {
			t.Fatal(err)
		}
	}
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
	plan(r, "origin/b-w2")
	p, _ := r.scan()
	r.want("planned base", p, "pitwall: worker #2.1 job-w1 (DEMO-1) and worker #3.1 job-w2 (DEMO-2) would conflict in a.go. Rebase b-w1 onto b-w2.")

	r = conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
	r.d.mu.Lock()
	r.d.st.PRs["w2"] = model.PR{Number: 4, State: model.PROpen, Base: "b-w1"}
	r.d.mu.Unlock()
	if p, _ = r.scan(); len(p) != 1 || !strings.HasSuffix(p[0], "in a.go. Rebase b-w2 onto b-w1.") {
		t.Fatalf("lines %q, want the pull request's base", p)
	}

	r = conflictRig(t, map[string]string{"w1": "p", "w2": "p", "w3": "p"}, "a.go")
	plan(r, "b-w2")
	if p, _ = r.scan(); len(p) != 1 || !strings.HasSuffix(p[0], "in a.go. Rebase b-w1 onto b-w2. For each other pair, stack one branch on the other, "+
		"or rebase the upper one if they are stacked already, or give one worker the files.") {
		t.Fatalf("lines %q, want both kinds of advice", p)
	}
}

// TestFleetConflictPruned: a save keeps what was told about a closed worker,
// which can reopen, and drops a worker that is gone for good.
func TestFleetConflictPruned(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p", "w3": "p"}, "a.go")
	if p, _ := r.scan(); len(p) != 1 {
		t.Fatalf("lines %q, want one", p)
	}
	r.d.mu.Lock()
	r.d.st.Closed = append(r.d.st.Closed, model.ClosedTab{ID: "c2", Tab: *r.d.workspace("w2")})
	r.d.st.Workspaces = slices.DeleteFunc(r.d.st.Workspaces, func(w model.Workspace) bool { return w.ID == "w2" || w.ID == "w3" })
	r.d.conflicts.dirty = true
	r.d.mu.Unlock()
	r.scan()
	want := toldConflict{"p", "w1", "w2", "a.go"}
	var c conflictsTold
	c.open(r.told)
	for name, files := range map[string]map[toldConflict]bool{"on disk": c.files, "in memory": r.d.conflicts.files} {
		if len(files) != 1 || !files[want] {
			t.Errorf("%s %v, want only %v", name, files, want)
		}
	}
}

// TestFleetConflictSendFails: a line the orchestrator's agent cannot take is
// tried at every scan and logged once.
func TestFleetConflictSendFails(t *testing.T) {
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p"}, "a.go")
	hooks := func(missing bool) {
		r.d.mu.Lock()
		defer r.d.mu.Unlock()
		if missing {
			delete(r.d.live.hookAt, "pa")
		} else {
			r.d.live.hookAt["pa"] = time.Now()
		}
		for i := range r.d.st.Panes {
			if p := &r.d.st.Panes[i]; p.ID == "pa" {
				p.HooksMissing = missing
			}
		}
	}
	conflictFails = logs.Limiter{Every: time.Hour}
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	hooks(true)
	for range 3 {
		p, _ := r.scan()
		r.want("no hooks", p)
	}
	if n := strings.Count(buf.String(), "through hooks"); n != 1 {
		t.Fatalf("logged %d times, want once:\n%s", n, &buf)
	}
	hooks(false)
	if p, _ := r.scan(); len(p) != 1 {
		t.Fatalf("lines %q, want the one that waited", p)
	}
}

// TestFleetConflictRace: racers change the same files on purpose, so they
// bring no line, but one that conflicts with a worker outside the race does.
func TestFleetConflictRace(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	r := conflictRig(t, map[string]string{"w1": "p", "w2": "p", "w3": "p"}, "a.go")
	r.d.mu.Lock()
	for _, id := range []string{"w1", "w2", "w3"} {
		r.d.workspace(id).WorktreeRoot = "/repo"
	}
	r.d.mu.Unlock()
	save := func(root string, branches ...string) {
		t.Helper()
		rc := race.Race{Name: "fast", Root: root}
		for _, b := range branches {
			rc.Branches = append(rc.Branches, race.Branch{Name: b})
		}
		if err := rc.Save(config.StateDir()); err != nil {
			t.Fatal(err)
		}
	}
	save("/elsewhere", "b-w1", "b-w3") // another repository's race is not theirs
	save("/repo", "b-w1", "b-w2")
	p, _ := r.scan()
	if len(p) != 1 || strings.Contains(p[0], "job-w1 (DEMO-1) and worker #3.1 job-w2") ||
		!strings.Contains(p[0], "job-w1 (DEMO-1) and worker #4.1 job-w3") || !strings.Contains(p[0], "job-w2 (DEMO-2) and worker #4.1 job-w3") {
		t.Fatalf("lines %q, want both racers against job-w3 only", p)
	}
}
