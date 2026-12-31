package daemon

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// Fleet mode ([fleet]): a worker started on a lane gets one nudge past its
// lane's timebox with no pull request open, and its parent tab one line
// past twice the timebox. A worker whose checks fail again after
// auto_send_failures sent them twice is escalated as [fleet] escalate says.

// fleetOn is config.toml when fleet mode is on.
func (d *Daemon) fleetOn() (config.Settings, bool) {
	if d.o.Fleet == nil {
		return config.Settings{}, false
	}
	s := d.o.Fleet()
	return s, s.Fleet.On
}

// localNudge replaces [fleet] nudge, which asks for a pull request, for a
// local-only worker.
const localNudge = "You are past this task's timebox. Commit what works on the branch, don't push or open a pull request, and list what is left."

// note is a message to type at a pane's prompt once d.mu is free.
type note struct {
	pane, text string
	kind       model.FleetMessageKind
}

// agentPane is the pane of w that runs its agent: the first live agent
// pane, else its first live pane; "" for none. Callers hold d.mu.
func (d *Daemon) agentPane(w model.Workspace) string {
	for _, ap := range d.st.AgentPanes(w) {
		if !ap.Pane.Exited {
			return ap.Pane.ID
		}
	}
	for _, t := range w.Tabs {
		for _, id := range layout.Panes(t.Layout) {
			if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 && !d.st.Panes[i].Exited {
				return id
			}
		}
	}
	return ""
}

// workerName is how a message to a parent names worker w: its address
// and name, as "#4.1 fix-login". Callers hold d.mu.
func (d *Daemon) workerName(w model.Workspace, pane string) string {
	name := d.tabName(w.ID, w.ID)
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane }); i >= 0 {
		if a := d.paneAddr(d.st.Panes[i]); a != "" {
			return a + " " + name
		}
	}
	return name
}

// checkFleet nudges each lane worker past its lane's timebox with no pull
// request open or merged, once, and past twice the timebox tells its
// parent tab, once. A worker that brought its lane's timebox from another
// machine is checked with it whether fleet mode is on here or not. A
// local-only worker has no pull request to wait for, so finishing stops both.
func (d *Daemon) checkFleet(now time.Time) {
	s, on := d.fleetOn()
	var notes []note
	d.mu.Lock()
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		l := &w.Lane
		if !on && l.Nudge == "" && (l.Timebox == 0 || !l.AttemptStart.IsZero()) {
			continue
		}
		tb, nudge := l.Timebox, cmp.Or(l.Nudge, s.Fleet.Nudge, config.DefaultNudge)
		if on && l.AttemptStart.IsZero() && tb <= 0 && l.Nudge == "" {
			tb = s.Fleet.Timebox(l.Name)
		}
		start := cmp.Or(l.AttemptStart, l.Start)
		if tb <= 0 || start.IsZero() || l.Nudged && l.Told {
			continue
		}
		if pr, ok := d.st.PRs[w.ID]; ok && pr.State != model.PRClosed {
			continue
		}
		missing := "with no pull request open"
		if l.Local {
			if d.st.WorkerLaneState(*w) == model.LaneDone {
				continue
			}
			nudge, missing = localNudge, "and has not finished"
		}
		age := now.Sub(start)
		worker := d.agentPane(*w)
		if age >= tb && !l.Nudged {
			l.Nudged, l.NudgedAt = true, now
			d.changed()
			if worker != "" {
				notes = append(notes, note{worker, nudge, model.FleetNudge})
			}
		}
		if age >= 2*tb && !l.Told {
			l.Told, l.ToldAt = true, now
			d.changed()
			if p := d.workspace(w.Parent); p != nil {
				if to := d.agentPane(*p); to != "" {
					notes = append(notes, note{to, fmt.Sprintf("pitwall: worker %s on the %s lane is past twice its %s timebox %s.",
						d.workerName(*w, worker), w.Lane.Name, fmt.Sprintf("%gm", tb.Minutes()), missing), model.FleetNudge})
				}
			}
		}
	}
	d.mu.Unlock()
	d.sendNotes(notes)
}

