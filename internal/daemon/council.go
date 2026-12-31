package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/council"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/parliament"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// A council: the [council] seats answer a question from a tab's agent,
// read only, each in a pane of the tab that no layout shows, rebut each
// other once, and the chair's verdict goes to that agent as Second
// opinion's review does. internal/council runs the rounds; this file
// starts the seats and sends each step's files.

// councilDir is where a council's brief and round files go.
func councilDir() string { return filepath.Join(config.StateDir(), "council") }

// seatLaunch is a seat that can start: its command and environment.
type seatLaunch struct {
	cmd, env []string
}

// startCouncil convenes the council on m.Pane's tab.
func (d *Daemon) startCouncil(ctx context.Context, m proto.CouncilStart) error {
	if d.o.Fleet == nil {
		return errors.New("this pitwall reads no config.toml, so it has no [council] seats")
	}
	if m.Mode == model.ModeParliament {
		return d.startParliament(ctx, m)
	}
	s := d.o.Fleet()
	cs := s.Council
	question := strings.TrimSpace(m.Question)
	rounds := cmp.Or(m.Rounds, cs.Rounds)
	switch {
	case question == "":
		return errors.New("the question is empty")
	case len(cs.Seats) < config.MinCouncilSeats:
		return errors.New("set two to five [council] seats in config.toml first")
	case rounds != 1 && rounds != 2:
		return fmt.Errorf("a council has 1 or 2 rounds, not %d", m.Rounds)
	}
	now := time.Now()
	seats, launches := d.councilSeats(ctx, s, m.Programs, now)

	d.mu.Lock()
	sp, w, err := d.councilTab(m.Pane)
	var base, tab string
	if err == nil {
		base, tab = d.st.Stats[w.ID].Base, w.ID
		if d.convening == nil {
			d.convening = map[string]bool{}
		}
		d.convening[tab] = true // why: a second start would rewrite the brief the first one's seats read
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	defer func() {
		d.mu.Lock()
		delete(d.convening, tab)
		d.mu.Unlock()
	}()
	var why []string
	for _, st := range seats {
		if st.State == model.SeatSatOut {
			why = append(why, st.Name+": "+st.Reason)
		}
	}
	if len(launches) < config.MinCouncilSeats {
		return fmt.Errorf("a council needs two seats that can start; %s", strings.Join(why, "; "))
	}
	if err := os.MkdirAll(councilDir(), 0o700); err != nil {
		return err
	}
	brief := filepath.Join(councilDir(), m.Pane+".md")
	var names []string
	for _, st := range seats {
		if st.State != model.SeatSatOut {
			names = append(names, st.Name)
		}
	}
	text := council.Brief(council.BriefInput{Question: question, Context: m.Context, Transcript: sp.Transcript, Base: base, Seats: names})
	if err := os.WriteFile(brief, []byte(text), 0o600); err != nil {
		return err
	}
	pointer := "You sit on a council. Your full instructions are in " + brief + ": read the whole file now and follow it exactly."

	d.mu.Lock()
	var closing []Pane
	defer func() {
		d.mu.Unlock()
		closeAll(closing)
	}()
	delete(d.convening, tab)
	sp, w, err = d.councilTab(m.Pane) // again: it may have closed meanwhile
	if err != nil {
		return err
	}
	if w.Council != nil { // the last council's seats go with it
		if w.Council.Run != nil {
			d.dropParliament(tab)
		}
		closing = d.closeSeats(w.Council)
		if w = d.workspace(tab); w == nil {
			return fmt.Errorf("no tab for pane %s", m.Pane)
		}
	}
	cwd := cmp.Or(sp.Cwd, w.Path)
	c := &model.Council{Pane: m.Pane, Question: question, Context: m.Context, Chair: cs.Chair, Rounds: rounds,
		Phase: model.CouncilAnswers, Started: now, Hold: !cs.SendVerdict}
	started := 0
	for i := range seats {
		st := &seats[i]
		l, ok := launches[st.Name]
		if !ok {
			continue
		}
		id := newID()
		cmd := store.AgyInteractive(append(slices.Clone(l.cmd), pointer))
		env := slices.Concat(d.profileEnv(w), l.env)
		if err := d.start(id, cmd, cwd, w.Ports, env); err != nil {
			st.State, st.FailCause, st.Reason = model.SeatFailed, model.FailStart, err.Error()
			c.Errors = append(c.Errors, st.Name+": "+err.Error())
			continue
		}
		d.st.Panes = append(d.st.Panes, paneRecord(id, w.ID, cwd, cmd, env))
		st.Pane, st.State = id, model.SeatWriting
		st.Turns = []model.CouncilTurn{{Round: 1, Started: now}}
		started++
	}
	c.Seats = seats
	w.Council = c
	if started < config.MinCouncilSeats {
		// shortcut: a seat that started stays as the failed council's pane until Stop; starts failing here is rare.
		c.Phase, c.Ended = model.CouncilFailed, now
	}
	d.changed()
	return nil
}

// councilTab is pane, the tab's agent, and its tab, or why no council can
// start there. Callers hold d.mu.
func (d *Daemon) councilTab(pane string) (model.Pane, *model.Workspace, error) {
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
	if i < 0 || d.panes[pane] == nil {
		return model.Pane{}, nil, fmt.Errorf("no running pane %s", pane)
	}
	sp := d.st.Panes[i]
	w := d.workspace(sp.WorkspaceID)
	switch {
	case w == nil:
		return sp, nil, fmt.Errorf("no tab for pane %s", pane)
	case sp.Exited || !model.IsAgent(sp.Provider):
		return sp, nil, errors.New("the tab runs no agent to give the verdict to")
	case d.st.IsCouncilSeat(pane):
		return sp, nil, errors.New("a council's seat cannot convene a council")
	case w.Council.Sitting() || d.convening[w.ID]:
		return sp, nil, errors.New("a council sits on this tab already; stop it first")
	}
	return sp, w, nil
}

// councilSeats are s's [council] seats, each sat out with its reason or
// with its launch: over sit_out_at, its CLI missing, or no read-only mode.
// programs are the caller's paths of the seats' commands.
func (d *Daemon) councilSeats(ctx context.Context, s config.Settings, programs map[string]string, now time.Time) ([]model.CouncilSeat, map[string]seatLaunch) {
	cs := s.Council
	var limits []flow.Limit
	if cs.SitOutAt > 0 && d.o.Limits != nil {
		limits = d.o.Limits()
		if slices.ContainsFunc(cs.Seats, func(name string) bool {
			p, _ := s.FindPreset(name)
			return agent.Identify("", p.Agent) == model.ProviderAntigravity
		}) {
			limits = slices.Concat(limits, d.routing.agy.Read(ctx, false))
		}
	}
	var seats []model.CouncilSeat
	launches := map[string]seatLaunch{}
	for _, name := range cs.Seats {
		p, _ := s.FindPreset(name)
		st := model.CouncilSeat{Name: name, Provider: agent.Identify("", p.Agent), State: model.SeatSatOut}
		st.Model, st.Effort, _ = config.SplitArgs(p.Agent, p.Args)
		seats = append(seats, st)
		last := &seats[len(seats)-1]
		base := strings.TrimSuffix(filepath.Base(p.Agent), ".exe")
		flags := council.ReadOnlyFlags(p.Agent)
		if flags == nil {
			last.Reason = fmt.Sprintf("pitwall has no read-only mode for %s", base)
			continue
		}
		program := programs[p.Agent]
		if program == "" {
			found, err := exec.LookPath(p.Agent)
			if err != nil {
				last.Reason = fmt.Sprintf("%s is not installed: no %s on PATH", base, base)
				continue
			}
			program = found
		}
		if reason := fleet.OverLimit(limits, p, cs.SitOutAt, now); reason != "" {
			last.Reason = reason
			continue
		}
		cmd, env, err := control.Launch(s, name, false, nil)
		if err != nil {
			last.Reason = err.Error()
			continue
		}
		cmd[0] = program
		launches[name] = seatLaunch{cmd: append(cmd, flags...), env: env}
	}
	return seats, launches
}

// councilOf is the tab whose council has the seat in pane, nil for none.
// Callers hold d.mu.
func (d *Daemon) councilOf(pane string) *model.Workspace {
	i := slices.IndexFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.Council.Seat(pane) != nil })
	if i < 0 {
		return nil
	}
	return &d.st.Workspaces[i]
}

