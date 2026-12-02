package daemon

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// Status for panes no hook reports on, read on the liveness poll: an agent
// started without hooks gets its state from its screen, and a shell running
// a command, or a pane opened with one, gets terminal-running with the
// command's name.

// Process reads behind detection; tests replace them. Only stat, comm, the
// exe link and the children lists are read, plus, for an interpreter such as
// node in the pane's foreground group, the start of its argv, which only
// agent.Script sees: arguments and the environment carry secrets.
var (
	sessionOf = procSession
	identify  = procIdentify
	commOf    = readComm
)

// shellComm is the comm of the shell a pane without a command starts. A
// session leader with another comm exec'd something else.
var shellComm = pathComm(pane.Shell())

// shells are the programs a pane's command may name and still be a shell,
// which at its prompt is no terminal command.
var shells = []string{"sh", "bash", "zsh", "fish", "dash", "ksh", "mksh", "tcsh", "csh", "nu", "elvish", "xonsh"}

// pathComm is the comm the kernel gives a program exec'd from path: its base,
// cut to 15 bytes.
func pathComm(path string) string {
	b := filepath.Base(path)
	return b[:min(len(b), 15)]
}

// paneShell is the comm of the shell a pane runs, or "" when its command is
// no shell.
func paneShell(cmd []string) string {
	if len(cmd) == 0 {
		return shellComm
	}
	if c := pathComm(cmd[0]); c == shellComm || slices.Contains(shells, c) {
		return c
	}
	return ""
}

// detected is what the poll keeps per pane. Guarded by d.mu.
type detected struct {
	sid   int       // the pane's session id, which is the pid of its first process
	cells []vt.Cell // the agent's screen at the last poll, to see it still
	// agent is the foreground agent that hooks could report on, since when
	// it was seen starting (zero when it already ran at the first poll),
	// and turns the polls in a row its screen showed a turn without a hook.
	agent model.Provider
	since time.Time
	turns int
	// popup is set while the screen of the agent in foreground group
	// popupFg shows a popup, and before is the activity it replaced, nil
	// for none.
	popup   bool
	popupFg int
	before  *model.Activity
}

// look is one pane's poll, read under d.mu and run outside it.
type look struct {
	id        string
	p         Pane
	shell     string // the comm of the shell the pane runs, or "" for a command
	hooked    bool   // a hook has reported from the pane: hooks own its agent
	hookFg    int    // the foreground group of the last hook
	reportSeq uint64 // the report seen before reading the foreground
	reported  bool
	sid       int
}

// detect polls every live pane. A pane whose foreground is its own shell
// costs one TIOCGPGRP ioctl, a comm read and a cwd readlink; any other foreground adds an exe
// read, and a detected agent without hooks adds a screen snapshot.
func (d *Daemon) detect(ctx context.Context) {
	d.mu.Lock()
	d.dropEndedPrograms()
	var looks []look
	for _, sp := range d.st.Panes {
		p := d.panes[sp.ID]
		if _, ok := p.(foregrounder); !ok || sp.Exited {
			continue
		}
		l := look{id: sp.ID, p: p, shell: paneShell(sp.Cmd), hooked: !d.live.hookAt[sp.ID].IsZero(), hookFg: d.live.fg[sp.ID]}
		l.reported, l.reportSeq = model.ReportedName(sp.Provider) != "", d.live.hookSeq[sp.ID]
		if det := d.live.det[sp.ID]; det != nil {
			l.sid = det.sid
		}
		looks = append(looks, l)
	}
	d.mu.Unlock()
	for _, l := range looks {
		d.lookAt(ctx, l)
	}
}

