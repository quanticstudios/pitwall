// Package model holds the types every other package shares. It imports only
// the standard library and internal/layout.
package model

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

type ProjectKind string

const (
	ProjectGit    ProjectKind = "git"
	ProjectFolder ProjectKind = "folder"
	ProjectGroup  ProjectKind = "group" // made by grouping tabs; no Root
)

// Project is a group of tabs within one Session. Tabs start ungrouped; a
// group is made after the fact from tabs the user picks. Git and folder
// projects also carry a Root, which new-worktree actions use.
type Project struct {
	ID        string
	SessionID string // the Session it belongs to
	Name      string
	Root      string // repo root or folder path; "" for a group
	Kind      ProjectKind
	Color     string // aide color id: "neutral", "red", "blue", ...
	Icon      string // aide lucide icon name ("folder", "code", ...); "" means "folder"
}

// Tab is the split tree of panes a Workspace shows. A workspace has exactly
// one: the user sees the workspace as a tab.
type Tab struct {
	ID string
	// Name is unused: the session's Name is the tab's name. Older state
	// files carried one per tab, which the store moves onto the session.
	Name string
	// Title is what the tab shows; the daemon keeps it current and it is
	// never empty. Highest first: the session's Name when NameSet; the
	// cleaned OSC title of an agent pane unless generic; the first prompt of
	// an agent pane (Pane.Prompt); a non-generic OSC title of a pane running
	// a command; that command's name; the live directory of the first pane
	// ("~" for home, else its base name). Generic means empty, "~", "claude",
	// "claude code", "codex", "pi", "π", "omp", or (case-insensitively) the base
	// name of the session directory or repo root, or the user's login name.
	Title  string
	Layout *layout.Node
}

// Workspace is one tab of a Session: a split tree of panes started in Path.
// Name is set only when a person chose one, and is unique in its session.
type Workspace struct {
	// Automation names the [[automations]] entry that started this tab as
	// its worker, "" for other tabs. Its events start no automations.
	Automation string `json:",omitempty"`
	Profile    string // account profile name, "" for the default environment
	ID         string
	SessionID  string // the Session that owns this tab
	ProjectID  string // "" while the session is ungrouped
	Name       string
	// NameSet is true when the user or the CLI chose Name (NewSession.Name,
	// RenameWorkspace, RenameTab, NewWorkspace.Name) and false when pitwall
	// generated it.
	NameSet bool
	// Label is the title of the session's tab (see Tab.Title), so it follows
	// the work and is never empty. A GUI shows Label first and keeps a
	// generated Name as the quiet secondary the CLI addresses.
	Label     string
	Branch    string    // git branch of Path, "" outside a repo
	Path      string    // directory the session started in
	FleetMeta FleetMeta `json:",omitzero"`
	// WorktreeRoot is the repo root when pitwall created Path as a git
	// worktree for this session. Only then does deleting the session remove
	// the directory.
	WorktreeRoot string
	// TaskRun records a disposable task's pane and starting commit until cleanup decides to keep or remove it.
	TaskRun *TaskRun `json:",omitempty"`
	// Ports is the block of TCP ports the daemon reserved for the worktree
	// at Path, set only with WorktreeRoot. Its panes get it as PORT,
	// PITWALL_PORT_BASE and PITWALL_PORTS; no other tab has the block while
	// this one exists.
	Ports PortBlock
	// RepoRoot is the git toplevel of Path, or Path outside a repo. Group by
	// folder uses it.
	RepoRoot string
	// RepoCommonDir identifies the Git repository shared by its worktrees.
	RepoCommonDir string `json:",omitempty"`
	// Origin is the listener the request that made the tab came in on:
	// OriginLocal, OriginWeb or OriginPhone, "" for one the daemon made by
	// itself or before origins were kept. The daemon sets it, never a
	// client (docs/designs/eng-3894/README.md, B2).
	Origin string `json:",omitempty"`
	// Trust is the repo top a web client may act in through this tab: set
	// for a local tab whose folder is a repo top, and for a worktree the
	// daemon made in a repo another tab is trusted for. nil for none.
	Trust *pinned.Repo `json:",omitempty"`
	// TrustLost is why the daemon dropped Trust at a start, "" if it did
	// not. Only the tab menu's Allow web access restores it.
	TrustLost string `json:",omitempty"`
	Detached  bool   // running but hidden from the sidebar until attached
	// Pinned keeps the tab from closing: the daemon refuses CloseTab and
	// KillSession for it, and an automatic archive skips it, until it is
	// unpinned.
	Pinned bool
	// Settled is when the tab moved to the inbox's Settled section: by
	// hand, after [sidebar] settle_after_days without agent activity, or
	// when its pull request merged. Zero while it is not settled. A new
	// turn or a request from its agent after that time clears it.
	Settled time.Time `json:",omitzero"`
	// AutoSettleOptOut excludes this tab from automatic settling.
	AutoSettleOptOut bool `json:",omitempty"`
	// AutoMerge is the tab's Merge when green switch.
	AutoMerge AutoMerge `json:",omitzero"`
	// SnoozedUntil hides the tab in the inbox's Snoozed section until that
	// time; SnoozedAt is when it was snoozed. An approval, question, plan
	// or failure from its agent after SnoozedAt clears both. Zero for none.
	SnoozedUntil time.Time `json:",omitzero"`
	SnoozedAt    time.Time `json:",omitzero"`
	// FocusedAt is when a window last showed one of the tab's panes or its
	// chat focused (proto.SeePane). The agent switcher lists tabs by it,
	// most recent first. Zero for never.
	FocusedAt time.Time `json:",omitzero"`
	// Color is the tab's color id ("red", "sky", see theme.ProjectColor),
	// "" for none.
	Color string
	// Parent is the tab whose pane opened this one with `pitwall new` or
	// `pitwall worktree new` (proto.NewSession.ParentPane), "" for a tab the
	// user opened. The sidebar hangs a tab under its parent's top ancestor.
	Parent string
	// RemoteParent marks a Parent that is a tab of another machine's
	// daemon (proto.NewSession.ParentTab): a worker started there with
	// pitwall new --host. Root then skips the group check.
	RemoteParent bool `json:",omitempty"`
	// ClientID keeps a client-chosen ID stable on reopen, so retrying the
	// original start still finds this tab and its parent's record stays valid.
	ClientID bool `json:",omitempty"`
	// Status is a line of text a script set with `pitwall status`, shown
	// under the tab's row; "" for none.
	Status string
	// Lane is the fleet lane the tab's agent started on with pitwall
	// worktree new --lane; its zero value is none.
	Lane      Lane
	UpdatedAt time.Time
	Tabs      []Tab  // exactly one; none for a project workspace before OpenPane
	ActiveTab string // the id of Tabs[0]
	// Chat is the id of the managed session this tab shows (State.Chats),
	// "" for a tab of panes. A chat tab has no Tabs and no panes.
	Chat string
	// Monitor marks a Monitor tab: it shows its daemon's machine (CPU,
	// memory, drives, network, processes) and has no Tabs and no panes.
	Monitor bool
	// Popup is the floating pane over the tab's splits that pitwall popup
	// opened, nil for none. It is not saved: a restart drops it.
	Popup *Popup `json:"-"`
	// Council is the tab's council, sitting or the last one; nil for
	// none. It is not saved: a restart drops it with its seats' panes.
	Council *Council `json:"-"`
}

