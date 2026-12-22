package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/claude"
	"github.com/quanticstudios/pitwall/internal/web"
)

// A fix round (pitwall fleet fix) starts a fresh agent on a worker's branch
// with the review, what the last agent reported and the approaches already
// ruled out. respawn does the start; this file finds the worker, checks who
// asks, and writes the prompt.

// Sizes of a fix prompt's parts, in bytes. Together they leave the skills
// and the contract about 45 KiB of the 128 KiB Linux takes in one argument.
const (
	maxFixTask     = 24 << 10
	maxFixReport   = 12 << 10
	maxFixReview   = 32 << 10
	maxFixStat     = 6 << 10
	maxFixRejected = 8 << 10
	maxRejection   = 1 << 10 // one approach
)

// fixRound is what a fix round adds to an escalation.
type fixRound struct {
	round  int
	review string
	report string // the previous agent's last, "" for none kept
	// reviewFile and reportFile hold both whole, for a prompt that cuts them.
	reviewFile, reportFile string
	rejected               []string // every round's, this one's last
	title                  string   // the task's ticket and title, for a prompt without its text
	force                  bool
	same                   bool             // the preset is the one the worker had
	closed                 *model.ClosedTab // the worker's record when its tab closed
	lane                   model.Lane       // the worker's lane before this round
	actor                  model.FleetActor // who asked
	// tab and pane are where respawn started the agent.
	tab, pane string
}

// fixFleet runs one fix round for the worker m names and returns the tab
// and pane of its new agent. A round that cannot start changes nothing.
func (d *Daemon) fixFleet(ctx context.Context, m web.FleetFix) (tab, pane string, err error) {
	review := fixText(m.Review)
	if review == "" {
		return "", "", chatError{"invalid", "the review is empty"}
	}
	if d.o.Fleet == nil {
		return "", "", errors.New("no settings to find the worker's preset in")
	}
	s := d.o.Fleet()

	d.mu.Lock()
	w, closed, err := d.fixTarget(m)
	if err != nil {
		d.mu.Unlock()
		if gone := (expiredWorker{}); errors.As(err, &gone) {
			err = gone.locate(ctx)
		}
		return "", "", err
	}
	e := escalation{ws: w.ID, dir: w.Path, fix: &fixRound{review: review, force: m.Force, closed: closed, lane: w.Lane, actor: model.FleetActor{Kind: model.FleetYou}}}
	if m.From != "" {
		e.fix.actor = d.fleetActor(m.From)
	}
	var was model.Pane
	if closed != nil {
		was = closed.Pane
	} else {
		e.dir = d.st.LivePath(w)
		if was = d.workerPane(w); was.ID == "" {
			d.mu.Unlock()
			return "", "", fmt.Errorf("the agent pitwall started in tab %s is gone: close the tab, then run the fix round again", w.ID)
		}
		if err := d.fixBlocked(w, was.ID, m.Force); err != nil {
			d.mu.Unlock()
			return "", "", err
		}
	}
	e.pane, e.key = was.ID, prKey(e.dir, w.Branch)

	out := d.fleetOutcome(w)
	e.fix.round = out.Fixes + 1
	e.fix.rejected = addRejected(out.Rejected, m.Rejected)
	_, task, _ := d.st.FleetTaskOf(w.ID)
	e.fix.title = strings.TrimSpace(d.st.Ticket(w) + " " + cmp.Or(task.Title, w.FleetMeta.Title, closedTitle(w)))

	// The round goes to the stage that wrote the code, as respawn's does.
	lane, _ := s.Fleet.Lane(w.Lane.Name)
	driver, wrote := cmp.Or(w.Lane.Driver, lane.Preset), was.ID
	if i := fleet.StageAuthorIndex(w.Lane, w.Lane.StageIndex); i >= 0 {
		driver, wrote = cmp.Or(w.Lane.Stages[i].Driver, driver), cmp.Or(w.Lane.Stages[i].Pane, wrote)
	}
	if n := len(out.Drivers); driver == "" && n > 0 {
		driver = out.Drivers[n-1]
	}
	e.fix.report = cmp.Or(d.keptReply(wrote), d.keptReply(was.ID))
	running := closed == nil && !was.Exited && !d.isParked(was.ID)
	d.mu.Unlock()

	name := cmp.Or(m.Preset, driver)
	if name == "" {
		return "", "", errors.New("the worker started without a preset, so pitwall cannot start another like it: pass --preset")
	}
	preset, ok := s.FindPreset(name)
	switch {
	case !ok && m.Preset == "":
		return "", "", fmt.Errorf("the worker's preset %q is not in the settings any more: pass --preset", name)
	case !ok:
		return "", "", fmt.Errorf("no preset %q", name)
	}
	e.fix.same = name == driver
	if running && !m.Force {
		// why: the activity can lag the screen, which ready also reads.
		if _, _, err := d.ready(was.ID); err != nil {
			return "", "", chatError{"busy", err.Error() + "; pass --force to replace it anyway"}
		}
	}
	if e.fix.report == "" {
		e.fix.report = storedReply(was)
	}
	e.fix.reviewFile = d.saveReport(was.ID+".fix-review", review)
	if e.fix.report != "" {
		e.fix.reportFile = d.saveReport(was.ID+".fix-report", e.fix.report)
	}
	if err := d.respawn(ctx, s, e, preset); err != nil {
		return "", "", err
	}
	if closed != nil {
		go d.refreshStats(d.stageCtx(), e.fix.tab)
	}
	return e.fix.tab, e.fix.pane, nil
}