func (d *Daemon) lookAt(ctx context.Context, l look) {
	fg := l.p.(foregrounder).Foreground()
	if fg <= 0 {
		d.followCwd(ctx, l)
		return
	}
	if l.sid == 0 {
		l.sid = sessionOf(fg) // every process on the terminal shares it
	}
	own := fg == l.sid
	var prov model.Provider
	var comm string
	var g vt.Grid
	var trace agent.ScreenTrace
	var screen model.AgentState // an agent's state read from its screen, without hooks
	idleShell := own && l.shell != "" && commOf(fg) == l.shell
	if l.reported && !idleShell {
		return // a tool can take the foreground while the agent still runs
	}
	switch {
	case idleShell: // the shell at its prompt, not exec'd into something else
	case l.hooked && fg == l.hookFg:
		return // the hooked agent: hooks own it
	default:
		prov, comm = identify(fg)
		if prov != "" && !l.hooked {
			g = l.p.Snapshot()
			trace = agent.ExplainScreen(prov, g)
			screen = trace.State
		}
	}
	var cwd string
	if own && l.shell != "" && prov == "" {
		cwd = l.p.Cwd() // the shell's directory names its tab
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if hooked := !d.live.hookAt[l.id].IsZero(); d.closing || d.panes[l.id] != l.p || hooked != l.hooked {
		return // closed, or a hook came during the read
	}
	if l.reported {
		if d.live.hookSeq[l.id] != l.reportSeq {
			return // a report arrived after the idle shell was read
		}
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == l.id }); i >= 0 {
			d.clearReported(&d.st.Panes[i])
		}
		l.hooked = false
	}
	if d.live.det == nil {
		d.live.det = map[string]*detected{}
	}
	det := d.live.det[l.id]
	fresh := det == nil
	if fresh {
		det = &detected{}
		d.live.det[l.id] = det
	}
	det.sid = l.sid
	if det.popup && det.popupFg != fg {
		det.popup, det.before = false, nil // its agent left the foreground
	}
	d.noteHooks(l.id, det, prov, screen, l.hooked, fresh)
	var prev model.AgentState
	if i := d.activityIndex(l.id); i >= 0 {
		a := d.st.Activities[i]
		if l.hooked && a.Provider != model.ProviderTerminal {
			return // a hook's activity, which only hooks and the exit check end
		}
		prev = a.State
	}
	d.setProvider(l.id, prov) // the foreground's agent, idle or busy; "" for a shell or a command
	switch {
	case prov != "" && l.hooked:
		// Another agent took the foreground after this poll's exit check:
		// never a terminal command, and the next poll reads its screen.
		d.setActivity(ctx, l.id, "", "", "")
		d.recordExplanation(l.id, prov, "", "hook-process-changed", agent.ScreenTrace{})
	case prov != "":
		s := screen
		rule := trace.Rule
		if popup := rule == agent.PopupRule; popup != det.popup {
			det.popup = popup
			switch {
			case popup:
				det.popupFg, det.before = fg, nil
				if i := d.activityIndex(l.id); i >= 0 {
					a := d.st.Activities[i]
					det.before = &a
				}
			case s == "" && (det.before == nil || idleState(det.before.State)):
				// The popup closed over the idle prompt it covered.
				det.cells = g.Cells
				d.restoreActivity(l.id, det.before)
				d.recordExplanation(l.id, prov, "", "screen-popup-closed", trace)
				return
			case det.before != nil:
				prev = det.before.State
			}
		}
		if s == "" && prev == model.StateWorking && !slices.Equal(det.cells, g.Cells) {
			rule = "screen-moving"
			s = model.StateWorking // a reply streaming with the spinner hidden
		} else if s == "" && (prev == model.StateWorking || prev == model.StateCompleted) {
			rule = "screen-still"
			s = model.StateCompleted
		}
		det.cells = g.Cells
		d.setActivity(ctx, l.id, prov, s, agent.ScreenDetail(prov, s, g))
		d.recordExplanation(l.id, prov, s, rule, trace)
	case !own || l.shell == "": // a job, or the command the pane was opened with
		det.cells = nil
		d.setActivity(ctx, l.id, model.ProviderTerminal, model.StateTerminalRunning, comm)
		d.recordExplanation(l.id, model.ProviderTerminal, model.StateTerminalRunning, "terminal-process", agent.ScreenTrace{})
	default:
		det.cells = nil
		d.setActivity(ctx, l.id, "", "", "")
		d.recordExplanation(l.id, "", "", "shell-prompt", agent.ScreenTrace{})
		if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == l.id }); i >= 0 && cwd != "" && d.st.Panes[i].Cwd != cwd {
			d.st.Panes[i].Cwd = cwd
			d.changed()
			go d.refreshStats(ctx, d.st.Panes[i].WorkspaceID) // a cd can change the repo
		}
	}
}