// Popup is a floating pane over a tab's splits. Its pane is in
// State.Panes but in no layout, and closes when its command exits.
type Popup struct {
	Pane string
	// Width and Height are as pitwall popup took them: "80%" of the
	// tab's area, or "100" cells; "" for the default.
	Width, Height string
	Title         string // shown on its border, "" for the command's name
}

// Popup sizes when pitwall popup names none, and the smallest box a popup
// gets while its tab's area can hold it.
const (
	PopupWidth     = "80%"
	PopupHeight    = "70%"
	PopupMinWidth  = 20
	PopupMinHeight = 5
)

// Adapted from tuios (MIT): internal/session/popup.go

// ParsePopupSize reads a --width or --height: a whole number of cells, or
// with a trailing % a share of the tab's area from 1% to 100%.
func ParsePopupSize(spec string) (value int, percent bool, err error) {
	s := strings.TrimSpace(spec)
	num, percent := strings.CutSuffix(s, "%")
	value, err = strconv.Atoi(num)
	switch {
	case err != nil || value <= 0:
		return 0, false, fmt.Errorf("size %q is not a number of cells or a percentage such as 80%%", spec)
	case percent && value > 100:
		return 0, false, fmt.Errorf("size %q is more than 100%%", spec)
	}
	return value, percent, nil
}

// ResolvePopupSize is spec in cells, of extent cells: fallback when spec
// is empty or bad, cut to extent, and at least floor while extent holds it.
func ResolvePopupSize(spec, fallback string, extent, floor int) int {
	if extent <= 0 {
		return 0
	}
	value, percent, err := ParsePopupSize(spec)
	if err != nil {
		value, percent, _ = ParsePopupSize(fallback)
	}
	if percent {
		value = extent * value / 100
	}
	return max(min(value, extent), min(floor, extent), 1)
}

// PaneChat reports whether p runs Claude Code's, Codex's or Antigravity's
// TUI, which a window can show as a desktop chat (a pane chat): the daemon
// answers Chat* messages for p.ID then. Until a hook names its transcript
// the chat is empty, and it reads the transcript once one is named.
func PaneChat(p Pane) bool {
	return (p.Provider == ProviderClaude || p.Provider == ProviderCodex || p.Provider == ProviderAntigravity) && !p.Exited
}

// IsPopup reports whether pane is a tab's popup.
func (s *State) IsPopup(pane string) bool {
	return slices.ContainsFunc(s.Workspaces, func(w Workspace) bool { return w.Popup != nil && w.Popup.Pane == pane })
}

const (
	RecapPreparing = "preparing"
	RecapReady     = "ready"
)

// Chat is a managed session's summary. The daemon keeps it current; the
// transcript is fetched with proto.ChatRead, never pushed in State. The
// JSON keys are the web protocol's session list (docs/web-protocol.md).
type Chat struct {
	ID          string   `json:"id"`          // a UUID the daemon chose; also the chat's Activity.PaneID
	WorkspaceID string   `json:"workspaceId"` // the tab it owns
	Provider    Provider `json:"provider"`
	Model       string   `json:"model"` // "" means the provider's default
	Effort      string   `json:"effort"`
	Mode        string   `json:"mode"` // permission mode: default, acceptEdits, plan, bypassPermissions
	// Title is the first prompt (first line, whitespace collapsed, cut to 48
	// runes, as Pane.Prompt) until someone renames the tab.
	Title        string    `json:"title"`
	RecentPrompt string    `json:"recentPrompt,omitempty"` // first prompt, at most 500 runes
	Pinned       bool      `json:"pinned,omitempty"`       // pinned in aide's task history (ChatPin)
	State        string    `json:"state"`                  // aide's sessionState: connecting, ready, running, waiting, stopped, error
	Pending      int       `json:"pending"`                // approvals and input requests waiting on someone
	Queued       int       `json:"queued"`                 // messages waiting for the running turn to end
	QueueHeld    string    `json:"queueHeld,omitempty"`    // why they wait for the user (ChatQueue.Held)
	Turns        int       `json:"turns"`
	Seq          int64     `json:"seq"` // the seq of the chat's latest delta
	UpdatedAt    time.Time `json:"updatedAt"`
	// Terminal is the pane of the chat's tab running claude --resume while
	// the tab shows Claude's own TUI (proto.ChatTerminal), "" in the chat.
	Terminal     string `json:"terminal,omitempty"`
	HandoffRecap string `json:"-"` // preparing, ready or empty
}

