// Package daemon owns all state: projects, workspaces, panes, agent activity
// and branch stats. Clients connect over proto and get StateMsg and Frame
// pushes.
package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quanticstudios/sector/procs"
	"github.com/quanticstudios/sector/sample"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/clone"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/errlog"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logind"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/acp"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/skillshare"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/teardown"
	"github.com/quanticstudios/pitwall/internal/timelog"
	"github.com/quanticstudios/pitwall/internal/vt"
	"github.com/quanticstudios/pitwall/internal/web"
	"github.com/quanticstudios/pitwall/internal/workfs"
)

const (
	frameInterval = time.Second / 60
	saveDelay     = time.Second
	// New panes start at this size; the GUI sends Resize once it lays them out.
	defaultCols, defaultRows = 80, 24
	// inputQueue is how many Input messages may wait behind a PTY write.
	inputQueue = 64
	// maxQueued is how many Error and PaneExited messages a client may have
	// unsent before it is disconnected. StateMsg and Frame coalesce instead.
	maxQueued = 1024
)

// writeTimeout is how long, in nanoseconds, one message may take to reach a
// client before it is disconnected. It is atomic because a test shortens it
// while write loops of earlier tests' daemons may still read it.
var writeTimeout atomic.Int64

func init() { writeTimeout.Store(int64(10 * time.Second)) }

// Build is this binary's version, set by main; StateMsg carries it.
var Build string

// Pane is what the daemon needs from a running pane; *pane.Pane has it.
type Pane interface {
	Write(b []byte) (int, error)
	Resize(cols, rows int) error
	Snapshot() vt.Grid
	SnapshotAt(off int) vt.Grid
	ScrollbackLen() int
	Modes() vt.Modes
	Dirty() <-chan struct{}
	Done() <-chan struct{}
	ExitCode() int
	Cwd() string
	Close() error
}

// Options are the daemon's collaborators. New wires the real packages; tests
// pass fakes to NewWith.
type Options struct {
	// The command owns StateLock. OnTakeover receives it (nil for older
	// daemons) before opening any state files and supplies the real options.
	StateLock  *os.File
	OnTakeover func(*os.File) (Options, error)

	DevProxy config.DevProxySettings // local dev servers; fixed until daemon restart
	// Browser is the command panes get as BROWSER, "" for none; see browserEnv.
	Browser string
	// Hosts reads [[hosts]] for resolving remote ssh destinations in the dev proxy.
	Hosts func() []config.Host
	// DialRemote opens a TCP stream to loopback port on a remote host over ssh;
	// nil uses DialRemoteSSH.
	DialRemote func(ctx context.Context, host, ssh string, port int) (net.Conn, error)
	// FetchRemoteDev fetches remote host's current worktree tabs and server ports
	// on demand when no window client streams them; nil skips lazy fetches.
	FetchRemoteDev func(ctx context.Context, host, ssh string) (proto.RemoteDevHost, error)
	// KeepAwake reads [agents] keep_awake and keep_awake_grace live; nil leaves it off.
	KeepAwake func() (bool, time.Duration)
	// InhibitIdle blocks Linux sleep or macOS idle sleep until its closer closes.
	InhibitIdle func(context.Context) (io.Closer, error)
	// UpdateScreenPatterns refreshes detection rules until ctx ends; nil
	// leaves the active rules alone without reading a cache or using the network.
	UpdateScreenPatterns func(ctx context.Context)
	// Profiles reads account profiles for new tabs; nil has none.
	Profiles func() map[string]config.Profile
	// Accounts is the folder that holds the sign-in folders pitwall makes
	// for accounts (accounts.go); "" serves no account commands.
	Accounts string
	// AcpRegistry reads the public list of ACP agents, when a client asks;
	// nil does not serve it.
	AcpRegistry func(context.Context) ([]acp.RegistryAgent, time.Time, error)
	StartPane   func(pane.Config) (Pane, error)
	NewVT       vt.NewFunc
	Derive      func(prev *model.Activity, provider model.Provider, payload []byte, now time.Time) (model.Activity, bool)
	SessionID   func(provider model.Provider, payload []byte) string
	RepoRoot    func(ctx context.Context, path string) (string, bool)
	Branch      func(ctx context.Context, path string) (branch string, inRepo bool)
	Stats       func(ctx context.Context, worktree string) (model.BranchStats, error)
	// StatsFrom is Stats against branch onto (gitstat.StatsFrom), for a
	// stacked worker; nil uses Stats.
	StatsFrom func(ctx context.Context, worktree, onto string) (model.BranchStats, error)
	// LandedTickets is gitstat.LandedTickets; nil leaves tasks queued.
	LandedTickets     func(ctx context.Context, repoRoot string, since time.Time) (map[string]time.Time, error)
	AddWorktree       func(ctx context.Context, repoRoot, name string, from model.WorktreeFrom) (path, branch string, err error)
	AddSparseWorktree func(ctx context.Context, repoRoot, name string, from model.WorktreeFrom, sparse []string) (path, branch string, err error)
	RemoveWorktree    func(ctx context.Context, repoRoot, path string, deleteBranch, force bool) error
	// Orphans runs git worktree prune in repoRoot and lists the worktrees
	// under its .worktrees that used says no tab uses; nil lists none.
	Orphans func(ctx context.Context, repoRoot string, used func(path string) bool) ([]model.Orphan, error)
	// Worktrees reads the settings for creation or removal in repoRoot and the
	// problems in the repo's own file; nil gives worktrees no ports and no
	// setup or teardown.
	Worktrees func(repoRoot string) (config.WorktreeSettings, []config.Problem)
	// Skillshare does the skillshare popup's work on this machine; its
	// zero value has no CLI.
	Skillshare skillshare.Client
	// Errors is errors.jsonl; nil logs nothing.
	Errors *errlog.Log
	// Timing is timing.jsonl; nil logs nothing.
	Timing *timelog.Log
	// FleetMessages gives the journal path. An empty path disables the journal.
	FleetMessages string
	// LookPath overrides exec.LookPath for detecting installed agent CLIs; nil uses exec.LookPath.
	LookPath func(string) (string, error)
	// SkillsEnv overrides skill discovery roots for named agents; nil uses fleet.SkillsEnvWithOverrides.
	SkillsEnv func(workDir string, env []string) skills.Env
	// Remote reads [remote]; nil never serves the phone page. RemoteDir
	// holds its pairings, devices and certificate.
	Remote    func() config.RemoteSettings
	RemoteDir string
	// TailscaleStart, when non-nil, overrides how the daemon starts a
	// built-in Tailscale node (used by tests to inject a fake runner).
	TailscaleStart func(cfg tsnetStartConfig) (tailscaleNode, error)
	// TailscaleCheck, when positive, overrides the polling interval for
	// tailscaleLoop (defaults to remoteCheck).
	TailscaleCheck time.Duration
	// Web reads [web]; nil never serves the web protocol. WebPath is
	// web.json, which holds the listener's address and token.
	Web           func() config.WebSettings
	WebPath       string
	Save          func(model.State) error
	Load          func() (model.State, error)
	RestoreCmd    func(model.Pane) []string
	Split         func(root *layout.Node, target, newPane string, dir layout.Dir) *layout.Node
	Remove        func(root *layout.Node, pane string) *layout.Node
	StatsInterval time.Duration // 0 means 30s

	// StartupPerAgentDelay reads [agents] startup_per_agent_delay_ms once
	// at startup; nil or 0 launches every pane immediately.
	StartupPerAgentDelay func() time.Duration

	// PR is the pull request of the branch checked out at dir, nil for
	// none (forge.View); nil never asks. ArchiveOnMerge reads [git]
	// archive_on_merge; nil means off.
	PR func(ctx context.Context, dir string) (*model.PR, error)
	// PRs batches timer reads by GitHub remote. PRWait reserves REST headroom.
	PRs          func(context.Context, []string) map[string]forge.Result
	PRWait       func(time.Time, time.Duration) time.Duration
	PRInvalidate func(string)
	// PRTick is how often the pull request loop wakes; 0 means prTick.
	PRTick time.Duration
	// CommonDir is the git common directory of a repository
	// (gitstat.CommonDir), so linked worktrees of one repository match; nil
	// matches by toplevel.
	CommonDir func(ctx context.Context, dir string) string
	// GroupPR is pull request ref, a number or a head branch, of the
	// repository at dir (forge.ViewRef), for fleet stacks no tab is on.
	GroupPR        func(ctx context.Context, dir, ref string) (*model.PR, error)
	ArchiveOnMerge func() bool
	// Settle reads [sidebar]: settle_after_days for settleLoop and
	// settle_on_merge for pollPRs. nil settles nothing on its own.
	Settle func() config.SidebarSettings
	// AutoSendFailures reads [git] send_failures_on_fail or its older name
	// auto_send_failures; nil means off. It
	// compares the commit at a dir (Head) with the pull request's and
	// fetches the failed checks with Failures (forge.Failures).
	AutoSendFailures func() bool
	Head             func(ctx context.Context, dir string) (string, error)
	Failures         func(ctx context.Context, dir string) ([]forge.FailedCheck, error)
	HandoffGit       func(context.Context, string) string // nil skips Git in handoff recaps
	// SuggestNext reads [chat] suggest_next; nil means off.
	SuggestNext func() bool
	// AwaySummary reads [chat] away_summary: a Since you left card asks
	// the agent's cheapest model for its two lines; nil means off.
	AwaySummary func() bool
	// SendReviewOnRequest reads [git] send_review_on_request; nil means off.
	SendReviewOnRequest func() bool
	Reviews             func(context.Context, string, int) ([]forge.Thread, []forge.Comment, error)
	// GH runs gh with args in dir (forge.Run), for the web's createPR,
	// editPR and mergePR; nil answers unsupported.
	GH func(ctx context.Context, dir string, args ...string) ([]byte, error)
	// Fleet reads config.toml for [fleet] and the presets its lanes name;
	// nil leaves fleet mode off. DiffStat is a branch's changes for the
	// brief of a worker respawned on the big lane; nil leaves them out.
	Fleet    func() config.Settings
	DiffStat func(ctx context.Context, dir string) (string, error)
	// Bell reports whether a BEL raises its pane's attention ([terminal]
	// bell); nil means it does.
	Bell func() bool
	// Radar reports whether the conflict radar is on ([git]
	// conflict_radar); it reads tabs' changes with Changes and merges their
	// commits with Conflicts. Any of the three nil keeps it off.
	Radar     func() bool
	Changes   func(ctx context.Context, worktree string) (gitstat.Changes, error)
	Conflicts func(ctx context.Context, dir, a, b string) ([]string, error)
	// FleetConflicts is the file that keeps which conflicts between workers
	// their orchestrator was told about; "" keeps them in memory only.
	FleetConflicts string
	// MaxRunning reads [agents] max_running; nil means 0, no limit.
	MaxRunning func() int
	// ResumeAfterLimit reads [agents] resume_after_limit; nil means off.
	// Limits are the plan limits pitwall tracks, for a limit message
	// that names no reset; nil knows none.
	ResumeAfterLimit func() bool
	Limits           func() []flow.Limit
	// Usage answers the web protocol's readUsage; nil serves none.
	Usage func(since time.Time) web.Usage
	// SaveLimit keeps a plan limit a chat's provider reported where
	// internal/flow reads it, for the limits view; nil keeps none.
	SaveLimit func(flow.Limit)
	// ClaudeContinues reads Claude Code's own usage-limit continue
	// option for the pane's environment; nil leaves pitwall in charge.
	ClaudeContinues func(model.Pane) bool
	// QuietAfter reads [agents] quiet_after, how long a working agent's
	// screen stays still before its row says quiet, and ContinueWhenQuiet
	// [agents] continue_when_quiet; nil means off.
	QuietAfter        func() time.Duration
	ContinueWhenQuiet func() bool
	// ParkIdleAfter reads [agents] park_idle_after, how long an agent sits
	// idle before the daemon parks it; nil or 0 never parks.
	ParkIdleAfter func() time.Duration
	// CloseDoneWorkers reads the live finished-worker delay; 0 disables it.
	CloseDoneWorkers func() time.Duration
	// ChatContinue reads [agents] chat_continue_after_restart; nil means
	// off.
	ChatContinue func() bool
	// RemoteControl reports whether panes show Claude Code's Remote
	// Control ([appearance] remote_control); nil means off.
	RemoteControl func() bool
	// Scrollback is the lines of history a new pane keeps ([terminal]
	// scrollback); nil leaves the emulator's default.
	Scrollback func() int
	// PersistScrollback reads [terminal] persist_scrollback; nil saves no history.
	PersistScrollback func() int
	// Graphics reports whether new panes show images ([terminal]
	// graphics); nil leaves the emulator's default, on.
	Graphics func() bool
	// Checkpoint snapshots a tab's work tree when its agent starts a turn,
	// and DropTurns deletes the tab's snapshots when it closes
	// (gitstat.Checkpoint); nil takes none. Checkpoint returns the
	// snapshot's commit.
	Checkpoint func(ctx context.Context, worktree, ws string) (string, error)
	DropTurns  func(ctx context.Context, dir, ws string) error
	// EndTurn snapshots a tab's work tree when its agent ends a turn
	// (gitstat.EndTurn), so a rewind tells the turn's changes from later
	// ones; nil takes none.
	EndTurn func(ctx context.Context, worktree, ws string) (string, error)
	// EndTurnAt records the end of the given checkpoint. When set it takes
	// precedence over EndTurn.
	EndTurnAt func(ctx context.Context, worktree, ws, checkpoint string) (string, error)
	// Providers run chats, by provider; a provider missing here refuses
	// ChatNew.
	Providers map[model.Provider]session.Provider
	// Chats is the folder that keeps chats (eventlog.Root); "" keeps them
	// in memory only, gone with the daemon.
	Chats string
	// Queues is the file that keeps pane chats' queues (panequeue.go);
	// "" keeps them in memory only.
	Queues string
	// StageReports is the folder that keeps finished stages' whole reports
	// and fix rounds' reviews (stage_reports.go); "" keeps none.
	StageReports string
	// Trees is the file of the daemon's records of the worktrees it made,
	// which web removal goes by (web_remove.go); "" keeps none, and a web
	// client can then remove no worktree.
	Trees string
	// AutomationChecks is the file of each automation's last check
	// (automationcheck.go); "" keeps none.
	AutomationChecks string
	// Clones is the folder web clones stage in (web_clone.go), emptied at
	// start; "" serves no gitClone.
	Clones string
	// Monitor reads the machine for Monitor tabs (monitor.go); nil reads
	// nothing and answers each watch with an Err. Defaults sets sector's
	// sample and procs.
	Monitor func() (sample.Snapshot, procs.Table, error)
	// LoadSample reads this machine's CPU, memory and free disk for State.Load
	// every LoadInterval (default 5s); nil leaves State.Load unknown.
	LoadSample   func(time.Time) (model.MachineLoad, error)
	LoadInterval time.Duration
	loadSampler  *loadSampler // default Linux sampler so NewWith can attach paneLoadOwners
}

