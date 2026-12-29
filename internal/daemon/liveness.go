package daemon

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// timing is a duration tests shorten while an earlier test's timers may
// still read it, so it is read and set atomically.
type timing struct{ v atomic.Int64 }

func newTiming(d time.Duration) *timing {
	t := &timing{}
	t.v.Store(int64(d))
	return t
}

func (t *timing) get() time.Duration { return time.Duration(t.v.Load()) }

// set makes it d and returns what it was.
func (t *timing) set(d time.Duration) time.Duration { return time.Duration(t.v.Swap(int64(d))) }

// Liveness timings; tests shorten them.
var (
	// livePoll is how often every pane gets its foreground process group
	// read, for the exit check here and for detect.
	livePoll = newTiming(time.Second)
	// settleDelay is how long after a key the screen is judged, and stillFor
	// how long before that the first of the two compared snapshots is taken.
	settleDelay = newTiming(1500 * time.Millisecond)
	stillFor    = newTiming(500 * time.Millisecond)
	// hookGrace is how long an agent whose hooks report its start may run
	// without one before its pane shows that hooks are missing.
	hookGrace = 20 * time.Second
)

// askedCommand is a command a hook asked to run and the UpdatedAt of the
// activity it belongs to: any other activity of the pane knows no command.
type askedCommand struct {
	command string
	at      time.Time
}

// liveness is what the daemon keeps to catch an activity no hook will end:
// a Claude turn the user interrupted and an agent that died. Guarded by d.mu.
type liveness struct {
	explanations map[string]proto.AgentExplanation
	lastHook     map[string]proto.AgentHook
	hookAt       map[string]time.Time // pane: when its agent last sent a hook
	fg           map[string]int       // pane: its foreground process group at that hook
	hookSeq      map[string]uint64    // pane: reports received, independent of clock precision
	background   map[string]bool      // a Stop hook reports background work until the next turn
	// asked is, per pane, the command its pending approval's hook reported, to
	// compare with the screen before answering. It stays here, unredacted: the
	// activity goes to every client and to disk.
	asked map[string]askedCommand
	// started marks a pane whose agent sends SessionStart (pitwall's hooks
	// since alpha.14), fresh one whose agent process started and has not
	// reported a permission mode yet, and resumeSeen a pane NewWith resumed
	// whose agent has sent its resume SessionStart; see Daemon.agentMode.
	started, fresh, resumeSeen map[string]bool
	det                        map[string]*detected // pane: what detect saw at its last poll
	// piRuntime is, per pane, the extension nonce of pi's latest
	// session_start (see agent.PiRuntime).
	piRuntime map[string]string
	// piRetired is, per pane, the nonces of pi runtimes that sent their
	// session_shutdown; their later reports are dropped.
	piRetired map[string]map[string]bool
	// tuiKeyAt is when the user last sent real keyboard input into the pane's
	// TUI (never daemon typing or focus reports), workStart is when the pane
	// entered StateWorking, and screenWait tracks forms seen while working.
	tuiKeyAt   map[string]time.Time
	workStart  map[string]time.Time
	screenWait map[string]*screenWait
	// scrapes is, per pane checkWaiting reads, its last read of the screen.
	scrapes map[string]scrape
	// popups is, per pane, the popup checkForms last read its buttons from.
	popups map[string]popupSeen
	// formReads is, per pane, checkForms' last read of its screen.
	formReads map[string]formRead
	// inputGen counts the keys queued to each pane, and inputAt is when the
	// last went in: a popup press checks no other key got between its reads.
	inputGen map[string]uint64
	inputAt  map[string]time.Time
	// enterAt is when the last Enter went to each pane (startedSession).
	enterAt map[string]time.Time
	// endedAt is when a non-hook transition (screen detection, settle, OSC 7501,
	// or quiet recovery) last ended a working or waiting stretch on the pane.
	endedAt map[string]time.Time
}

// foregrounder is the optional Pane method behind the exit check;
// *pane.Pane has it.
type foregrounder interface{ Foreground() int }