// workerPane is the pane of worker w's own agent, exited or not, and never
// an agent the user or the worker split beside it: the active stage's pane,
// else the first in the layout that pitwall started for the task. The zero
// Pane means it is gone. Callers hold d.mu.
func (d *Daemon) workerPane(w model.Workspace) model.Pane {
	out := d.fleetOutcome(w)
	replaced := out.Fixes > 0 || len(out.Drivers) > 1
	var stage string
	if i := w.Lane.StageIndex; i >= 0 && i < len(w.Lane.Stages) {
		stage = w.Lane.Stages[i].Pane // "" in a state an older pitwall saved
	}
	for _, t := range w.Tabs {
		for _, id := range layout.Panes(t.Layout) {
			i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id })
			if i < 0 {
				continue
			}
			p := d.st.Panes[i]
			// why: an agent too new, or stuck too early, has not reported.
			if !model.IsAgent(d.paneProvider(id)) && (len(p.Cmd) == 0 || !model.IsAgent(agent.Identify("", p.Cmd[0]))) {
				continue
			}
			var own bool
			var prompt string
			if len(p.Cmd) > 0 {
				prompt = p.Cmd[len(p.Cmd)-1]
			}
			switch {
			case stage != "":
				own = id == stage && runsStarted(p)
			case len(p.Cmd) == 0: // the user started the agent in the tab's shell
				own = w.Lane.Driver == ""
			case handOverBrief(prompt), strings.Contains(prompt, stageMiddleLine), strings.Contains(prompt, stageLastLine), strings.Contains(prompt, control.LocalLine):
				own = true
			default:
				own = p.Held && !replaced // a tab's command is held, a split's is not
			}
			if own {
				return p
			}
		}
	}
	return model.Pane{}
}

// handOverBrief reports whether prompt is, or ends in, the brief of an
// agent that took a worker's place.
func handOverBrief(prompt string) bool {
	return slices.ContainsFunc([]string{askedOpening, ciOpening, fixOpening}, func(s string) bool {
		return strings.HasPrefix(prompt, s) || strings.Contains(prompt, "\n\n"+s)
	})
}