// councilTurn takes reply, the turn pane's agent just ended, for its
// council, if pane is a seat. Callers hold d.mu.
func (d *Daemon) councilTurn(pane, reply string, now time.Time) {
	if w := d.councilOf(pane); w != nil {
		if w.Council.Run != nil {
			d.parliamentEvent(w.ID, parlEvent{pane: pane, reply: reply, ran: d.statuslines[pane].Model})
			return
		}
		d.councilStep(w, council.TurnEnded(w.Council, pane, reply, now), now)
	}
}

// councilGone fails the seat in pane of w's council, its pane gone with cause and reason.
// Callers hold d.mu.
func (d *Daemon) councilGone(w *model.Workspace, pane string, cause model.CouncilFailCause, reason string) {
	if w != nil && w.Council.Seat(pane) != nil {
		now := time.Now()
		if w.Council.Run != nil {
			d.parliamentEvent(w.ID, parlEvent{pane: pane, failed: "its pane closed"})
			return
		}
		d.councilStep(w, council.SeatFailed(w.Council, pane, cause, reason, now), now)
	}
}

// councilFailed fails the seat in pane, whose turn ended on an error
// such as an API failure: its pane stays open to read. Callers hold d.mu.
func (d *Daemon) councilFailed(pane, detail string) {
	if w := d.councilOf(pane); w != nil {
		now := time.Now()
		if w.Council.Run != nil {
			d.parliamentEvent(w.ID, parlEvent{pane: pane, failed: "its turn failed: " + cmp.Or(detail, "an error"), down: limitHit(detail, now)})
			return
		}
		d.councilStep(w, council.SeatFailed(w.Council, pane, model.FailTurnError, "its turn failed: "+cmp.Or(detail, "an error"), now), now)
	}
}