// sawHook records a hook event from a pane's agent. The terminal's
// foreground group at that moment is the agent's job: Claude Code was
// measured keeping it through its own tool runs. Callers hold d.mu.
func (d *Daemon) sawHook(id string) {
	if d.live.hookAt == nil {
		d.live.hookAt, d.live.fg = map[string]time.Time{}, map[string]int{}
	}
	d.live.hookAt[id] = time.Now()
	if d.live.hookSeq == nil {
		d.live.hookSeq = map[string]uint64{}
	}
	d.live.hookSeq[id]++
	d.setHooksMissing(id, false)
	if f, ok := d.panes[id].(foregrounder); ok {
		if pg := f.Foreground(); pg > 0 {
			d.live.fg[id] = pg
		}
	}
}

// noteInput starts a settle check when a key may have ended the turn without
// a hook: Esc or Ctrl+C while working, or any key while the agent waits on a
// form (approve, deny, answer). Claude Code fires no hook for an interrupt or
// a denied permission.
func (d *Daemon) noteInput(id string, b []byte) {
	d.mu.Lock()
	if len(b) > 0 && !focusReport(b) {
		d.touchWorker(id)
	}
	i := d.activityIndex(id)
	reported := i >= 0 && model.ReportedName(d.st.Activities[i].Provider) != ""
	var s model.AgentState
	if i >= 0 {
		s = d.st.Activities[i].State
	}
	if !focusReport(b) {
		d.programInput(id)
	}
	d.mu.Unlock()
	if reported {
		return // only reports change a self-reported agent's state
	}
	switch {
	case s == model.StateWorking && isInterrupt(b):
	case s == model.StatePendingApproval, s == model.StateAwaitingInput, s == model.StatePlanReady:
	default:
		return
	}
	go d.settle(id, time.Now())
}

// settle judges the screen settleDelay after a key at `at`, unless a hook
// arrived since, which always wins. A form still on screen keeps the state. A
// spinner, or a screen that changed in the last stillFor, means a turn runs:
// the state becomes working (an approved tool can run for minutes before its
// PostToolUse). A still screen with neither means the turn ended, and the
// activity goes, which is the agent idle at its prompt.
func (d *Daemon) settle(id string, at time.Time) {
	p, err := d.pane(id)
	if err != nil {
		return
	}
	time.Sleep(settleDelay.get() - stillFor.get())
	before := p.Snapshot()
	time.Sleep(stillFor.get())
	g := p.Snapshot()

	d.mu.Lock()
	defer d.mu.Unlock()
	i := d.activityIndex(id)
	if d.closing || d.panes[id] != p || d.live.hookAt[id].After(at) || i < 0 {
		return
	}
	// why: a popup's own watcher puts back the state it covered, which no key ends.
	if a := d.st.Activities[i]; a.State != model.StateWorking && !waits(a.State) || popupOwned(d.live.screenWait[id], a) {
		return
	}
	prov := d.st.Activities[i].Provider
	trace := agent.ExplainScreen(prov, g)
	switch agent.ReadScreenOf(prov, g) {
	case agent.ScreenForm:
		return
	case agent.ScreenNone:
		if slices.Equal(before.Cells, g.Cells) {
			provider := d.st.Activities[i].Provider
			d.dropActivity(id)
			d.recordExplanation(id, provider, "", "settle-still", trace)
			return
		}
	}
	d.recordExplanation(id, d.st.Activities[i].Provider, model.StateWorking, "settle-working", trace)
	delete(d.live.background, id)
	delete(d.live.screenWait, id)
	if a := &d.st.Activities[i]; a.State != model.StateWorking || a.Background {
		prev := a.State
		now := time.Now()
		a.Background = false
		a.ReportStatus = ""
		a.State, a.Detail, a.UpdatedAt = model.StateWorking, "", now
		d.noteWorkState(id, prev, model.StateWorking, now)
		d.changed()
	}
}

// isInterrupt reports whether input is a bare Esc or Ctrl+C press, in legacy
// or kitty keyboard encoding (Claude Code and Codex push kitty flags).
func isInterrupt(b []byte) bool {
	switch string(b) {
	case "\x1b", "\x03", "\x1b[27u", "\x1b[27;1u", "\x1b[27;1:1u", "\x1b[99;5u", "\x1b[99;5:1u":
		return true
	}
	return false
}