// fixBlocked reports why worker w's agent in pane must not be replaced now:
// a stage hand-off or sign-off under way, or, without force, a turn or a
// background task. Callers hold d.mu.
func (d *Daemon) fixBlocked(w model.Workspace, pane string, force bool) error {
	switch {
	case w.Lane.SignOff != nil:
		return chatError{"busy", "the worker waits for the user's sign-off: answer it first"}
	case w.Lane.PendingAdvance != nil || d.stageAdvancing[w.ID]:
		return chatError{"busy", "the worker is being handed to its next stage: try again once that agent runs"}
	case force:
		return nil
	}
	i := d.activityIndex(pane)
	if i < 0 {
		return nil
	}
	switch a := d.st.Activities[i]; {
	case waits(a.State):
		return chatError{"busy", "the worker waits on the user; pass --force to replace it anyway"}
	case a.Background || d.live.background[pane]:
		return chatError{"busy", "the worker has a background task running; pass --force to replace it anyway"}
	case a.State == model.StateWorking:
		return chatError{"busy", "the worker is working on a turn; pass --force to replace it anyway"}
	}
	return nil
}

// fixTarget is the worker m names: by its task in a fleet plan, then among
// the open tabs, then among the closed ones, whose record it returns too.
// It refuses one the caller does not own. Callers hold d.mu.
func (d *Daemon) fixTarget(m web.FleetFix) (model.Workspace, *model.ClosedTab, error) {
	st := d.st
	type match struct {
		w      model.Workspace
		closed *model.ClosedTab
	}
	var refused, expired error
	find := func(owner string) (found []match) { // the workers of the matching tasks in owner's plan
		for _, t := range st.Fleet[owner].Tasks {
			if t.Workspace == "" || !strings.EqualFold(t.ID, m.Target) && !strings.EqualFold(t.Ticket, m.Target) {
				continue
			}
			var c match
			if w := st.Workspace(t.Workspace); w != nil {
				c.w = *w
			} else if i := slices.IndexFunc(st.Closed, func(c model.ClosedTab) bool { return c.Tab.ID == t.Workspace }); i >= 0 {
				rec := st.Closed[i]
				c = match{rec.Tab, &rec}
			} else {
				expired = expiredWorker{task: t, repo: d.tabRepo(owner)}
				continue
			}
			if err := d.mayFix(m.From, c.w); err != nil {
				refused = err
				continue
			}
			found = append(found, c)
		}
		return found
	}
	found := find(d.fleetActor(m.From).Workspace) // the caller's own plan first
	if len(found) == 0 {
		for owner := range st.Fleet {
			found = append(found, find(owner)...)
		}
	}
	switch {
	case len(found) > 1:
		return model.Workspace{}, nil, fmt.Errorf("several tasks match %s: name the worker by its tab or @pane", m.Target)
	case len(found) == 1 && found[0].closed != nil:
		return d.fixClosed(*found[0].closed)
	case len(found) == 1:
		return found[0].w, nil, nil
	case refused != nil:
		return model.Workspace{}, nil, refused
	}
	if s := st.Session(m.Session); s != nil {
		m.Session = s.Name // JSON clients name a session by id too
	}
	id, _, err := control.ResolveFleetWorker(st, control.Caller{Session: m.Session, Pane: m.From}, m.Target)
	if err == nil {
		w := *st.Workspace(id)
		return w, nil, d.mayFix(m.From, w)
	}
	if slices.ContainsFunc(st.Workspaces, func(w model.Workspace) bool { return strings.EqualFold(st.Ticket(w), m.Target) }) {
		return model.Workspace{}, nil, err // several open tabs have the ticket
	}
	at, byID := strings.CutPrefix(m.Target, "@")
	for i := len(st.Closed) - 1; i >= 0; i-- { // the newest first
		c := st.Closed[i]
		_, replied := d.workerReplies[c.ID][at]
		if byID && (c.Tab.ID == at || c.ID == at || c.Pane.ID == at || replied) ||
			!byID && (closedTitle(c.Tab) == m.Target || strings.EqualFold(st.Ticket(c.Tab), m.Target)) {
			if refused = d.mayFix(m.From, c.Tab); refused == nil {
				return d.fixClosed(c)
			}
		}
	}
	return model.Workspace{}, nil, cmp.Or(refused, expired, err)
}

// tabRepo is a folder in the repository of tab id, open or closed, "" when
// pitwall no longer knows the tab. Callers hold d.mu.
func (d *Daemon) tabRepo(id string) string {
	if w := d.workspace(id); w != nil {
		return cmp.Or(w.WorktreeRoot, w.RepoRoot, w.Path)
	}
	for _, c := range d.st.Closed {
		if c.Tab.ID == id {
			return cmp.Or(c.Root(), c.Tab.Path)
		}
	}
	return ""
}