func (d *Daemon) sendNotes(notes []note) {
	for _, n := range notes {
		if err := d.sendNote(n); err != nil {
			log.Printf("fleet: pane %s: %q", n.pane, err)
		}
	}
}

// sendNote queues n for its pane's agent, which gets it once its turn ends.
func (d *Daemon) sendNote(n note) error {
	m := proto.Send{Pane: n.pane, Text: n.text}
	_, err := d.enqueueFleetSend(m, "", false, 0, nil, false, model.FleetPitwall, cmp.Or(n.kind, model.FleetNudge), "")
	return err
}

// escalation is a lane worker whose checks failed again after two sends,
// one the user asked to respawn (asked), or one a review sends to a fresh
// agent (fix).
type escalation struct {
	ws, key, dir, pane string
	pr                 model.PR
	asked              bool
	fix                *fixRound
}

// escalations lists, for [fleet] escalate, the lane workers whose open
// pull request has a failed check on a head auto_send_failures has not
// sent, after it sent autoSendMax, and marks each escalated. Callers hold
// d.mu.
func (d *Daemon) escalations(answered map[string]bool, keys map[string]string, mode string, now time.Time) []escalation {
	if mode == "off" {
		return nil
	}
	var out []escalation
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		k := keys[w.ID]
		pr, ok := d.st.PRs[w.ID]
		sent := d.prs.sent[k]
		if w.Lane.Name == "" || w.Lane.Escalated || !answered[k] || !ok || pr.State != model.PROpen || pr.CI() != model.CheckFail ||
			pr.Head == "" || len(sent) < autoSendMax || slices.Contains(sent, pr.Head) {
			continue
		}
		outcome := d.fleetOutcome(*w)
		if outcome.Escalated {
			continue
		}
		pane := d.agentPane(*w)
		if pane == "" {
			continue
		}
		w.Lane.Escalated, w.Lane.EscalatedAt = true, now
		outcome.Escalated = true
		d.storeFleetOutcome(w, outcome)
		d.changed()
		out = append(out, escalation{ws: w.ID, key: k, dir: d.st.LivePath(*w), pane: pane, pr: pr})
	}
	return out
}

// escalate tries the next preset for a respawn, or tells the worker's parent.
func (d *Daemon) escalate(ctx context.Context, s config.Settings, e escalation) {
	if s.Fleet.Escalate == "respawn" {
		big, _ := s.Fleet.Lane("big")
		var next string
		d.mu.Lock()
		if w := d.workspace(e.ws); w != nil {
			lane, _ := s.Fleet.Lane(w.Lane.Name)
			current := cmp.Or(w.Lane.Driver, lane.Preset)
			if idx := fleet.StageAuthorIndex(w.Lane, w.Lane.StageIndex); idx >= 0 && idx < len(w.Lane.Stages) {
				current = cmp.Or(w.Lane.Stages[idx].Driver, current)
			}
			next = cmp.Or(fleet.NextPreset(lane, big, current), current)
		}
		d.mu.Unlock()
		if preset, ok := s.FindPreset(next); ok && next != "" {
			if err := d.respawn(ctx, s, e, preset); err == nil {
				return
			} else {
				log.Printf("fleet: tab %s: respawn as %s: %q", e.ws, next, err)
			}
		}
	}
	d.mu.Lock()
	var notes []note
	if w := d.workspace(e.ws); w != nil {
		if p := d.workspace(w.Parent); p != nil {
			if to := d.agentPane(*p); to != "" {
				notes = append(notes, note{to, fmt.Sprintf("pitwall: worker %s: CI failed again on pull request #%d after pitwall sent it the failures twice (%s).",
					d.workerName(*w, e.pane), e.pr.Number, strings.Join(e.pr.Failed(), ", ")), model.FleetEscalation})
			}
		}
	}
	d.mu.Unlock()
	d.sendNotes(notes)
}