// livenessLoop drops the activity of a pane whose foreground group is no
// longer the one its agent's hooks came from: the agent exited to the shell,
// crashed, was killed or was suspended. SessionEnd covers only clean exits.
// Every portPoll it also probes the tabs' port blocks.
func (d *Daemon) livenessLoop(ctx context.Context) {
	t := time.NewTicker(livePoll.get())
	defer t.Stop()
	var portsAt, uploadsAt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		d.checkQueue(time.Now())
		d.checkForeground()
		d.detect(ctx)
		d.checkWaiting(ctx)
		d.checkLimits()
		d.checkQuiet()
		d.checkWaking()
		d.checkDoneWorkers(time.Now())
		d.checkPark(time.Now())
		d.checkForms()
		d.checkRemoteControl()
		if now := time.Now(); now.Sub(uploadsAt) >= time.Minute {
			d.sweepUploads(now)
			d.sweepSecrets(now)
			uploadsAt = now
		}
		if time.Since(portsAt) >= portPoll {
			portsAt = time.Now()
			d.checkPorts()
			d.checkServers()
		}
	}
}

func (d *Daemon) checkForeground() {
	type probe struct {
		id   string
		p    Pane
		f    foregrounder
		want int
	}
	var probes []probe
	d.mu.Lock()
	for id := range d.live.hookAt {
		if d.panes[id] == nil {
			delete(d.live.fg, id)
			delete(d.live.hookAt, id)
			delete(d.live.hookSeq, id)
			delete(d.live.background, id)
		}
	}
	for id := range d.live.explanations {
		if d.panes[id] == nil {
			delete(d.live.explanations, id)
			delete(d.live.lastHook, id)
			delete(d.live.asked, id)
		}
	}
	for id := range d.live.det {
		if d.panes[id] == nil {
			delete(d.live.det, id)
		}
	}
	for id := range d.live.piRuntime {
		if d.panes[id] == nil {
			delete(d.live.piRuntime, id)
		}
	}
	for id := range d.live.piRetired {
		if d.panes[id] == nil {
			delete(d.live.piRetired, id)
		}
	}
	for id := range d.live.tuiKeyAt {
		if d.panes[id] == nil {
			delete(d.live.tuiKeyAt, id)
		}
	}
	for id := range d.live.workStart {
		if d.panes[id] == nil {
			delete(d.live.workStart, id)
		}
	}
	for id := range d.live.screenWait {
		if d.panes[id] == nil {
			delete(d.live.screenWait, id)
		}
	}
	for id := range d.live.endedAt {
		if d.panes[id] == nil {
			delete(d.live.endedAt, id)
		}
	}
	// Hooks own a pane only while their agent's group is in the foreground.
	// Once it leaves, an agent started later without hooks is detect's.
	for id, want := range d.live.fg {
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 && model.ReportedName(d.st.Panes[i].Provider) != "" {
			continue // detect releases self-reports only at an idle shell
		}
		p := d.panes[id]
		if p == nil {
			continue
		}
		select {
		case <-p.Done():
			continue // why: the process ended; exited decides what its activity does
		default:
		}
		if f, ok := p.(foregrounder); ok {
			probes = append(probes, probe{id: id, p: p, f: f, want: want})
		}
	}
	d.mu.Unlock()

	var left []probe
	for _, pr := range probes {
		if pr.f.Foreground() != pr.want {
			left = append(left, pr)
		}
	}
	if len(left) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, pr := range left {
		if d.panes[pr.id] != pr.p || d.live.fg[pr.id] != pr.want {
			continue
		}
		select {
		case <-pr.p.Done():
			continue
		default:
		}
		delete(d.live.fg, pr.id)
		delete(d.live.hookAt, pr.id)
		d.dropActivity(pr.id)
		delete(d.live.background, pr.id)
		d.setProvider(pr.id, "") // detect names the next agent, if one took over
		d.recordExplanation(pr.id, "", "", "hook-process-left", agent.ScreenTrace{})
	}
}

// activityIndex is the index of a pane's activity, or -1. Callers hold d.mu.
func (d *Daemon) activityIndex(id string) int {
	return slices.IndexFunc(d.st.Activities, func(a model.Activity) bool { return a.PaneID == id })
}