type Daemon struct {
	// The workspace files' guard (web_files.go): the home folder's IDs,
	// recorded once, and every chat's account folders.
	homeOnce sync.Once
	home     workfs.Guard
	homeErr  error
	accounts accountSet
	// accountsMu makes addAccount and removeAccount take turns.
	accountsMu sync.Mutex

	// pressMu holds one button's keys at a time: two buttons' keys
	// interleaved would pick what neither meant.
	pressMu sync.Mutex
	// workerAnswerMu holds one web answer to a worker at a time, and
	// workerAsks the question each worker's tab last showed one, by tab
	// (web_fleet_act.go). Lock them in this order, before mu.
	workerAnswerMu sync.Mutex
	workerAsks     struct {
		sync.Mutex
		seen map[string]askSeen
	}
	tabStarts       map[string]chan struct{} // in-flight client-chosen ids; guarded by mu
	worktreeDeletes map[string]bool          // guarded by mu
	worktreeJobs    sync.WaitGroup
	o               Options
	devProxyStop    func() // startup listener, adopted by Serve or closed by shutdown

	scrollbackFiles map[string]string // editor pane: its temporary file; guarded by mu

	pathPopups map[string]time.Time // file viewer pane: when it opened; guarded by mu

	fleetJournal fleetJournal
	clones       *clone.Stage // nil: gitClone is not served; see web_clone.go
	provCache    providerProbeCache
	providerPath providerSearchPath

	mu             sync.Mutex
	st             model.State
	panes          map[string]Pane
	sizes          map[string][2]int                                        // per pane, the last size it took; a process started in the pane again starts at it
	inputs         map[string]chan []byte                                   // per pane, drained by writeInput
	holds          map[string]chan chan []byte                              // per pane, how a handoff takes writeInput's unwritten input
	views          map[string]*view                                         // scroll positions, see scroll.go
	clients        map[*client]struct{}                                     // gui clients only
	watchers       map[*client]struct{}                                     // watch clients: StateMsg and PaneExited, no frames
	pages          map[string]pageAsk                                       // page id: who asked for it and the window that answers, see page.go
	useSeq         uint64                                                   // the last client.used
	asks           []agentAsk                                               // what chats' agents ask the person, see requests.go
	formOwner      map[string]*client                                       // form id: the connection of its pitwall form, see forms.go
	formCallbacks  map[string]func(context.Context, proto.FormAnswer) error // daemon-owned forms, see forms.go
	stageAdvancing map[string]bool                                          // workspace id: stage hand-off in flight, see fleet_stages.go
	signOffTaken   map[string]bool                                          // workspace id: an answer took its sign-off form and is not through, see takeFormLocked
	closing        bool
	frozen         bool // see Freeze
	savePending    bool
	live           liveness
	turns          timelog.Tracker       // each pane's running turn, for timing.jsonl
	heads          sync.Map              // chat+turn: a headline on its way, see headline.go
	turnCwd        map[string]string     // a running turn's hook-reported folder
	resumed        map[string]time.Time  // pane: when NewWith relaunched it with a resume command
	restoring      startupRestores       // see restore.go
	attn           map[string]*attention // pane: seen time and OSC notification, see attention.go
	clip           model.Clipboard       // the latest OSC 52 write, see attention.go
	clipAt         time.Time             // when it came
	clipSeq        atomic.Uint64         // numbers OSC 52 writes as they arrive
	// olderNoticed is set once olderNotice was shown; see foreignHook.
	olderNoticed  bool
	pushWake      chan struct{} // wakes pushLoop, nil when it is not running
	pushMu        sync.Mutex    // refcounts pushLoop shared by loopback and Tailscale remote servers
	pushRefs      int
	pushCancel    context.CancelFunc
	phoneTick     chan struct{}          // closed at the next change, nil while no phone stream waits
	phoneSeq      uint64                 // the last phone message's id
	phoneDropped  map[string][]uint64    // pane: phone messages its agent left before they went in
	phoneSpin     map[string]*statusGate // pane: the spinner row its phone tab shows
	phoneIcons    remote.Icons           // the repo icons the phone app's rows show
	faces         faceCache              // named agent faces and validated portrait bytes
	agyList       []string               // agy's models for the phone, nil until listed (phoneAgyModels)
	agyListing    sync.Once
	agyModelsOnce sync.Once
	agyModelList  string
	paneCmd       map[string]*sync.Mutex        // pane: held while a phone slash command goes in
	awakeWake     chan struct{}                 // wakes keepAwakeLoop on activity changes
	awake         atomic.Pointer[web.KeepAwake] // keepAwakeLoop's last state, for keepAwake
	doctoring     atomic.Bool                   // a doctor runs; one at a time on every transport
	prs           prPoll                        // see pr.go
	routing       fleetRouting
	radar         radar             // see radar.go
	conflicts     conflictsTold     // see fleet_overlaps.go
	chatRefs      map[string]uint64 // chat: bumps when a ref in its repo changes, see refs.go
	refRepos      []string          // the git common dirs refsLoop watches, for tests
	automations   automationRunner
	queue         taskQueue // see task.go
	phoneSettings map[string]phoneSettings
	statuslines   map[string]statuslineRec // pane: its Claude Code statusline's last report
	// paneChats are the pane chats a window read, by pane id (panechat.go).
	paneChats map[string]*paneChat
	// paneChatSeq is the highest seq a replaced or dropped pane chat reached,
	// so a new session in the same pane (/clear, /resume, restart) always
	// sends a fresh snapshot rather than matching a client's old seq.
	paneChatSeq map[string]int64
	// paneStreams are the pane chats with subscribers, by pane id
	// (panestream.go).
	paneStreams map[string]*paneStream
	// replies is, per pane, the last message of its agent's latest
	// finished turn, for proto.Read; see talk.go. Not in st: it would
	// ride on every StateMsg.
	replies       map[string]string
	doneWorkers   map[string]workerClock
	turnCount     map[string]uint64            // finished turns per pane, so a new one shows even when the clock has not moved
	workerReplies map[string]map[string]string // closed-tab record id or live workspace id: pane replies
	mail          mail                         // see talk.go
	reviews       map[string]string            // second opinions: reviewer pane to the pane it reviews; see opinion.go
	cacheTimers   map[string]*time.Timer       // by pane: a state push when its prompt cache runs out; see cache.go
	convening     map[string]bool              // tabs a council is starting on; see council.go
	parl          parliaments                  // the parliament runs; see parliament.go
	chats         map[string]*chat             // live chats by id; see chats.go
	suggests      suggestJobs                  // each chat's latest suggested-prompt run; see chatsuggest.go
	away          awayState                    // when chats were last seen and their Since you left cards; see away.go
	srvSeen       seenServers                  // the tab each server found was in; see servers.go
	remoteDev     remoteDevState               // remote hosts' dev-proxy tabs and ports; see devproxy.go
	// archiving are the chats dropChat closes, until their folder is archived.
	archiving map[string]chan struct{}
	// unarchiveMu runs one unarchive at a time: two of one chat would race
	// over its folder.
	unarchiveMu sync.Mutex
	wt          webWorktrees // worktree setups web clients run
	trees       trees        // the worktrees it made (web_remove.go)
	// listSinks are the web connections watching the chat list; see web.go.
	listSinks map[web.Sink]bool
	lim       limitResumes          // see resume.go
	quiet     map[string]*quietPane // see quiet.go
	repeats   map[string]repeatRun  // see repeat.go
	refusals  refusalScan           // see refusals.go; has its own lock
	// refusalJobs are the logRefusals running; shutdown waits for them.
	refusalJobs sync.WaitGroup
	park        parking    // see park.go
	sendMu      sync.Mutex // one deliver types at a time
	// queueMu serializes writes of Options.Queues: queueSaved is the last
	// one written, of generation queueWrote; queueGen, guarded by mu,
	// numbers each look at the queues, so an older one never lands last.
	queueMu         sync.Mutex
	queueSaved      []byte
	queueWrote      uint64
	queueGen        uint64
	turnLocksMu     sync.Mutex
	turnLocks       map[string]*turnLockEntry // per-workspace turn checkpoint/end/drop lock
	paneCheckpoints map[string]*string        // the prompt hook's checkpoint per pane, guarded by mu

	history map[string]cachedHistory // guarded by mu; routine saves reuse these blobs

	saveMu  sync.Mutex // serializes snapshot+write so an old save never lands last
	helloMu sync.Mutex // see firstSession

	// ln and stop are Serve's listener and how to end it, set before it
	// accepts; gate pauses accepting during a handoff, and handedOff
	// marks one that a new daemon took over. See handoff.go.
	ln        net.Listener
	stop      context.CancelFunc
	served    context.Context // Serve's, ended when the daemon stops
	gate      acceptGate
	handedOff bool
	// lines serves the socket's JSON clients (lines.go), set by Serve.
	lines *web.Server
	// ctlWatch are the control commands watching state and pane exits;
	// see control.go. Guarded by mu.
	ctlWatch  map[*ctlWatch]bool
	ctlEvents map[*ctlEventSub]bool

	// prog is, per pane, its OSC 7501 records, and progSeq numbers program
	// reports as they arrive; see program.go. prog is guarded by mu.
	prog    map[string]*paneProgram
	progSeq atomic.Uint64

	mon      monitor    // Monitor tabs' sampler, see monitor.go
	imgQueue imageQueue // bounds concurrent workspace image decodes, see workspace_image.go
}

// New loads state from store.Path() with store.Open, which sets aside a file
// it cannot read, and relaunches saved panes with store.RestoreCmd.
func New() (*Daemon, error) { return NewWith(Defaults()) }

// Defaults are the Options New runs with, for Takeover too.
func Defaults() Options {
	path := store.Path()
	errs, err := errlog.Open(filepath.Join(filepath.Dir(path), "errors.jsonl"))
	if err != nil {
		log.Printf("errors log: %q", err)
	}
	timing, err := timelog.Open(filepath.Join(filepath.Dir(path), "timing.jsonl"))
	if err != nil {
		log.Printf("timing log: %q", err)
	}
	awake := setting(config.Path(), func(s config.Settings) config.Settings { return s })
	prs := forge.NewPoller()
	ls := newLinuxLoadSampler()
	var loadSample func(time.Time) (model.MachineLoad, error)
	if ls != nil {
		loadSample = ls.sample
	}
	return Options{
		FleetMessages: filepath.Join(filepath.Dir(path), "fleet-messages.jsonl"),
		KeepAwake: func() (bool, time.Duration) {
			s := awake()
			return s.KeepAwake, s.KeepAwakeGrace
		},
		InhibitIdle: logind.InhibitIdle,
		UpdateScreenPatterns: func(ctx context.Context) {
			agent.UpdateScreenPatterns(ctx, config.StateDir(), setting(config.Path(), func(s config.Settings) bool { return s.UpdateScreenPatterns }))
		},
		Providers:  configuredProviders(),
		Skillshare: skillshare.Local(),
		Errors:     errs,
		Timing:     timing,
		StartPane: func(c pane.Config) (Pane, error) {
			p, err := pane.Start(c)
			if err != nil {
				return nil, err // a nil *pane.Pane must not become a non-nil Pane
			}
			return p, nil
		},
		NewVT:             vt.New,
		Derive:            agent.Derive,
		SessionID:         agent.SessionID,
		RepoRoot:          gitstat.RepoRoot,
		Branch:            gitBranch,
		Stats:             gitstat.Stats,
		StatsFrom:         gitstat.StatsFrom,
		LandedTickets:     gitstat.LandedTickets,
		AddWorktree:       gitstat.AddWorktree,
		AddSparseWorktree: gitstat.AddSparseWorktree,
		RemoveWorktree:    gitstat.RemoveWorktree,
		PR:                prs.View,
		PRs:               prs.Poll,
		PRWait:            prs.Wait,
		PRInvalidate:      prs.Invalidate,
		GroupPR:           forge.ViewRef,
		CommonDir:         gitstat.CommonDir,
		ArchiveOnMerge:    func() bool { s, _ := config.Load(); return s.ArchiveOnMerge },
		Settle:            func() config.SidebarSettings { s, _ := config.Load(); return s.Sidebar },
		AutoSendFailures:  func() bool { s, _ := config.Load(); return s.AutoSendFailures },
		Head:              gitHead,
		HandoffGit:        handoffGit,
		Failures:          forge.Failures,
		Fleet:             func() config.Settings { s, _ := config.Load(); return s },
		DiffStat:          diffStat,
		Orphans:           pruneOrphans,
		Save:              func(s model.State) error { return store.Save(path, s) },
		Load:              func() (model.State, error) { return store.Open(path) },
		RestoreCmd:        store.RestoreCmd,
		Bell:              setting(config.Path(), func(s config.Settings) bool { return s.Bell }),
		PersistScrollback: setting(config.Path(), func(s config.Settings) int { return s.PersistScrollback }),
		Scrollback:        setting(config.Path(), func(s config.Settings) int { return s.Scrollback }),
		Graphics:          setting(config.Path(), func(s config.Settings) bool { return s.Graphics }),
		Radar:             setting(config.Path(), func(s config.Settings) bool { return s.ConflictRadar }),
		Changes:           gitstat.Changed,
		Conflicts:         gitstat.Conflicts,
		FleetConflicts:    filepath.Join(filepath.Dir(path), "fleet-conflicts.json"),
		MaxRunning:        setting(config.Path(), func(s config.Settings) int { return s.MaxRunning }),
		ResumeAfterLimit:  setting(config.Path(), func(s config.Settings) bool { return s.ResumeAfterLimit }),
		Limits:            trackedLimits(),
		Usage:             usageReader(),
		SaveLimit:         saveLimit,
		Profiles:          func() map[string]config.Profile { s, _ := config.Load(); return s.Profiles },
		ClaudeContinues:   claudeAutoContinue,
		QuietAfter:        setting(config.Path(), func(s config.Settings) time.Duration { return s.QuietAfter }),
		ContinueWhenQuiet: setting(config.Path(), func(s config.Settings) bool { return s.ContinueWhenQuiet }),
		CloseDoneWorkers:  setting(config.Path(), func(s config.Settings) time.Duration { return s.CloseDoneWorkers }),
		ParkIdleAfter:     setting(config.Path(), func(s config.Settings) time.Duration { return s.ParkIdleAfter }),
		ChatContinue:      setting(config.Path(), func(s config.Settings) bool { return s.ChatContinue }),
		RemoteControl:     setting(config.Path(), func(s config.Settings) bool { return s.RemoteControl }),
		Remote:            remoteSetting(),
		RemoteDir:         remote.Dir(),
		Web:               setting(config.Path(), func(s config.Settings) config.WebSettings { return s.Web }),
		DevProxy:          func() config.DevProxySettings { s, _ := config.Load(); return s.DevProxy }(),
		Hosts:             func() []config.Host { s, _ := config.Load(); return s.Hosts },
		DialRemote:        DialRemoteSSH,
		WebPath:           web.Path(),
		Split:             layout.Split,
		Remove:            layout.Remove,
		Checkpoint:        configuredCheckpoint,
		DropTurns:         gitstat.DropTurns,
		EndTurnAt:         gitstat.EndTurnAt,

		StartupPerAgentDelay: setting(config.Path(), func(s config.Settings) time.Duration { return s.StartupPerAgentDelay }),

		SendReviewOnRequest: func() bool { s, _ := config.Load(); return s.SendReviewOnRequest },
		SuggestNext:         func() bool { s, _ := config.Load(); return s.Chat.SuggestNext },
		AwaySummary:         func() bool { s, _ := config.Load(); return s.Chat.AwaySummary },
		Reviews:             forge.Reviews,
		GH:                  forge.Run,

		Worktrees: func(root string) (config.WorktreeSettings, []config.Problem) {
			return config.LoadWorktrees(config.Path(), root)
		},
		Chats:            eventlog.Root(),
		Queues:           filepath.Join(config.StateDir(), "chat-queues.json"),
		StageReports:     filepath.Join(config.StateDir(), "stage-reports"),
		Trees:            filepath.Join(config.StateDir(), "worktree-records.json"),
		AutomationChecks: AutomationChecksPath(),
		Clones:           filepath.Join(config.StateDir(), "clones"),
		Accounts:         filepath.Join(config.StateDir(), "accounts"),
		AcpRegistry:      (&acp.Registry{}).List,
		Monitor:          sectorReader(),
		LoadSample:       loadSample,
		loadSampler:      ls,
	}
}

// restoreRepoRoots sets every loaded tab's RepoRoot, asking each folder
// once and the folders at the same time, a few at once. Only NewWith calls
// it, before anything else reads d.st.
func (d *Daemon) restoreRepoRoots() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	paths := map[string]int{}
	for _, w := range d.st.Workspaces {
		if _, ok := paths[w.Path]; !ok {
			paths[w.Path] = len(paths)
		}
	}
	roots := make([]string, len(paths))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8) // why: one git process per folder; a long tab list must not start hundreds
	for path, i := range paths {
		wg.Go(func() {
			sem <- struct{}{}
			roots[i] = d.repoRoot(ctx, path)
			<-sem
		})
	}
	wg.Wait()
	for i := range d.st.Workspaces {
		d.st.Workspaces[i].RepoRoot = roots[paths[d.st.Workspaces[i].Path]]
	}
}

// NewWith loads state through o.Load and relaunches every saved pane that had
// not exited, using o.RestoreCmd in the pane's saved Cwd. Activities from the
// previous run are dropped, except a finished turn of an agent session that
// resumes: it sits at its prompt with that turn done. A resumed agent that
// was mid-turn gets restartLine typed once it is back (see restartNudge).
//
// A held pane (model.Pane.Held) is relaunched only when its agent session
// can be resumed (store.Resumes). One whose command had exited comes back exited with its code,
// and any other one comes back exited with ExitUnknown, because running its
// command twice may not be safe. Either shows a notice in place of its
// screen, which is not saved.
func NewWith(o Options) (*Daemon, error) {
	st, err := o.Load()
	if err != nil {
		return nil, err
	}
	if st.Daemon == "" {
		st.Daemon = newID()
	}
	saved := st.Activities
	st.Activities = nil
	st.PRs = map[string]model.PR{}
	d := fromState(o, st)
	d.fleetJournal.open(o.FleetMessages)
	d.conflicts.open(o.FleetConflicts)
	d.loadHistory()
	d.restoreRepoRoots()
	d.recheckTrust()
	d.trees.mu.Lock()
	d.treesLoad() // at start, so a file that does not parse is logged then
	d.trees.mu.Unlock()
	d.openClones()
	d.devProxyStop = d.serveDevProxy()
	d.mu.Lock() // watchers of already started panes read d.panes
	defer d.mu.Unlock()
	if !d.resumeOn() {
		for _, p := range d.st.Panes {
			d.consumeResume(p.ID)
		}
	}
	if o.StartupPerAgentDelay != nil {
		d.restoring.delay = o.StartupPerAgentDelay()
	}
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		w.Tabs = slices.DeleteFunc(w.Tabs, func(t model.Tab) bool { return t.Layout == nil })
		if tabIndex(w, w.ActiveTab) < 0 && len(w.Tabs) > 0 {
			w.ActiveTab = w.Tabs[0].ID
		}
	}
	var gone []string
	for i := range d.st.Panes {
		p := &d.st.Panes[i]
		if p.ScrollbackFile != "" {
			if err := os.Remove(p.ScrollbackFile); err != nil && !os.IsNotExist(err) {
				log.Printf("scrollback restore cleanup: %v", err)
			}
			gone = append(gone, p.ID)
			continue
		}
		if p.Exited && !p.Held {
			gone = append(gone, p.ID) // saved by an older daemon, which kept exited panes
			continue
		}
		if b := agent.Identify(model.ReportedName(p.Provider), ""); b != "" {
			p.Provider, p.ResumeCmd = b, nil // saved when a report named a built-in agent
		}
		agyRepair(p)
		// why: argv cannot tell, since `claude --resume s` restores to the same argv.
		resumes := store.Resumes(*p)
		if model.ReportedName(p.Provider) != "" && !resumes {
			d.clearReported(p)
		}
		if p.Held && (p.Exited || !resumes) {
			d.panes[p.ID] = d.stoppedPane(p)
			d.sizes[p.ID] = [2]int{defaultCols, defaultRows}
			continue
		}
		if d.restoreParked(p, saved) {
			d.sizes[p.ID] = [2]int{defaultCols, defaultRows}
			continue
		}
		if d.restoring.delay > 0 && (resumes || model.IsAgent(p.Provider) && len(p.Cmd) > 0) {
			if w := d.workspace(p.WorkspaceID); w == nil || w.Lane.PendingAdvance == nil {
				d.restoring.pending = append(d.restoring.pending, p.ID)
				continue
			}
		}
		if err := d.restorePane(*p, saved); err != nil {
			log.Printf("restore pane %s: %q", p.ID, err)
			gone = append(gone, p.ID)
			continue
		}
	}
	for _, id := range gone {
		closeAll(d.removePane(id))
	}
	d.loadChats()
	d.loadQueues()
	for _, p := range d.st.Panes {
		if p.CacheExpires.After(time.Now()) {
			d.cacheTimer(p.ID, p.CacheExpires)
		}
	}
	d.tidy()
	d.st.Closed = model.PruneClosed(d.st.Closed, time.Now())
	for i := range d.st.Closed {
		d.st.Closed[i].Gone = !isDir(d.st.Closed[i].Folder())
	}
	d.restoring.saved = saved
	d.orderRestores()
	d.restoreNext()
	d.restoreStageSignOffs()
	d.resumeStageAdvances()
	d.mendFleetPlans()
	return d, nil
}

