package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/parliament"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// A parliament: a council whose Mode is parliament. The [council] seats get
// roles instead of one shared question, and each turn is a fresh read-only
// session in a pane no layout shows. internal/parliament decides everything;
// this file starts its jobs, hands their replies back, reads the files they
// cite and keeps the run on disk.
//
// A step replaces Council.Run by a changed copy and never edits the one
// there, so a snapshot of the state can share it.

// parliaments is the daemon's side of the runs. Its maps are under d.mu.
type parliaments struct {
	step     sync.Mutex // held through a step; taken before d.mu
	events   map[string][]parlEvent
	launches map[string]map[string]seatLaunch // by tab, then seat
	programs map[string]map[string]string     // by tab, as CouncilStart.Programs
	timers   map[string]*time.Timer           // the next Tick of a tab's run
}

// parlEvent is the end of a turn in pane, or of the job id that has none.
type parlEvent struct {
	pane, job, reply, ran, failed string
	down                          bool
}

func parliamentDir() string { return filepath.Join(config.StateDir(), "parliament") }

func parliamentFile(tab string) string { return filepath.Join(parliamentDir(), tab+".json") }

// parliamentJobs is the folder of run's jobs, of every run's for "".
func parliamentJobs(run string) string { return filepath.Join(parliamentDir(), "jobs", run) }

// savedParliament is a run's file.
type savedParliament struct {
	Council  *model.Council
	Programs map[string]string
}

// startParliament opens a run on m.Pane's tab.
func (d *Daemon) startParliament(ctx context.Context, m proto.CouncilStart) error {
	s := d.o.Fleet()
	cs, ps := s.Council, s.Parliament
	question := strings.TrimSpace(m.Question)
	switch {
	case !ps.Enabled:
		return errors.New("Parliament is off; set enabled = true under [parliament] in config.toml")
	case question == "":
		return errors.New("the question is empty")
	case len(cs.Seats) < config.MinCouncilSeats:
		return errors.New("set two to five [council] seats in config.toml first")
	}
	now := time.Now()
	infos, launches := d.councilSeats(ctx, s, m.Programs, now)
	var seats []model.ParliamentSeat
	var out []string
	for _, st := range infos {
		if _, ok := launches[st.Name]; !ok {
			out = append(out, st.Name+" sits out: "+st.Reason)
			continue
		}
		seats = append(seats, model.ParliamentSeat{Name: st.Name, Provider: st.Provider, Model: parliament.Canonical(st.Provider, st.Model),
			Effort: st.Effort, Family: fleet.ProviderFamily(st.Provider)})
	}

	d.parl.step.Lock()
	defer d.parl.step.Unlock()
	d.mu.Lock()
	var closing []Pane
	defer func() {
		d.mu.Unlock()
		closeAll(closing)
	}()
	sp, w, err := d.councilTab(m.Pane)
	if err != nil {
		return err
	}
	pins := map[string]string{}
	for role, seat := range ps.Pins {
		pins[role] = seat
	}
	for role, seat := range m.Pins {
		pins[role] = seat
	}
	o := parliament.Options{ID: newID(), Question: question, Depth: cmp.Or(m.Depth, ps.Depth), MinDepth: ps.MinDepth, TimeLimit: ps.TimeLimit,
		Notes: contextNotes(m.Context, sp.Transcript, d.st.Stats[w.ID].Base), Required: m.Roles, Pins: pins, Seats: seats, Seed: rand.Uint64()}
	if m.FollowUp {
		if w.Council == nil || !w.Council.Run.Followable() {
			return errors.New("this tab has no parliament's ruling to follow up on")
		}
		o.Prior = priorRun(w.Council.Run)
	}
	run, err := parliament.New(o, now)
	if err != nil {
		return errors.New(strings.Join(append([]string{err.Error()}, out...), "; "))
	}
	run.Limits = append(run.Limits, out...)
	if w.Council != nil { // the last council's seats go with it
		tab := w.ID
		closing = d.closeSeats(w.Council)
		if w = d.workspace(tab); w == nil {
			return fmt.Errorf("no tab for pane %s", m.Pane)
		}
	}
	parliament.Begin(run, parliament.Host{Now: now})
	d.parl.init()
	d.dropParliament(w.ID)
	d.parl.launches[w.ID], d.parl.programs[w.ID] = launches, m.Programs
	w.Council = &model.Council{Mode: model.ModeParliament, Run: run, Pane: m.Pane, Question: question, Context: m.Context, Rounds: 1,
		Phase: model.CouncilAnswers, Started: now, Hold: !cs.SendVerdict}
	mirrorRun(w.Council)
	d.changed()
	go d.parliamentStep(w.ID) // it waits for d.parl.step
	return nil
}