// respawn starts preset, then closes e's agent pane. The
// brief includes the contract, diff stat, failed checks and old screen, or
// a fix round's parts. A fix round on a closed tab opens the tab again.
func (d *Daemon) respawn(ctx context.Context, s config.Settings, e escalation, preset config.AgentPreset) error {
	contract, err := s.Fleet.ReadContract()
	if err != nil {
		return err
	}
	var closed *model.ClosedTab
	if e.fix != nil {
		closed = e.fix.closed
	}
	d.mu.Lock()
	old := d.panes[e.pane]
	var was model.Pane
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == e.pane }); i >= 0 {
		was = d.st.Panes[i]
	}
	w := d.workspace(e.ws)
	profEnv := d.profileEnv(w)
	if closed != nil {
		w, was = &closed.Tab, closed.Pane
		if w.Profile != "" {
			profEnv = profileVars(was.Env)
		}
	}
	guarded, secrets := slices.ContainsFunc(was.Env, guard.EnvOn), slices.ContainsFunc(was.Env, guard.SecretsOn)
	var agentName, workDir, repoRoot, task string
	targetStageIdx := -1
	var hasNextStage, local bool
	if w != nil {
		task = d.originalTask(*w, was, contract)
		secrets = secrets || s.GuardSecrets && w.Parent != ""
		local = w.Lane.Local || d.localTask(w.ID) // a plan can mark a task whose tab closed
		agentName = w.Lane.Agent
		stageIdx := w.Lane.StageIndex
		if !e.asked {
			if idx := fleet.StageAuthorIndex(w.Lane, w.Lane.StageIndex); idx >= 0 && idx < len(w.Lane.Stages) {
				targetStageIdx = idx
				stageIdx = idx
				agentName = w.Lane.Stages[idx].Agent
			}
		}
		hasNextStage = stageIdx >= 0 && stageIdx+1 < len(w.Lane.Stages)
		workDir = cmp.Or(w.Path, e.dir)
		repoRoot = cmp.Or(w.WorktreeRoot, w.RepoRoot)
	}
	d.mu.Unlock()
	if old == nil && closed == nil {
		return fmt.Errorf("no pane %s", e.pane)
	}
	var screen, stat, failures string
	if e.fix == nil {
		screen = screenText(old.Snapshot())
	}
	if d.o.DiffStat != nil {
		sctx, cancel := ctx, func() {}
		if e.fix != nil {
			sctx, cancel = context.WithTimeout(ctx, stageStatWait)
		}
		stat, _ = d.o.DiffStat(sctx, e.dir)
		cancel()
	}
	if d.o.Failures != nil && !e.asked && e.fix == nil {
		cctx, cancel := context.WithTimeout(ctx, autoSendTimeout)
		if checks, err := d.o.Failures(cctx, e.dir); err == nil && len(checks) > 0 {
			failures = forge.ForLocal(forge.FailuresPrompt(e.pr.Number, checks), local)
		}
		cancel()
	}
	push := !hasNextStage && !local
	text := respawnBrief(e.pr, stat, failures, screen, push)
	if e.asked {
		text = askedBrief(stat, screen, push)
	}
	if e.fix != nil {
		e.fix.lane.Local = local
		text = e.fix.brief(task, stat, push, 100)
	}
	var brief string
	var cmd, env []string
	var skillsLoaded, skillWarnings []string
	if agentName != "" {
		agents, loadErrs := fleet.LoadRoster(s, repoRoot)
		for _, err := range loadErrs {
			log.Printf("fleet: roster load: %v", err)
		}
		ag, ok := fleet.FindAgent(agents, agentName)
		if !ok {
			return fmt.Errorf("unknown agent %q (see pitwall agents ls)", agentName)
		}
		args := slices.Clone(preset.Args)
		if e.fix != nil && e.fix.same {
			args = e.fix.args(s, preset, ag)
		}
		pa := &preparedAgent{
			agent:        ag,
			settings:     s,
			preset:       preset,
			args:         args,
			cli:          agent.Identify("", preset.Agent),
			contract:     contract,
			hasNextStage: hasNextStage,
		}
		nw := proto.NewWorkspace{LaneBrief: text, Guard: guarded || s.GuardWorkers, Env: profEnv, Local: local}
		if secrets {
			nw.Env = guard.WithSecrets(nw.Env)
		}
		if err := d.finalizeNamedAgent(pa, cmp.Or(workDir, e.dir), &nw); err != nil {
			return err
		}
		brief, cmd, env = pa.prompt, nw.Cmd, nw.Env
		skillsLoaded, skillWarnings = pa.skills, pa.warnings
	} else {
		var err error
		brief, err = d.promptWithNotes(cmp.Or(workDir, e.dir), func(notes string) (string, error) {
			return s.Fleet.Brief(notes + control.LocalBrief(text, local))
		})
		if err != nil {
			return err
		}
		cmd = store.AgyInteractive(append(append([]string{preset.Agent}, preset.Args...), brief))
		env = slices.Clone(preset.Env)
		if preset.Guard || s.GuardWorkers || guarded {
			env = append(env, guard.Env+"=1")
		}
		if secrets {
			env = guard.WithSecrets(env)
		}
	}

	if over := windowsArgv(cmd) - argvLimit; e.fix != nil && argvLimit > 0 && over > 0 {
		short := e.fix.fit(task, stat, push, windowsArgv([]string{text})-over)
		if short == "" {
			return fmt.Errorf("the prompt is too long for a Windows command line by %d characters, even with its parts cut: shorten the fleet contract or the role's brief and skills", over)
		}
		last := len(cmd) - 1
		cmd[last], brief = strings.Replace(cmd[last], text, short, 1), strings.Replace(brief, text, short, 1)
	}

	var at closedPlace
	if closed != nil {
		at = d.closedPlace(ctx, *closed, closed.Tab.Path)
		if was := closed.Tab.Branch; was != "" && at.branch != was {
			now := "branch " + at.branch
			if at.branch == "" {
				now = "no branch"
			}
			return fmt.Errorf("the worktree of %q is on %s now, and the worker was on %s: check out %s in %s, then run the fix round again", closedTitle(closed.Tab), now, was, was, at.path)
		}
	}

	d.mu.Lock()
	if g := d.prs.gates[e.ws]; e.fix != nil && g != nil && g.merging {
		d.mu.Unlock()
		return chatError{"busy", "Merge when green is merging the worker's pull request right now: look at how that ends first"}
	}
	ti := 0
	if closed != nil {
		if e.ws, err = d.placeClosed(*closed, at); err != nil {
			d.mu.Unlock()
			return err
		}
		w = d.workspace(e.ws)
	} else {
		w = d.workspace(e.ws)
		if w == nil || d.panes[e.pane] != old || e.asked && !d.hasLiveAgentPane(*w, e.pane) {
			d.mu.Unlock()
			return fmt.Errorf("the worker's tab or pane closed")
		}
		if ti = paneTab(w, e.pane); ti < 0 {
			d.mu.Unlock()
			return fmt.Errorf("pane %s is in no tab", e.pane)
		}
		if e.fix != nil {
			if err := d.fixBlocked(*w, e.pane, e.fix.force); err != nil {
				d.mu.Unlock()
				return err
			}
		}
	}
	id := newID()
	if agentName == "" {
		env = append(env, profEnv...)
	}
	var in, out []letter
	if closed == nil {
		role := w.Lane.Agent
		if i := w.Lane.StageIndex; i >= 0 && i < len(w.Lane.Stages) {
			role = w.Lane.Stages[i].Agent
		}
		cmd, in, out = d.withMail(e.pane, role, cmd)
	}
	if err := d.start(id, cmd, w.Path, w.Ports, env); err != nil {
		if closed != nil {
			d.unplaceClosed(e.ws)
		}
		d.mu.Unlock()
		return err
	}
	p := paneRecord(id, w.ID, w.Path, cmd, env)
	p.Held = e.fix != nil // as a worker's first pane: an agent that ends at once leaves its error in view
	d.st.Panes = append(d.st.Panes, p)
	if closed != nil {
		d.reopened(*closed, w.ID)
	}
	from, kind, said := model.FleetActor{Kind: model.FleetPitwall}, model.FleetEscalation, brief
	if e.fix != nil {
		from, kind, said = e.fix.actor, model.FleetSend, "Fix round: "+e.fix.review
	}
	m := d.newFleetMessage(from, id, kind, said)
	d.fleetJournal.add(m, model.FleetDelivered)
	if out := d.fleetOutcome(*w); out.Task == "" && task != "" {
		out.Task = task
		d.storeFleetOutcome(w, out)
	}
	l := w.Lane
	prevModel := cmp.Or(d.settingsOf(e.pane).model, was.Model)
	var closing []Pane
	done := func() {}
	if closed != nil {
		w.Tabs = []model.Tab{{ID: newID(), Layout: &layout.Node{Pane: id}}}
		w.ActiveTab = w.Tabs[0].ID
	} else {
		w.Tabs[ti].Layout = d.o.Split(w.Tabs[ti].Layout, e.pane, id, layout.Horizontal)
		if e.fix != nil {
			d.keepStageReply(w.ID, e.pane, "")
		}
		closing, done = d.replacePane(e.pane, id, in, out)
	}
	if w = d.workspace(e.ws); w != nil {
		now := time.Now()
		name, timebox, nudge := "big", s.Fleet.Timebox("big"), ""
		lane, _ := s.Fleet.Lane(l.Name)
		same := cmp.Or(l.Driver, lane.Preset) == preset.Name
		if e.asked || e.fix != nil || same || fleet.NextPreset(lane, config.LaneSettings{}, l.Driver) == preset.Name {
			name, timebox, nudge = l.Name, l.Timebox, l.Nudge
			if l.AttemptStart.IsZero() && l.Timebox == 0 && l.Nudge == "" {
				timebox = s.Fleet.Timebox(l.Name)
			}
		}
		failed := max(autoSendMax+1, len(d.fleetOutcome(*w).FailingHeads))
		reason := fmt.Sprintf("CI failed %d times on %s. Next in the %s lane is %s.", failed, cmp.Or(l.Driver, l.Model, "the previous worker"), name, preset.Name)
		if same {
			reason = fmt.Sprintf("CI failed %d times on %s. Started a fresh agent on the same preset.", failed, preset.Name)
		}
		escalated, escalatedAt := true, cmp.Or(l.EscalatedAt, now)
		if e.asked {
			reason = fmt.Sprintf("Respawned as %s from the fleet view.", preset.Name)
			escalated, escalatedAt = l.Escalated, l.EscalatedAt
		}
		if e.fix != nil {
			reason = fmt.Sprintf("Fix round %d after a review, on %s.", e.fix.round, preset.Name)
			escalated, escalatedAt = l.Escalated, l.EscalatedAt
		}
		laneSkills, laneWarnings := l.Skills, l.SkillWarnings
		if agentName != "" {
			laneSkills, laneWarnings = skillsLoaded, skillWarnings
		}
		stages := slices.Clone(l.Stages)
		stageIdx := l.StageIndex
		laneAgent := l.Agent
		signOff := l.SignOff
		if targetStageIdx >= 0 && targetStageIdx < len(stages) && stages[targetStageIdx].Agent == agentName {
			stageIdx = targetStageIdx
			laneAgent = agentName
			signOff = nil
			stages[stageIdx].FinishedAt = time.Time{}
			stages[stageIdx].Hold = ""
			stages[stageIdx].Pane = id
			stages[stageIdx].Driver = preset.Name
			stages[stageIdx].Model = p.Model
			stages[stageIdx].StartedAt = now
			for i := stageIdx + 1; i < len(stages); i++ {
				stages[i] = model.StageStep{Agent: stages[i].Agent}
			}
		} else if stageIdx >= 0 && stageIdx < len(stages) {
			stages[stageIdx].Pane, stages[stageIdx].Hold = id, ""
			stages[stageIdx].Driver = preset.Name
			stages[stageIdx].Model = cmp.Or(p.Model, stages[stageIdx].Model)
		}
		w.Lane = model.Lane{
			Name: name, Agent: laneAgent, Skills: laneSkills, SkillWarnings: laneWarnings, Driver: preset.Name, Model: p.Model, Effort: p.Effort,
			PrevDriver: l.Driver, PrevModel: cmp.Or(prevModel, l.Model), Outcome: l.Outcome,
			RouteReason: reason,
			Start:       now, OrigStart: cmp.Or(l.OrigStart, l.Start), AttemptStart: now,
			Timebox: timebox, Nudge: nudge, Escalated: escalated, EscalatedAt: escalatedAt,
			Stages: stages, StageIndex: stageIdx, SignOff: signOff, Local: l.Local || local,
			CISent: l.CISent, CISentAt: l.CISentAt,
		}
		if e.fix != nil {
			out := d.fleetOutcome(*w)
			out.Fixes, out.Rejected = e.fix.round, e.fix.rejected
			d.storeFleetOutcome(w, out)
			d.fleetAttempt(w, nil, now) // a review round, not a CI respawn
			e.fix.tab, e.fix.pane = w.ID, id
			d.holdMerge(w)
		} else {
			d.fleetAttempt(w, &l, now)
		}
	}
	delete(d.prs.sent, e.key) // the new agent gets its own sends
	delete(d.prs.red, e.key)
	d.changed()
	d.mu.Unlock()
	done()
	closeAll(closing)
	log.Printf("fleet: tab %s: started %s in place of pane %s (asked %v, fix %v)", e.ws, preset.Name, e.pane, e.asked, e.fix != nil)
	return nil
}