// fromState is a daemon holding st and no panes.
func fromState(o Options, st model.State) *Daemon {
	st.Starts = maps.Clone(st.Starts)
	// Older state has only live tabs and the bounded reopen archive.
	// Retain those identities before startup can prune either of them.
	remember := func(w model.Workspace, name string) {
		if !w.ClientID {
			return
		}
		if st.Starts == nil {
			st.Starts = map[string]model.TabStart{}
		}
		if _, ok := st.Starts[w.ID]; !ok {
			st.Starts[w.ID] = model.TabStart{SessionID: w.SessionID, SessionName: name, Parent: w.Parent}
		}
	}
	for _, w := range st.Workspaces {
		name := ""
		if s := st.Session(w.SessionID); s != nil {
			name = s.Name
		}
		remember(w, name)
	}
	for _, c := range st.Closed {
		remember(c.Tab, c.Session)
	}
	st.DevProxyPort = 0 // A handoff's listener belongs to the sending daemon.
	st.Load = nil       // Freshly sampled by this daemon.
	if o.StatsInterval == 0 {
		o.StatsInterval = 30 * time.Second
	}
	if o.Branch == nil {
		o.Branch = gitBranch
	}
	if st.Stats == nil {
		st.Stats = map[string]model.BranchStats{}
	}
	d := &Daemon{o: o, st: st, panes: map[string]Pane{}, sizes: map[string][2]int{}, inputs: map[string]chan []byte{}, holds: map[string]chan chan []byte{}, clients: map[*client]struct{}{}, watchers: map[*client]struct{}{}, resumed: map[string]time.Time{}, chats: map[string]*chat{}}
	// What the user saw before a restart stays seen.
	// shortcut: FocusedAt is per tab, so looking at one pane of a split marks
	// them all seen across a restart; save it per pane if that loses a turn.
	for _, p := range st.Panes {
		if w := d.workspace(p.WorkspaceID); w != nil {
			d.attnOf(p.ID).seen = w.FocusedAt
		}
	}
	for id := range o.Providers {
		if _, ok := knownProviderSpecs[id]; ok {
			d.providerPath = readProviderSearchPath()
			break
		}
	}
	if o.loadSampler != nil {
		o.loadSampler.owners = d.paneLoadOwners
	}
	d.prs = prPoll{seen: map[string]*prSeen{}, sent: map[string][]string{}, red: map[string]prRed{}, wake: make(chan struct{}, 1)}
	d.mail = newMail()
	d.adoptStagePanes()
	if d.o.Fleet != nil {
		d.refreshFaces("")
	}
	// A handoff preserves live background work. NewWith drops activities
	// before calling fromState because it relaunches the saved processes.
	for _, a := range st.Activities {
		if a.State == model.StateWorking && a.Background {
			if d.live.background == nil {
				d.live.background = map[string]bool{}
			}
			d.live.background[a.PaneID] = true
		}
	}
	return d
}

// tidy drops sessions and tasks nothing refers to and fixes titles and
// orders once the panes are in. Callers hold d.mu.
func (d *Daemon) tidy() {
	d.adopt()
	// A chat tab whose chat did not load has nothing to show.
	d.st.Workspaces = slices.DeleteFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.Chat != "" && d.chats[w.Chat] == nil })
	d.st.Sessions = slices.DeleteFunc(d.st.Sessions, func(s model.Session) bool {
		return len(s.Remotes) == 0 && // a shared session's tabs may all be on other hosts
			!slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.SessionID == s.ID }) &&
			!slices.ContainsFunc(d.st.Projects, func(p model.Project) bool { return p.SessionID == s.ID }) &&
			!slices.ContainsFunc(d.st.Tasks, func(t model.Task) bool { return t.SessionID == s.ID })
	})
	d.st.Tasks = slices.DeleteFunc(d.st.Tasks, func(t model.Task) bool { return d.st.Session(t.SessionID) == nil })
	d.retitle()
	d.fixOrders()
}