// dropActivity removes a pane's activity, if any. Callers hold d.mu.
func (d *Daemon) dropActivity(id string) {
	if d.frozen {
		return
	}
	delete(d.live.asked, id)
	delete(d.live.background, id)
	delete(d.live.workStart, id)
	delete(d.live.screenWait, id)
	if i := d.activityIndex(id); i >= 0 {
		prev := d.st.Activities[i].State
		d.st.Activities = slices.Delete(d.st.Activities, i, i+1)
		if prev == model.StateWorking || waits(prev) {
			d.noteNonHookEnd(id, time.Now())
		}
		if len(d.mail.queue[id]) > 0 {
			d.wake(id, 0)
		}
		d.changed()
	}
}

// noteNonHookEnd records that a non-hook state change ended an active or
// waiting turn on pane id so queued sends do not stall for sendStart.
// Callers hold d.mu.
func (d *Daemon) noteNonHookEnd(id string, at time.Time) {
	if d.live.endedAt == nil {
		d.live.endedAt = map[string]time.Time{}
	}
	if at.After(d.live.endedAt[id]) {
		d.live.endedAt[id] = at
	}
}

// agentMode tracks which agent process a hook comes from, for the
// permission mode a resume starts with, and reports whether p.AgentMode
// must stay as it is. An agent that reported bypassPermissions was started
// with bypass allowed (cdang); it keeps bypass across shift+tab, /clear and
// compaction for as long as it runs, so a resume starts it the same way.
// SessionStart tells processes apart: "startup" or "resume" is a new
// process, which counts only once it reports its own mode, and "startup"
// is a new session that never ran with bypass. A resumed session keeps its
// saved mode only in the process pitwall started for it with that mode
// (store.RestoreCmd); any other resume, typed by the user or an in-process
// /resume, starts with no mode until it reports one. Without SessionStart
// hooks (older installs, Codex) the mode follows every report. Callers hold
// d.mu.
func (d *Daemon) agentMode(p *model.Pane, payload []byte) (keep bool) {
	if d.live.started == nil {
		d.live.started, d.live.fresh, d.live.resumeSeen = map[string]bool{}, map[string]bool{}, map[string]bool{}
	}
	if started, resumed := agent.NewProcess(payload); started || resumed {
		d.live.started[p.ID], d.live.fresh[p.ID] = true, true
		// Only pitwall's own relaunch, once, and only if the saved mode went
		// into its command: a saved command's own --permission-mode wins
		// over AgentMode in RestoreCmd.
		_, own := d.resumed[p.ID]
		own = own && resumed && !d.live.resumeSeen[p.ID] && d.modeInRestore(*p)
		if resumed {
			d.live.resumeSeen[p.ID] = true
		}
		switch {
		case agent.PermissionMode(payload) != "":
			return false // the process reports its own mode in this hook
		case own:
			return true
		}
		p.AgentMode = "" // a new process has no mode until it reports one
		return false
	}
	if agent.PiEvent(payload) == "" && sessionEnd(payload) {
		// The process is gone: the next one starts over, and pitwall's own
		// relaunch, if this was it, is used up.
		delete(d.live.started, p.ID)
		d.live.resumeSeen[p.ID] = true
		return false
	}
	// Only Claude sends SessionStart; another agent in the pane reports its
	// own mode.
	return p.Provider == model.ProviderClaude && d.live.started[p.ID] && !d.live.fresh[p.ID] && p.AgentMode == "bypassPermissions"
}

// modeInRestore reports whether p's resume command carries p.AgentMode:
// it differs from the one RestoreCmd builds without a mode.
func (d *Daemon) modeInRestore(p model.Pane) bool {
	bare := p
	bare.AgentMode = ""
	return !slices.Equal(d.o.RestoreCmd(p), d.o.RestoreCmd(bare))
}

// sessionEnd reports whether a hook is Claude's or Codex's SessionEnd.
func sessionEnd(payload []byte) bool {
	var p struct {
		Event string `json:"hook_event_name"`
	}
	return json.Unmarshal(payload, &p) == nil && p.Event == "SessionEnd"
}