// respawnAs starts m.Preset in place of worker m.Workspace's agent, as the
// fleet view's Respawn as asks. A failure leaves the old agent running and
// says why in the notice.
func (d *Daemon) respawnAs(ctx context.Context, m proto.RespawnAs) error {
	err := func() error {
		if d.o.Fleet == nil {
			return fmt.Errorf("no settings to find preset %q in", m.Preset)
		}
		s := d.o.Fleet()
		preset, ok := s.FindPreset(m.Preset)
		if !ok {
			return fmt.Errorf("no preset %q", m.Preset)
		}
		d.mu.Lock()
		w := d.workspace(m.Workspace)
		if w == nil {
			d.mu.Unlock()
			return fmt.Errorf("no tab %s", m.Workspace)
		}
		if !d.hasLiveAgentPane(*w, m.Pane) {
			d.mu.Unlock()
			return fmt.Errorf("tab %s no longer runs an agent in pane %s", m.Workspace, m.Pane)
		}
		dir := d.st.LivePath(*w)
		e := escalation{ws: w.ID, dir: dir, pane: m.Pane, key: prKey(dir, w.Branch), pr: d.st.PRs[w.ID], asked: true}
		d.mu.Unlock()
		return d.respawn(ctx, s, e, preset)
	}()
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.st.Notice = proto.RespawnRefusedPrefix + err.Error()
		d.changed()
	} else if strings.HasPrefix(d.st.Notice, proto.RespawnRefusedPrefix) {
		d.st.Notice = ""
		d.changed()
	}
	return err
}