// Serve accepts clients until ctx is done, then saves state and closes panes.
func (d *Daemon) Serve(ctx context.Context, ln net.Listener) error {
	var settings config.Settings
	if d.o.Fleet != nil {
		settings = d.o.Fleet()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.mu.Lock()
	d.ln, d.stop, d.served = ln, cancel, ctx
	d.automations.settings = settings
	d.lines = &web.Server{Version: Build, Control: localCtl{ctlHub{d}}, Fleet: ctlHub{d}, Diag: ctlHub{d}, Usage: d.o.Usage}
	d.awakeWake = make(chan struct{}, 1)
	d.mu.Unlock()
	context.AfterFunc(ctx, func() {
		ln.Close()
		d.lines.Close()
		d.mu.Lock()
		d.stopRestores()
		d.mu.Unlock()
	})
	d.radar.mu.Lock()
	d.radar.ctx = ctx
	d.radar.mu.Unlock()
	d.recordHome() // the fs commands' guard; its error answers each one
	d.loadParliaments()
	var wg sync.WaitGroup
	if len(settings.Automations) > 0 {
		wg.Go(func() { d.automationLoop(ctx) })
	}
	wg.Go(func() { d.statsLoop(ctx) })
	wg.Go(func() { d.refsLoop(ctx, refsEvery) })
	wg.Go(func() { d.prLoop(ctx) })
	wg.Go(func() { d.groupPRLoop(ctx) })
	wg.Go(func() { d.fleetLimitsLoop(ctx) })
	if d.o.Fleet != nil {
		wg.Go(func() { d.facesLoop(ctx) })
	}
	wg.Go(func() { d.settleLoop(ctx) })
	wg.Go(func() { d.noteOrphans(ctx) })
	wg.Go(func() { d.trashLoop(ctx) })
	if d.o.UpdateScreenPatterns != nil {
		wg.Go(func() { d.o.UpdateScreenPatterns(ctx) })
	}
	wg.Go(func() { d.historyLoop(ctx, historyEvery) })
	wg.Go(func() { d.livenessLoop(ctx) }) // waited for: tests swap the globals it reads
	wg.Go(func() { d.secretLoop(ctx) })
	wg.Go(func() { d.remoteLoop(ctx) })
	wg.Go(func() { d.tailscaleLoop(ctx) })
	wg.Go(func() { d.webLoop(ctx) })
	wg.Go(func() { d.devProxyLoop(ctx) })
	wg.Go(func() { d.keepAwakeLoop(ctx) })
	if d.o.LoadSample != nil {
		// Off wg so a stalled statfs on a hung mount never blocks daemon shutdown.
		go d.loadLoop(ctx)
	}

	var acceptErr error
	for {
		nc, err := ln.Accept()
		if err != nil {
			if d.gate.wait(err) {
				continue // a handoff paused accepting and failed
			}
			if ctx.Err() == nil {
				acceptErr = err
			}
			break
		}
		wg.Go(func() { d.serveConn(ctx, nc) })
	}
	cancel()
	wg.Wait()
	d.worktreeJobs.Wait()
	d.provCache.stop()
	d.shutdown()
	return acceptErr
}

func (d *Daemon) shutdown() {
	defer d.closeFleetJournal()
	d.refusalJobs.Wait() // they write to Errors
	if d.devProxyStop != nil {
		d.devProxyStop()
	}
	d.mu.Lock()
	d.stopRestores()
	d.mu.Unlock()
	d.closeChats()
	d.sendMu.Lock()
	d.saveMu.Lock()
	d.mu.Lock()
	for _, r := range d.lim.pending {
		r.stop()
	}
	clear(d.lim.pending)
	if d.handedOff {
		// The state and panes are the new daemon's now.
		d.mu.Unlock()
		d.saveMu.Unlock()
		d.sendMu.Unlock()
		d.o.Errors.Close(time.Second)
		d.o.Timing.Close(time.Second)
		return
	}
	for _, t := range d.mail.wake {
		t.Stop()
	}
	clear(d.mail.wake)
	var qData []byte
	var qGen uint64
	if d.o.Queues != "" {
		qData, qGen = d.queuesJSON()
	}
	d.closing = true
	s, live := d.storedStateNoCwd()
	sources := d.historySources(s)
	panes := slices.Collect(maps.Values(d.panes))
	d.mu.Unlock()
	if d.o.Queues != "" {
		d.writeQueues(qData, qGen)
	}
	d.sendMu.Unlock()
	fillCwds(&s, live)
	captureHistory(&s, sources)
	d.mu.Lock()
	d.cacheHistory(&s, sources)
	d.mu.Unlock()
	if err := d.o.Save(s); err != nil {
		log.Printf("save state: %q", err)
	}
	d.saveMu.Unlock()
	d.parl.step.Lock() // a parliament's step under way saves its run first
	d.parl.step.Unlock()

	var wg sync.WaitGroup
	for _, p := range panes {
		wg.Go(func() { p.Close() })
	}
	wg.Wait()
	d.o.Errors.Close(time.Second)
	d.o.Timing.Close(time.Second)
}

// client is one connection's outbound queue. Bursts coalesce: a pending
// StateMsg is built from the current state when the writer gets to it, and a
// newer Frame for a pane replaces an unsent older one. The writer sends a
// GUI of FrameRows' Level each Frame as a proto.Diff from the last one it
// sent of that pane.
type client struct {
	conn    *proto.Conn
	nc      net.Conn // for write deadlines
	session string   // the session a GUI shows, from SessionShow; guarded by Daemon.mu
	focus   string   // the pane a GUI shows focused in a focused window, from SeePane; guarded by Daemon.mu
	// view is the panes a GUI draws, from proto.View, nil for one below
	// that Level, which gets every pane's frames; live is those of them it
	// gets at the live screen, from View.Live. Both guarded by Daemon.mu.
	view    map[string]bool
	live    map[string]bool
	pages   bool     // a GUI on another machine that takes OpenPage, from PageWindow; guarded by Daemon.mu
	secrets []string // files given to it by AnswerRequest, which go with it; guarded by Daemon.mu
	used    uint64   // orders the GUIs by when each was last focused or typed into; guarded by Daemon.mu
	level   int      // the client's Hello.Level
	diffs   bool     // the GUI takes FrameRows
	moves   bool     // the GUI takes FocusDir
	wake    chan struct{}
	mu      sync.Mutex
	state   bool
	frames  map[string]proto.Frame
	// sample is the newest MonitorSample not yet sent: a slow window
	// gets the latest reading, never a backlog.
	sample *proto.MonitorSample
	load   *proto.LoadMsg // newest unsent sample, including a clear
	// fresh is the panes whose next frame goes whole: they left the view,
	// or came back into it.
	fresh map[string]bool
	msgs  []any
}

func (c *client) push(f func()) {
	c.mu.Lock()
	f()
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// queue adds m to the unsent messages, or disconnects a client that has let
// maxQueued pile up.
func (c *client) queue(m any) {
	c.push(func() {
		if len(c.msgs) >= maxQueued {
			c.conn.Close()
			return
		}
		c.msgs = append(c.msgs, m)
	})
}

func (d *Daemon) stateMsg(level int) proto.StateMsg {
	d.mu.Lock()
	s := d.snapshot()
	d.mu.Unlock()
	return proto.StateMsg{State: forLevel(s, level), Level: proto.Level, Build: Build}
}

func (d *Daemon) writeLoop(c *client, done <-chan struct{}) {
	sent := map[string]proto.Frame{} // what the GUI holds, for diffs
	for {
		select {
		case <-c.wake:
		case <-done:
			return
		}
		c.mu.Lock()
		load := c.load
		c.load = nil
		state, frames, fresh, msgs, reading := c.state, c.frames, c.fresh, c.msgs, c.sample
		c.state, c.frames, c.fresh, c.msgs, c.sample = false, map[string]proto.Frame{}, nil, nil, nil
		c.mu.Unlock()
		var out []any
		// Build all GUI Sync replies and the pending push from one
		// snapshot. It includes any load we just drained, and no older
		// snapshot can be waiting in the next batch.
		var snapshot any
		if state {
			snapshot = d.stateMsg(c.level)
			out = append(out, snapshot)
		}
		for i, m := range msgs {
			if _, ok := m.(proto.Sync); ok {
				if snapshot == nil {
					snapshot = d.stateMsg(c.level)
				}
				msgs[i] = snapshot
			}
		}
		if snapshot == nil && load != nil {
			out = append(out, *load)
		}
		for id := range fresh {
			delete(sent, id)
		}
		for id, f := range frames {
			if !c.diffs {
				out = append(out, f)
				continue
			}
			var m any = f
			if old, ok := sent[id]; ok {
				m = proto.Diff(&old, f)
			}
			if m != nil {
				out = append(out, m)
			}
			sent[id] = f
		}
		if reading != nil {
			out = append(out, *reading)
		}
		for _, m := range append(out, msgs...) {
			c.nc.SetWriteDeadline(time.Now().Add(time.Duration(writeTimeout.Load())))
			if err := c.conn.Send(m); err != nil {
				c.conn.Close()
				return
			}
		}
	}
}

// serveConn requires Hello first. Only Kind "gui" receives StateMsg, Frame
// and PaneExited pushes, and "watch" the first and last of those; every kind
// gets Error replies to failed requests. Any Hello.Level of proto.Version is
// served; see proto.Version for what that asks of a new message type. A hook
// of any Version is served too, its AgentEvents alone. On Linux a client
// that opens with '{' speaks the web protocol as JSON lines instead.
func (d *Daemon) serveConn(ctx context.Context, nc net.Conn) {
	ctx = withOrigin(ctx, model.OriginLocal) // the local socket is the local user (B2)
	var skillshareCalls skillshareCalls
	defer skillshareCalls.close()
	var cancelSearch context.CancelFunc
	defer func() {
		if cancelSearch != nil {
			cancelSearch()
		}
	}()
	defer nc.Close()
	raw := nc // why: jsonClient replaces nc below, while this closure may already run
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	nc, isJSON, err := jsonClient(nc)
	if err != nil {
		return
	}
	if isJSON {
		d.lines.ServeLines(nc)
		return
	}
	conn := proto.NewConn(nc)
	defer conn.Close()
	m, err := conn.Recv()
	if err != nil {
		return
	}
	hello, ok := m.(proto.Hello)
	if ok && hello.Kind == "handoff" {
		// why: before the Version check, since the new daemon may be a
		// build of another Version; the handoff has its own. Shutdown
		// waits for it: closing it after Commit would read as the new
		// daemon dying and resume these panes under two readers.
		stop()
		d.serveHandoff(nc, conn, hello.Level)
		return
	}
	// A hook of another Version is served: its AgentEvent never changes.
	foreign := ok && hello.Version != proto.Version
	if !ok || foreign && hello.Kind != "hook" {
		if ok, held := refusals.Allow(fmt.Sprint(hello.Version), time.Now()); ok {
			log.Printf("client refused: protocol version %d, want %d%s", hello.Version, proto.Version, heldNote(held))
		}
		conn.Send(proto.Refusal())
		// why: Windows resets a socket closed with input unread, and the reset can drop the refusal.
		nc.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		io.Copy(io.Discard, nc)
		return
	}
	if foreign {
		d.foreignHook(hello.Version)
	}

	c := &client{conn: conn, nc: nc, level: hello.Level, wake: make(chan struct{}, 1), frames: map[string]proto.Frame{}}
	defer d.dropForms(c)
	defer d.dropAsks(c)
	defer d.dropPages(c)
	cid := newID()[:6]
	// errs keeps an input flood into a pane that stopped reading from
	// logging a line per message.
	errs := logs.Limiter{Every: 10 * time.Second}
	peer := 0
	if hello.Kind == "hook" {
		peer = peerPID(nc)
	}
	if hello.Kind != "hook" { // one connection per agent event
		kind := clientKind(hello.Kind)
		log.Printf("client %s: %s connected", cid, kind)
		defer func() { log.Printf("client %s: %s disconnected: %q", cid, kind, err) }()
	}
	done := make(chan struct{})
	defer close(done)
	defer d.dropRemoteDevClient(c)
	go d.writeLoop(c, done)
	// ChatReads and ChatSubscribes run in order off the loop: one that
	// reads a big transcript must not hold up the keys sent after it.
	reads := make(chan any, 64)
	defer close(reads)
	go func() {
		for r := range reads {
			if s, ok := r.(proto.ChatSubscribe); ok {
				d.chatSubscribe(ctx, c, s)
				continue
			}
			reply, _ := d.chatRequest(ctx, r)
			c.queue(reply)
		}
		d.dropSubs(c) // after the last subscribe, so none outlives the client
	}()

	if hello.Kind == "gui" {
		if err := d.firstSession(ctx, hello.Cwd, hello.Session); err != nil {
			c.queue(proto.Error{Message: err.Error()})
		}
		type connectReq struct {
			id         string
			p          Pane
			live       bool
			prevOff    int
			prevPushed uint64
		}
		var reqs []connectReq
		d.mu.Lock()
		d.clients[c] = struct{}{}
		d.use(c)
		if hello.Level >= proto.Since(proto.View{}) {
			c.view = map[string]bool{}
		}
		c.diffs = hello.Level >= proto.Since(proto.FrameRows{})
		c.moves = hello.Level >= proto.Since(proto.FocusDir{})
		c.push(func() { c.state = true })
		for id, p := range d.panes {
			if c.shows(id) {
				off, pushed := d.viewState(id)
				reqs = append(reqs, connectReq{id: id, p: p, live: c.live[id], prevOff: off, prevPushed: pushed})
			}
		}
		d.mu.Unlock()
		if len(reqs) > 0 {
			type captured struct {
				req       connectReq
				frame     proto.Frame
				newOff    int
				newPushed uint64
			}
			out := make([]captured, len(reqs))
			for i, r := range reqs {
				f, newOff, newPushed := captureViewFrame(r.id, r.p, r.live, r.prevOff, r.prevPushed)
				out[i] = captured{req: r, frame: f, newOff: newOff, newPushed: newPushed}
			}
			d.mu.Lock()
			if _, ok := d.clients[c]; ok {
				for _, item := range out {
					if d.panes[item.req.id] == item.req.p {
						d.updateView(item.req.id, item.req.live, item.req.prevOff, item.req.prevPushed, item.newOff, item.newPushed)
					}
				}
				c.push(func() {
					for _, item := range out {
						if d.panes[item.req.id] == item.req.p && c.shows(item.req.id) && c.live[item.req.id] == item.req.live {
							c.frames[item.req.id] = item.frame
						}
					}
				})
			}
			d.mu.Unlock()
		}
		defer func() {
			d.unwatchMonitor(c)
			d.mu.Lock()
			delete(d.clients, c)
			d.awayLooks(c.focus)
			if c.session != "" && !d.closing {
				d.changed() // Session.Windows drops
			}
			d.mu.Unlock()
		}()
	}
	if hello.Kind == "watch" {
		d.mu.Lock()
		d.watchers[c] = struct{}{}
		c.push(func() { c.state = true })
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			delete(d.watchers, c)
			d.mu.Unlock()
		}()
	}

	var sendWaits sync.WaitGroup
	defer sendWaits.Wait()
	connCtx, connCancel := context.WithCancel(ctx)
	var journalReads chan proto.FleetMessages
	defer func() {
		connCancel()
		if journalReads != nil {
			close(journalReads)
		}
	}()

	for {
		var m any
		m, err = conn.Recv()
		if err != nil {
			return
		}
		if _, ok := m.(proto.AgentEvent); foreign && !ok {
			continue
		}
		if ev, ok := m.(proto.AgentEvent); ok {
			pane, server, nested := d.codexRoute(ev, peer)
			if nested || !server && d.nestedHook(ev, peer) {
				if ok, held := nestedDrops.Allow(ev.Pane, time.Now()); ok {
					log.Printf("pane %s: dropped a %s hook from an agent its agent started%s", ev.Pane, ev.Provider, heldNote(held))
				}
				continue
			}
			if server && pane == "" {
				if ok, held := nestedDrops.Allow(ev.Pane, time.Now()); ok {
					log.Printf("pane %s: dropped a codex hook from a shared app-server: no single Codex pane holds its session or folder%s", ev.Pane, heldNote(held))
				}
				continue
			}
			if server {
				ev.Pane = pane
				m = ev
			}
		}
		if _, ok := m.(proto.Sync); ok {
			if hello.Kind == "gui" {
				c.queue(proto.Sync{}) // writeLoop snapshots alongside load pushes
			} else {
				c.queue(d.stateMsg(c.level))
			}
			continue
		}
		if request, ok := m.(proto.Tmux); ok {
			output, err := d.tmux(request)
			result := proto.TmuxResult{Output: output}
			if err != nil {
				result.Error = err.Error()
			}
			c.queue(result)
			continue
		}
		if s, ok := m.(proto.SearchAll); ok {
			if cancelSearch != nil {
				cancelSearch()
			}
			searchCtx, cancel := context.WithCancel(ctx)
			cancelSearch = cancel
			if hello.Level >= proto.Since(s) && s.Query != "" {
				go d.searchAll(searchCtx, s, func(r proto.SearchAllResult) { c.queue(r) })
			}
			continue
		}
		if q, ok := m.(proto.Commands); ok {
			c.queue(d.commands(q))
			continue
		}
		if q, ok := m.(proto.FleetMessages); ok {
			if journalReads == nil {
				journalReads = make(chan proto.FleetMessages, 1)
				go func() {
					for q := range journalReads {
						if connCtx.Err() != nil {
							return
						}
						c.queue(d.readFleetMessages(q, hello.Level))
					}
				}()
			}
			select {
			case journalReads <- q:
			default:
				c.queue(proto.FleetMessagesResult{ID: q.ID, Err: "fleet journal read queue is full"})
			}
			continue
		}
		if s, ok := m.(proto.Search); ok {
			c.queue(d.search(s)) // a reply to this client alone
			continue
		}
		if q, ok := m.(proto.WorktreeQuery); ok {
			// A reply to this client alone, off the loop: a move preview waits
			// on other tabs' chats and runs git, and the keys sent after it must not.
			go func() { c.queue(d.worktreeQuery(ctx, q)) }()
			continue
		}
		if h, ok := m.(proto.HostCheck); ok {
			c.queue(proto.HostCheckResult{Problems: CheckStart(ctx, h)}) // a reply to this client alone
			continue
		}
		if s, ok := m.(proto.SyncRemoteDev); ok {
			d.syncRemoteDev(c, s)
			continue
		}
		if s, ok := m.(proto.Scrollback); ok {
			if hello.Level < proto.Since(s) {
				c.queue(proto.Error{Message: "scrollback needs protocol level 56"})
			} else {
				c.queue(d.scrollback(s))
			}
			continue
		}
		if t, ok := m.(proto.Text); ok {
			c.queue(d.text(t))
			continue
		}
		if f, ok := m.(proto.Favicon); ok {
			c.queue(favicon(f)) // a reply to this client alone
			continue
		}
		if a, ok := m.(proto.AgentAvatar); ok {
			c.queue(d.agentAvatar(a)) // a reply to this client alone
			continue
		}
		if w, ok := m.(proto.WorkspaceImage); ok {
			d.queueWorkspaceImage(connCtx, w, func(res proto.WorkspaceImageResult) { c.queue(res) })
			continue
		}
		if f, ok := m.(proto.ReadFile); ok {
			go func() { c.queue(answerReadFile(f)) }() // a reply to this client alone; a disk may be slow
			continue
		}
		if r, ok := m.(proto.Skillshare); ok {
			skillshareCalls.request(ctx, d, r, func(m any) { c.queue(m) })
			continue
		}
		if i, ok := m.(proto.Image); ok {
			c.queue(d.image(i)) // a reply to this client alone
			continue
		}
		if p, ok := m.(proto.PasteImage); ok {
			c.queue(d.pasteImage(p)) // a reply to this client alone
			continue
		}
		if s, ok := m.(proto.SecretSave); ok {
			c.queue(d.saveSecret(s)) // a reply to this client alone
			continue
		}
		if r, ok := m.(proto.ChatRead); ok {
			reads <- r // a reply to this client alone
			continue
		}
		if r, ok := m.(proto.ChatSubscribe); ok {
			reads <- r
			continue
		}
		if r, ok := m.(proto.ChatRewindCheck); ok {
			go func() { c.queue(d.chatRewindCheck(ctx, r)) }() // a reply to this client alone; git may take a moment
			continue
		}
		if a, ok := m.(proto.ChatAside); ok {
			go func() { c.queue(d.chatAside(ctx, a)) }() // a reply to this client alone, once its agent is done
			continue
		}
		if f, ok := m.(proto.ChatFind); ok {
			go func() { c.queue(d.chatFind(f)) }() // a reply to this client alone; a pane chat's reads its whole transcript
			continue
		}
		if s, ok := m.(proto.ServerStop); ok {
			go func() { c.queue(d.serverStop(ctx, s)) }() // a reply to this client alone, once it stopped or the grace ran out
			continue
		}
		if s, ok := m.(proto.ChatSuggest); ok {
			go func() { c.queue(d.chatSuggest(ctx, s)) }() // a reply to this client alone, once the agent answered
			continue
		}
		if a, ok := m.(proto.ChatAwayDismiss); ok {
			d.mu.Lock()
			d.awayDrop(a.Chat)
			d.mu.Unlock()
			continue
		}
		if reply, ok := d.chatRequest(ctx, m); ok {
			c.queue(reply) // a reply to this client alone
			continue
		}
		if r, ok := m.(proto.AgentExplain); ok {
			c.queue(d.agentExplain(r))
			continue
		}
		if r, ok := m.(proto.Read); ok {
			c.queue(d.read(r)) // a reply to this client alone
			continue
		}
		if s, ok := m.(proto.Send); ok && hello.Level >= proto.SendResultLevel {
			if s.Wait {
				sendWaits.Go(func() {
					res, err := d.sendReportAck(connCtx, s, func() { c.queue(proto.SendResult{Pane: s.Pane, Queued: true, Accepted: true}) })
					if err != nil {
						c.queue(proto.Error{Message: err.Error()})
						return
					}
					c.queue(res)
				})
				continue
			}
			if hello.Kind == "gui" {
				// Enqueue synchronously on the connection loop so two quick
				// submits to one pane never race into reverse queue order;
				// only the wait runs off the loop.
				notify, imm, err := d.startSend(s)
				if err != nil {
					c.queue(proto.SendResult{Pane: s.Pane, Err: err.Error()})
					continue
				}
				if imm != nil {
					c.queue(*imm)
					continue
				}
				sendWaits.Go(func() {
					res, err := d.finishSend(connCtx, s, notify)
					if err != nil {
						c.queue(proto.SendResult{Pane: s.Pane, Err: err.Error()})
						return
					}
					c.queue(res)
				})
				continue
			}
			res, err := d.sendReport(connCtx, s)
			if err != nil {
				c.queue(proto.Error{Message: err.Error()})
			} else {
				c.queue(res)
			}
			continue
		}
		if f, ok := m.(proto.OpenForm); ok {
			if err := d.openForm(c, f); err != nil {
				c.queue(proto.Error{Message: err.Error()})
			}
			continue
		}
		if r, ok := m.(proto.OpenRequest); ok {
			if err := d.openRequest(c, r); err != nil {
				c.queue(proto.Error{Message: err.Error()})
			}
			continue
		}
		if _, ok := m.(proto.PageWindow); ok {
			d.mu.Lock()
			c.pages = hello.Kind == "gui"
			d.mu.Unlock()
			continue
		}
		if p, ok := m.(proto.OpenPage); ok {
			d.openPage(c, p)
			continue
		}
		if p, ok := m.(proto.PageOpened); ok {
			d.pageOpened(c, p)
			continue
		}
		if w, ok := m.(proto.MonitorWatch); ok {
			if hello.Kind == "gui" && hello.Level >= proto.MonitorLevel {
				d.watchMonitor(ctx, c, w.WorkspaceID, w.Interval)
			}
			continue
		}
		if v, ok := m.(proto.View); ok {
			if hello.Kind == "gui" {
				d.setView(c, v.Panes, v.Live)
			}
			continue
		}
		if see, ok := m.(proto.SeePane); ok && hello.Kind == "gui" && hello.Level >= proto.SeeFocusLevel {
			d.mu.Lock()
			was := c.focus
			c.focus = see.Pane
			if see.Pane != "" {
				d.use(c)
			}
			d.awayLooks(was)
			d.awayLooks(see.Pane)
			d.mu.Unlock()
		}
		if show, ok := m.(proto.SessionShow); ok && hello.Kind == "gui" {
			if err := d.sessionShow(c, show.SessionID); err != nil {
				c.queue(proto.Error{Message: err.Error()})
			}
			continue
		}
		if g, ok := m.(proto.MergeWhenGreen); ok {
			why := ""
			if g.On {
				why = d.notUser(hello.Kind, socketPeer(raw))
			}
			if why != "" {
				log.Printf("client %s: merge when green for tab %s refused: %s", cid, g.WorkspaceID, why)
				err = errors.New("merge when green: " + why)
			} else {
				err = d.setMergeWhenGreen(g)
			}
			if err != nil {
				c.queue(proto.Error{Message: err.Error()})
			}
			continue
		}
		if _, ok := m.(proto.RespawnAs); ok && hello.Kind != "gui" {
			c.queue(proto.Error{Message: "Respawn as needs a GUI connection"})
			continue
		}
		if hello.Kind == "gui" {
			switch request := m.(type) {
			case proto.DeleteWorkspace, proto.DeleteWorktree, proto.RespawnAs:
				d.worktreeJobs.Go(func() {
					if err := d.handle(ctx, request); err != nil {
						c.queue(proto.Error{Message: err.Error()})
					}
					if _, orphan := request.(proto.DeleteWorktree); orphan {
						c.queue(d.worktreeQuery(ctx, proto.WorktreeQuery{Orphans: true}))
					}
				})
				continue
			}
		}
		var answerPane string
		if hello.Kind == "gui" && hello.Level >= proto.SendResultLevel {
			switch a := m.(type) {
			case proto.Answer:
				answerPane = a.Pane
			case proto.Press:
				answerPane = a.Pane
			case proto.FormAnswer:
				d.mu.Lock()
				if fi := slices.IndexFunc(d.st.Forms, func(f model.Form) bool { return f.ID == a.ID }); fi >= 0 {
					answerPane = d.st.Forms[fi].PaneID
				}
				d.mu.Unlock()
			}
		}
		start := time.Now()
		herr := d.handle(ctx, m)
		if answerPane != "" {
			if herr != nil {
				c.queue(proto.SendResult{Pane: answerPane, Err: herr.Error()})
			} else {
				c.queue(proto.SendResult{Pane: answerPane, Delivered: true})
			}
		}
		if in, ok := m.(proto.Input); ok && herr == nil {
			d.mu.Lock()
			d.use(c)
			d.mu.Unlock()
			d.noteUserKey(in.Pane, in.Data) // why: here, not in handle, which the daemon's own typing calls
		}
		if took := time.Since(start); took > slowHandler {
			log.Printf("client %s: %T took %v", cid, m, took.Round(time.Millisecond))
		}
		if herr != nil {
			if errors.As(herr, new(checkError)) {
				// runCheck logs a failed check, once an hour
			} else if ok, held := errs.Allow(fmt.Sprintf("%T", m), start); ok {
				log.Printf("client %s: %T: %q%s", cid, m, herr, heldNote(held))
			}
			c.queue(proto.Error{Message: herr.Error()})
		}
	}
}

// queueInput writes data to pane's input. With gen set, it refuses with
// errOtherInput unless pane's key count is still *gen, and moves *gen on
// past data: the check and the write are one step, so no key gets between.
func (d *Daemon) queueInput(pane string, data []byte, gen *uint64) error {
	// why: queued under d.mu, so a handoff, which holds it, takes
	// every byte queued before it and none after.
	d.mu.Lock()
	ch := d.inputs[pane]
	queued := false
	switch {
	case ch == nil:
	case gen != nil && d.live.inputGen[pane] != *gen:
		d.mu.Unlock()
		return errOtherInput
	default:
		select {
		case ch <- data:
			queued = true
			if pressed, _, enter := userKeys(data); pressed {
				if d.live.inputGen == nil {
					d.live.inputGen, d.live.inputAt = map[string]uint64{}, map[string]time.Time{}
				}
				d.live.inputGen[pane]++
				d.live.inputAt[pane] = time.Now()
				if enter {
					if d.live.enterAt == nil {
						d.live.enterAt = map[string]time.Time{}
					}
					d.live.enterAt[pane] = time.Now()
				}
			}
			if gen != nil {
				*gen = d.live.inputGen[pane]
			}
		default:
		}
	}
	d.mu.Unlock()
	if ch == nil {
		return fmt.Errorf("pane %s is not running", pane)
	}
	if !queued {
		return fmt.Errorf("pane %s %w; dropped %d bytes", pane, errInputFull, len(data))
	}
	d.noteInput(pane, data)
	return nil
}

// clientKind is a Hello's Kind for the log: a kind pitwall sends, else
// "other", since a client can send any text.
func clientKind(k string) string {
	switch k {
	case "gui", "cli", "watch", "hook":
		return k
	}
	return "other"
}

// slowHandler is how long one request may take before the log notes it.
const slowHandler = 500 * time.Millisecond

// refusals keeps clients of another Version, and hooks of one, to a log
// line a minute per version: a hook is one connection per agent event.
var refusals = logs.Limiter{Every: time.Minute}

// nestedDrops keeps a nested agent's dropped hooks to a log line a minute
// per pane.
var nestedDrops = logs.Limiter{Every: time.Minute}

// olderNotice is State.Notice once a hook of a newer Version reaches this
// daemon: the binary on PATH was upgraded and the daemon kept running.
const olderNotice = "The daemon is older than pitwall; restart it to finish the upgrade. Run pitwall and choose Restart now."

// foreignHook notes a hook of protocol Version v, which this daemon serves
// anyway: a log line a minute per version, with a count, and for a newer
// v olderNotice, once per daemon.
func (d *Daemon) foreignHook(v int) {
	if ok, held := refusals.Allow(fmt.Sprint("hook ", v), time.Now()); ok {
		log.Printf("hook of protocol version %d served by a daemon of %d%s", v, proto.Version, heldNote(held))
	}
	if v < proto.Version {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.olderNoticed && d.st.Notice == "" {
		d.olderNoticed = true
		d.st.Notice = olderNotice
		d.changed()
	}
}

// resizes keeps a window drag to a log line a second per pane.
var resizes = logs.Limiter{Every: time.Second}

// heldNote is the suffix for a line that a Limiter held others back for.
func heldNote(held int) string {
	if held == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d more since the last line)", held)
}

func (d *Daemon) handle(ctx context.Context, m any) error {
	switch m := m.(type) {
	case proto.AddProject:
		return d.addProject(ctx, m)
	case proto.ForkPane:
		return d.tryForkPane(ctx, m)
	case proto.NewWorkspace:
		return d.newWorkspace(ctx, m)
	case proto.RenameWorkspace:
		return d.renameWorkspace(m)
	case proto.SetProjectAppearance:
		return d.setAppearance(m)
	case proto.SetTabOptions:
		return d.setTabOptions(m)
	case proto.SetTabInbox:
		return d.setTabInbox(m)
	case proto.ReopenTab:
		return d.reopenTab(ctx, m)
	case proto.ForgetTab:
		return d.forgetTab(m)
	case proto.DetachSession:
		return d.editWorkspace(m.WorkspaceID, func(w *model.Workspace) error { w.Detached = m.Detached; return nil })
	case proto.AllowWebAccess:
		return d.allowWebAccess(ctx, m)
	case proto.CloseDoneWorkers:
		return d.closeDoneWorkers(m.WorkspaceID)
	case proto.KillSession:
		return d.killSession(m)
	case proto.FocusSession:
		return d.focusSession(m)
	case proto.FocusDir:
		return d.focusDir(m)
	case proto.NewTab:
		return d.newTab(ctx, m)
	case proto.CloseTab:
		return d.killSession(proto.KillSession{WorkspaceID: m.WorkspaceID})
	case proto.SelectTab:
		return nil // a session has one tab
	case proto.RenameTab:
		return d.renameTab(m)
	case proto.GroupByFolder:
		return d.groupByFolder(ctx, m)
	case proto.SetLayout:
		return d.setLayout(m)
	case proto.DeleteWorkspace:
		return d.deleteWorkspace(ctx, m)
	case proto.DeleteWorktree:
		return d.deleteWorktree(ctx, m)
	case proto.EditScrollback:
		return d.editScrollback(m)
	case proto.ClearPane:
		return d.clearPane(m)
	case proto.OpenPane:
		return d.openPane(m)
	case proto.OpenPopup:
		return d.tryPopup(m)
	case proto.ClosePane:
		return d.closePane(m.Pane)
	case proto.Input:
		if d.holdParked(m.Pane, m.Data) {
			return nil
		}
		p, err := d.pane(m.Pane)
		if err != nil {
			return err
		}
		d.unscroll(m.Pane, p)
		return d.queueInput(m.Pane, m.Data, nil)
	case proto.Resize:
		d.mu.Lock()
		if slices.Contains(d.restoring.pending, m.Pane) {
			d.sizes[m.Pane] = [2]int{m.Cols, m.Rows}
			d.mu.Unlock()
			return nil
		}
		d.mu.Unlock()
		p, err := d.pane(m.Pane)
		if err != nil {
			return err
		}
		if s, ok := p.(interface{ SetCellSize(w, h int) }); ok && m.CellW > 0 && m.CellH > 0 {
			s.SetCellSize(m.CellW, m.CellH)
		}
		if err := p.Resize(m.Cols, m.Rows); err != nil {
			return err
		}
		size := [2]int{m.Cols, m.Rows}
		d.mu.Lock()
		exited := d.inputs[m.Pane] == nil
		old := d.sizes[m.Pane]
		if d.panes[m.Pane] == p {
			d.sizes[m.Pane] = size
		}
		d.mu.Unlock()
		if old != size {
			if ok, held := resizes.Allow(m.Pane, time.Now()); ok {
				log.Printf("pane %s: resized %dx%d to %dx%d%s", m.Pane, old[0], old[1], m.Cols, m.Rows, heldNote(held))
			}
		}
		if exited {
			d.pushFrame(m.Pane, p) // a held pane's watcher has stopped
		}
		return nil
	case proto.Scroll:
		return d.scroll(m)
	case proto.AgentEvent:
		if settled, ok := agent.PiSettled(m.Payload); ok && (m.Provider == model.ProviderPi || m.Provider == model.ProviderOmp) {
			// why: a shutdown that carries the run's result is that agent_settled, then the shutdown.
			if err := d.agentEvent(ctx, proto.AgentEvent{Pane: m.Pane, Provider: m.Provider, Payload: settled}); err != nil {
				return err
			}
		}
		return d.agentEvent(ctx, m)
	case proto.SeePane:
		return d.seePane(m.Pane)
	case proto.RespawnAs:
		return d.respawnAs(ctx, m)
	case proto.AskStatus:
		return d.askStatus(ctx, m)
	case proto.Answer:
		return d.answerNotice(d.remoteAnswer(m.Pane, m.At, m.Allow))
	case proto.Press:
		return d.answerNotice(d.pressOffer(m.Pane, m.At, m.Label))
	case proto.Prompt:
		return d.prompt(m)
	case proto.Send:
		err := d.send(m)
		if err == nil && m.From == "" {
			d.recordPrompt(m.Pane)
		}
		return err
	case proto.Deliver:
		return d.windowDeliver(m)
	case proto.CancelResume:
		return d.cancelResume(m)
	case proto.SecondOpinion:
		return d.secondOpinion(m)
	case proto.CacheRecap:
		return d.cacheRecapRun(m)
	case proto.CouncilStart:
		return d.startCouncil(ctx, m)
	case proto.CouncilStop:
		return d.stopCouncil(m)
	case proto.CouncilSend:
		return d.sendCouncil(m)
	case proto.SetStatus:
		return d.setStatus(m)
	case proto.FormAnswer:
		return d.answerForm(ctx, m)
	case proto.ReopenSignOff:
		return d.reopenStageSignOff(m.WorkspaceID)
	case proto.NewSession:
		return d.newSession(ctx, m)
	case proto.SessionNew:
		return d.sessionNew(ctx, m)
	case proto.SessionRename:
		return d.sessionRename(m)
	case proto.SessionKill:
		return d.sessionKill(m)
	case proto.SessionLink:
		return d.sessionLink(m)
	case proto.SetOrigin:
		return d.setOrigin(m)
	case proto.RemoteWorkers:
		return d.remoteWorkers(m)
	case proto.SyncRemoteDev:
		d.syncRemoteDev(nil, m)
		return nil
	case proto.Reparent:
		return d.reparent(m)
	case proto.SessionOrder:
		return d.sessionOrder(m)
	case proto.SessionShow:
		return errors.New("only a GUI shows a session")
	case proto.SetSessionGroup:
		return d.setSessionGroup(m)
	case proto.MoveSession:
		return d.moveSession(m)
	case proto.MoveGroup:
		return d.moveGroup(m)
	case proto.NewGroup:
		return d.newGroup(m)
	case proto.RenameGroup:
		return d.renameGroup(m)
	case proto.DeleteGroup:
		return d.deleteGroup(m)
	case proto.Unknown:
		return fmt.Errorf("this pitwall daemon is older than the client and does not know %s", m.Name)
	case proto.TriggerAutomation:
		for _, a := range d.automations.settings.Automations {
			if a.Enabled && a.Name == m.Name {
				return d.startAutomation(ctx, a, "manual", "", "", "")
			}
		}
		return fmt.Errorf("no enabled automation %q", m.Name)
	case proto.NewTask:
		return d.newTask(ctx, m)
	case proto.DropTask:
		return d.dropTask(ctx, m)
	case proto.DismissNotice:
		d.mu.Lock()
		defer d.mu.Unlock()
		if m.Notice != "" && d.st.Notice == m.Notice {
			d.st.Notice = ""
			d.changed()
		}
		return nil
	}
	return fmt.Errorf("unexpected message %T", m)
}

func (d *Daemon) addProject(ctx context.Context, m proto.AddProject) error {
	path, err := filepath.Abs(m.Path)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(path); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	root, isGit := d.o.RepoRoot(ctx, path)
	kind := model.ProjectGit
	if !isGit {
		root, kind = path, model.ProjectFolder
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	session, err := d.targetSession(m.SessionID, "")
	if err != nil {
		return err
	}
	for _, p := range d.st.Projects {
		if p.SessionID == session && p.Root == root {
			return fmt.Errorf("project %s is already open", root)
		}
	}
	p := model.Project{ID: newID(), SessionID: session, Name: filepath.Base(root), Root: root, Kind: kind, Color: "neutral"}
	d.st.Projects = append(d.st.Projects, p)
	if kind == model.ProjectFolder {
		d.st.Workspaces = append(d.st.Workspaces, model.Workspace{
			ID: newID(), SessionID: session, ProjectID: p.ID, Name: p.Name, Path: root, RepoRoot: root, UpdatedAt: time.Now(),
			Origin: originOf(ctx), // no Trust: a folder project is no repo top (B2)
		})
	}
	d.changed()
	return nil
}

func (d *Daemon) newWorkspace(ctx context.Context, m proto.NewWorkspace) (result error) {
	if m.Task != "" {
		d.mu.Lock()
		replay, err := d.fleetTaskStart(&m)
		d.mu.Unlock()
		if replay || err != nil {
			return err
		}
	}
	if m.Local && m.Agent == "" && m.Lane == "" && len(m.Cmd) > 0 {
		return errors.New("a local-only worker needs a named agent or a lane, so pitwall can write its prompt")
	}
	unlock, err := d.lockTabStart(ctx, m.ID)
	if err != nil {
		return err
	}
	defer unlock()
	if rest, ok := strings.CutPrefix(m.Root, "~/"); ok {
		// worktree new --host maps the repo here to the same folder under this home.
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		m.Root = filepath.Join(home, rest)
	}
	d.mu.Lock()
	pi := slices.IndexFunc(d.st.Projects, func(p model.Project) bool { return p.ID == m.ProjectID })
	var p model.Project
	ok := pi >= 0
	if ok {
		p = d.st.Projects[pi]
	} else if parent := d.paneTab(m.ParentPane); m.ProjectID == "" && m.Root != "" && parent != nil {
		p, ok = model.Project{SessionID: parent.SessionID, Root: m.Root, Kind: model.ProjectGit}, true
	} else if m.ProjectID == "" && m.Root != "" && d.st.Session(m.SessionID) != nil {
		// A worktree in the requested session's part here, with or without
		// a parent tab on the machine that requested it.
		p, ok = model.Project{SessionID: m.SessionID, Root: m.Root, Kind: model.ProjectGit}, true
	}
	var started bool
	var startErr error
	if ok && m.ID != "" {
		started, startErr = d.startedTab(m.ID, p.SessionID, m.ParentTab)
		if started && m.Task != "" {
			startErr = d.replayFleetTask(m.ParentTab, m.Task, m.ID)
		}
	}
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("no project %s", m.ProjectID)
	}
	if started || startErr != nil {
		return startErr
	}
	var settings config.Settings
	if m.Lane != "" || m.Agent != "" {
		if d.o.Fleet != nil {
			settings = d.o.Fleet()
		}
	}
	if m.Agent != "" && d.o.Limits != nil {
		d.refreshFleetLimits(ctx, settings)
	}
	switch m.Routing {
	case config.RoutingAuto:
		if settings.Fleet.Routing != config.RoutingAuto && d.o.Limits != nil {
			d.refreshFleetLimits(ctx, settings)
		}
		settings.Fleet.Routing = config.RoutingAuto
	case config.RoutingStatic:
		settings.Fleet.Routing = config.RoutingStatic
	case "":
	default:
		return fmt.Errorf("unknown fleet routing %q: use static or auto", m.Routing)
	}
	var namedAgent *preparedAgent
	var brief string
	if m.Agent != "" {
		namedAgent, err = d.prepareNamedAgent(settings, p.Root, p.SessionID, m)
		if err != nil {
			return err
		}
	} else {
		brief, err = d.workspaceBrief(settings, m, p.Root)
		if err != nil {
			return err
		}
	}
	named := m.Name != ""
	if !named {
		m.Name = cmp.Or(m.From.Name(), d.nextWorkspaceName(p.ID))
	}

	path, branch, owned := p.Root, "", ""
	var wt config.WorktreeSettings
	var problems []error
	if p.Kind == model.ProjectGit {
		var err error
		if path, branch, wt, problems, err = d.worktree(ctx, p.Root, m.Name, m.From); err != nil {
			return err
		}
		owned = p.Root
	}
	gitTop := d.gitRoot(ctx, path)
	root := cmp.Or(gitTop, path)
	if namedAgent != nil {
		if err = d.finalizeNamedAgent(namedAgent, path, &m); err != nil {
			if owned != "" {
				d.mu.Lock()
				users := d.st.WorktreeUsers(path, "")
				d.mu.Unlock()
				if len(users) == 0 {
					fresh := m.From.Kind == model.FromNew || m.From.Kind == model.FromRemote
					cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
					defer cancel()
					err = errors.Join(err, d.removeWorktree(cleanup, owned, path, model.PortBlock{}, fresh, true, true, ""))
				}
			}
			return err
		}
	}

	failedStart := false
	top := repoTop(path, gitTop) // its file reads stay off d.mu
	d.mu.Lock()
	defer func() {
		users := d.st.WorktreeUsers(path, "")
		d.mu.Unlock()
		if failedStart && owned != "" {
			if len(users) > 0 {
				// why: a tab opened it since git made it; force would take its work.
				result = errors.Join(result, fmt.Errorf("worktree kept at %s: tabs %s use it", path, strings.Join(users, ", ")))
				return
			}
			// A refused start must not claim its id or leave its new branch
			// blocking a retry. No pane ran, so no teardown is needed. git
			// made the branch of FromNew and FromRemote with -b just now;
			// FromBranch's and FromPR's may hold work and stay.
			fresh := m.From.Kind == model.FromNew || m.From.Kind == model.FromRemote
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			result = errors.Join(result, d.removeWorktree(cleanup, owned, path, model.PortBlock{}, fresh, true, true, ""))
		}
	}()
	if err := ctx.Err(); err != nil {
		failedStart = true
		return err
	}
	if d.closing || d.handedOff {
		failedStart = true
		return errors.New("daemon is closing")
	}
	if d.st.Session(p.SessionID) == nil {
		failedStart = true
		return fmt.Errorf("no session %s", p.SessionID)
	}
	if m.ID != "" {
		// why: the same id may have started while the worktree was made.
		if started, err := d.startedTab(m.ID, p.SessionID, m.ParentTab); started || err != nil {
			if started && m.Task != "" {
				err = d.replayFleetTask(m.ParentTab, m.Task, m.ID)
			}
			return err
		}
	}
	if m.Task != "" {
		// why: another tab may have taken the task while the worktree was made.
		if err := d.canLinkFleetTask(m.ParentTab, m.Task, m.ID); err != nil {
			failedStart = true
			return err
		}
	}
	var reason string
	var route *model.FleetRoute
	if namedAgent == nil {
		reason, route, err = d.routeWorkspace(settings, &m, brief, time.Now())
		if err != nil {
			failedStart = true
			return err
		}
	}
	w := model.Workspace{
		ID: cmp.Or(m.ID, newID()), SessionID: p.SessionID, ProjectID: p.ID, Name: m.Name, NameSet: named, Branch: branch, Path: path, UpdatedAt: time.Now(),
		ClientID:     m.ID != "",
		Automation:   d.automations.workers[m.ID],
		WorktreeRoot: owned, RepoRoot: root,
		FleetMeta: m.FleetMeta,
	}
	w.Parent = d.parentTab(m.ParentPane, w.SessionID)
	if parent := d.workspace(w.Parent); parent != nil {
		w.ProjectID = parent.ProjectID // hang under the parent, in its group or none
	} else if m.ParentTab != "" && m.ParentPane == "" {
		w.Parent, w.RemoteParent = m.ParentTab, true
	}
	if owned != "" {
		w.Ports = portBlock(d.st.Workspaces, wt.PortBase, wt.PortStep)
		if _, statErr := os.Stat(filepath.Join(path, ".git")); statErr == nil {
			if saveErr := teardown.SavePorts(path, w.Ports); saveErr != nil {
				problems = append(problems, fmt.Errorf("save worktree ports: %w", saveErr))
			}
		}
	}
	d.trustNew(ctx, &w, owned != "", top)
	d.st.Workspaces = append(d.st.Workspaces, w)
	err = nil
	if len(problems) > 0 {
		err = fmt.Errorf("worktree %s is ready, but: %w", m.Name, errors.Join(problems...))
	}
	typed, serr := setupInput(wt)
	if serr != nil {
		err = errors.Join(err, serr)
	}
	if typed != nil && len(m.Cmd) > 0 {
		err = errors.Join(err, errors.New("setup not typed: the tab runs a command"))
		typed = nil
	}
	if typed != nil || err != nil || len(m.Cmd) > 0 {
		// The tab opens on a shell with setup typed in, so it runs in view
		// and the shell stays once it ends. A problem shows as the shell's
		// notice: a GUI shows no request's error.
		nw := &d.st.Workspaces[len(d.st.Workspaces)-1]
		if aerr := d.addTab(nw, path, m.Cmd, m.Env); aerr != nil {
			d.st.Workspaces = d.st.Workspaces[:len(d.st.Workspaces)-1]
			failedStart = true
			d.changed()
			return errors.Join(err, aerr)
		} else {
			sp := d.st.Panes[len(d.st.Panes)-1]
			id := sp.ID
			if (m.Lane != "" || m.Agent != "") && len(m.Cmd) > 0 {
				now := time.Now()
				nw.Lane = model.Lane{
					Name: m.Lane, Agent: m.Agent, Driver: m.Driver, Model: sp.Model, Effort: sp.Effort,
					Start: now, OrigStart: now, AttemptStart: now,
					Timebox: m.Timebox, Nudge: m.Nudge, Route: route, Local: m.Local,
				}
				if namedAgent != nil {
					nw.Lane.Effort = cmp.Or(sp.Effort, namedAgent.agent.Effort)
					nw.Lane.Skills = namedAgent.skills
					nw.Lane.SkillWarnings = namedAgent.warnings
					nw.Lane.RouteReason = namedAgent.reason
					var taskStages []string
					if m.Task != "" {
						if owner := cmp.Or(m.ParentTab, nw.Parent); owner != "" {
							plan := d.st.Fleet[owner]
							if t := plan.Task(m.Task); t != nil {
								taskStages = t.Stages
							}
						}
					}
					initLaneStages(&nw.Lane, namedAgent, sp.ID, sp.Model, m.Driver, taskStages, now)
				} else if m.Driver != "" {
					nw.Lane.RouteReason = cmp.Or(reason, "lane preset")
				}
				if m.Nudge == "" && m.Timebox == 0 && m.Lane != "" {
					nw.Lane.Timebox = settings.Fleet.Timebox(m.Lane)
				}
			}
			if typed != nil {
				d.inputs[id] <- typed
			}
			if err != nil {
				d.showNotice(id, d.attnOf(id), vt.Notification{Title: "Worktree setup", Body: err.Error()})
			}
		}
	}
	d.rememberStart(w, m.ParentPane)
	if m.Task != "" {
		err = errors.Join(err, d.linkFleetTask(m.ParentTab, m.Task, w.ID))
	} else if owner := cmp.Or(m.ParentTab, w.Parent); owner != "" && len(m.Cmd) > 0 {
		if task := d.fleetTaskOnBranch(owner, w); task != "" {
			err = errors.Join(err, d.linkFleetTask(owner, task, w.ID))
		}
	}
	if len(m.Cmd) > 0 {
		d.fleetAttempt(d.workspace(w.ID), nil, time.Now())
	}
	d.changed()
	if err != nil {
		return err
	}
	return nil
}

func (d *Daemon) editWorkspace(id string, f func(*model.Workspace) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(id)
	if w == nil {
		return fmt.Errorf("no workspace %s", id)
	}
	if err := f(w); err != nil {
		return err
	}
	d.changed()
	return nil
}

// setLayout takes a layout only when its leaves are exactly the tab's panes:
// one built from stale state could hide a live pane or bring back a closed
// one. The GUI re-reads state when it gets the error.
func (d *Daemon) setLayout(m proto.SetLayout) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	ti := tabIndex(w, m.TabID)
	if ti < 0 {
		return fmt.Errorf("no tab %q in session %s", m.TabID, w.ID)
	}
	t := &w.Tabs[ti]
	want, got := layout.Panes(t.Layout), layout.Panes(m.Layout)
	slices.Sort(want)
	slices.Sort(got)
	if m.Layout == nil || !slices.Equal(got, want) || !sanitize(m.Layout) {
		return fmt.Errorf("layout for tab %s does not match its panes", t.ID)
	}
	t.Layout = m.Layout
	d.changed()
	return nil
}