// expiredWorker is the refusal for task, whose tab closed and has left the
// closed tabs pitwall keeps. repo is a folder in its owner's repository.
type expiredWorker struct {
	task model.FleetTask
	repo string
}

func (e expiredWorker) Error() string {
	return fmt.Sprintf("the closed tab of task %s is not in pitwall's history any more, which keeps the newest %d for %d days", e.task.ID, model.ClosedKeep, model.ClosedDays)
}

// locate is e with the task's worktree, or how to find it. It runs git, so
// callers do not hold d.mu.
func (e expiredWorker) locate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, stageStatWait)
	defer cancel()
	var at []string
	if e.repo != "" {
		trees, _ := gitstat.ListWorktrees(ctx, e.repo)
		ticket := strings.ToUpper(cmp.Or(e.task.Ticket, e.task.ID))
		for _, t := range trees {
			// A plan often leaves the branch out; its name then has the ticket.
			if t.Branch != "" && t.Branch == e.task.Branch || e.task.Branch == "" && model.ParseTicket(strings.ToUpper(t.Branch)) == ticket {
				at = append(at, t.Path)
			}
		}
	}
	if len(at) > 0 {
		return fmt.Errorf("%w. Its worktree is %s: start an agent there with pitwall new", e, strings.Join(at, " or "))
	}
	return fmt.Errorf("%w. Find its worktree with git worktree list, and start an agent there with pitwall new", e)
}

// fixClosed is closed worker c when a new agent can still start in its
// worktree.
func (d *Daemon) fixClosed(c model.ClosedTab) (model.Workspace, *model.ClosedTab, error) {
	if !isDir(c.Tab.Path) {
		return model.Workspace{}, nil, fmt.Errorf("the worktree of %q is gone: %s", closedTitle(c.Tab), c.Tab.Path)
	}
	return c.Tab, &c, nil
}

// isWorker reports whether w is a tab another tab, a lane, a role or a
// fleet plan started. Callers hold d.mu.
func (d *Daemon) isWorker(w model.Workspace) bool {
	_, _, planned := d.st.FleetTaskOf(w.ID)
	return w.Chat == "" && !w.Monitor && (w.Parent != "" || planned || w.Lane.Name != "" || w.Lane.Agent != "")
}

// mayFix reports why pane from may not replace the agent of worker w. The
// tab that owns w may, and so may the user's own shell: a pane that runs no
// agent, in a tab no other tab started, or no pane at all. Callers hold d.mu.
func (d *Daemon) mayFix(from string, w model.Workspace) error {
	owner, _, _ := d.st.FleetTaskOf(w.ID)
	if !d.isWorker(w) {
		return fmt.Errorf("%q is not a fleet worker", closedTitle(w))
	}
	if from == "" {
		return nil
	}
	a := d.fleetActor(from)
	if a.Workspace != "" && a.Workspace != w.ID {
		if a.Workspace == owner || a.Workspace == w.Parent && !w.RemoteParent {
			return nil
		}
		t := d.workspace(a.Workspace)
		if t != nil && t.Parent == "" && a.Pane != "" && !model.IsAgent(d.paneProvider(a.Pane)) {
			return nil
		}
	}
	return chatError{"refused", fmt.Sprintf("only the tab that started %q, or your own shell, may start a fix round for it", closedTitle(w))}
}

// placeClosed puts closed worker c back among the tabs, on its lane and
// with no pane yet, and returns its id. Callers hold d.mu, and then call
// reopened or unplaceClosed.
func (d *Daemon) placeClosed(c model.ClosedTab, at closedPlace) (string, error) {
	if !slices.ContainsFunc(d.st.Closed, func(r model.ClosedTab) bool { return r.ID == c.ID }) {
		return "", fmt.Errorf("the tab of %q opened again meanwhile", closedTitle(c.Tab))
	}
	w := d.closedWorkspace(c, at)
	w.Lane = c.Tab.Lane
	if c.Tab.AutoMerge.On { // an agent can run this, so it stays off, but the user sees that it is
		w.AutoMerge.Why = "the tab was closed"
	}
	d.st.Workspaces = append(d.st.Workspaces, w)
	return w.ID, nil
}