func (p *parliaments) init() {
	if p.launches == nil {
		p.events, p.launches = map[string][]parlEvent{}, map[string]map[string]seatLaunch{}
		p.programs, p.timers = map[string]map[string]string{}, map[string]*time.Timer{}
	}
}

// contextNotes says what the user picked besides the question.
func contextNotes(c model.CouncilContext, transcript, base string) []string {
	var out []string
	if !c.ChatSince.IsZero() && transcript != "" {
		out = append(out, fmt.Sprintf("The asking agent's conversation since %s, in the transcript %s", c.ChatSince.Format("2006-01-02 15:04 -0700"), transcript))
	}
	if c.Diff {
		b := cmp.Or(base, "origin/HEAD")
		out = append(out, fmt.Sprintf("The branch's changes, uncommitted ones too: git log --oneline %s..HEAD, git diff --merge-base %s, git status --short", b, b))
	}
	for _, f := range c.Files {
		out = append(out, "The file "+f)
	}
	return out
}

// priorRun is what a follow-up takes from the run p, which is Followable.
// Checks stay behind: they were of that run's options.
func priorRun(p *model.Parliament) *model.ParliamentPrior {
	if p.Ruling == nil {
		return p.Prior
	}
	out := &model.ParliamentPrior{Question: p.Question, Verdict: p.Ruling.Verdict, Answer: p.Ruling.Answer}
	for _, ev := range p.Evidence {
		if ev.SubjectID == "" && ev.Kind != "user" && ev.Origin != "context" {
			out.Evidence = append(out.Evidence, ev)
		}
	}
	return out
}

// parliamentEvent takes the end of a turn and has the run go on. The step
// runs on its own: the caller may hold pointers into d.st.Panes, which the
// step changes. Callers hold d.mu.
func (d *Daemon) parliamentEvent(tab string, ev parlEvent) {
	d.parl.events[tab] = append(d.parl.events[tab], ev)
	go d.parliamentStep(tab)
}

// parliamentStep takes tab's events into its run and does what the run asks
// next, until it asks for nothing.
func (d *Daemon) parliamentStep(tab string) {
	d.parl.step.Lock()
	defer d.parl.step.Unlock()
	for d.parliamentOnce(tab) {
	}
}