// councilStep does what step asks of w's council. Callers hold d.mu.
func (d *Daemon) councilStep(w *model.Workspace, step council.Step, now time.Time) {
	c := w.Council
	switch step {
	case council.Rebut:
		file, err := d.councilFile(c, "round2", council.RebuttalBrief(*c))
		for _, s := range c.Seats {
			if err == nil && s.State == model.SeatWriting {
				d.councilLetter(c, s.Pane, "Round 2 of the council: read "+file+" now and follow it exactly.")
			}
		}
	case council.Chair:
		file, err := d.councilFile(c, "verdict", council.ChairBrief(*c))
		for _, s := range c.Seats {
			if err == nil && s.State == model.SeatWriting {
				d.councilLetter(c, s.Pane, "You chair the council: read "+file+" now and write the verdict as it says.")
			}
		}
	case council.Verdict:
		if !c.Hold {
			d.relayVerdict(c, now)
		}
	}
	d.changed()
}

// councilFile writes text as council/<pane>.<name>.md and returns its
// path. A failed write fails the council. Callers hold d.mu.
func (d *Daemon) councilFile(c *model.Council, name, text string) (string, error) {
	file := filepath.Join(councilDir(), c.Pane+"."+name+".md")
	err := os.MkdirAll(councilDir(), 0o700)
	if err == nil {
		err = os.WriteFile(file, []byte(text), 0o600)
	}
	if err != nil {
		c.Errors = append(c.Errors, "write "+file+": "+err.Error())
		c.Phase, c.Ended = model.CouncilFailed, time.Now()
	}
	return file, err
}