// noteHooks sets Pane.HooksMissing from one poll: the foreground runs an
// agent pitwall has hooks for, prov, and no hook came from
// it while its screen showed a turn for three polls, or, for an agent
// whose hooks report its start, for hookGrace after it was seen starting.
// An agent already running when the daemon started may have reported to
// the daemon before, so time alone never flags it. Callers hold d.mu.
func (d *Daemon) noteHooks(id string, det *detected, prov model.Provider, screen model.AgentState, hooked, fresh bool) {
	kind := prov
	if !agent.HooksFor(kind) {
		kind = ""
	}
	if kind != det.agent {
		det.agent, det.since, det.turns = kind, time.Time{}, 0
		if kind != "" && !fresh {
			det.since = time.Now()
		}
	}
	if screen != "" {
		det.turns++
	} else {
		det.turns = 0
	}
	// why: Codex sends no hook until its first prompt, and Cursor's CLI is not documented to send its sessionStart, so only a turn shows their hooks are missing.
	startHook := kind != "" && kind != model.ProviderCodex && kind != model.ProviderCursor && !det.since.IsZero() && time.Since(det.since) >= hookGrace
	d.setHooksMissing(id, !hooked && kind != "" && (det.turns >= 3 || startHook))
}

// setHooksMissing sets Pane.HooksMissing, pushing state only on a change.
// Callers hold d.mu.
func (d *Daemon) setHooksMissing(id string, missing bool) {
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 && d.st.Panes[i].HooksMissing != missing {
		d.st.Panes[i].HooksMissing = missing
		d.changed()
	}
}

// setProvider records which agent runs in a pane's foreground now, ""
// for none, pushing state only on a change. A transcript belongs to the
// agent whose hook named it: the next agent's pane chat waits for its own
// hook, never showing the last one's session. Callers hold d.mu.
func (d *Daemon) setProvider(id string, prov model.Provider) {
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 && d.st.Panes[i].Provider != prov {
		d.st.Panes[i].Provider, d.st.Panes[i].Transcript = prov, ""
		delete(d.phoneSettings, id)
		delete(d.statuslines, id)
		d.changed()
	}
}

// setActivity makes a pane's activity the given one, or drops it when state is
// "". An agent's provider is also recorded on the pane. Callers hold d.mu.
func (d *Daemon) setActivity(ctx context.Context, id string, prov model.Provider, state model.AgentState, detail string) {
	if state == "" {
		d.dropActivity(id)
		return
	}
	pi := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id })
	if pi < 0 {
		return
	}
	p := &d.st.Panes[pi]
	delete(d.live.background, id)
	now := time.Now()
	next := model.Activity{PaneID: id, WorkspaceID: p.WorkspaceID, Provider: prov, State: state, Detail: detail, UpdatedAt: now}
	i := d.activityIndex(id)
	var prevState model.AgentState
	if i >= 0 {
		prevState = d.st.Activities[i].State
	}
	switch {
	case i < 0:
		d.st.Activities = append(d.st.Activities, next)
	case d.st.Activities[i].Provider == prov && d.st.Activities[i].State == state && d.st.Activities[i].Detail == detail && !d.st.Activities[i].Background:
		return
	default:
		if d.st.Activities[i].Provider == prov {
			next.SessionID = d.st.Activities[i].SessionID
		}
		d.st.Activities[i] = next
	}
	d.noteWorkState(id, prevState, state, now)
	if (prevState == model.StateWorking || waits(prevState)) && (state == model.StateCompleted || state == model.StateError) {
		d.noteNonHookEnd(id, now)
	}
	if prov != model.ProviderTerminal {
		p.Provider = prov
		if w := d.workspace(p.WorkspaceID); w != nil {
			w.UpdatedAt = now
		}
		if state == model.StateCompleted {
			go d.refreshStats(ctx, p.WorkspaceID)
		}
	}
	if (state == model.StateCompleted || state == model.StateError) && len(d.mail.queue[id]) > 0 {
		d.wake(id, 0)
	}
	d.changed()
}

// groupWalk bounds the processes read behind a foreground leader that is no
// agent. A wrapper has one child; the bound keeps a build's tree from being
// read every second.
const groupWalk = 16