// minRatio is the smallest share of a split SetLayout keeps; the GUI clamps
// drags to the same value.
const minRatio = 0.05

// sanitize reports whether every split under n has two or more children and
// no leaf has any, and rewrites each split's ratios to sum to 1 with none
// below minRatio before normalizing. A missing or invalid ratio becomes an
// equal share.
func sanitize(n *layout.Node) bool {
	if n.Pane != "" {
		return len(n.Children) == 0
	}
	if len(n.Children) < 2 {
		return false
	}
	r := make([]float64, len(n.Children))
	total := 0.0
	for i, c := range n.Children {
		if c == nil || !sanitize(c) {
			return false
		}
		r[i] = 1 / float64(len(r))
		if len(n.Ratios) == len(r) && n.Ratios[i] >= 0 && !math.IsInf(n.Ratios[i], 0) {
			r[i] = max(n.Ratios[i], minRatio)
		}
		total += r[i]
	}
	for i := range r {
		r[i] /= total
	}
	n.Ratios = r
	return true
}

func (d *Daemon) deleteWorkspace(ctx context.Context, m proto.DeleteWorkspace) error {
	d.mu.Lock()
	w := d.workspace(m.WorkspaceID)
	var ws model.Workspace
	var closing []Pane
	if w != nil {
		ws = *w
		if ws.WorktreeRoot != "" {
			// Finished workers in the folder close now, so they don't hold it.
			closing = d.closeFinishedWorkers(ws.ID)
			if len(closing) > 0 {
				d.changed()
			}
			if users := d.st.WorktreeUsers(ws.Path, ws.ID); len(users) > 0 {
				message := "worktree folder is also used by tabs " + strings.Join(users, ", ") + "; removing it leaves those tabs without their folder"
				if !m.Force {
					err := fmt.Errorf("%s; force is required", message)
					d.st.Notice = "Worktree not removed: " + err.Error()
					d.changed()
					d.mu.Unlock()
					closeAll(closing)
					return err
				}
				log.Print(message)
			}
		}
	}
	d.mu.Unlock()
	closeAll(closing)
	if w == nil {
		return fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	// Only a worktree pitwall created for this session is removed. Sessions
	// can be regrouped anywhere, so neither the group nor the path decides.
	var err error
	if ws.WorktreeRoot != "" {
		// A kept branch is still reported, but the worktree is gone, so the
		// workspace goes too.
		if err = d.removeWorktree(ctx, ws.WorktreeRoot, ws.Path, ws.Ports, m.RemoveBranch, m.Force, m.SkipTeardown, m.Teardown); err != nil && !errors.Is(err, gitstat.ErrBranchKept) {
			return err
		}
		if ws.ClientID {
			// The commit worktree new --host pushed for this tab to start from.
			gitstat.DeleteRef(ctx, ws.WorktreeRoot, gitstat.BaseRef(ws.ID))
		}
	}

	d.mu.Lock()
	closing = d.removeWorkspace(ws.ID)
	d.changed()
	d.mu.Unlock()
	closeAll(closing)
	return err
}

func (d *Daemon) openPane(m proto.OpenPane) error {
	return d.openPaneFile(m, "")
}

func (d *Daemon) openPaneFile(m proto.OpenPane, path string) error {
	_, err := d.openPaneEnv(m, path, nil)
	return err
}

// openPaneEnv opens the pane m asks for, with the scrollback in path when
// set and extra added to its environment, and returns its id.
func (d *Daemon) openPaneEnv(m proto.OpenPane, path string, extra []string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		return "", fmt.Errorf("no workspace %s", m.WorkspaceID)
	}
	if w.Chat != "" {
		return "", errors.New("a chat tab has no panes")
	}
	if w.Monitor {
		return "", errors.New("a Monitor tab has no panes")
	}
	var t *model.Tab
	if ti := tabIndex(w, m.TabID); ti >= 0 {
		t = &w.Tabs[ti]
	} else if m.TabID != "" {
		return "", fmt.Errorf("no tab %s in session %s", m.TabID, w.ID)
	}
	if m.Target != "" && (t == nil || !slices.Contains(layout.Panes(t.Layout), m.Target)) {
		return "", fmt.Errorf("no pane %s in tab %q of session %s", m.Target, m.TabID, w.ID)
	}
	// A split opens where the pane it splits is, which a cd may have moved
	// away from the session's folder.
	cwd := w.Path
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.Target }); i >= 0 && d.st.Panes[i].Cwd != "" {
		if fi, err := os.Stat(d.st.Panes[i].Cwd); err == nil && fi.IsDir() {
			cwd = d.st.Panes[i].Cwd
		}
	}
	id := newID()
	env := append(d.profileEnv(w), extra...)
	if err := d.start(id, m.Cmd, cwd, w.Ports, env); err != nil {
		return "", err
	}
	if path != "" {
		d.cleanScrollback(id, d.panes[id], path)
	}
	sp := paneRecord(id, w.ID, cwd, m.Cmd, env)
	sp.ScrollbackFile = path
	d.st.Panes = append(d.st.Panes, sp)
	leaf := &layout.Node{Pane: id}
	switch {
	case t == nil: // a project's workspace gets its first tab with its first pane
		w.Tabs = append(w.Tabs, model.Tab{ID: newID(), Layout: leaf})
		w.ActiveTab = w.Tabs[len(w.Tabs)-1].ID
	case m.Target == "":
		// No target with panes already open: put the new pane beside the whole tree.
		t.Layout = &layout.Node{Dir: m.Dir, Ratios: []float64{0.5, 0.5}, Children: []*layout.Node{t.Layout, leaf}}
	default:
		t.Layout = d.o.Split(t.Layout, m.Target, id, m.Dir)
	}
	d.changed()
	return id, nil
}