// unplaceClosed takes back placeClosed's tab, the last one. Callers hold d.mu.
func (d *Daemon) unplaceClosed(id string) {
	session := d.st.SessionOf(id)
	d.st.Workspaces = d.st.Workspaces[:len(d.st.Workspaces)-1]
	d.endSession(session)
	d.changed()
}

// reopened drops c's record, whose tab is open again as id, and gives that
// tab its links and kept replies. Callers hold d.mu.
func (d *Daemon) reopened(c model.ClosedTab, id string) {
	d.st.Closed = slices.DeleteFunc(slices.Clone(d.st.Closed), func(r model.ClosedTab) bool { return r.ID == c.ID })
	d.repoint(c.Tab.ID, id)
	d.moveStageReplies(c.ID, id)
}

// args is preset's flags as the role ag started with them: a named agent's
// own effort replaces the preset's.
func (f *fixRound) args(s config.Settings, preset config.AgentPreset, ag roster.Agent) []string {
	mdl, effort := f.lane.Model, f.lane.Effort
	if i := fleet.StageAuthorIndex(f.lane, f.lane.StageIndex); i >= 0 && f.lane.Agent != ag.Name {
		mdl, effort = f.lane.Stages[i].Model, ""
	}
	m, ok := roster.ModelByID(fleet.MatchModelID(fleet.ProviderFamily(agent.Identify("", preset.Agent)), mdl))
	if ok {
		if p, args, err := fleet.ResolvePreset(s, m.ID, cmp.Or(effort, m.EffortFor(ag))); err == nil && p.Name == preset.Name {
			return args
		}
	}
	return slices.Clone(preset.Args)
}

// fit is brief with its parts cut further, until it takes at most units of
// a Windows command line, or "" when it cannot.
func (f *fixRound) fit(task, stat string, push bool, units int) string {
	for share := 95; share > 0; share -= 5 {
		if s := f.brief(task, stat, push, share); windowsArgv([]string{s}) <= units {
			return s
		}
	}
	return ""
}

// brief is the round's prompt, after the contract and the role's brief.
// push is as for askedBrief. share is how much of
// each part's size it may use, in percent.
func (f *fixRound) brief(task, stat string, push bool, share int) string {
	if share < 100 { // originalTask already cut it to the whole size
		task = bound(task, maxFixTask*share/100)
	}
	var b strings.Builder
	fmt.Fprintf(&b, fixOpening+"%d, after a review. Another agent did the work so far; its commits are on the branch.\n", f.round)
	part := func(title, tag, text, none string) {
		if text == "" {
			fmt.Fprintf(&b, "\n%s: %s\n", title, none)
			return
		}
		fmt.Fprintf(&b, "\n%s:\n<%s>\n%s\n</%s>\n", title, tag, text, tag)
	}
	part("Original task", "task", task, "pitwall did not keep its text. It is "+f.title+". Read the ticket and the branch's commits for the rest.")
	part("The previous agent's last report", "report", boundIn(f.report, maxFixReport*share/100, f.reportFile), "No report is kept. Judge its work from the branch.")
	part("Review", "review", boundIn(f.review, maxFixReview*share/100, f.reviewFile), "")
	part("The branch's changes against the default branch", "diffstat", bound(fixText(stat), maxFixStat*share/100), "pitwall found none. Check with git.")
	b.WriteString("\nRejected approaches, which earlier rounds or the reviewer ruled out. Don't try them again:\n" + rejectedLines(f.rejected, max(maxFixRejected*share/100, 2*maxRejection)))
	b.WriteString("\nWhat to do:\nFix the findings in the review. If you reject a finding, say which one you reject and why instead of changing the code for it. Run the checks the task asks for. ")
	switch {
	case push:
		b.WriteString("Then commit and push, unless the task says not to push. If the branch has an open pull request, the push updates it: don't open a second one.")
	case f.lane.Local:
		b.WriteString("Commit on the branch, and don't push or open a pull request: this task is local-only.")
	default:
		b.WriteString("Commit on the branch, and don't push or open a pull request: a later stage does.")
	}
	return b.String()
}