// Lane is a fleet worker's lane and what pitwall did about it: at most
// one nudge past the lane's timebox, one message to the parent tab past
// twice the timebox, and one escalation on repeat red checks.
type Lane struct {
	Name  string    // small, normal or big
	Start time.Time // attempt start for clients and saves without AttemptStart
	// Nudged, Told and Escalated are set once each is done, so a daemon
	// restart does not repeat them.
	Nudged, Told, Escalated bool
	// Timebox is frozen for new attempts. A zero timebox disables their timer.
	// Nudge holds the source host's text when the worker starts remotely.
	Timebox time.Duration
	Nudge   string

	Agent                 string     `json:",omitempty"` // named agent role, such as "designer"
	Face                  *AgentFace `json:"-"`          // visual identity filled by the daemon
	Skills                []string   `json:",omitempty"` // skills loaded when the worker started
	SkillWarnings         []string   `json:",omitempty"` // missing built-in skills skipped at start
	Driver, Model, Effort string     // preset name and launch settings
	PrevDriver, PrevModel string
	RouteReason           string
	Route                 *FleetRoute   `json:",omitempty"`
	Outcome               *FleetOutcome `json:",omitempty"`
	OrigStart             time.Time     // task start, preserved across attempts
	AttemptStart          time.Time
	NudgedAt, ToldAt      time.Time
	EscalatedAt           time.Time
	Stages                []StageStep   `json:",omitempty"`
	StageIndex            int           `json:",omitempty"`
	SignOff               *StageSignOff `json:",omitempty"`
	PendingAdvance        *StageAdvance `json:",omitempty"`
	// Local is set for work that stays on its branch: each stage, respawn
	// and fix round is told to commit and not to push or open a pull request.
	Local bool `json:",omitempty"`
	// CISent is how often auto_send_failures sent this worker its failed
	// checks, over all its attempts, and CISentAt when it last did.
	CISent   int       `json:",omitempty"`
	CISentAt time.Time `json:",omitzero"`
}

// PortBlock is the TCP ports First to Last; the zero value is none.
type PortBlock struct{ First, Last int }

// String is "3010-3019", or "" for none.
func (b PortBlock) String() string {
	if b.First == 0 {
		return ""
	}
	return strconv.Itoa(b.First) + "-" + strconv.Itoa(b.Last)
}

// Env is the port environment shared by a worktree's panes and teardown.
func (b PortBlock) Env() []string {
	if b.First == 0 {
		return nil
	}
	first := strconv.Itoa(b.First)
	return []string{"PORT=" + first, "PITWALL_PORT_BASE=" + first, "PITWALL_PORTS=" + b.String()}
}

type Provider string

const (
	ProviderClaude      Provider = "claude"
	ProviderCodex       Provider = "codex"
	ProviderPi          Provider = "pi"
	ProviderOmp         Provider = "omp" // Oh My Pi, a fork of pi
	ProviderGemini      Provider = "gemini"
	ProviderOpenCode    Provider = "opencode"
	ProviderCursor      Provider = "cursor"
	ProviderAmp         Provider = "amp"
	ProviderAider       Provider = "aider"
	ProviderAntigravity Provider = "antigravity" // Google Antigravity CLI, agy
	ProviderTerminal    Provider = "terminal"
)

// Agents are the coding agents pitwall recognizes, in the order lists of
// them show.
var Agents = []Provider{ProviderClaude, ProviderCodex, ProviderPi, ProviderOmp, ProviderGemini, ProviderOpenCode, ProviderCursor, ProviderAmp, ProviderAider, ProviderAntigravity}

// ReportedName is the label of a self-reported provider, or "" for a built-in.
// Self-reports use the agent: prefix so labels cannot impersonate built-ins.
func ReportedName(p Provider) string {
	if name, ok := strings.CutPrefix(string(p), "agent:"); ok {
		return name
	}
	return ""
}

// IsAgent reports whether p is a built-in or self-reported agent.
func IsAgent(p Provider) bool { return slices.Contains(Agents, p) || ReportedName(p) != "" }

type Pane struct {
	// ScrollbackFile marks an editor pane that a restart removes with its temporary file.
	ScrollbackFile string

	ID          string
	WorkspaceID string
	Cmd         []string // argv as launched; empty means the user's shell
	Model       string   `json:",omitempty"`
	Effort      string   `json:",omitempty"`
	// Cwd is where the pane started; the daemon follows a shell at its
	// prompt into the directory it changes to, about once a second.
	Cwd            string
	Title          string // last OSC title, spinner and status glyphs stripped
	TmuxTitle      string // explicit pane title from the tmux shim, overriding OSC titles
	TmuxHoldFailed bool   // the tmux shim's remain-on-exit=failed
	Exited         bool
	ExitCode       int
	// ExitUnknown marks an Exited pane whose exit code was lost: the daemon
	// restarted while its command ran and did not run it again.
	ExitUnknown bool
	// Held panes run a command from NewSession.Cmd and stay, Exited, after
	// it ends, until closed. A restart keeps them; see daemon.NewWith.
	Held      bool
	Provider  Provider // "" until a hook reports or detection sees an agent
	SessionID string   // agent session id from hooks, used to resume
	// LimitResume keeps the limit acted on, including cancelled or consumed resumes.
	LimitResume *LimitResume `json:",omitempty"`
	// ResumeCmd is the argv a self-reported agent supplies for its exact session.
	ResumeCmd []string
	// Prompt is the first prompt of the agent session (SessionID), first
	// line only, whitespace collapsed and cut to 48 runes. A new session
	// clears it; the next prompt fills it.
	Prompt string
	// LastPromptAt is the latest prompt submission in this daemon run.
	LastPromptAt time.Time `json:"-"`
	// AgentMode is the permission mode a resume starts the agent in: the
	// mode its latest hook reported (agent.PermissionMode), except that an
	// agent that reported bypassPermissions keeps it while the same process
	// runs, so one started with bypass (cdang) resumes with it.
	AgentMode string
	// Transcript is the agent session's own file, from its latest hook:
	// Claude's transcript, Codex's rollout or pi's session. "" until a hook
	// names one. Not saved; the next hook after a restart names it again.
	Transcript string `json:"-"`
	// CacheExpires is when the prompt cache of a Claude Code session runs
	// out, from its transcript's last main-thread reply; zero when unknown
	// and for every other agent. CacheHour marks the one-hour cache.
	CacheExpires time.Time `json:",omitzero"`
	CacheHour    bool      `json:",omitempty"`
	// HooksMissing marks a pane whose agent has hooks `pitwall hooks
	// install` sets up, but none of them reported: the agent runs with a
	// turn on its screen, or has run for a while, without one. The daemon
	// fills it in; it is not saved.
	HooksMissing bool `json:"-"`
	// RemoteControl marks a pane whose agent can be driven from another
	// device: Claude Code with /remote-control on. The daemon fills it in;
	// it is not saved.
	RemoteControl bool `json:"-"`
	// Env is what the pane's command gets on top of the daemon's
	// environment: a preset's variables and the guard's. A restart starts
	// the pane with it again.
	Env []string
	// History holds compressed text and SGR colors for a restart. Live states omit it.
	History *PaneHistory `json:",omitempty"`
	// Program is what a program in the pane says it is doing, with OSC
	// 7501 or pitwall status: its most urgent report. Nil when none
	// reported or the reports ended. The daemon fills it in; it is not
	// saved.
	Program *Program `json:"-"`
}