// closePane closes a pane, and its tab and session when it was their last.
func (d *Daemon) closePane(id string) error {
	d.mu.Lock()
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id })
	if i < 0 {
		d.mu.Unlock()
		return fmt.Errorf("no pane %s", id)
	}
	if w := d.workspace(d.st.Panes[i].WorkspaceID); w != nil && w.Pinned && !d.st.IsPopup(id) && d.st.PaneCount(w.ID) == 1 {
		d.mu.Unlock()
		return fmt.Errorf("tab %q is pinned; unpin it to close its last pane", w.Name)
	}
	if w := d.workspace(d.st.Panes[i].WorkspaceID); d.taskRunEnded(w, true) && w.TaskRun.Pane == id && d.st.PaneCount(w.ID) == 1 {
		d.queueTaskCleanup(w.ID, true)
		d.mu.Unlock()
		return nil
	}
	closing := d.removePane(id)
	d.changed()
	d.mu.Unlock()
	closeAll(closing)
	return nil
}

// dropPane forgets a pane's handle and activity; the caller removes it from
// st.Panes and closes the returned handle outside the lock.
func (d *Daemon) dropPane(id string) Pane {
	d.restoring.pending = slices.DeleteFunc(d.restoring.pending, func(p string) bool { return p == id })
	if len(d.restoring.pending) == 0 {
		d.stopRestores()
	}
	h := d.panes[id]
	delete(d.panes, id)
	delete(d.park.idle, id)
	delete(d.park.waking, id)
	delete(d.park.stalled, id)
	delete(d.park.keys, id)
	delete(d.history, id)
	delete(d.paneCheckpoints, id)
	delete(d.sizes, id)
	delete(d.inputs, id)
	delete(d.holds, id)
	delete(d.views, id)
	delete(d.resumed, id)
	delete(d.pathPopups, id)
	delete(d.live.explanations, id)
	delete(d.live.lastHook, id)
	delete(d.live.asked, id)
	delete(d.live.hookAt, id)
	delete(d.live.hookSeq, id)
	delete(d.live.background, id)
	delete(d.live.endedAt, id)
	delete(d.live.fg, id)
	delete(d.live.started, id)
	delete(d.live.fresh, id)
	delete(d.live.resumeSeen, id)
	delete(d.live.det, id)
	delete(d.live.piRuntime, id)
	delete(d.live.piRetired, id)
	delete(d.attn, id)
	delete(d.prog, id)
	delete(d.replies, id)
	delete(d.turnCount, id)
	delete(d.phoneSettings, id)
	delete(d.statuslines, id)
	delete(d.reviews, id)
	delete(d.st.Away, id)
	delete(d.away.seen, id)
	if t := d.mail.wake[id]; t != nil {
		t.Stop()
	}
	delete(d.mail.wake, id)
	d.dropQueuedMail(id, fmt.Sprintf("pane %s closed", id), false)
	delete(d.mail.queue, id)
	if d.mail.chat[id] != nil {
		delete(d.mail.chat, id)
		d.queuesChanged()
	}
	delete(d.mail.typed, id)
	d.admitted(id)
	delete(d.mail.keyAt, id)
	delete(d.repeats, id)
	delete(d.mail.sent, id)
	delete(d.mail.drafting, id)
	delete(d.mail.returnAt, id)
	delete(d.mail.delivered, id)
	delete(d.mail.daemonPrompt, id)
	delete(d.mail.held, id)
	delete(d.mail.resumedReady, id)
	delete(d.mail.resumeSkills, id)
	d.dropResume(id)
	delete(d.lim.seen, id)
	d.st.Activities = slices.DeleteFunc(d.st.Activities, func(a model.Activity) bool { return a.PaneID == id })
	dropSecrets(id)
	return h
}

// closeAll closes in the background: Pane.Close can take 2s to kill a
// process group that ignores SIGHUP.
func closeAll(ps []Pane) {
	for _, p := range ps {
		if p != nil {
			go func() {
				start := time.Now()
				p.Close()
				if took := time.Since(start); took > slowClose {
					log.Printf("pane close took %v", took.Round(time.Millisecond))
				}
			}()
		}
	}
}

// slowClose is how long closing a pane may take before the log notes it:
// longer than the SIGKILL that follows an ignored SIGHUP.
const slowClose = 3 * time.Second

// agentEvent applies one hook event.
func (d *Daemon) agentEvent(ctx context.Context, m proto.AgentEvent) error {
	d.mu.Lock()
	d.pokePane(m.Pane)
	pi := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.Pane })
	if pi < 0 {
		chat := d.isChat(m.Pane)
		d.mu.Unlock()
		if chat {
			return nil // a chat's stream is its state, and its loop takes the checkpoint
		}
		return fmt.Errorf("no pane %s", m.Pane)
	}
	p := &d.st.Panes[pi]
	if d.isParked(p.ID) {
		d.mu.Unlock()
		return nil // the parked agent's last hooks, such as its SessionEnd
	}
	if m.Provider == "report" {
		if st, ok := agent.DecodeStatusline(m.Payload); ok {
			d.keepStatusline(p.ID, st)
			d.mu.Unlock()
			return nil
		}
		if pp, ok := programHook(m.Payload); ok {
			d.mu.Unlock()
			d.programFromHook(m.Pane, pp)
			return nil
		}
		r, err := agent.DecodeReport(m.Payload)
		if err != nil {
			d.mu.Unlock()
			return err
		}
		// A report naming a built-in agent's program, as "antigravity" or
		// "claude", is that agent: its hooks and the poll name the pane.
		if agent.Identify(r.Name, "") != "" {
			if model.ReportedName(p.Provider) != "" {
				d.clearReported(p)
			}
			d.mu.Unlock()
			return nil
		}
		// Built-in hooks and detection keep authority over built-in agents.
		known := model.IsAgent(p.Provider) && model.ReportedName(p.Provider) == ""
		if f, ok := d.panes[p.ID].(foregrounder); ok {
			prov, _ := identify(f.Foreground())
			known = known || prov != ""
		}
		if known {
			d.mu.Unlock()
			return nil
		}
		m.Provider = model.Provider("agent:" + r.Name)
		if r.Release {
			if p.Provider == m.Provider {
				d.clearReported(p)
			}
			d.mu.Unlock()
			return nil
		}
		if p.Provider != m.Provider {
			p.ResumeCmd, p.SessionID, p.AgentMode, p.Prompt, p.Transcript = nil, "", "", "", ""
			d.dropActivity(p.ID)
		}
		if r.ResumeCmd != nil {
			p.ResumeCmd = slices.Clone(r.ResumeCmd)
		}
		d.changed()
	} else if model.ReportedName(m.Provider) != "" {
		d.mu.Unlock()
		return errors.New("self-reported agents must use report-agent")
	} else if model.ReportedName(p.Provider) != "" {
		p.ResumeCmd = nil // a built-in hook takes authority from a self-report
	}
	// The pane's pi runtime is the one of its latest session_start; a report
	// from any other, such as one /reload replaced, changes nothing, and
	// neither does one a runtime sends after its session_shutdown.
	piEvent := ""
	if m.Provider == model.ProviderPi || m.Provider == model.ProviderOmp {
		piEvent = agent.PiEvent(m.Payload)
	}
	if rt, start := agent.PiRuntime(m.Payload); rt != "" {
		if d.live.piRetired[p.ID][rt] {
			d.mu.Unlock()
			log.Printf("pane %s: dropped a report from a pi runtime that shut down", p.ID)
			return nil
		}
		if piEvent == "session_shutdown" {
			if d.live.piRetired == nil {
				d.live.piRetired = map[string]map[string]bool{}
			}
			if d.live.piRetired[p.ID] == nil {
				d.live.piRetired[p.ID] = map[string]bool{}
			}
			d.live.piRetired[p.ID][rt] = true
		}
		if cur := d.live.piRuntime[p.ID]; !start && cur != "" && cur != rt {
			d.mu.Unlock()
			return nil
		}
		if start {
			if d.live.piRuntime == nil {
				d.live.piRuntime = map[string]string{}
			}
			d.live.piRuntime[p.ID] = rt
		}
	}
	subagent := agent.SubagentHook(m.Payload)
	sid := d.o.SessionID(m.Provider, m.Payload)
	if m.Provider == model.ProviderAntigravity && !subagent && p.Provider == model.ProviderAntigravity && p.SessionID != "" && sid != "" && sid != p.SessionID {
		// Defense in depth: an agy subagent hook that reached the daemon with
		// its own conversation id never replaces the pane's main session, and
		// while a turn is running only a new user prompt can switch sessions.
		if agyForeignSubagent(homeOf(p.Env), agent.Transcript(m.Payload), sid) {
			d.mu.Unlock()
			return nil
		}
		if ai := slices.IndexFunc(d.st.Activities, func(a model.Activity) bool { return a.PaneID == p.ID }); ai >= 0 && busy(d.st.Activities[ai].State) && !agent.PromptSubmitted(m.Payload) {
			d.mu.Unlock()
			return nil
		}
	}
	d.sawHook(p.ID)
	ai := slices.IndexFunc(d.st.Activities, func(a model.Activity) bool { return a.PaneID == p.ID })
	if ai >= 0 && d.st.Activities[ai].Provider == model.ProviderTerminal {
		// Startup hooks leave activity unchanged, so discard the detected wrapper first.
		d.dropActivity(p.ID)
		ai = -1
	}
	var prev *model.Activity
	if ai >= 0 {
		cp := d.st.Activities[ai]
		prev = &cp
	}
	now := time.Now()
	// why: UpdatedAt names the prompt an answer is for, and a coarse clock, as on Windows, gives two reports one time.
	if prev != nil && !now.After(prev.UpdatedAt) {
		now = prev.UpdatedAt.Add(time.Nanosecond)
	}
	changed := false
	limit := func() {} // a turn that ended on a usage limit schedules its resume
	// why: a held `pi -p` pane shuts down right after its result; the tab keeps showing it.
	keep := p.Held && piEvent == "session_shutdown" && prev != nil && ended(prev.State)
	if keep {
		log.Printf("pane %s: pi shut down; held, keeping %q", p.ID, prev.State)
	}

	next, derived := d.o.Derive(prev, m.Provider, m.Payload, now)
	if derived && m.Provider == model.ProviderAntigravity && d.agyTrusting(p.ID) {
		// why: agy runs a prompt given with -i in a scratch folder while it asks to trust its own; the question is what needs the user.
		derived = false
	}
	// An agy subagent's PostToolUse counts as pane activity (restarting
	// quiet silence below) but never alters the main turn's state or detail.
	agySubagent := m.Provider == model.ProviderAntigravity && subagent
	if agySubagent {
		derived = false
	}
	activity, mapped := d.o.Derive(nil, m.Provider, m.Payload, now)
	if mapped && activity.State == model.StateWorking {
		d.admitted(p.ID) // the prompt's turn runs: its own busy check now keeps git writes out
	}
	// Repeated work hooks restart silence; idle reminders and slash commands do not.
	if q := d.quiet[p.ID]; q != nil && mapped && activity.State != "" {
		q.since = now
	}
	if tasks := agent.BackgroundTasks(m.Payload); len(tasks) > 0 {
		log.Printf("pane %s: Stop with background tasks %s", p.ID, strings.Join(tasks, " "))
	}
	// why: no new turn follows when the work a Stop waited on ends without waking the agent; a SubagentStop may be the only sign.
	bgEnded := d.live.background[p.ID] && prev != nil && prev.State == model.StateWorking && agent.BackgroundEnded(m.Payload)
	if bgEnded {
		next, derived = *prev, true
		next.State, next.UpdatedAt = model.StateCompleted, now
		delete(d.live.background, p.ID)
	}
	bgRunning := agent.BackgroundRunning(m.Payload)
	if bgRunning {
		if d.live.background == nil {
			d.live.background = map[string]bool{}
		}
		d.live.background[p.ID] = true
	} else if !agent.SubagentHook(m.Payload) && (mapped && activity.State == model.StateWorking || derived && (next.State == "" || ended(next.State))) {
		delete(d.live.background, p.ID)
	}
	// Derive suppresses equal state/detail, but entering or leaving
	// background work is still an activity change, even without a reply.
	if !derived && prev != nil && prev.Background != (prev.State == model.StateWorking && d.live.background[p.ID]) {
		next, derived = *prev, true
		next.UpdatedAt = now
	}
	command, asks := agent.AskedCommand(m.Payload)
	// why: Derive sees no change in two requests with one description, and an answer to the first must not land on the second.
	if asks && !derived && prev != nil && prev.State == model.StatePendingApproval && command != d.askedOf(*prev) {
		next, derived = *prev, true
		next.UpdatedAt = now
		next.Buttons, next.Menu = nil, false
	}
	if derived {
		d.bindAsked(p.ID, prev, next, command, asks)
		if d.live.lastHook == nil {
			d.live.lastHook = map[string]proto.AgentHook{}
		}
		d.live.lastHook[p.ID] = proto.AgentHook{Provider: m.Provider, State: next.State, At: now}
	}
	var stageDone func()
	if derived && !keep {
		d.recordExplanation(p.ID, m.Provider, next.State, "hook", agent.ScreenTrace{})
		changed = true
		// why: a later SubagentStop can end the hold without another main-turn reply.
		msg := agent.LastMessage(m.Payload)
		reply := msg
		if bgEnded {
			reply = d.replies[p.ID]
		}
		kept := !bgEnded && msg != "" && (next.State == model.StateCompleted || bgRunning)
		if kept {
			next.ReportStatus, _, _ = parseReport(msg)
			d.keepReply(p.ID, msg)
		} else if !bgEnded && next.State != model.StateCompleted && !bgRunning {
			next.ReportStatus = ""
		}
		held := ""
		if next.State == model.StateCompleted && (kept || bgEnded) {
			d.noteMergeVerdict(*p, reply, next.ReportStatus)
			if held, stageDone = d.holdStage(*p, reply, next.ReportStatus); held != "" {
				next.ReportStatus, next.Detail = model.ReportBlocked, held
			}
		}
		if kept || held != "" {
			d.noteReport(*p, reply, held, now)
		}
		if next.State == model.StateCompleted && (bgEnded || msg != "") {
			d.relayReview(p.ID)
			d.councilTurn(p.ID, reply, now)
			if held == "" && (reply != "" || next.ReportStatus == model.ReportDone) {
				stageDone = d.onStageReplyLocked(*p, reply, next.ReportStatus, now)
			}
		}
		if next.State == model.StateError {
			d.logError(p.WorkspaceID, errlog.Event{T: now, Pane: p.ID, Provider: string(m.Provider), Kind: errlog.API, Output: next.Detail, Cwd: d.where(p).Cwd})
			d.councilFailed(p.ID, next.Detail)
		}
		switch {
		case next.State == "" && ai >= 0:
			d.dropActivity(p.ID)
		case next.State == "":
		default:
			var prevState model.AgentState
			if prev != nil {
				prevState = prev.State
			}
			delete(d.live.screenWait, p.ID)
			d.noteWorkState(p.ID, prevState, next.State, now)
			next.PaneID, next.WorkspaceID = p.ID, p.WorkspaceID
			// why: a turn that ended on a background shell reads Background, not Working, until the agent works again.
			next.Background = next.State == model.StateWorking && d.live.background[p.ID]
			if next.Provider == "" {
				next.Provider = m.Provider
			}
			if ai >= 0 {
				d.st.Activities[ai] = next
			} else {
				d.st.Activities = append(d.st.Activities, next)
			}
			if next.State == model.StateCompleted && (prev == nil || prev.State != model.StateCompleted) {
				go d.refreshStats(ctx, p.WorkspaceID)
			}
			if (next.State == model.StateCompleted || next.State == model.StateError) && !bgEnded {
				limitNow := resumeNow()
				if msg, resets, ok := agent.UsageLimit(agent.LastMessage(m.Payload), limitNow); ok {
					if d.lim.seen[p.ID] != msg {
						d.fleetCooldown(*p, m.Provider, limitNow, resets)
					}
					if d.resumeOn() {
						id, turn := p.ID, next.UpdatedAt
						d.lim.seenMsg(id, msg)
						limit = func() { d.limitStopped(id, turn, msg, resets) }
					}
				} else if next.State == model.StateError && (prev == nil || prev.State != next.State || prev.Detail != next.Detail) {
					if _, resets, ok := fleetLimit(next.Detail, limitNow); ok {
						d.fleetCooldown(*p, m.Provider, limitNow, resets)
					}
				}
			}
			if next.State == model.StateCompleted || next.State == model.StateError {
				d.emitEventLocked(web.ControlEvent{
					Event:  "turn.end",
					At:     now.UTC(),
					Tab:    p.WorkspaceID,
					Pane:   p.ID,
					Agent:  string(next.Provider),
					State:  web.EventAgentState(next.State),
					Detail: next.Detail,
				})
			}
		}
	}
	if p.Provider != m.Provider {
		if p.Provider != "" {
			p.AgentMode = "" // a permission mode belongs to the agent that reported it
		}
		delete(d.phoneSettings, p.ID)
		delete(d.statuslines, p.ID)
		p.Provider, changed = m.Provider, true
	}
	prevMode := p.AgentMode
	keepMode := d.agentMode(p, m.Payload)
	if p.AgentMode != prevMode {
		changed = true
	}
	forkSource := sid != "" && sid == store.ForkSource(*p)
	if !subagent && sid != "" && sid != p.SessionID && !forkSource {
		delete(d.paneCheckpoints, p.ID)
		delete(d.phoneSettings, p.ID)
		delete(d.statuslines, p.ID)
		p.SessionID, p.Prompt, p.Transcript, changed = sid, "", "", true // a new session reports its own file
		p.CacheExpires, p.CacheHour = time.Time{}, false
		if !keepMode {
			p.AgentMode = "" // and its own mode
		}
	}
	if !subagent {
		if t := agent.Transcript(m.Payload); t != "" && t != p.Transcript && !forkSource {
			p.Transcript, changed = t, true
		}
		if mode := agent.PermissionMode(m.Payload); mode != "" && mode != p.AgentMode && !keepMode {
			p.AgentMode, changed = mode, true
		}
		if agent.PermissionMode(m.Payload) != "" {
			delete(d.live.fresh, p.ID)
		}
		if p.Prompt == "" {
			// Secrets go before the cut, so no part of a key names the tab.
			if s := promptTitle(logs.Redact(agent.Prompt(m.Provider, m.Payload))); s != "" {
				p.Prompt, changed = s, true
			}
		}
	}
	turn := d.turns.Started(p.ID) // this hook may end it
	d.hookTurn(p, m.Payload, now) // a call may start the turn, as Cursor's first does
	turn = cmp.Or(d.turns.Started(p.ID), turn)
	if !agySubagent {
		if f, ok := agent.ToolFailure(m.Provider, m.Payload); ok {
			kind := errlog.Tool
			switch {
			case f.Refused:
				kind = errlog.Refusal
			case f.Shell:
				kind = errlog.Command
			}
			// Trimmed once here: the signature is the one the Agent errors page
			// groups the stored line under, and Redact never sees megabytes.
			e := errlog.Trim(errlog.Event{T: now, Pane: p.ID, Provider: string(m.Provider), Kind: kind, Tool: f.Tool,
				Command: f.Command, Output: f.Output, Exit: f.Exit, Cwd: cmp.Or(f.Cwd, d.where(p).Cwd),
				Quiet: f.Quiet, Probe: f.Probe, Interrupted: f.Interrupted, Hook: f.Hook, Ms: f.Ms})
			d.logError(p.WorkspaceID, e)
			if f.Interrupted || f.Quiet {
				d.dropRepeat(p.ID) // the user stepped in, or a search ran and found nothing
			} else {
				d.noteFailure(p.ID, errlog.Signature(e), now)
			}
		} else if c, ok := agent.ToolCall(m.Payload); ok && c.End {
			d.dropRepeat(p.ID)
		}
		if c, ok := agent.ToolCall(m.Payload); ok {
			d.turns.Tool(p.ID, c, now)
		}
	}
	if t := agent.Transcript(m.Payload); t != "" && agent.ReadsRefusals(m.Provider) && d.o.Errors != nil {
		pane, tab, sub := p.ID, p.WorkspaceID, agent.SubagentTranscript(m.Payload)
		d.refusalJobs.Go(func() { d.logRefusals(pane, tab, m.Provider, t, sub, turn) })
	}
	var turnDir, turnWS string // a tab to checkpoint once d.mu is free
	var pendingCheckpoint *string
	if !subagent && d.o.Checkpoint != nil && agent.Prompt(m.Provider, m.Payload) != "" {
		if w := d.workspace(p.WorkspaceID); w != nil {
			turnDir, turnWS = d.st.LivePath(*w), w.ID
			if d.paneCheckpoints == nil {
				d.paneCheckpoints = make(map[string]*string)
			}
			pendingCheckpoint = new(string)
			d.paneCheckpoints[p.ID] = pendingCheckpoint
		}
	}
	var endWS, endCheckpoint string
	if !subagent && agent.Stopped(m.Payload) {
		if checkpoint := d.paneCheckpoints[p.ID]; checkpoint != nil {
			endWS, endCheckpoint = p.WorkspaceID, *checkpoint
		}
	}
	if !subagent && agent.Stopped(m.Payload) {
		go d.headlineSoon(p.ID)
		if p.Provider == model.ProviderClaude && p.Transcript != "" {
			go d.cacheSoon(p.ID, p.Transcript)
		}
	}
	if !subagent && agent.PromptSubmitted(m.Payload) {
		if d.mail.resumedReady == nil {
			d.mail.resumedReady = map[string]bool{}
		}
		d.mail.resumedReady[p.ID] = true
		if !d.mail.daemonPrompt[p.ID] {
			p.LastPromptAt, changed = now, true
		}
	}
	if !subagent && agent.Prompt(m.Provider, m.Payload) != "" {
		d.notePrompt(p.ID, now)
	}
	if len(d.mail.queue[p.ID]) > 0 {
		d.wake(p.ID, 0) // a turn may have ended
	}
	droppedResume := false
	if r := d.lim.pending[p.ID]; r != nil && d.resumeBlocked(p.ID, r) != "" {
		droppedResume = d.dropResume(p.ID)
	}
	changed = changed || droppedResume
	if changed {
		if w := d.workspace(p.WorkspaceID); w != nil {
			w.UpdatedAt = now
		}
		d.changed()
	}
	d.mu.Unlock()
	if droppedResume {
		d.save()
	}
	limit()
	if stageDone != nil {
		stageDone()
	}
	if turnWS != "" {
		// The hook is answered once the snapshot is taken, so the turn's
		// first edits stay out of it. pitwall hook waits a little longer
		// for a prompt.
		rev := d.checkpointWait(turnDir, turnWS)
		d.mu.Lock()
		*pendingCheckpoint = rev
		d.mu.Unlock()
	}
	if endWS != "" {
		d.turnEnd(endWS, endCheckpoint) // before the hook returns, so edits after it count as the user's
	}
	return nil
}