// rejectedLines is list, a line each, without the oldest past limit bytes.
func rejectedLines(list []string, limit int) string {
	if len(list) == 0 {
		return "None so far.\n"
	}
	size, from := 0, len(list)
	for from > 0 && size+len(list[from-1])+3 <= limit {
		from--
		size += len(list[from]) + 3
	}
	var b strings.Builder
	if from > 0 {
		fmt.Fprintf(&b, "[pitwall cut the %d oldest]\n", from)
	}
	for _, r := range list[from:] {
		b.WriteString("- " + r + "\n")
	}
	return b.String()
}

// addRejected is old and then more's new entries, each on one line.
func addRejected(old, more []string) []string {
	out := slices.Clone(old)
	for _, r := range more {
		r = strings.Join(strings.Fields(bound(logs.Redact(fixText(r)), maxRejection)), " ")
		if r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// fixText is s as an argument can carry it: valid UTF-8 and no NUL.
func fixText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", ""))
}

// bound is s cut to n bytes, with a mark that says how much is missing.
func bound(s string, n int) string {
	if len(s) <= n {
		return s
	}
	head := strings.ToValidUTF8(s[:n], "")
	return fmt.Sprintf("%s\n[pitwall cut the last %d of %d bytes]", head, len(s)-len(head), len(s))
}

// originalTask is what w's first agent was asked: as kept once an agent was
// replaced, else from the command of pane was, "" when neither has it.
// Callers hold d.mu.
func (d *Daemon) originalTask(w model.Workspace, was model.Pane, contract string) string {
	out := d.fleetOutcome(w)
	// why: past the first attempt with no kept task, was ran a hand-over brief.
	if out.Task != "" || len(out.Drivers) > 1 || len(was.Cmd) < 2 {
		return out.Task
	}
	task := was.Cmd[len(was.Cmd)-1]
	if !strings.ContainsAny(task, " \n") {
		return "" // a flag or its value
	}
	task = fleet.WithoutNotes(strings.TrimPrefix(task, contract))
	if w.Lane.Agent == "" { // a lane's brief has the line at its end, a role's before the task
		task = strings.TrimSuffix(task, "\n\n"+control.LocalLine)
	}
	for _, line := range []string{stageMiddleLine, stageLastLine, control.LocalLine} {
		if _, after, ok := strings.Cut(task, line); ok {
			task = after
			break
		}
	}
	if handOverBrief(strings.TrimSpace(task)) {
		return ""
	}
	return bound(logs.Redact(fixText(task)), maxFixTask)
}

// keptReply is the last reply kept of pane, open or closed, as pitwall read
// prints it. Callers hold d.mu.
func (d *Daemon) keptReply(pane string) string {
	if r, ok := d.replies[pane]; ok {
		return r
	}
	for _, replies := range d.workerReplies {
		if r, ok := replies[pane]; ok {
			return r
		}
	}
	return ""
}

// storedReply is the last message of p's stored Claude Code or Codex
// session, from the account the pane ran under, "" for none.
func storedReply(p model.Pane) string {
	if !validChatID(p.SessionID) {
		return ""
	}
	var files []string
	switch p.Provider {
	case model.ProviderClaude:
		files, _ = filepath.Glob(filepath.Join(claude.ConfigDir(p.Env, p.Cwd), "projects", "*", p.SessionID+".jsonl"))
	case model.ProviderCodex:
		files = []string{codexRollout(p)}
	}
	for _, path := range files {
		if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxTranscript {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		snap, err := reduceCapped(p.SessionID, p.Provider, data, maxTranscript)
		if err != nil {
			continue
		}
		for _, it := range slices.Backward(snap.Content) {
			if text := fixText(it.Text); it.Kind == session.KindAssistantText && text != "" {
				return logs.Redact(text)
			}
		}
	}
	return ""
}