// askStatus sends proto.AskStatusPrompt to the worker's agent pane through the
// normal delivery queue, the same path pitwall send uses.
func (d *Daemon) askStatus(ctx context.Context, m proto.AskStatus) error {
	d.mu.Lock()
	var pane, chatID string
	switch {
	case m.Pane != "":
		if c := d.chats[m.Pane]; c != nil {
			if m.Workspace != "" && c.cfg.Workspace != m.Workspace {
				d.mu.Unlock()
				return fmt.Errorf("chat %s is not in tab %s", m.Pane, m.Workspace)
			}
			chatID = m.Pane
		} else {
			i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.Pane })
			if i < 0 {
				d.mu.Unlock()
				return fmt.Errorf("no pane %s", m.Pane)
			}
			p := d.st.Panes[i]
			if m.Workspace != "" && p.WorkspaceID != m.Workspace {
				d.mu.Unlock()
				return fmt.Errorf("pane %s is not in tab %s", m.Pane, m.Workspace)
			}
			if p.Exited {
				d.mu.Unlock()
				return fmt.Errorf("pane %s has exited", m.Pane)
			}
			if !model.IsAgent(d.paneProvider(p.ID)) {
				d.mu.Unlock()
				return fmt.Errorf("pane %s runs no agent", m.Pane)
			}
			pane = p.ID
		}
	case m.Workspace != "":
		w := d.workspace(m.Workspace)
		if w == nil {
			d.mu.Unlock()
			return fmt.Errorf("no tab %s", m.Workspace)
		}
		if w.Chat != "" && d.chats[w.Chat] != nil {
			chatID = w.Chat
		} else {
			for _, ap := range d.st.AgentPanes(*w) {
				if !ap.Pane.Exited {
					pane = ap.Pane.ID
					break
				}
			}
			if pane == "" {
				d.mu.Unlock()
				return fmt.Errorf("tab %s has no running agent", m.Workspace)
			}
		}
	default:
		d.mu.Unlock()
		return fmt.Errorf("ask status needs a worker tab or pane")
	}
	d.mu.Unlock()
	if chatID != "" {
		return chatRefusal(d.chatRequest(ctx, proto.ChatSend{Chat: chatID, Text: proto.AskStatusPrompt}))
	}
	if err := d.send(proto.Send{Pane: pane, Text: proto.AskStatusPrompt}); err != nil {
		return err
	}
	d.recordPrompt(pane)
	return nil
}