// turnWait is how long a prompt's hook waits for its checkpoint.
const turnWait = 2 * time.Second

// checkpointWait takes tab ws's turn checkpoint at dir, waiting for it at
// most turnWait; past that the turn goes on and the checkpoint finishes
// on its own. It returns the checkpoint's commit, "" for none or past
// turnWait.
func (d *Daemon) checkpointWait(dir, ws string) string {
	start := time.Now()
	done := make(chan string, 1)
	go func() {
		rev := d.checkpoint(dir, ws)
		if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
			log.Printf("tab %s: checkpoint in %q took %v", ws, logs.Redact(dir), elapsed.Round(time.Millisecond))
		}
		done <- rev
	}()
	select {
	case rev := <-done:
		return rev
	case <-time.After(turnWait):
		log.Printf("tab %s: checkpoint in %q exceeded the %v prompt wait", ws, logs.Redact(dir), turnWait)
		return ""
	}
}

type turnLockEntry struct {
	mu   sync.Mutex
	refs int
}

// lockTurn serializes checkpoint, turnEnd, and DropTurns per workspace without
// blocking concurrent turns in unrelated workspaces.
func (d *Daemon) lockTurn(key string) func() {
	d.turnLocksMu.Lock()
	if d.turnLocks == nil {
		d.turnLocks = map[string]*turnLockEntry{}
	}
	e := d.turnLocks[key]
	if e == nil {
		e = &turnLockEntry{}
		d.turnLocks[key] = e
	}
	e.refs++
	d.turnLocksMu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		d.turnLocksMu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(d.turnLocks, key)
		}
		d.turnLocksMu.Unlock()
	}
}

// checkpoint snapshots tab ws's work tree at dir, unless the tab closed
// while it waited: its refs are dropped then, and a checkpoint would make
// them again.
func (d *Daemon) checkpoint(dir, ws string) string {
	unlock := d.lockTurn(ws)
	defer unlock()
	d.mu.Lock()
	open := d.workspace(ws) != nil
	d.mu.Unlock()
	if !open {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rev, err := d.o.Checkpoint(ctx, dir, ws)
	if err != nil {
		log.Printf("tab %s: checkpoint: %q", ws, err)
		return ""
	}
	return rev
}

// nextWorkspaceName is "workspace-N", the first N not taken in the project,
// so it is also a valid, unused branch name.
func (d *Daemon) nextWorkspaceName(projectID string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	for n := 1; ; n++ {
		name := fmt.Sprintf("workspace-%d", n)
		if !slices.ContainsFunc(d.st.Workspaces, func(w model.Workspace) bool {
			return w.ProjectID == projectID && (w.Name == name || w.Branch == name)
		}) {
			return name
		}
	}
}

func (d *Daemon) statsLoop(ctx context.Context) {
	t := time.NewTicker(d.o.StatsInterval)
	defer t.Stop()
	for {
		d.refreshStats(ctx, "")
		d.landFleetTasks(ctx)
		d.checkClosed()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refreshStats reads the branch and stats of every session in a git repo,
// detached ones included, or of session only when it is not "". Sessions
// outside a repo have no branch and no stats.
func (d *Daemon) refreshStats(ctx context.Context, only string) {
	d.mu.Lock()
	paths := map[string]string{}
	for _, w := range d.st.Workspaces {
		if only == "" || w.ID == only {
			// Branch and stats follow the shell's cd; a stacked worker
			// counts against its base, keyed after a NUL.
			paths[w.ID] = d.st.LivePath(w) + "\x00" + d.statsOnto(w)
		}
	}
	d.mu.Unlock()

	type git struct {
		branch string
		repo   bool
		stats  *model.BranchStats
	}
	uniq := make([]string, 0, len(paths))
	pathIdx := make(map[string]int, len(paths))
	for _, path := range paths {
		if _, ok := pathIdx[path]; !ok {
			pathIdx[path] = len(uniq)
			uniq = append(uniq, path)
		}
	}
	results := make([]git, len(uniq))
	if len(uniq) > 0 {
		const maxWorkers = 4
		workers := min(maxWorkers, len(uniq))
		var next atomic.Int64
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for {
					i := int(next.Add(1) - 1)
					if i >= len(uniq) || ctx.Err() != nil {
						return
					}
					path, onto, _ := strings.Cut(uniq[i], "\x00")
					var g git
					g.branch, g.repo = d.o.Branch(ctx, path)
					if g.repo {
						stats := d.o.Stats
						if onto != "" && d.o.StatsFrom != nil {
							stats = func(ctx context.Context, dir string) (model.BranchStats, error) { return d.o.StatsFrom(ctx, dir, onto) }
						}
						if s, err := stats(ctx, path); err == nil {
							g.stats = &s
						}
					}
					results[i] = g
				}
			})
		}
		wg.Wait()
	}
	if ctx.Err() != nil {
		return // git was cut short, not answering "not a repo"
	}

	defer d.kickRadar()
	d.mu.Lock()
	defer d.mu.Unlock()
	changed := false
	for id, path := range paths {
		g := results[pathIdx[path]]
		w := d.workspace(id)
		if w == nil {
			continue
		}
		moved := false
		if w.Branch != g.branch {
			w.Branch, moved = g.branch, true
		}
		old, had := d.st.Stats[id]
		switch {
		case !g.repo && had:
			delete(d.st.Stats, id)
			moved = true
		case g.stats != nil && (!had || old != *g.stats):
			d.st.Stats[id], moved = *g.stats, true
		}
		if c := d.chats[w.Chat]; moved && c != nil {
			go c.run(func() { // a prepared handoff recap names the old branch and stats
				if c.warm != nil {
					d.chatChanged(c)
				}
			})
		}
		changed = changed || moved
	}
	if changed {
		d.changed()
	}
}

// start launches a pane and its watcher, at the pane's last size when it
// had one and the default size otherwise. A pane in a tab with ports gets
// them in its environment, and its output is watched for a port conflict;
// env comes after them. Callers hold d.mu.
func (d *Daemon) start(id string, cmd []string, cwd string, ports model.PortBlock, env []string) error {
	return d.startVT(id, cmd, cwd, ports, env, d.o.NewVT)
}

func (d *Daemon) startVT(id string, cmd []string, cwd string, ports model.PortBlock, env []string, newVT vt.NewFunc) error {
	if d.closing || d.handedOff {
		return errors.New("daemon is closing")
	}
	if err := guardGate(cmd, env, cwd); err != nil {
		err = fmt.Errorf("%w: %v", errUnguarded, err)
		log.Printf("pane %s: %v", id, err)
		return err
	}
	size, ok := d.sizes[id]
	if !ok || size[0] <= 0 || size[1] <= 0 {
		size = [2]int{defaultCols, defaultRows}
	}
	portVars := portEnv(ports)
	for _, w := range d.st.Workspaces {
		if ports.First != 0 && w.Ports == ports {
			portVars = d.worktreeEnv(w)
			break
		}
	}
	if len(cmd) > 0 && agent.Identify(filepath.Base(cmd[0]), "") == model.ProviderAntigravity {
		if note := agyTrustWorktree(cwd, env); note != "" {
			log.Printf("pane %s: %s", id, note)
		}
	}
	p, err := d.o.StartPane(pane.Config{ID: id, Cmd: cmd, Cwd: cwd, Env: slices.Concat(d.browserEnv(), portVars, env), Cols: size[0], Rows: size[1], NewVT: d.paneVT(id, ports, newVT)})
	if err != nil {
		return err
	}
	program, provider := "shell", model.Provider("")
	if len(cmd) > 0 {
		program = filepath.Base(cmd[0]) // never its arguments
	}
	if i := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == id }); i >= 0 {
		sp := &d.st.Panes[i]
		provider = sp.Provider
		sp.History = nil
		if len(cmd) == 0 {
			sp.Model, sp.Effort = "", ""
		} else {
			m, e, _ := config.SplitArgs(cmd[0], cmd[1:])
			sp.Model, sp.Effort = cmp.Or(sp.Model, m), cmp.Or(sp.Effort, e)
		}
	}
	log.Printf("pane %s: started %q, provider %q, %dx%d", id, program, provider, size[0], size[1])
	d.run(id, p, size, nil)
	return nil
}

// browserEnv is BROWSER for a new pane: Options.Browser, which opens a page
// on the machine whose window shows the pane. A BROWSER the user set for the
// daemon stays, an empty one too, and a preset's comes later and wins.
func (d *Daemon) browserEnv() []string {
	if _, set := os.LookupEnv("BROWSER"); set || d.o.Browser == "" {
		return nil
	}
	return []string{"BROWSER=" + d.o.Browser}
}

// paneVT is newVT with pane id's notifications and, for a pane in a tab
// with ports, its watch for a port conflict.
func (d *Daemon) paneVT(id string, ports model.PortBlock, newVT vt.NewFunc) vt.NewFunc {
	newVT = d.notifyingVT(id, newVT)
	if ports.First != 0 && newVT != nil {
		inner := newVT
		newVT = func(cols, rows int, reply io.Writer) vt.Emulator {
			// why: the emulator writes under the pane's lock, which d.mu precedes.
			return &portWatch{Emulator: inner(cols, rows, reply), hit: func() { go d.portInUse(id) }}
		}
	}
	return newVT
}

// run adopts a running pane: its frames, its exit and its input, which
// starts with queued. Callers hold d.mu.
func (d *Daemon) run(id string, p Pane, size [2]int, queued [][]byte) {
	d.panes[id] = p
	if d.live.background[id] {
		// Background came from a hook in the handing-off daemon. Keep
		// detection from treating its idle input box as a finished turn.
		d.sawHook(id)
	}
	d.sizes[id] = size
	in, hold := make(chan []byte, max(inputQueue, len(queued))), make(chan chan []byte)
	for _, b := range queued {
		in <- b
	}
	d.inputs[id], d.holds[id] = in, hold
	go d.watch(id, p)
	go writeInput(p, in, hold)
}

// writeInput writes one pane's input on a goroutine of its own: a program
// that stops reading stdin blocks this goroutine, never a client connection
// or shutdown. A handoff pauses the pane, which ends a blocked write, and
// sends a channel on hold: writeInput answers on it with the input it took
// but did not write, then goes on with what comes back.
func writeInput(p Pane, in <-chan []byte, hold <-chan chan []byte) {
	var rest []byte
	for {
		if len(rest) == 0 {
			select {
			case rest = <-in:
			case r := <-hold:
				r <- nil
				rest = <-r
			case <-p.Done():
				return
			}
			continue
		}
		n, err := p.Write(rest)
		switch {
		case err == nil:
			rest = nil
		case errors.Is(err, os.ErrDeadlineExceeded):
			rest = rest[n:]
			select {
			case r := <-hold:
				r <- rest
				rest = <-r
			case <-p.Done():
				return
			}
		default:
			rest = nil // a pane that cannot take input has exited, which watch reports
		}
	}
}

// titlePoll is how long a pane's title may lag its output while no GUI
// shows it; a GUI that does gets the title with every frame.
const titlePoll = 500 * time.Millisecond

// watch pushes at most 60 frames a second for one pane and keeps its title.
// Dirty has capacity 1, so signals that arrive during the wait fold into the
// next snapshot.
func (d *Daemon) watch(id string, p Pane) {
	var last time.Time
	var titleDue <-chan time.Time
	for {
		select {
		case <-p.Dirty():
			if wait := time.Until(last.Add(frameInterval)); wait > 0 {
				select {
				case <-time.After(wait):
				case <-p.Done():
				}
			}
			last = time.Now()
			title, shown := d.pushFrame(id, p)
			if shown {
				d.setTitle(id, p, title)
			}
			if titleDue == nil {
				d.mu.Lock()
				prov := d.paneProvider(id)
				if !shown || hasModelFooter(prov) {
					titleDue = time.After(titlePoll)
				}
				d.mu.Unlock()
			}
		case <-titleDue:
			titleDue = nil
			d.mu.Lock()
			prov := d.paneProvider(id)
			d.mu.Unlock()
			if hasModelFooter(prov) {
				g := p.Snapshot()
				d.setTitle(id, p, g.Title)
				var m, e string
				switch prov {
				case model.ProviderClaude:
					m, e = agent.ClaudeSettings(g)
				case model.ProviderCodex:
					m, e, _ = agent.CodexFooter(g)
				case model.ProviderAntigravity:
					_, m, e, _ = agent.AgyFooter(g)
				}
				d.mu.Lock()
				d.keepPaneSettings(id, p, prov, m, e)
				d.mu.Unlock()
			} else {
				d.setTitle(id, p, paneTitle(p))
			}
		case <-p.Done():
			d.pushFrame(id, p)
			d.exited(id, p)
			return
		}
	}
}