// parliamentOnce is one step, true when another must follow. It holds d.mu
// only at both ends: reading a cited file may take a while. Callers hold
// d.parl.step, so nobody else changes the run meanwhile.
func (d *Daemon) parliamentOnce(tab string) (again bool) {
	d.mu.Lock()
	w := d.workspace(tab)
	events := d.parl.events[tab]
	delete(d.parl.events, tab)
	if w == nil || w.Council == nil || w.Council.Run == nil || !w.Council.Sitting() || d.closing || d.handedOff {
		if w == nil {
			d.dropParliament(tab)
		}
		d.mu.Unlock()
		return false
	}
	c := w.Council
	cwd := w.Path
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == c.Pane }); i >= 0 {
		cwd = cmp.Or(d.st.Panes[i].Cwd, cwd)
	}
	waiting := map[string]bool{}
	for _, a := range d.st.Activities {
		if model.AwaitingAnswer(a.State) {
			waiting[a.PaneID] = true
		}
	}
	run := c.Run.Clone()
	d.mu.Unlock()

	h := parliament.Host{Now: time.Now(), Waiting: func(pane string) bool { return waiting[pane] },
		Cite: func(ref string) (model.Evidence, error) { return citedLines(cwd, ref) }}
	for _, ev := range events {
		id := ev.job
		for _, j := range run.Jobs {
			if ev.pane != "" && j.Pane == ev.pane && j.Busy() {
				id = j.ID
			}
		}
		if ev.failed != "" {
			parliament.Failed(run, id, ev.failed, ev.down, h)
		} else {
			parliament.Done(run, id, ev.reply, ev.ran, h)
		}
	}
	parliament.Tick(run, h)
	pointers := map[string]string{}
	var bad []parlEvent
	for _, j := range run.Jobs {
		if j.State == model.JobQueued {
			file, err := writeJob(run, j)
			if err != nil {
				bad = append(bad, parlEvent{job: j.ID, failed: "its files could not be written: " + err.Error()})
				continue
			}
			pointers[j.ID] = "You do one job for pitwall. Your full instructions are in " + file + ": read that whole file and the packet.json beside it now, and follow the instructions exactly."
		}
	}

	d.mu.Lock()
	if w = d.workspace(tab); w == nil || w.Council != c || !c.Sitting() || d.closing || d.handedOff { // it closed or stopped meanwhile
		d.mu.Unlock()
		return false
	}
	c.Run = run
	closing := d.closeEnded(c)
	w = d.workspace(tab)
	if w == nil {
		d.mu.Unlock()
		closeAll(closing)
		return false
	}
	for id, pointer := range pointers {
		if ev := d.startJob(w, run, id, pointer, cwd, h.Now); ev != nil {
			bad = append(bad, *ev)
		}
	}
	mirrorRun(c)
	if run.State.Over() {
		d.endParliament(c, h.Now)
	}
	d.parl.events[tab] = append(d.parl.events[tab], bad...)
	again = len(d.parl.events[tab]) > 0
	if at := parliament.Wake(run); !at.IsZero() {
		if t := d.parl.timers[tab]; t != nil {
			t.Stop()
		}
		d.parl.timers[tab] = time.AfterFunc(time.Until(at)+time.Second, func() { d.parliamentStep(tab) })
	}
	saved := savedParliament{Council: c.Clone(), Programs: d.parl.programs[tab]}
	d.changed()
	d.mu.Unlock()
	closeAll(closing)
	saveParliament(tab, saved)
	return again
}

// startJob starts job id in a new pane of w, or says why it could not.
// Callers hold d.mu.
func (d *Daemon) startJob(w *model.Workspace, run *model.Parliament, id, pointer, cwd string, now time.Time) *parlEvent {
	j := run.Job(id)
	l, ok := d.parl.launches[w.ID][j.Seat]
	if !ok {
		return &parlEvent{job: id, failed: "its seat cannot start", down: true}
	}
	pane := newID()
	cmd := store.AgyInteractive(append(slices.Clone(l.cmd), pointer))
	env := slices.Concat(d.profileEnv(w), l.env)
	if err := d.start(pane, cmd, cwd, w.Ports, env); err != nil {
		return &parlEvent{job: id, failed: "its agent did not start: " + err.Error(), down: true}
	}
	d.st.Panes = append(d.st.Panes, paneRecord(pane, w.ID, cwd, cmd, env))
	parliament.Started(run, id, pane, now)
	return nil
}

// closeEnded closes the panes of jobs that ended. Callers hold d.mu and
// close the handles outside it.
func (d *Daemon) closeEnded(c *model.Council) []Pane {
	var closing []Pane
	for i := range c.Run.Jobs {
		j := &c.Run.Jobs[i]
		if j.Busy() || j.Pane == "" {
			continue
		}
		pane := j.Pane
		j.Pane = ""
		if s := c.Seat(pane); s != nil {
			s.Pane = "" // first: a seat's closed pane fails its job
		}
		closing = append(closing, d.removePane(pane)...)
		os.RemoveAll(filepath.Join(parliamentJobs(c.Run.ID), j.ID))
	}
	return closing
}

// endParliament ends c as its run did, and gives a ruling to the tab's
// agent. One that asks the user something waits for the user to send it.
// Callers hold d.mu.
func (d *Daemon) endParliament(c *model.Council, now time.Time) {
	os.RemoveAll(parliamentJobs(c.Run.ID))
	c.Ended, c.Phase = now, model.CouncilFailed
	r := c.Run.Ruling
	if r == nil {
		c.Errors = append(c.Errors, cmp.Or(c.Run.FailWhy, "the run stopped"))
		return
	}
	c.Phase = model.CouncilDone
	c.Verdict = &model.CouncilVerdict{Chair: "Speaker", Raw: strings.TrimSpace(r.Answer + "\n\n" + parliament.Details(c.Run))}
	c.Hold = c.Hold || r.Verdict == "needs_input"
	if !c.Hold {
		d.relayVerdict(c, now)
	}
}