// councilLetter queues text for a seat's agent, typed as it is. Callers
// hold d.mu.
func (d *Daemon) councilLetter(c *model.Council, pane, text string) {
	d.mail.queue[pane] = append(d.mail.queue[pane], letter{from: c.Pane, text: text, plain: true})
	d.queuesChanged()
	d.wake(pane, 0)
}

// relayVerdict queues c's verdict for the agent that asked, as relayReview
// does. Callers hold d.mu.
func (d *Daemon) relayVerdict(c *model.Council, now time.Time) {
	if c.Verdict == nil || !c.SentAt.IsZero() {
		return
	}
	if d.panes[c.Pane] == nil {
		c.Errors = append(c.Errors, "the asking pane closed before the verdict")
		return
	}
	from := c.Pane
	if i := slices.IndexFunc(c.Seats, func(s model.CouncilSeat) bool { return s.Name == c.Chair }); i >= 0 {
		from = cmp.Or(c.Seats[i].Pane, from)
	}
	l := letter{from: from, text: c.Handoff()}
	if c.Run != nil { // its sessions have ended: nobody is there to answer
		l.text, l.plain = "[pitwall: message from pitwall]\n"+parliament.Handoff(c.Run), true
	}
	d.mail.queue[c.Pane] = append(d.mail.queue[c.Pane], l)
	c.SentAt = now
	d.queuesChanged()
	d.wake(c.Pane, 0)
}

// sendCouncil queues the held verdict on m's tab.
func (d *Daemon) sendCouncil(m proto.CouncilSend) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(m.WorkspaceID)
	switch {
	case w == nil:
		return fmt.Errorf("no tab %s", m.WorkspaceID)
	case w.Council == nil || w.Council.Verdict == nil:
		return errors.New("the council on this tab has no verdict yet")
	case !w.Council.SentAt.IsZero():
		return errors.New("the verdict went to the tab's agent already")
	}
	d.relayVerdict(w.Council, time.Now())
	if w.Council.SentAt.IsZero() {
		return errors.New(w.Council.Errors[len(w.Council.Errors)-1])
	}
	d.changed()
	return nil
}

// stopCouncil stops m's tab's council and closes its seats' panes.
func (d *Daemon) stopCouncil(m proto.CouncilStop) error {
	d.parl.step.Lock() // a step under way ends first
	defer d.parl.step.Unlock()
	d.mu.Lock()
	w := d.workspace(m.WorkspaceID)
	if w == nil || w.Council == nil {
		d.mu.Unlock()
		return fmt.Errorf("no council on tab %s", m.WorkspaceID)
	}
	c := w.Council
	if c.Sitting() {
		if c.Run != nil {
			d.stopParliament(w.ID, c)
		}
		c.Phase, c.Ended = model.CouncilStopped, time.Now()
	}
	closing := d.closeSeats(c)
	d.changed()
	d.mu.Unlock()
	closeAll(closing)
	return nil
}

// closeSeats takes c's seats' panes out of the state and returns their
// handles for the caller to close outside d.mu, which it holds.
func (d *Daemon) closeSeats(c *model.Council) []Pane {
	var closing []Pane
	for i := range c.Seats {
		if pane := c.Seats[i].Pane; pane != "" {
			c.Seats[i].Pane = ""
			closing = append(closing, d.removePane(pane)...)
		}
	}
	return closing
}

// withoutCouncils is s as the store keeps it: a restart drops councils,
// so their seats' panes are left out. Workspace.Council itself is never
// saved.
func withoutCouncils(s model.State) model.State {
	if !slices.ContainsFunc(s.Workspaces, func(w model.Workspace) bool { return w.Council != nil }) {
		return s
	}
	s.Panes = slices.DeleteFunc(slices.Clone(s.Panes), func(p model.Pane) bool { return s.IsCouncilSeat(p.ID) })
	return s
}