func hasModelFooter(p model.Provider) bool {
	return p == model.ProviderClaude || p == model.ProviderCodex || p == model.ProviderAntigravity
}

// pushFrame sends GUIs a frame of id and returns its title, or reports false
// when there was no GUI to build one for.
func (d *Daemon) pushFrame(id string, p Pane) (string, bool) {
	d.mu.Lock()
	if d.panes[id] != p {
		d.mu.Unlock()
		return "", false
	}
	d.pokePane(id) // the screen runs ahead of the transcript (panelive.go)
	if d.phoneTick != nil {
		close(d.phoneTick) // phoneTabs reads settings outside the frame lock.
		d.phoneTick = nil
	}
	var needShared, needLive bool
	for c := range d.clients {
		if !c.shows(id) {
			continue
		}
		if c.live[id] {
			needLive = true
		} else {
			needShared = true
		}
	}
	if !needShared && !needLive {
		d.mu.Unlock()
		return "", false
	}
	prevOff, prevPushed := d.viewState(id)
	d.mu.Unlock()

	var f, lf *proto.Frame
	var newOff int
	var newPushed, livePushed uint64
	if needShared {
		fr, off, pushed := captureViewFrame(id, p, false, prevOff, prevPushed)
		f, newOff, newPushed = &fr, off, pushed
	}
	if needLive {
		fr, _, pushed := captureViewFrame(id, p, true, 0, 0)
		lf, livePushed = &fr, pushed
	}

	d.mu.Lock()
	if d.panes[id] != p {
		d.mu.Unlock()
		return "", false
	}
	if needShared {
		d.updateView(id, false, prevOff, prevPushed, newOff, newPushed)
	} else if needLive {
		d.updateView(id, true, prevOff, prevPushed, 0, livePushed)
	}
	for c := range d.clients {
		if !c.shows(id) {
			continue
		}
		var fr *proto.Frame
		if c.live[id] {
			fr = lf
		} else {
			fr = f
		}
		if fr == nil {
			continue
		}
		frame := *fr
		c.push(func() { c.frames[id] = frame })
	}
	d.mu.Unlock()

	if f == nil {
		f = lf
	}
	return f.Grid.Title, true
}

// shows reports whether c draws pane id. Callers hold d.mu.
func (c *client) shows(id string) bool { return c.view == nil || c.view[id] }

// setView makes panes what c draws, live the ones it draws at the live
// screen, and queues a frame of each pane it did not draw before, or now
// draws at another scroll: its last frame may be long stale.
func (d *Daemon) setView(c *client, panes, live []string) {
	type viewReq struct {
		id         string
		p          Pane
		live       bool
		prevOff    int
		prevPushed uint64
	}
	var reqs []viewReq
	d.mu.Lock()
	view := map[string]bool{}
	for _, id := range panes {
		view[id] = true
	}
	was := c.live
	c.live = map[string]bool{}
	for _, id := range live {
		if view[id] {
			c.live[id] = true
		}
	}
	old := c.view
	c.view = view
	c.push(func() {
		if c.fresh == nil {
			c.fresh = map[string]bool{}
		}
		for id := range old {
			if !view[id] {
				c.fresh[id] = true // frees its last frame
				delete(c.frames, id)
			}
		}
	})
	for id := range view {
		if p := d.panes[id]; p != nil && (old == nil || !old[id] || was[id] != c.live[id]) {
			off, pushed := d.viewState(id)
			reqs = append(reqs, viewReq{id: id, p: p, live: c.live[id], prevOff: off, prevPushed: pushed})
		}
	}
	d.mu.Unlock()

	if len(reqs) == 0 {
		return
	}
	type captured struct {
		req       viewReq
		frame     proto.Frame
		newOff    int
		newPushed uint64
	}
	out := make([]captured, len(reqs))
	for i, r := range reqs {
		f, newOff, newPushed := captureViewFrame(r.id, r.p, r.live, r.prevOff, r.prevPushed)
		out[i] = captured{req: r, frame: f, newOff: newOff, newPushed: newPushed}
	}
	d.mu.Lock()
	if _, ok := d.clients[c]; ok {
		for _, item := range out {
			if d.panes[item.req.id] == item.req.p {
				d.updateView(item.req.id, item.req.live, item.req.prevOff, item.req.prevPushed, item.newOff, item.newPushed)
			}
		}
		c.push(func() {
			if c.fresh == nil {
				c.fresh = map[string]bool{}
			}
			for _, item := range out {
				if d.panes[item.req.id] == item.req.p && c.shows(item.req.id) && c.live[item.req.id] == item.req.live {
					c.frames[item.req.id] = item.frame
					c.fresh[item.req.id] = true
				}
			}
		})
	}
	d.mu.Unlock()
}

// resumeGrace is how soon after a restart a resumed agent may fail and get a
// shell instead of closing its pane; tests shorten it.
var resumeGrace = 3 * time.Second

// exited handles a pane whose process ended. A held pane stays, Exited with
// the exit code, and keeps a completed or error activity, so its tab still
// shows how the agent's run ended; a held pane whose resume fails keeps that
// failure's exit code too, with no shell. Any other pane closes, and its tab
// and session when it was their last, except that an agent resumed in a pane
// that was a shell gets the shell back whenever it exits, as it would have
// before the restart, and a pane opened with a command whose resume exits
// non-zero within resumeGrace of the restart (the session expired, the
// binary moved) gets a shell in its place too. After that grace, its exit
// closes the pane like any other command's.
func (d *Daemon) exited(id string, p Pane) {
	d.mu.Lock()
	// why: at session end SIGTERM reaches every agent with this daemon, and
	// an agent's exit must not close its tab before shutdown saves it.
	stopping := d.served != nil && d.served.Err() != nil
	if d.closing || d.frozen || stopping || d.panes[id] != p || d.isParked(id) {
		d.mu.Unlock()
		return // closed on purpose: by ClosePane, DeleteWorkspace, shutdown or parking; Thaw runs it again when frozen
	}
	i := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == id })
	if i < 0 {
		d.mu.Unlock()
		return
	}
	code := p.ExitCode()
	sp := &d.st.Panes[i]
	if d.reparkFailed(id, p, code) {
		d.mu.Unlock()
		d.pushParked(id)
		d.save()
		return
	}
	if w := d.workspace(sp.WorkspaceID); w != nil && w.TaskRun != nil && w.TaskRun.Pane == id {
		sp.Held = true
	}
	if at, ok := d.pathPopups[id]; ok {
		if notice := pathPopupExitNotice(sp.Cmd[0], code, time.Since(at)); notice != "" {
			d.st.Notice = notice
		}
	}
	// A held pane keeps a failed resume's exit, which pitwall wait reports.
	if at, ok := d.resumed[id]; ok && (len(sp.Cmd) == 0 || !sp.Held && code != 0 && time.Since(at) < resumeGrace) {
		log.Printf("pane %s: exited %d; resumed %q session, opening a shell", id, code, sp.Provider)
		size, sized := d.sizes[id]
		newVT := d.carryVT(*sp, p)
		history := d.history[id]
		closeAll([]Pane{d.dropPane(id)})
		// why: the window sends no Resize for a size it already sent, so the
		// shell must start at that size, not the default.
		if sized {
			d.sizes[id] = size
		}
		sp.Cmd, sp.Provider, sp.SessionID, sp.Title, sp.Prompt, sp.AgentMode, sp.Transcript = nil, "", "", "", "", "", ""
		sp.ResumeCmd = nil
		delete(d.phoneSettings, id)
		delete(d.statuslines, id)
		err := d.startVT(id, nil, sp.Cwd, d.portsOf(sp.WorkspaceID), sp.Env, newVT)
		if err == nil {
			if history.history != nil {
				d.history[id] = history
			}
			d.changed()
			d.mu.Unlock()
			return
		}
		log.Printf("pane %s: shell after failed resume: %q", id, err)
	}
	var closing []Pane
	if d.chatOfTerminal(id) != nil {
		sp.Held = false // the chat comes back instead (removeTab)
	}
	if code != 0 && sp.TmuxHoldFailed {
		sp.Held = true
	}
	if sp.Held {
		sp.ResumeCmd = nil
		// why: the tab keeps the command's output on screen, and pitwall wait reads its status.
		d.st.Panes[i].Exited, d.st.Panes[i].ExitCode = true, code
		log.Printf("pane %s: exited %d; held", id, code)
		delete(d.inputs, id)
		delete(d.holds, id)
		delete(d.live.hookAt, id)
		delete(d.live.fg, id)
		delete(d.live.started, id)
		delete(d.live.fresh, id)
		delete(d.live.resumeSeen, id)
		delete(d.live.endedAt, id)
		delete(d.mail.resumedReady, id)
		delete(d.mail.resumeSkills, id)
		d.dropQueuedMail(id, fmt.Sprintf("pane %s exited with code %d", id, code), true)
		d.programExited(id)
		d.st.Activities = slices.DeleteFunc(d.st.Activities, func(a model.Activity) bool { return a.PaneID == id && !ended(a.State) })
		d.pokePR(sp.WorkspaceID) // a gh pr create or merge may have changed it
		if w := d.workspace(sp.WorkspaceID); w != nil && w.TaskRun != nil && w.TaskRun.Pane == id {
			d.queueTaskCleanup(w.ID, false)
		}
	} else {
		log.Printf("pane %s: exited %d; closed", id, code)
		d.councilGone(d.workspace(sp.WorkspaceID), id, model.FailPaneExited, "Pane exited")
		closing = d.removePane(id)
	}
	d.changed()
	for c := range d.clients {
		c.queue(proto.PaneExited{Pane: id, ExitCode: code})
	}
	for c := range d.watchers {
		c.queue(proto.PaneExited{Pane: id, ExitCode: code})
	}
	for w := range d.ctlWatch {
		w.exited(id, code)
	}
	d.mu.Unlock()
	closeAll(closing)
}

// ended reports whether s is how an agent's run ends: done or error.
func ended(s model.AgentState) bool { return s == model.StateCompleted || s == model.StateError }

func (d *Daemon) pane(id string) (Pane, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.panes[id]; p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("no pane %s", id)
}

// workspace returns a pointer into d.st; callers hold d.mu.
func (d *Daemon) workspace(id string) *model.Workspace {
	if i := slices.IndexFunc(d.st.Workspaces, func(w model.Workspace) bool { return w.ID == id }); i >= 0 {
		return &d.st.Workspaces[i]
	}
	return nil
}

// changed records a mutation: callers hold d.mu. GUI clients get a StateMsg
// and a save runs saveDelay after the first unsaved change, so a steady
// stream of agent events cannot postpone it forever.
func (d *Daemon) changed() {
	select {
	case d.awakeWake <- struct{}{}:
	default:
	}
	now := time.Now()
	d.syncTurns(now)
	d.pumpQueue(now)
	d.pruneNotices()
	d.dropOrphanForms()
	d.wakeTabs()
	d.retitle()
	d.fixOrders()
	d.recordWorkerHistory(now)
	d.st.Inbox = inboxOf(&d.st)
	d.st.Version++
	d.pokePanes() // hooks, queue edits and the like change what a pane chat shows
	select {
	case d.pushWake <- struct{}{}:
	default:
	}
	if d.phoneTick != nil {
		close(d.phoneTick)
		d.phoneTick = nil
	}
	for c := range d.clients {
		c.push(func() { c.state = true })
	}
	for c := range d.watchers {
		c.push(func() { c.state = true })
	}
	for s := range d.listSinks {
		s.ListChanged()
	}
	for w := range d.ctlWatch {
		w.changed()
	}
	if !d.savePending && !d.closing {
		d.savePending = true
		time.AfterFunc(saveDelay, d.save)
	}
}

// Freeze saves the state now and keeps the panes that exit from then on, so
// that agents the system stops on its way down come back after the reboot.
// Serve's panes are kept the same way, without this save, once its context ends.
func (d *Daemon) Freeze() {
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	d.frozen = true
	d.mu.Unlock()
	d.Save()
}

// Thaw undoes Freeze, for a shutdown called off, and closes the panes that
// exited meanwhile as it would have then.
func (d *Daemon) Thaw() {
	d.mu.Lock()
	d.frozen = false
	// why: deliver returns while frozen without re-arming, so a called-off shutdown would leave queued letters waiting for a hook.
	for pane, q := range d.mail.queue {
		if len(q) > 0 {
			d.wake(pane, 0)
		}
	}
	gone := map[string]Pane{}
	for id, p := range d.panes {
		select {
		case <-p.Done():
			gone[id] = p
		default:
		}
	}
	d.mu.Unlock()
	for id, p := range gone {
		d.exited(id, p)
	}
}

// Save writes the state now, as before the system sleeps.
func (d *Daemon) Save() { d.saveState(true) }

func (d *Daemon) save() { d.saveState(false) }

func (d *Daemon) saveState(history bool) error {
	d.saveMu.Lock()
	defer d.saveMu.Unlock()
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		return fmt.Errorf("daemon is closing")
	}
	d.savePending = false
	s, live := d.storedStateNoCwd()
	var sources map[string]historySource
	if history {
		sources = d.historySources(s)
	}
	d.mu.Unlock()
	fillCwds(&s, live)
	if history {
		captureHistory(&s, sources)
		d.mu.Lock()
		if d.closing {
			d.mu.Unlock()
			return fmt.Errorf("daemon is closing")
		}
		d.cacheHistory(&s, sources)
		d.mu.Unlock()
	}
	if err := d.o.Save(s); err != nil {
		log.Printf("save state: %q", err)
		return err
	}
	return nil
}

// storedState is the state the store keeps: saveSnapshot without popups
// or chat tabs' terminal views, which a restart does not bring back. A
// handoff takes saveSnapshot itself, since its panes live on.
func (d *Daemon) storedState() model.State {
	s, live := d.storedStateNoCwd()
	fillCwds(&s, live)
	return s
}

func (d *Daemon) storedStateNoCwd() (model.State, map[string]Pane) {
	s, live := d.saveSnapshotNoCwd()
	return withoutChatTerminals(withoutCouncils(withoutPopups(s))), live
}

// saveSnapshot is snapshot with the start history and each live pane's
// current directory, so a restart relaunches the shell where the user left it.
func (d *Daemon) saveSnapshot() model.State {
	s, live := d.saveSnapshotNoCwd()
	fillCwds(&s, live)
	return s
}

// saveSnapshotNoCwd captures state and live pane handles under d.mu without
// running h.Cwd() syscalls under the global lock.
func (d *Daemon) saveSnapshotNoCwd() (model.State, map[string]Pane) {
	s := d.snapshot()
	s.Starts = maps.Clone(d.st.Starts)
	s.Activities = append(s.Activities, d.restoreActivities()...)
	live := make(map[string]Pane, len(s.Panes))
	for _, p := range s.Panes {
		if h := d.panes[p.ID]; h != nil && !p.Exited {
			live[p.ID] = h
		}
	}
	for i := range s.Panes {
		p := &s.Panes[i]
		if h := d.history[p.ID]; h.limit > 0 && h.limit == d.historyLines(*p) {
			p.History = h.history
		}
	}
	return s, live
}

// fillCwds populates each live pane's current working directory outside d.mu.
func fillCwds(s *model.State, live map[string]Pane) {
	for i, p := range s.Panes {
		if h := live[p.ID]; h != nil && !p.Exited {
			if cwd := h.Cwd(); cwd != "" {
				s.Panes[i].Cwd = cwd
			}
		}
	}
}

// snapshot deep-copies the state so it can be encoded outside d.mu.
func (d *Daemon) snapshot() model.State {
	s := d.st
	s.Sessions = slices.Clone(s.Sessions)
	for i := range s.Sessions {
		s.Sessions[i].Order = slices.Clone(s.Sessions[i].Order)
		s.Sessions[i].Windows = 0
		for c := range d.clients {
			if c.session == s.Sessions[i].ID {
				s.Sessions[i].Windows++
			}
		}
	}
	s.Projects = slices.Clone(s.Projects)
	s.Workspaces = cloneWorkspaces(s.Workspaces)
	s.Panes = slices.Clone(s.Panes)
	for i := range s.Panes {
		p := &s.Panes[i]
		set := d.settingsOf(p.ID)
		p.Model, p.Effort = cmp.Or(set.model, p.Model), cmp.Or(set.effort, p.Effort)
		p.History = nil
	}
	s.Activities = d.attended()
	for i, a := range s.Activities {
		s.Activities[i] = s.AwaitPR(a)
		s.Activities[i].Command = d.askedOf(a)
	}
	s.Stats = maps.Clone(s.Stats)
	s.PRs = maps.Clone(s.PRs)           // entries are replaced, never changed in place
	s.Overlaps = maps.Clone(s.Overlaps) // the radar replaces a tab's list whole
	s.Tasks = slices.Clone(s.Tasks)
	s.Chats = slices.Clone(s.Chats)   // chatChanged updates entries in place
	s.Closed = slices.Clone(s.Closed) // checkClosed sets Gone in place
	s.Starts = nil                    // grows with every JSON start, and no client reads it
	s.Forms = slices.Clone(s.Forms)
	for i := range s.Closed {
		s.Closed[i].Pane.History = nil
	}
	s.Queued = nil
	for id, q := range d.mail.queue {
		if s.Queued == nil {
			s.Queued = map[string]int{}
		}
		s.Queued[id] = len(q)
	}
	s.ChatQueues = d.chatQueues(s.Chats)
	s.Drafting = maps.Clone(d.mail.drafting)
	s.Away = maps.Clone(s.Away) // cards are replaced, never changed in place
	s.Reports = maps.Clone(s.Reports)
	s.WorkerHistory = maps.Clone(s.WorkerHistory)
	s.Fleet = maps.Clone(s.Fleet) // plans are replaced whole, never changed in place
	s.DraftHeld = maps.Clone(d.mail.held)
	s.Delivered = maps.Clone(d.mail.delivered)
	s.Skillshare = d.o.Skillshare.Installed != nil && d.o.Skillshare.Installed()
	s.Clipboard = d.clip
	if time.Since(d.clipAt) > clipKeep {
		s.Clipboard.Text = ""
	}
	d.fillFaces(&s)
	return s
}

// cloneWorkspaces is ws with its own tabs, layouts and councils, which the
// daemon changes in place.
func cloneWorkspaces(ws []model.Workspace) []model.Workspace {
	ws = slices.Clone(ws)
	for i := range ws {
		tabs := slices.Clone(ws[i].Tabs)
		for j := range tabs {
			tabs[j].Layout = cloneNode(tabs[j].Layout)
		}
		ws[i].Tabs = tabs
		ws[i].Council = ws[i].Council.Clone()
	}
	return ws
}

func cloneNode(n *layout.Node) *layout.Node {
	if n == nil {
		return nil
	}
	c := *n
	c.Ratios = slices.Clone(n.Ratios)
	c.Children = make([]*layout.Node, len(n.Children))
	for i, ch := range n.Children {
		c.Children[i] = cloneNode(ch)
	}
	if n.Children == nil {
		c.Children = nil
	}
	return &c
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