// shipVerb is how a respawn brief ends: push, or only commit when a later
// stage follows and pushes, or when the work is local-only.
func shipVerb(push bool) string {
	if push {
		return "push"
	}
	return "commit on the branch"
}

// The openings of the briefs for an agent that takes a worker's place.
// handOverBrief tells such a brief from a task by them.
const (
	askedOpening = "You take over this branch from another agent, at the user's request."
	ciOpening    = "You take over this branch from an agent that could not get its checks to pass:"
	fixOpening   = "You take over this branch for fix round "
)

// askedBrief is the brief of the agent the user put in place of another.
// push is false for a stage that a later stage follows, which only commits,
// and for local-only work.
func askedBrief(stat, screen string, push bool) string {
	var b strings.Builder
	b.WriteString(askedOpening + " Read what is done, finish the task and " + shipVerb(push) + ".\n")
	if stat != "" {
		b.WriteString("\nThe branch's changes against the default branch:\n" + stat + "\n")
	}
	if screen != "" {
		b.WriteString("\nThe previous agent's last screen:\n" + screen + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// respawnBrief is the brief of the agent that takes over a branch whose
// checks kept failing. push is as for askedBrief.
func respawnBrief(pr model.PR, stat, failures, screen string, push bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, ciOpening+" pull request #%d failed again after that agent got its failures twice. Fix the branch and %s.\n", pr.Number, shipVerb(push))
	if stat != "" {
		b.WriteString("\nThe branch's changes against the default branch:\n" + stat + "\n")
	}
	if failures != "" {
		b.WriteString("\n" + failures + "\n")
	} else if f := pr.Failed(); len(f) > 0 {
		b.WriteString("\nFailed checks: " + strings.Join(f, ", ") + "\n")
	}
	if screen != "" {
		b.WriteString("\nThe previous agent's last screen:\n" + screen + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// diffStat is the work tree at dir's changes against the default branch,
// a line per file as "path +3 -1".
func diffStat(ctx context.Context, dir string) (string, error) {
	_, files, err := gitstat.Files(ctx, dir)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, f := range files {
		lines = append(lines, fmt.Sprintf("%s +%d -%d", f.Path, f.Add, f.Del))
	}
	return strings.Join(lines, "\n"), nil
}