// Program is one report of the Program Status Protocol (OSC 7501), the
// one a pane shows.
type Program struct {
	App   string // the program's own name, "" when it gave none
	State string // working, blocked, done or error
	Kind  string // what a blocked program waits for: permission, question, auth or ""
	// Progress is 0 to 100, or -1 when the program reports none.
	Progress  int
	Message   string // its title and message, joined with ": "
	UpdatedAt time.Time
}

// Activity is p as an agent's activity: blocked is awaiting input, or a
// pending approval for kind=permission; error, done and working map to
// their own states.
func (p Program) Activity() AgentState {
	switch p.State {
	case "working":
		return StateWorking
	case "blocked":
		if p.Kind == "permission" {
			return StatePendingApproval
		}
		return StateAwaitingInput
	case "done":
		return StateCompleted
	case "error":
		return StateError
	}
	return ""
}

// LimitResume identifies one usage limit and whether its continuation still waits.
type LimitResume struct {
	PaneID, SessionID string
	Provider          Provider
	Turn, Since       time.Time
	Resets            time.Time
	Message           string
	Pending           bool
	Drafting          bool
}

// ChatQueue is a chat's queue as the sidebar and the board show it: how
// many messages wait, and Held, why they wait for the user although the
// turn ended, as "Waiting for your answer" or "Paused"; "" while they
// wait only for the turn.
type ChatQueue struct {
	N    int
	Held string
}

// PaneHistory is the main screen and recent scrollback, with no terminal modes.
type PaneHistory struct {
	Cols    int
	SavedAt time.Time
	Data    []byte // gzip of UTF-8 text with SGR colors
}

type MergeStatus string

const (
	MergeUnknown   MergeStatus = ""
	MergeUpToDate  MergeStatus = "up-to-date"
	MergeClean     MergeStatus = "clean"
	MergeConflicts MergeStatus = "conflicts"
)

type BranchStats struct {
	Additions   int
	Deletions   int
	MergeStatus MergeStatus
	Ahead       int
	Behind      int
	// Base is the ref used for comparison, such as "refs/remotes/origin/main".
	Base string
	// Compare is the web page to open a pull request on, for a branch
	// with commits pushed to an origin that is not GitHub; else "".
	Compare string
	// DefaultBranch is the repo's default branch (origin/HEAD, else the
	// local default), or "" when unknown.
	DefaultBranch string
	// Pushed reports that the last observed origin branch contains local HEAD.
	Pushed bool
}

// Session is a named set of tabs and groups, like a tmux session. A window
// shows one session; every session keeps running in the daemon. A session
// ends when its last tab does.
type Session struct {
	ID   string
	Name string // unique; generated ("swift-otter") until renamed
	// Order is the sidebar order of the session's top-level items: group
	// IDs (Project.ID) and the IDs of ungrouped tabs, interleaved. A
	// group's tabs keep their relative order from State.Workspaces. Read it
	// through State.TopOrder, which repairs a stale or missing Order.
	Order  []string
	UsedAt time.Time // when a window last showed it, or when it was made
	// Windows is how many GUI windows show the session now. The daemon
	// fills it in; it is not saved.
	Windows int `json:"-"`
	// Remotes are the sessions on other hosts that windows show as part of
	// this one, a shared session. This daemon never talks to those hosts: a
	// window joins their tabs in, and Order may then name their tabs and
	// groups. A session with Remotes stays when its last tab here closes.
	Remotes []RemoteSession `json:",omitempty"`
	// Killing is set once a window killed this shared session: windows
	// send the kill to each part's host until the part is gone, then end
	// the session here.
	Killing bool `json:",omitempty"`
	// Origin is, for a part of another machine's shared session, the
	// daemon and session it was made for; zero for an ordinary session.
	Origin Origin `json:",omitzero"`
	// Workers are the tabs this session's tabs started on other machines,
	// recorded before the start, so a start the connection lost is known.
	// They outlive the part they run in, which ends with its last tab.
	Workers []RemoteWorker `json:",omitempty"`
	// FleetOwner selects one orchestrator tab in Fleet. Empty shows all.
	FleetOwner string `json:",omitempty"`
}

// RemoteWorker is a tab a session's tab started on another machine.
type RemoteWorker struct {
	ID     string // the tab's id there
	Host   string // the [[hosts]] name
	Parent string // the tab here that started it
	Since  time.Time
	// Lost says why the tab will never show there, such as "never
	// started"; "" while it may.
	Lost string `json:",omitempty"`
}

// Origin names a session on another machine's daemon: the State.Daemon
// of that daemon and the session's id there.
type Origin struct{ Daemon, Session string }

// RemoteSession is a session on another host that is part of a shared
// session. On its host it is an ordinary session, named after the shared one.
type RemoteSession struct {
	Host    string // the [[hosts]] name
	Session string // the session's id on that host
	// Forget are that host's tabs a window closed while the host was down;
	// the next window that reaches the host closes them there.
	Forget []string `json:",omitempty"`
}

// Remote is session's part on host, or nil.
func (s *Session) Remote(host string) *RemoteSession {
	if i := slices.IndexFunc(s.Remotes, func(r RemoteSession) bool { return r.Host == host }); i >= 0 {
		return &s.Remotes[i]
	}
	return nil
}