// mirrorRun makes c's seats the run's jobs, so what finds a council's panes
// finds a parliament's.
func mirrorRun(c *model.Council) {
	c.Seats = nil
	c.Phase = model.CouncilAnswers
	for _, j := range c.Run.Jobs {
		s := model.CouncilSeat{Name: j.ID, State: model.SeatDone, Turns: []model.CouncilTurn{{Round: 1, Started: j.Started, Ended: j.Ended}}}
		for _, x := range c.Run.Seats {
			if x.Name == j.Seat {
				s.Model, s.Effort, s.Provider = x.Model, x.Effort, x.Provider
			}
		}
		switch j.State {
		case model.JobQueued, model.JobRunning:
			s.State, s.Pane = model.SeatWriting, j.Pane
		case model.JobFailed, model.JobCancelled:
			s.State, s.Reason = model.SeatFailed, j.Why
		}
		c.Seats = append(c.Seats, s)
		if j.Role == "speaker" {
			c.Phase = model.CouncilChairing
		}
	}
}

// writeJob writes j's two files into a folder of its own and returns the
// instructions' path.
func writeJob(run *model.Parliament, j model.ParliamentJob) (string, error) {
	dir := filepath.Join(parliamentJobs(run.ID), j.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	text, data := parliament.Files(run, j)
	file := filepath.Join(dir, "instructions.md")
	return file, errors.Join(os.WriteFile(filepath.Join(dir, "packet.json"), []byte(data), 0o600), os.WriteFile(file, []byte(text), 0o600))
}

func saveParliament(tab string, s savedParliament) {
	b, err := json.Marshal(s)
	if err == nil {
		err = os.MkdirAll(parliamentDir(), 0o700)
	}
	if err == nil {
		err = store.WriteAtomic(parliamentFile(tab), b)
	}
	if err != nil {
		log.Printf("parliament %s: save: %v", tab, err)
	}
}

// stopParliament cancels tab's run, whose panes the caller closes. Callers
// hold d.parl.step and d.mu.
func (d *Daemon) stopParliament(tab string, c *model.Council) {
	run := c.Run.Clone()
	parliament.Cancel(run, parliament.Host{Now: time.Now()})
	for i := range run.Jobs {
		run.Jobs[i].Pane = ""
	}
	c.Run = run
	os.RemoveAll(parliamentJobs(run.ID))
	d.dropParliament(tab)
}

// dropParliament forgets tab's run. Callers hold d.mu.
func (d *Daemon) dropParliament(tab string) {
	if t := d.parl.timers[tab]; t != nil {
		t.Stop()
	}
	delete(d.parl.timers, tab)
	delete(d.parl.launches, tab)
	delete(d.parl.programs, tab)
	os.Remove(parliamentFile(tab))
}

// loadParliaments brings the saved runs back after a restart. A turn whose
// pane lived on, through a handoff, goes on; a lost one runs again.
func (d *Daemon) loadParliaments() {
	files, _ := filepath.Glob(filepath.Join(parliamentDir(), "*.json"))
	keep := map[string]bool{}
	defer func() { // a tab that closed left its jobs' files
		dirs, _ := os.ReadDir(parliamentJobs(""))
		for _, e := range dirs {
			if !keep[e.Name()] {
				os.RemoveAll(parliamentJobs(e.Name()))
			}
		}
	}()
	for _, f := range files {
		tab := strings.TrimSuffix(filepath.Base(f), ".json")
		var s savedParliament
		b, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(b, &s)
		}
		if err != nil || s.Council == nil || s.Council.Run == nil {
			log.Printf("parliament %s: load: %v", tab, err)
			continue
		}
		keep[s.Council.Run.ID] = s.Council.Sitting()
		d.resumeParliament(tab, s)
	}
}