// State is everything a client needs to draw the sidebar and the layout.
// The daemon sends a fresh copy on every change.
type State struct {
	Version uint64
	// Daemon is a random id the daemon makes once and saves, which names
	// it in the Origin of its sessions' parts on other machines.
	Daemon     string    `json:",omitempty"`
	Sessions   []Session // in the order the switcher lists them
	Projects   []Project
	Workspaces []Workspace
	Panes      []Pane
	Activities []Activity             // one per pane with an agent or a running command
	Stats      map[string]BranchStats // keyed by workspace id
	// PRs is the pull request of each tab's branch, keyed by workspace id,
	// for tabs whose branch has one gh can see. The daemon fills it in; it
	// is not saved.
	PRs map[string]PR `json:"-"`
	// Notice is what a window shows until someone dismisses it: why the
	// daemon started without the saved tabs, or that it restored some. It
	// is not saved.
	Notice string `json:"-"`
	// Clipboard is the latest text a program put on the clipboard with OSC
	// 52. The daemon fills it in; it is not saved.
	Clipboard Clipboard `json:"-"`
	// Overlaps is the conflict radar ([git] conflict_radar): per tab, the
	// other tabs whose branches change some of the same files. The daemon
	// fills it in; it is not saved.
	Overlaps map[string][]Overlap `json:"-"`
	// Tasks are the queued tasks of every session, first to start first.
	Tasks []Task
	// Queued counts, per pane, the messages from pitwall send that wait to
	// be typed into it. The daemon fills it in; it is not saved.
	Queued map[string]int `json:"-"`
	// Drafting marks the panes the user typed in since a prompt of theirs
	// went in, which is when text in an input box counts as their draft.
	// The daemon fills it in; it is not saved.
	Drafting map[string]bool `json:"-"`
	// DraftHeld marks the panes whose queued messages wait for the user's
	// draft. The daemon fills it in; it is not saved.
	DraftHeld map[string]bool `json:"-"`
	// ChatQueues is, per pane chat (by pane id) and New task chat (by chat
	// id), what its queue holds. The daemon fills it in; it is not saved.
	ChatQueues map[string]ChatQueue `json:"-"`
	// Delivered is, per pane, the highest proto.Deliver.Seq the daemon typed.
	// A pane gone from it says nothing about what was typed. The daemon fills
	// it in; it is not saved.
	Delivered map[string]uint64 `json:"-"`
	// Listening is, per tab with Ports, the ports of its block that accept
	// a connection on the daemon's machine, ascending; a tab with none is
	// missing. The daemon fills it in and replaces it whole; it is not
	// saved.
	Listening map[string][]int `json:"-"`
	// Servers is, per tab, the processes its panes and its chat's agent
	// started that listen on a loopback or wildcard TCP port, by first
	// port; a tab with none is missing. The daemon fills it in and
	// replaces it whole; it is not saved.
	Servers map[string][]Server `json:"-"`
	// DevProxyPort is the port this daemon's local dev proxy actually bound.
	// Zero means no proxy is listening. It is not saved.
	DevProxyPort int `json:"-"`
	// Skillshare reports whether the skillshare CLI is on this daemon's
	// PATH, for the window's skillshare button.
	Skillshare bool `json:"-"`
	// Chats are the live (not archived) chats of every session. The daemon
	// fills it in; it is not saved in state.json.
	Chats []Chat `json:"-"`
	// Closed are the tabs that closed, oldest first, within PruneClosed's
	// bounds, for tab search to reopen.
	Closed []ClosedTab `json:",omitempty"`
	// Starts retains successful client-chosen start identities after the
	// reopen archive expires. Entries contain no command or environment
	// and are never evicted: a full history refuses new client ids.
	Starts map[string]TabStart `json:",omitempty"`
	// Forms are the open forms of `pitwall form`, oldest first. The daemon
	// fills it in; it is not saved.
	Forms []Form `json:"-"`
	// Away is, per chat id, its Since you left card while it shows. The
	// daemon fills it in; it is not saved.
	Away map[string]Away `json:"-"`
	// Reports are, per orchestrator chat id, its workers' cards, oldest
	// first, a few dozen at most. The daemon fills it in; it is not saved.
	Reports map[string][]Report `json:"-"`
	// Headlines is, per chat id, its finished turns' headlines, oldest
	// first. The daemon replaces a chat's list whole, and saves it.
	Headlines map[string][]Headline `json:",omitempty"`
	// Inbox is what waits on the user across the tabs, for the chat's
	// inbox dock and the phone. The daemon fills it in; it is not saved.
	Inbox Inbox `json:"-"`
	// Load is the daemon's latest CPU, memory and free disk reading, or nil
	// when unsupported or from an older daemon. It is not saved.
	Load *MachineLoad `json:"-"`
	// WorkerHistory is, per worker tab id, its lane state transitions since it
	// started, oldest first. The daemon maintains it so Crew lanes survive GUI
	// and daemon restarts.
	WorkerHistory map[string][]WorkerEvent `json:",omitempty"`
	// Fleet is, per orchestrator tab id, its fleet plan. It outlives the
	// tab closing; only an explicit clear removes it. The daemon replaces
	// a plan whole.
	Fleet map[string]FleetPlan `json:",omitempty"`
	// Faces is the visual identity of each loaded named agent role, keyed by
	// agent name. The daemon fills it in; it is not saved.
	Faces map[string]AgentFace `json:"-"`
}

// Server is a process that listens on TCP ports, for a chat's Servers
// panel: its name (the kernel's, never its arguments), its ports
// ascending, and whether an agent started it rather than a terminal.
type Server struct {
	PID   int
	Name  string
	Ports []int
	Agent bool
}

// TabStart is the immutable context of a successful client-chosen id.
type TabStart struct {
	SessionID   string
	SessionName string
	Parent      string
	ParentPane  string
}

// Form is a form or dashboard from `pitwall form`, shown over the tab of
// its pane until the user answers it or its command ends.
type Form struct {
	ID          string
	WorkspaceID string
	PaneID      string
	Spec        string // internal/form markup
	Title       string
	Waits       bool // it asks the user something; a dashboard does not
	OpenedAt    time.Time
}

// Overlap is another tab whose branch, in the same repository, changes
// some of the same files as this tab's, committed or not.
type Overlap struct {
	WorkspaceID string // the other tab
	Branch      string // its branch
	// Files are the files both branches change, relative to the repo root:
	// the Conflicts that conflict first, then the rest, each part sorted.
	Files []string
	// Conflicts counts the files that merging the two branches' commits
	// would leave in conflict. Uncommitted changes are never counted.
	Conflicts int
}

// Task is an agent to start on a prompt, in a tab of its own: at once, or
// from its session's queue (State.Tasks) when an agent there finishes.
type Task struct {
	// FreshWorktree gives each run a unique branch and removes an unchanged worktree when the run ends.
	FreshWorktree bool          `json:",omitempty"`
	NextStart     time.Time     `json:",omitzero"`  // zero starts when queue capacity allows
	Repeat        time.Duration `json:",omitempty"` // zero runs once; otherwise advance from NextStart

	Profile   string // the account profile its tab keeps across restarts
	ID        string
	SessionID string
	GroupID   string // the group its tab joins and its queue entry shows under, "" for none
	// Dir is the folder the agent runs in, or the repo a worktree is made
	// from.
	Dir string
	// Worktree names a new worktree and its branch, made off Base, or the
	// default branch when Base is "". Branch instead checks out an
	// existing branch in a new worktree. With neither, the agent runs in
	// Dir.
	Worktree, Base, Branch string
	Cmd                    []string // the agent, its flags and the prompt
	Env                    []string // added to the agent's environment, as Pane.Env
}

// TaskRun survives a restart so an exited task can finish its worktree cleanup.
type TaskRun struct {
	Pane string
	Base string // starting commit, independent of later changes to the base branch
}

// Title is the first line of a task's last argument, its prompt, or the
// command's name when it has no arguments.
func (t Task) Title() string {
	if len(t.Cmd) == 0 {
		return ""
	}
	s := t.Cmd[len(t.Cmd)-1]
	if len(t.Cmd) == 1 {
		s = filepath.Base(s)
	}
	for l := range strings.Lines(s) {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// Clipboard is an OSC 52 clipboard write. A GUI writes Text once per Seq;
// the daemon leaves Text out of states sent a few seconds after the write.
type Clipboard struct {
	Seq  uint64
	Text string
}

// LivePath is where the tab is now: the live working directory of the first
// pane in its layout when the daemon knows it, else the folder it started in.
func (s *State) LivePath(w Workspace) string {
	for _, t := range w.Tabs {
		if t.ID != w.ActiveTab {
			continue
		}
		if panes := layout.Panes(t.Layout); len(panes) > 0 {
			for _, p := range s.Panes {
				if p.ID == panes[0] && p.Cwd != "" {
					return p.Cwd
				}
			}
		}
	}
	return w.Path
}

// Session returns the session id, or nil.
func (s *State) Session(id string) *Session {
	if i := slices.IndexFunc(s.Sessions, func(x Session) bool { return x.ID == id }); i >= 0 {
		return &s.Sessions[i]
	}
	return nil
}

// SessionNamed returns the session called name, or nil.
func (s *State) SessionNamed(name string) *Session {
	if i := slices.IndexFunc(s.Sessions, func(x Session) bool { return x.Name == name }); i >= 0 {
		return &s.Sessions[i]
	}
	return nil
}

// PartOf returns the session made for origin, or nil; nil for a zero origin.
func (s *State) PartOf(origin Origin) *Session {
	if i := slices.IndexFunc(s.Sessions, func(x Session) bool { return x.Origin == origin }); origin != (Origin{}) && i >= 0 {
		return &s.Sessions[i]
	}
	return nil
}

// Recent is the most recently used session, preferring sessions that are not
// being killed, or nil when there is none.
func (s *State) Recent() *Session {
	var best, killing *Session
	for i := range s.Sessions {
		if s.Sessions[i].Killing {
			if killing == nil || s.Sessions[i].UsedAt.After(killing.UsedAt) {
				killing = &s.Sessions[i]
			}
			continue
		}
		if best == nil || s.Sessions[i].UsedAt.After(best.UsedAt) {
			best = &s.Sessions[i]
		}
	}
	if best != nil {
		return best
	}
	return killing
}

// RecentFree is the most recently used session no window shows, or nil.
// Windows must be filled in, as it is in the daemon's snapshots.
func (s *State) RecentFree() *Session {
	var best *Session
	for i := range s.Sessions {
		if s.Sessions[i].Windows == 0 && (best == nil || s.Sessions[i].UsedAt.After(best.UsedAt)) {
			best = &s.Sessions[i]
		}
	}
	return best
}

// SessionOf is the session of the tab or group id, "" when there is none.
func (s *State) SessionOf(id string) string {
	for _, w := range s.Workspaces {
		if w.ID == id {
			return w.SessionID
		}
	}
	for _, p := range s.Projects {
		if p.ID == id {
			return p.SessionID
		}
	}
	return ""
}

// View is the state with only session's groups, tabs, panes, activities,
// stats, PRs, overlaps, listening ports and fleet plans; Sessions stays whole.
func (s *State) View(session string) State {
	v := *s
	v.Projects = slices.DeleteFunc(slices.Clone(s.Projects), func(p Project) bool { return p.SessionID != session })
	v.Workspaces = slices.DeleteFunc(slices.Clone(s.Workspaces), func(w Workspace) bool { return w.SessionID != session })
	in := make(map[string]bool, len(v.Workspaces))
	for _, w := range v.Workspaces {
		in[w.ID] = true
	}
	v.Panes = slices.DeleteFunc(slices.Clone(s.Panes), func(p Pane) bool { return !in[p.WorkspaceID] })
	v.Activities = slices.DeleteFunc(slices.Clone(s.Activities), func(a Activity) bool { return !in[a.WorkspaceID] })
	v.Stats = make(map[string]BranchStats, len(v.Workspaces))
	for id, st := range s.Stats {
		if in[id] {
			v.Stats[id] = st
		}
	}
	v.PRs = make(map[string]PR, len(s.PRs))
	for id, pr := range s.PRs {
		if in[id] {
			v.PRs[id] = pr
		}
	}
	v.Overlaps = make(map[string][]Overlap, len(s.Overlaps))
	for id, o := range s.Overlaps {
		if in[id] {
			v.Overlaps[id] = o
		}
	}
	v.Listening = make(map[string][]int, len(s.Listening))
	for id, l := range s.Listening {
		if in[id] {
			v.Listening[id] = l
		}
	}
	if len(s.WorkerHistory) > 0 {
		v.WorkerHistory = make(map[string][]WorkerEvent, len(s.WorkerHistory))
		for id, h := range s.WorkerHistory {
			if in[id] {
				v.WorkerHistory[id] = h
			}
		}
	}
	if len(s.Fleet) > 0 {
		owners := make(map[string]string, len(s.Fleet))
		for _, c := range s.Closed {
			if _, ok := s.Fleet[c.Tab.ID]; ok {
				owners[c.Tab.ID] = c.Tab.SessionID
			}
		}
		for _, w := range s.Workspaces {
			if _, ok := s.Fleet[w.ID]; ok {
				owners[w.ID] = w.SessionID
			}
		}
		v.Fleet = make(map[string]FleetPlan)
		for id, ownerSession := range owners {
			if ownerSession == session {
				v.Fleet[id] = s.Fleet[id]
			}
		}
	}
	return v
}

// TopOrder is session's top-level items in sidebar order: its Order with
// unknown and repeated IDs dropped, then any item Order misses, ungrouped
// tabs before groups. A shared session (Remotes) keeps the IDs in Order of
// no tab or group in s: they are other hosts'. A tab whose group is gone counts as ungrouped.
// Detached tabs keep their place.
func (s *State) TopOrder(session string) []string {
	groups := make(map[string]bool, len(s.Projects))
	for _, p := range s.Projects {
		if p.SessionID == session {
			groups[p.ID] = true
		}
	}
	var implied []string
	for _, w := range s.Workspaces {
		if w.SessionID == session && !groups[w.ProjectID] {
			implied = append(implied, w.ID)
		}
	}
	for _, p := range s.Projects {
		if p.SessionID == session {
			implied = append(implied, p.ID)
		}
	}
	top := make(map[string]bool, len(implied))
	for _, id := range implied {
		top[id] = true
	}
	var order []string
	// why: a shared session's Order also names other hosts' tabs and
	// groups, which this state lacks; they keep their places.
	foreign := false
	if ss := s.Session(session); ss != nil {
		order, foreign = ss.Order, len(ss.Remotes) > 0
	}
	out := make([]string, 0, len(implied))
	seen := map[string]bool{}
	for _, id := range order {
		switch {
		case top[id]:
			out = append(out, id)
			delete(top, id)
		case foreign && !seen[id] && !known(s, id):
			out = append(out, id)
		}
		seen[id] = true
	}
	for _, id := range implied {
		if top[id] {
			out = append(out, id)
		}
	}
	return out
}

// known reports whether id is a tab or group of any session in s.
func known(s *State, id string) bool {
	return slices.ContainsFunc(s.Workspaces, func(w Workspace) bool { return w.ID == id }) ||
		slices.ContainsFunc(s.Projects, func(p Project) bool { return p.ID == id })
}

// Ordered is every tab of session, detached ones included, in sidebar
// order: the top-level items in TopOrder, each group's tabs at the group's
// place, and each tab's workers (see Root) right after it.
func (s *State) Ordered(session string) []Workspace {
	groups := make(map[string]bool, len(s.Projects))
	for _, p := range s.Projects {
		if p.SessionID == session {
			groups[p.ID] = true
		}
	}
	// Indexes into s.Workspaces: a Workspace is near 1 KB, and the sidebar
	// orders a session's tabs every frame.
	inGroup := map[string][]int{}
	loose := map[string]int{}
	kids := map[string][]int{} // as Workers has them
	n := 0
	for i := range s.Workspaces {
		w := &s.Workspaces[i]
		if w.SessionID != session {
			continue
		}
		n++
		switch r := s.Root(*w); {
		case r != "":
			kids[r] = append(kids[r], i)
		case groups[w.ProjectID]:
			inGroup[w.ProjectID] = append(inGroup[w.ProjectID], i)
		default:
			loose[w.ID] = i
		}
	}
	out := make([]Workspace, 0, n)
	add := func(i int) {
		out = append(out, s.Workspaces[i])
		for _, k := range kids[s.Workspaces[i].ID] {
			out = append(out, s.Workspaces[k])
		}
	}
	for _, id := range s.TopOrder(session) {
		if i, ok := loose[id]; ok {
			add(i)
			continue
		}
		for _, i := range inGroup[id] {
			add(i)
		}
	}
	if len(out) == 0 {
		return nil // as before: callers encode it
	}
	return out
}

// ParentOf is w's immediate parent tab in the sidebar, when it still exists
// in w's session and group (or across groups for a remote worker).
func (s *State) ParentOf(w Workspace) *Workspace {
	if w.Parent == "" {
		return nil
	}
	p := s.Workspace(w.Parent)
	// A worker on another machine is in its own group there.
	if p == nil || p.SessionID != w.SessionID || p.ProjectID != w.ProjectID && !w.RemoteParent {
		return nil
	}
	return p
}

// Root is the tab w hangs under in the sidebar: its Parent's top ancestor
// that is still open, following parents in w's session and group through
// closed tabs too, so a closed worker's own workers stay under its parent.
// "" when w hangs under nothing.
func (s *State) Root(w Workspace) string {
	root := ""
	for range 16 { // ponytail: depth cap instead of cycle detection; parents only ever point at older tabs
		if p := s.ParentOf(w); p != nil {
			w = *p
			root = w.ID
			continue
		}
		if w.Parent == "" || s.Workspace(w.Parent) != nil {
			break
		}
		// A closed parent: walk on through it, by ParentOf's rules.
		i := slices.IndexFunc(s.Closed, func(c ClosedTab) bool { return c.Tab.ID == w.Parent })
		if i < 0 {
			break
		}
		c := s.Closed[i].Tab
		if c.SessionID != w.SessionID || c.ProjectID != w.ProjectID && !w.RemoteParent {
			break
		}
		w = c
	}
	return root
}

// AncestorOf reports whether tab a is an ancestor of tab id on this
// machine, through closed tabs too, since a reopened tab takes its
// children back. Past 16 levels it reports true, to fail closed.
func (s *State) AncestorOf(a, id string) bool {
	for range 16 {
		var w *Workspace
		if w = s.Workspace(id); w == nil {
			if i := slices.IndexFunc(s.Closed, func(c ClosedTab) bool { return c.Tab.ID == id }); i >= 0 {
				w = &s.Closed[i].Tab
			}
		}
		if w == nil || w.Parent == "" || w.RemoteParent {
			return false
		}
		if id = w.Parent; id == a {
			return true
		}
	}
	return true
}

// Workers is session's tabs that hang under another (see Root), by that
// tab, in the order they opened.
func (s *State) Workers(session string) map[string][]Workspace {
	out := map[string][]Workspace{}
	for _, w := range s.Workspaces {
		if w.SessionID == session {
			if r := s.Root(w); r != "" {
				out[r] = append(out[r], w)
			}
		}
	}
	return out
}

// Numbered is session's tabs as pitwall ls numbers them, from 1: the
// sidebar's order, then the detached tabs.
func (s *State) Numbered(session string) []Workspace {
	all := s.Ordered(session)
	shown := slices.DeleteFunc(slices.Clone(all), func(w Workspace) bool { return w.Detached })
	return append(shown, slices.DeleteFunc(all, func(w Workspace) bool { return !w.Detached })...)
}

// setOrder stores order as the Order of id's session.
func (s *State) setOrder(id string, order []string) {
	if ss := s.Session(s.SessionOf(id)); ss != nil {
		ss.Order = order
	}
}

// DeleteGroup drops group id and ungroups its tabs into its place, in
// their order.
func (s *State) DeleteGroup(id string) {
	session := s.SessionOf(id)
	order := s.TopOrder(session)
	at := slices.Index(order, id)
	if at < 0 {
		return
	}
	var tabs []string
	for i := range s.Workspaces {
		if w := &s.Workspaces[i]; w.ProjectID == id {
			w.ProjectID = ""
			tabs = append(tabs, w.ID)
		}
	}
	s.setOrder(id, slices.Replace(order, at, at+1, tabs...))
	s.Projects = slices.DeleteFunc(s.Projects, func(p Project) bool { return p.ID == id })
}

// PlaceTop moves the top-level item id before the top-level item before
// of the same session, or last when before is "" or not top-level.
func (s *State) PlaceTop(id, before string) {
	o := slices.DeleteFunc(s.TopOrder(s.SessionOf(id)), func(x string) bool { return x == id })
	at := slices.Index(o, before)
	if before == "" || at < 0 {
		at = len(o)
	}
	s.setOrder(id, slices.Insert(o, at, id))
}

// PlaceTopAfter moves the top-level item id right after the top-level item
// after of the same session, or last when after is not top-level.
func (s *State) PlaceTopAfter(id, after string) {
	o := slices.DeleteFunc(s.TopOrder(s.SessionOf(id)), func(x string) bool { return x == id })
	at := slices.Index(o, after) + 1
	if at == 0 {
		at = len(o)
	}
	s.setOrder(id, slices.Insert(o, at, id))
}

// SessionSummary is what lists of sessions show about one.
type SessionSummary struct {
	Tabs, Detached int
	// Working counts agent panes at work. NeedsYou counts panes with a
	// question, an approval or an error, and finished turns and plans the
	// user has not seen; Unseen counts the panes with Activity.Unseen.
	Working, NeedsYou, Unseen int
	Agents                    []Provider // the agents running in it, in model.Agents order
	Active                    time.Time  // the newest tab's UpdatedAt
}

// Summary sums up session.
func (s *State) Summary(session string) SessionSummary {
	var out SessionSummary
	watching := s.Watching()
	in := map[string]bool{}
	for _, w := range s.Workspaces {
		if w.SessionID != session {
			continue
		}
		in[w.ID] = true
		if w.Detached {
			out.Detached++
		} else {
			out.Tabs++
		}
		if w.UpdatedAt.After(out.Active) {
			out.Active = w.UpdatedAt
		}
	}
	agents := map[Provider]bool{}
	for _, p := range s.Panes {
		if in[p.WorkspaceID] && IsAgent(p.Provider) {
			agents[p.Provider] = true
		}
	}
	for _, a := range s.Activities {
		if !in[a.WorkspaceID] {
			continue
		}
		if watching[a.WorkspaceID] && a.State == StateCompleted {
			a.State, a.Unseen = StateWatching, false
		}
		agent := IsAgent(a.Provider)
		if agent {
			agents[a.Provider] = true
		}
		switch {
		case agent && (a.State == StateWorking || a.State == StateConnecting):
			out.Working++
		case Tier(&a) == TierAttention || NeedsYou(a.State) && a.Unseen:
			out.NeedsYou++
		}
		if a.Unseen {
			out.Unseen++
		}
	}
	for _, p := range Agents {
		if agents[p] {
			out.Agents = append(out.Agents, p)
		}
	}
	var reported []Provider
	for p := range agents {
		if ReportedName(p) != "" {
			reported = append(reported, p)
		}
	}
	slices.Sort(reported)
	out.Agents = append(out.Agents, reported...)
	return out
}

// Workspace is the tab with id, nil when there is none.
func (s *State) Workspace(id string) *Workspace {
	for i := range s.Workspaces {
		if s.Workspaces[i].ID == id {
			return &s.Workspaces[i]
		}
	}
	return nil
}

// PaneCount is how many panes tab id has.
func (s *State) PaneCount(id string) int {
	n, popup := 0, ""
	if w := s.Workspace(id); w != nil && w.Popup != nil {
		popup = w.Popup.Pane
	}
	for _, p := range s.Panes {
		if p.WorkspaceID == id && p.ID != popup && !s.IsCouncilSeat(p.ID) {
			n++
		}
	}
	return n
}

// GenericTitle reports a terminal or chat title that says nothing about the
// work: empty, an agent's own name, a directory or program path, the name of
// w's directory or repo, or any extra names (such as the OS login name).
func GenericTitle(w Workspace, title string, extra ...string) bool {
	switch strings.ToLower(title) {
	case "", "~", "claude", "claude code", "codex", "pi", "π", "omp",
		"gemini", "opencode", "cursor", "amp", "aider", "antigravity":
		return true
	}
	if strings.HasPrefix(title, "/") || strings.HasPrefix(title, "~/") || strings.HasPrefix(title, "./") || strings.HasPrefix(title, "../") || strings.HasPrefix(title, `\\`) ||
		len(title) > 2 && title[1] == ':' && (title[2] == '\\' || title[2] == '/') {
		return true
	}
	for _, s := range append([]string{filepath.Base(w.Path), filepath.Base(w.RepoRoot)}, extra...) {
		if s != "" && s != "." && s != "/" && strings.EqualFold(title, s) {
			return true
		}
	}
	return false
}

// Workspace.Origin values.
const (
	OriginLocal = "local" // the GUI and the CLI, over the local socket
	OriginWeb   = "web"   // a web client, over /ws
	OriginPhone = "phone" // the phone page's New, POST /api/new
)