func (d *Daemon) resumeParliament(tab string, s savedParliament) {
	c := s.Council
	var launches map[string]seatLaunch
	if c.Sitting() && d.o.Fleet != nil {
		_, launches = d.councilSeats(context.Background(), d.o.Fleet(), s.Programs, time.Now())
	}
	d.parl.step.Lock()
	defer d.parl.step.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(tab)
	if w == nil { // the tab closed
		os.Remove(parliamentFile(tab))
		return
	}
	w.Council = c
	if !c.Sitting() {
		return
	}
	d.parl.init()
	d.parl.launches[tab], d.parl.programs[tab] = launches, s.Programs
	parliament.Resume(c.Run, parliament.Host{Now: time.Now(), Alive: func(pane string) bool { return d.panes[pane] != nil }})
	mirrorRun(c)
	go d.parliamentStep(tab)
}

var citeRef = regexp.MustCompile(`^(.+):(\d+)(?:-(\d+))?$`)

// Bounds on a cited passage.
const (
	maxCitedLines = 40
	maxCitedFile  = 4 << 20
	maxCitedText  = 6000
)

// citedLines reads "<path>:<first>-<last>" in the folder cwd as evidence. A
// path that leads out of it, or to a file that keeps secrets, is refused.
func citedLines(cwd, ref string) (model.Evidence, error) {
	m := citeRef.FindStringSubmatch(ref)
	if m == nil {
		return model.Evidence{}, errors.New("not <path>:<first>-<last>")
	}
	name := filepath.FromSlash(m[1])
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(cwd, name)
		if err != nil {
			return model.Evidence{}, err
		}
		name = rel
	}
	name = filepath.Clean(name)
	first, _ := strconv.Atoi(m[2])
	last := first
	if m[3] != "" {
		last, _ = strconv.Atoi(m[3])
	}
	if !filepath.IsLocal(name) || first < 1 || last < first || last-first >= maxCitedLines {
		return model.Evidence{}, errors.New("no such lines in this folder")
	}
	slash := filepath.ToSlash(name)
	if keepsSecrets(slash) {
		return model.Evidence{}, errors.New("a file that keeps secrets")
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return model.Evidence{}, err
	}
	defer root.Close()
	// O_NONBLOCK: a FIFO there must not hold the step.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return model.Evidence{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxCitedFile {
		return model.Evidence{}, errors.New("not a text file pitwall can quote")
	}
	b := make([]byte, fi.Size())
	n, _ := f.ReadAt(b, 0)
	lines := strings.Split(strings.TrimSuffix(string(b[:n]), "\n"), "\n")
	if last > len(lines) || strings.ContainsRune(string(b[:n]), 0) {
		return model.Evidence{}, errors.New("no such lines in this file")
	}
	text := logs.Redact(strings.Join(lines[first-1:last], "\n"))
	if len(text) > maxCitedText {
		text = strings.ToValidUTF8(text[:maxCitedText], "") + "\n(cut)"
	}
	where := fmt.Sprintf("%s:%d", slash, first)
	if last > first {
		where += fmt.Sprintf("-%d", last)
	}
	return model.Evidence{Kind: "source", Origin: "folder", SourceGroup: slash, Locator: where,
		Snapshot: parliament.Snapshot(string(b[:n])), Excerpt: text, Result: "observed"}, nil
}

// keepsSecrets reports whether the file at the slash path p usually holds
// credentials.
func keepsSecrets(p string) bool {
	p = strings.ToLower(p)
	base := path.Base(p)
	switch {
	case slices.Contains(strings.Split(p, "/"), ".git"), slices.Contains(strings.Split(p, "/"), ".ssh"), slices.Contains(strings.Split(p, "/"), ".aws"):
		return true
	case strings.HasPrefix(base, ".env"):
		return !strings.HasSuffix(base, ".example") && !strings.HasSuffix(base, ".sample")
	case slices.Contains([]string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".tfvars", ".tfstate"}, path.Ext(base)):
		return true
	}
	return slices.Contains([]string{".netrc", ".npmrc", ".pypirc", ".pgpass", ".git-credentials"}, base) || strings.HasPrefix(base, "id_rsa") ||
		strings.HasPrefix(base, "id_ed25519") || strings.HasPrefix(base, "credentials") || strings.HasPrefix(base, "secrets.")
}

// limitHit reports whether detail, a failed turn's, says the agent is out of
// quota: its seat takes no more jobs.
func limitHit(detail string, now time.Time) bool {
	_, _, ok := agent.UsageLimit(detail, now)
	return ok
}
