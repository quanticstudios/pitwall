// Package proto is the wire format between the daemon and its clients over a
// unix socket. Framing and the client/server conn types live beside this file.
package proto

import (
	"fmt"
	"time"

	"github.com/quanticstudios/sector/procs"
	"github.com/quanticstudios/sector/sample"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// Version is the protocol major. A client and a daemon interoperate when
// their Versions match, whatever their Levels; a daemon refuses any other
// Version with an Error that RefusedVersion reads.
//
// Level counts additive changes within a Version. When a message changes,
// decide which kind of change it is:
//
//   - Additive, bump Level: a new field in a struct, or a new message type
//     appended to Messages, where a peer that ignores the field or never
//     sends the message still behaves correctly. gob leaves a field the
//     sender lacks at its zero value and skips one the receiver lacks, and
//     Recv returns Unknown for a type this build lacks. A daemon sends a
//     message type added at level N only to clients whose Hello.Level is at
//     least N, and a client sends one only when the daemon's StateMsg.Level
//     is at least N: peers below level 1 drop the connection on a type they
//     do not know.
//   - Breaking, bump Version and set Level to 0: a field removed or renamed,
//     a field's type changed, a message type removed, or a field or message
//     whose meaning changes so that an older peer would act on it wrongly.
//     Running daemons then refuse the new clients, and the GUI asks to
//     restart the daemon, which stops every program running in a pane.
//   - A removed field is additive, not breaking, when an older peer already
//     treats its zero value as the normal case, as Level 64's fields are.
//     Record it with -update after checking that peer's code.
//
// Hello and AgentEvent never change, and neither does the refusal: agents'
// hooks run whatever binary is on PATH, so daemons serve a Hello{Kind:
// "hook"} of any Version, and a hook that an older daemon refuses says
// Hello again at the Version the refusal names.
//
// TestWireFingerprint checks a layout change against testdata/wire.txt and
// fails until the right number is bumped.
//
// Level 113 added the JSON fields Snapshot.QueueTurn and remote.Tab's
// queueTurn: the running turn a queue waits behind, its start and the
// subagents and background commands it runs. An older daemon sends none,
// and the strip keeps its old line.
// Level 112 added Activity.Notice so the sidebar can distinguish terminal
// notifications from prompts that need an answer.
// Level 111 added State.WorkerHistory: per-worker lane state transitions kept
// by the daemon so Crew lanes survive GUI restarts.
// Level 110 added Send.Wait, Send.Timeout and SendResult (SendResultLevel):
// Send reports whether the message was delivered immediately or queued and why,
// and with Wait waits until it is typed or Timeout expires.
// Level 109 added MachineLoad.Seq and MachineLoad.Detail
// (MachineLoadDetailLevel): per-core CPU, memory/swap/disk byte totals and
// top CPU users for the sidebar's machine load hover card. Older peers leave
// Detail nil and show only the strip.
// Level 108 added SyncRemoteDev, RemoteDevHost and RemoteDevTab
// (RemoteDevProxyLevel): the local dev proxy routes remote worktree tabs and
// forwarded host ports over the existing ssh connection.
// Level 107 added State.Load (MachineLoadLevel): each daemon's CPU, memory
// and free disk reading. Older peers leave it nil and show nothing.
// Level 106 added ClearPane (ClearPaneLevel): clear a pane's screen and
// scrollback while keeping the current prompt line.
// Level 102 added State.Away and ChatAwayDismiss (AwayLevel): a chat's
// Since you left card, and the window or phone dismissing it.
// Level 101 added Codex and Antigravity chats to ChatTerminal
// (ChatTerminalAgentsLevel).
// Level 100 added ChatSubscribe and ChatDeltas.Push (SubscribeLevel): the
// daemon pushes a chat's deltas to the window instead of the window
// polling ChatRead.
// Level 99 added ChatSend.Join (JoinLevel): the chat's queued messages go
// with the sent one, ahead of it, as one message.
// Level 98 added ChatAnswer.Step and Target (QuestionStepLevel): step-by-step
// question driving and live TUI synchronization for pane chats.
// Level 97 added State.Servers, ServerStop, ServerStopResult, ChatSuggest
// and ChatSuggestResult: a chat's Servers panel and its suggested next
// prompt (ServersLevel, SuggestLevel).
// Level 96 added ChatRewindCheck, ChatRewindFiles and ChatRewind.Stash:
// a window lists the files a rewind puts back before it asks, and a
// daemon at RewindFilesLevel refuses a rewind of the files while another
// agent works in the folder or files changed after the agent's last turn,
// unless Stash, and keeps the files in a backup ref first. It also added
// ChatFind and ChatFindResult: a find in a whole chat, its history not
// loaded yet too (ChatFindLevel).
// Level 95 added no message: a daemon at LimitQueueLevel queues a pane
// chat's ChatSend How "queue" at an idle prompt, and drops a chat's limit
// resume when a message is queued.
// Level 94 added no message: a daemon at PastedFileLevel saves a
// pasted-text attachment to a file and gives the agent its path, up to
// MaxPastedText.
// Level 93 added no message: a daemon at SlashLevel puts the agent's
// slash commands in every chat's session.Snapshot.Commands, pane chats'
// included, from the chat's start.
// Level 92 added no message: a daemon at EmptyPaneChatLevel answers the
// Chat* messages for an agent pane before a hook named its transcript.
// Level 91 added State.ChatQueues and Chat.QueueHeld, and the JSON
// fields Snapshot.QueueReason and QueuedInput.Alone: a daemon at
// SmartQueueLevel keeps queues through restarts, sends what is queued as
// one prompt, holds a queue with a reason, and takes ChatQueue Actions
// "separate" and "together".
// Level 90 added no message: a daemon at AntigravityLevel answers the
// Chat* messages for a pane running Antigravity CLI's TUI, and starts
// chats with Provider "antigravity" when agy is on its PATH.
// Level 89 added ChatAside and ChatAsideResult: a side question about a
// chat that its agent never sees. A daemon at that level also answers
// ChatRewind for a pane chat (PaneRewindLevel).
// Level 88 added QueuedMessage.Error and ChatQueue Action "now", and a
// pane chat holds what is queued mid-turn and takes queue actions
// (QueueLevel).
// Level 87 added no message: a daemon at CodexPaneChatLevel answers the
// Chat* messages for a pane running Codex's TUI too.
// Level 85 added no message: a daemon at PaneChatLevel answers the Chat*
// messages for a pane running Claude Code's TUI (model.PaneChat), with the
// pane's id as the chat's, so a window can show that pane as a chat.
// Level 83 added Activity.Background: a turn that ended with a background
// shell or subagent still running, which reads Background, not Working.
// Level 82 added Activity.Repeats and Repeating: a working agent that
// keeps failing with one error signature.
// Level 81 added State.Starts and model.TabStart: retained client start
// identities survive closed-tab archive pruning.
// Level 79 added HostCheck and HostCheckResult: whether a worker another
// machine asks for can start here.
// Level 78 added NewWorkspace.Timebox and Nudge, model.Lane.Timebox and
// Nudge, and a leading ~/ in NewWorkspace.Root: a worktree for a worker
// whose parent is on another machine, with its lane's rules.
// Level 77 added NewSession.ID and ParentTab, NewWorkspace.ID, ParentTab
// and SessionID, Workspace.RemoteParent and ClientID, ClosedTab.Origin,
// Session.Workers, RemoteWorkers and Reparent: a tab started on another
// machine once, under its parent here.
// Level 76 added State.Daemon, Session.Origin, SessionNew.Origin and
// SetOrigin: a host's part of a shared session names the session it was
// made for.
// Level 75 added no message: a daemon at GuardGateLevel refuses a guarded
// start the guard would not hold in.
// Level 74 added Skillshare, SkillshareResult and State.Skillshare: the
// skillshare popup runs on the machine of its tab.
// Level 73 added CloseDoneWorkers and ClosedTab.FinishedWorker.
// Level 72 added State.DevProxyPort: the port the daemon's dev proxy bound.
// Level 71 added Task.FreshWorktree and Workspace.TaskRun for disposable task worktrees.
// Level 70 added NewSession.Monitor and model.Workspace.Monitor: Monitor
// tabs. A client below MonitorTabLevel never sees one.
// Level 69 added MonitorWatch and MonitorSample: a Monitor tab's readings
// of its daemon's machine, drawn with sector's view.
// Level 68 added SessionLink, SessionOrder and model.Session.Remotes:
// shared sessions, whose tabs are on several hosts.
// Level 67 added Activity.Command, the command a pending approval asks
// to run, for the board's cards.
// Level 66 added Pane.LastPromptAt for jumping to the latest prompt.
// Level 65 added Pane.LimitResume for saved usage-limit continuations.
// Level 64 removed decision models: Activity.Advice, AdviceP, AdviceRule,
// Urgency, Review and Stuck, State.Decide and ChatApprove.By. An older window
// reads their zero values, which is what a daemon with decisions off sent.
// Level 63 added worktree teardown approval and command previews.
// Level 62 added ForkPane for terminal agent forks and WorktreeInfo.UsedBy.
// Level 61 added Press, Activity.Options, OptionNotes, Buttons and Menu:
// a row presses an answer the form on its pane's screen offers.
// Level 60 added OpenPopup.Path, resolved and appended to Cmd by the daemon.
// Level 59 added State.Drafting, DraftHeld and Delivered, and Deliver: a
// message waits for the user's draft in an agent's input box, and the window's
// go through the daemon so that one check holds them all.
// Level 58 added Pane.History for saved pane output; live StateMsg omits it.
// Level 57 added Commands, CommandResult and Frame.PromptMarks.
// Level 56 added EditScrollback, Scrollback, ScrollbackResult and Pane.ScrollbackFile.
// Level 55 added View.Live: panes a GUI wants at the live screen whatever
// the shared scroll position, as picture in picture shows them.
// Level 54 added OpenPopup and Workspace.Popup: a floating pane over a
// tab's splits, from pitwall popup.
// Level 53 added OpenForm, FormAnswer and State.Forms: `pitwall form`
// shows a form or a dashboard over the caller's tab.
// Level 52 added Pane.Program: what a program reported with OSC 7501 or
// pitwall status.
// Level 51 added Tmux, TmuxResult, Pane.TmuxTitle, Pane.TmuxHoldFailed and FocusSession.Pane.
// Level 50 added State.Closed, ReopenTab and ForgetTab: tab search
// reopens closed tabs.
// Level 49 added SetTabInbox and Workspace.Settled, SnoozedUntil and
// SnoozedAt: the sidebar inbox's settled and snoozed tabs.
// Level 48 added images (the kitty graphics protocol): vt.Grid.Images,
// FrameRows.Images, Image and ImageResult, and Resize.CellW and CellH.
// Level 46 added ChatUnarchive: a chat archived back to a tab, as aide's
// Restore does.
// Level 45 added ChatRename, ChatPin and model.Chat.Pinned: rename and
// pin a chat, as aide's task history does.
// Level 44 added ChatRewind.KeepFiles: a rewind of the conversation alone.
// Level 43 added ChatSet.Provider: switch a chat to another provider.
// Level 42 added ChatNew.Attachments, ChatSend.Attachments and
// QueuedMessage.Attachments: aide's images, files and pasted text.
// Level 41 added chat prompt excerpts, queue actions and per-start fake failures.
// Level 40 added ChatFork and ChatRewind.
// Level 39 added ChatProviders and ChatProviderList for configured chat agents.
// Level 38 added Task.NextStart and Task.Repeat: scheduled queued tasks.
// Level 37 added chats (managed sessions): model.Chat, State.Chats,
// Workspace.Chat and the Chat* messages. A client below ChatLevel never
// sees a chat tab.
// Level 36 added Activity.AutoContinues: the hover card explains when
// Claude Code handles its own usage-limit resume.
// Level 35 added account profiles on NewSession, NewTab and Task.
// Level 34 added SearchAll and SearchAllResult: cancellable session search.
// Level 33 added PR.ChangeRequests, the reviews requesting changes.
// Level 32 added PasteImage and PasteImageResult: a window whose daemon
// runs on another machine pastes an image from its own clipboard.
// Level 31 added Favicon and FaviconResult: a window whose daemon runs
// on another machine gets repo icons from the daemon.
// Level 30 added NewWorkspace.Lane and Workspace.Lane: a fleet worker's
// lane, its timebox and what pitwall did about it.
// Level 29 added Env on NewSession, NewWorkspace, Task and Pane: a
// preset's variables and the guard's, kept across restarts.
// Level 28 added SetStatus, Workspace.Status and Activity.QuietSince: a
// script's line under a tab's row, and how long a working agent's screen
// has been still.
// Level 27 added PR.Head, Reason and Detail, why a pull request is not
// ready to merge, and BranchStats.Compare, the page to open one off GitHub.
// Level 26 added SecondOpinion: another agent reviews a tab's changes,
// and the daemon sends its reply to the tab's agent.
// Level 25 added StateMsg.Build: the window offers to restart a daemon
// that runs an older release at the same Level.
// Level 24 added Activity.Resumes and CancelResume: the daemon types
// continue into an agent a usage limit stopped, once the limit resets.
// Level 23 added State.Listening, the open ports of each tab's block.
// Level 22 added NewWorkspace.Root: an agent's worktree tab joins the
// agent's group, not the repo's.
// Level 21 added Activity.Stuck, a long-working agent the decision
// model says is stuck.
// Level 20 added Workspace.Parent and ParentPane on NewSession and
// NewWorkspace: a tab an agent opens hangs under the agent's tab.
// Level 19 added FocusDir, from `pitwall focus`: vim at the edge of its
// windows moves the GUI's focus to the next pane.
// Level 18 added SetTabOptions and Workspace.Pinned and Color: a pinned
// tab refuses CloseTab and KillSession.
// Level 17 added Pane.RemoteControl: Claude Code's /remote-control is on.
// Level 16 added Send and State.Queued: a message to another agent that
// the daemon types at its next prompt.
// Level 15 added Prompt, Read and ReadResult: an agent types into another
// agent's pane and reads its reply.
// Level 14 added View and FrameRows: a GUI of this Level gets frames of
// the panes it shows alone, and of each one the rows that changed.
// Level 13 added Text, TextResult and vt.Grid.Wrapped: a copy of a
// selection that runs past the view.
// Level 12 added State.Tasks, NewTask and DropTask: the task queue.
// Level 11 added NewWorkspace.From and Cmd, DeleteWorkspace.Force,
// WorktreeQuery, WorktreeInfo and DeleteWorktree.
// Level 10 added State.Overlaps, the conflict radar.
// Level 9 added State.PRs, the pull request of each tab's branch.
// Level 8 added Answer, Allow or Deny from a GUI.
// Level 7 added Pane.HooksMissing.
// Level 6 added Workspace.Ports, the port block of a worktree tab.
// Level 5 added Scroll.Prompts and State.Clipboard, and GUIs that send
// SeePane on every change of their focused pane, "" for none.
// Level 4 added Search, SearchResult and Frame.ScrollPushed.
// Level 3 added model.BranchStats.Base, the default branch's ref.
// Level 2 added State.Notice and DismissNotice: why the daemon started
// without the saved tabs.
// Level 1 added Hello.Level, StateMsg.Level and Unknown, and made a
// matching Version enough. Daemons of Version 16 and earlier refuse every
// Version but their own and ignore Level.
//
// Version 18 added Pane.ResumeCmd for self-reported agents. Levels through
// 48 remain available so clients keep the existing feature gates.
// Version 17 added AgentExplain and AgentExplanation.
// Version 16 added NewSession.Loose, a tab outside every group.
// Version 15 added Pane.Transcript, the agent session's own file.
// Version 14 added Pane.Held and ExitUnknown: a held pane survives a daemon
// restart.
// Version 13 added Pane.AgentMode.
// Version 12 added NewSession.Cmd and Hello.Kind "watch", and a pane
// opened with NewSession.Cmd stays, Exited, after its process ends, until
// the daemon restarts.
// Version 11 added decision models: Activity.Advice, AdviceP, AdviceRule,
// Urgency and Review, and State.Decide.
// Version 10 added vt.Cell.Link, the OSC 8 hyperlink on each cell of a frame.
// Version 9 added sessions: model.Session and State.Sessions in place of
// State.Order, SessionID on tabs and groups, Hello.Session, SessionNew,
// SessionRename, SessionKill and SessionShow, and NewSession.SessionID,
// AddProject.SessionID and FocusSession.SessionID.
// Version 8 added Activity.Unseen and SeePane, and OSC 9/99/777
// notifications show as an awaiting-input activity.
// Version 7 added State.Order, one order for groups and ungrouped tabs: at
// the top level MoveSession.Before and MoveGroup.Before may name a group or
// a tab. Tabs get no generated name.
// Version 6 has one tab per session: NewTab creates a session, CloseTab
// kills one, RenameTab names one and SelectTab does nothing.
// Version 5 added MoveSession and MoveGroup for drag-and-drop ordering.
// Version 4 added Workspace.NameSet and Label and Pane.Prompt.
// Version 3 added tabs, detach, kill, group by folder, Sync and FocusSession.
// Version 2 added sessions and groups (NewSession, SetSessionGroup, NewGroup,
// RenameGroup, DeleteGroup, Hello.Cwd) and length-prefixed frames.
const Version = 18

// Level is the count of additive changes within Version; see Version.
// Level 114 added PR bases, branch push and default branch data, pane model
// and effort, and worker attempt and driver fields.
//
// Level 115 added State.Fleet and NewWorkspace.Task.
//
// Level 116 added Prompt.From.
//
// Level 117 added daemon fleet routing.
//
// Level 118 added FleetOutcome to lanes and fleet tasks.
//
// Level 119 added caller-resolved paths for local fleet launches.
//
// Level 120 added Workspace.RepoCommonDir for grouping linked worktrees.
//
// Level 121 added per-launch fleet metadata and routing, task branches,
// and the selected orchestrator in a session.
//
// Level 122 added RespawnAs and FleetMessages for the fleet view.
//
// Level 123 added the confirmed pane for RespawnAs and paged FleetMessages.
//
// Level 124 added Activity.ReportStatus so a completed turn's report status
// (done, blocked or progress) persists across restarts and report eviction.
//
// Level 125 added Agent to lanes and fleet outcomes.
//
// Level 126 added named agent casting: NewWorkspace.Agent, FleetPlan.Cast,
// and Lane.Skills / Lane.SkillWarnings.
//
// Level 127 added agent stages on lanes and tasks: Lane.Stages,
// Lane.StageIndex, Lane.SignOff, Lane.PendingAdvance, FleetTask.Stages,
// and ReopenSignOff.
//
// Level 128 added agent faces: State.Faces, Lane.Face, StageStep.Face,
// AgentAvatar, and AgentAvatarResult.
//
// Level 129 added StageStep.Pane so wait --children can list each finished
// stage's pane id while the daemon retains its reply.
//
// Level 130 added AskStatus for asking a silent worker for its status.
//
// Level 131 added CacheRecap (CacheRecapLevel): restart a Claude Code
// session from a recap once its prompt cache expired.
//
// Level 132 added councils: Workspace.Council, CouncilStart, CouncilStop
// and CouncilSend.
//
// Level 133 added Workspace.FocusedAt: when a window last showed the tab's
// agent focused, which the agent switcher orders by.
//
// Level 134 added FleetTask.QueuedAt and PR.MergedAt so queued tasks and merged
// PRs track their true state timestamps.
//
// Level 135 added CouncilSeat.FailCause: the typed cause when a seat fails.
//
// Level 136 added ChatProvider.Path, Version, SignedIn and Fix so provider
// discovery reports CLI availability and sign-in state; older clients ignore
// them.
//
// Level 137 added ServiceTier and Traits on ChatNew and ChatSet for speed
// and model traits (ENG-3633).
//
// Level 138 added Attachments on ChatAnswer for user-input answer attachments
// (ENG-3633).
//
// Level 139 added Attachments and HasAttachments on ChatQueue so edit can
// update queued attachments (ENG-3633).
//
// Level 140 added sample.Host.IOStall, from sector 0.1.10.
//
// Level 141 added Content on ChatApprove for MCP form responses (ENG-3633).
//
// Level 142 added model.Check's Status, URL, Workflow, Started and
// Finished: GitHub's own outcome of a check, for the web's prChecks.
//
// Level 143 added ChatNew.FetchBase and PR, for the web's start.
//
// Level 144 added Profile on ChatNew (ENG-3861).
//
// Level 145 added Workspace.AutoSettleOptOut.
//
// Level 146 added SetTabInbox.Only for single-field inbox updates.
//
// Level 147 added WorkspaceImage and WorkspaceImageResult for reading images
// inside a workspace on another host.
//
// Level 148 added LoadMsg (LoadMsgLevel): a load-only change reaches a GUI as
// its State.Load alone, not a whole StateMsg.
//
// Level 149 added MoveToWorktree and ChatHandoff (HandoffLevel).
//
// Level 150 added WorktreeQuery.Move, WorktreeInfo.Others,
// MoveToWorktree.Changed and Previewed, and ChatResult.Source
// (MovePreviewLevel).
//
// Level 151 added AllowWebAccess and model.Workspace.Origin, Trust and
// TrustLost (TrustLevel, ENG-3894).
//
// Level 152 added ChatApprove.Option: answer a prompt with one of its
// session.Approval.Options. A client needs no level check, since only a
// daemon at this level fills Approval.Options.
//
// Level 153 added model.Chat.HandoffRecap.
//
// Level 154 added TriggerAutomation and model.Workspace.Automation.
//
// Level 155 added model.InboxItem.Answer, which only the phone's copy of a
// tab's inbox sets; a window reads it as false.
//
// Level 156 added model.FleetOutcome.Fixes, Rejected and Task (ENG-4024):
// a task's review rounds, the approaches they ruled out and its first
// prompt. An older peer shows none.
//
// Level 157 added NewWorkspace.Local, HostCheck.Local, model.Lane.Local and
// model.FleetTask.Local (LocalLevel). An older daemon ignores HostCheck.Local
// and checks the push too.
//
// Level 158 added MergeWhenGreen and model.Workspace.AutoMerge
// (MergeWhenGreenLevel, ENG-4031).
//
// Level 159 added model.StageStep.Hold (ENG-4044): why a stage's DONE did
// not hand off. An older peer drops it and still shows the tab as needing the
// user, from its Activity.ReportStatus.
//
// Level 161 added ReadFile and ReadFileResult (ReadFileLevel, ENG-4246): a
// file link clicked in a window on another machine. A window tells the user
// that an older daemon cannot send it.
//
// Level 162 added PageWindow, OpenPage and PageOpened (OpenPageLevel).
//
// Level 163 added SecretSave and SecretSaved (SecretLevel, ENG-4245).
//
// Level 164 added model.FleetTask.Landed: a planned task's work reached the
// default branch without a tab. An older peer drops it and shows the task as
// queued.
//
// Level 166 added model.Lane.CISent and CISentAt, model.StageSignOff.MoreImages
// and model.StageAdvance.Note (ENG-4326). An older peer drops them.
//
// Level 167 added OpenRequest and RequestAnswer (AgentRequestLevel,
// ENG-4327). Level 165 was handed out and not used.
//
// Level 168 added model.ClosedTab.End, a worker's last state. A window reads
// an older daemon's as unknown and leaves the closed worker out of Crew.
//
// Level 169 added parliaments: CouncilStart.Mode and what goes with it,
// Council.Mode and Council.Run.
const Level = 169

// ParliamentLevel added CouncilStart.Mode. An older daemon would drop the
// field and convene a plain council.
const ParliamentLevel = 169

// AgentRequestLevel added OpenRequest and RequestAnswer.
const AgentRequestLevel = 167

// SecretLevel added SecretSave and SecretSaved. A client never sends a
// value to an older daemon.
const SecretLevel = 163

// ReadFileLevel added ReadFile.
const ReadFileLevel = 161

// LocalLevel added local-only workers. An older daemon would drop the flag
// and tell the worker to push, so clients refuse to send it one.
const LocalLevel = 157

// MergeWhenGreenLevel added MergeWhenGreen.
const MergeWhenGreenLevel = 158

// MergeWhenGreen turns tab WorkspaceID's Merge when green on or off. The
// daemon takes On only from a window outside its own panes and chats, so an
// agent cannot give itself a merge; anyone may turn it off.
type MergeWhenGreen struct {
	WorkspaceID string
	On          bool
}

// AutomationLevel added TriggerAutomation.
const AutomationLevel = 154

// TrustLevel added AllowWebAccess.
const TrustLevel = 151

// AllowWebAccess trusts tab WorkspaceID's folder for web access as a new
// local tab's: the tab menu's Allow web access, the only way back after a
// start dropped the tab's Trust. The daemon takes it only from the local
// socket.
type AllowWebAccess struct {
	WorkspaceID string
}

// MovePreviewLevel added WorktreeQuery.Move and WorktreeInfo.Others: what
// a MoveToWorktree would carry, for its confirmation; MoveToWorktree's
// Changed and Previewed, which refuse a move of files the confirmation
// did not list; and ChatResult.Source.
const MovePreviewLevel = 150

// HandoffLevel added MoveToWorktree and ChatHandoff.
const HandoffLevel = 149

// WorkspaceImageLevel added WorkspaceImage and WorkspaceImageResult.
const WorkspaceImageLevel = 147

// CacheRecapLevel is the level that added CacheRecap.
const CacheRecapLevel = 131

const CouncilLevel = 132

const FacesLevel = 128
const StagesLevel = 127
const NamedAgentsLevel = 126
const FleetRoutingLevel = 117
const FleetLaunchPathsLevel = 119
const FleetLaunchOptionsLevel = 121

// RepoCommonDirLevel is the level that added Workspace.RepoCommonDir.
const RepoCommonDirLevel = 120

// FleetPlanLevel is the level that added State.Fleet and NewWorkspace.Task.
const FleetPlanLevel = 115

// MachineLoadDetailLevel is the level that added MachineLoad.Seq and
// MachineLoad.Detail for the machine load hover card.
const MachineLoadDetailLevel = 109

// SendResultLevel is the level that added SendResult and Send.Wait/Timeout.
const SendResultLevel = 110

// MachineLoadLevel is the level that added State.Load, each machine's CPU,
// memory and free disk reading.
const MachineLoadLevel = 107

// ClearPaneLevel is the level that added ClearPane.
const ClearPaneLevel = 106

// RemoteDevProxyLevel is the level that added SyncRemoteDev for forwarding
// remote worktree tabs and ports through the local dev proxy.
const RemoteDevProxyLevel = 108

// WorkerReportLevel is the level that added State.Reports, the worker report cards.
const WorkerReportLevel = 105

// HeadlineLevel is the level that added State.Headlines, the turn headlines.
const HeadlineLevel = 104

// DockLevel is the first daemon that fills State.Inbox, the chat's inbox
// dock.
const DockLevel = 103

// AwayLevel is the first daemon that fills State.Away and takes
// ChatAwayDismiss.
const AwayLevel = 102

// SubscribeLevel added ChatSubscribe and ChatDeltas.Push. Below it a
// window polls ChatRead.
const SubscribeLevel = 100

// ChatTerminalAgentsLevel is the first daemon whose ChatTerminal flips
// Codex and Antigravity chats too; a window offers their terminal view
// only from it.
const ChatTerminalAgentsLevel = 101

// JoinLevel added ChatSend.Join. Below it a window steers the draft alone
// and leaves the queue for the turn's end.
const JoinLevel = 99

// QuestionStepLevel added ChatAnswer.Step and Target for driving TUI pane
// chats' question screens one step at a time.
const QuestionStepLevel = 98

// PastedFileLevel is the first daemon that saves a ChatSend's pasted-text
// attachment to a file in the tab's paste folder and puts the file's path
// where the text names it ([Pasted text #N]), for the agent to read,
// instead of quoting the text in the prompt; it takes up to
// MaxPastedText of it.
const PastedFileLevel = 94

// MaxPastedText is the most text one pasted-text attachment carries to a
// daemon at PastedFileLevel.
const MaxPastedText = 8 << 20

// LimitQueueLevel is the first daemon that queues a pane chat's ChatSend
// How "queue" while its agent is idle, and drops a chat's limit resume
// when a message is queued, so a continue queued at a usage limit goes
// once, when the limit resets.
const LimitQueueLevel = 95

// RewindFilesLevel added ChatRewindCheck, ChatRewindFiles and
// ChatRewind.Stash; a window offers Revert files too only from it.
const RewindFilesLevel = 96

// ChatFindLevel added ChatFind and ChatFindResult. Below it a window
// finds in what it has loaded of a chat.
const ChatFindLevel = 96

// SmartQueueLevel is the first daemon that joins a chat's queue into one
// prompt, takes ChatQueue Actions "separate" and "together", and steers a
// managed Claude chat with Send now.
const SmartQueueLevel = 91

// SlashLevel is the first daemon that sends each chat its agent's slash
// commands; with an older one the composer's / menu says it has none.
const SlashLevel = 93

// QueueLevel is the first daemon that takes ChatQueue Action "now" and
// queue actions on a pane chat, whose mid-turn messages it holds until
// the turn ends.
const QueueLevel = 88

// ChatAsideLevel added ChatAside and ChatAsideResult.
const ChatAsideLevel = 89

// PaneRewindLevel is the first daemon that rewinds a pane chat through
// Claude Code's own rewind picker.
const PaneRewindLevel = 89

// ChatPageLevel added ChatRead.Before and Item and ChatDeltas.Older, Page
// and Item: a chat's history comes as its tail, then in pages, with long
// fields cut until a window asks for the item whole.
const ChatPageLevel = 86

// ChatNowLevel is the first daemon sure to take ChatSend How "now": level
// 85 daemons came both before and after it, and the older ones refuse it.
const ChatNowLevel = 86

// ServersLevel is the first daemon that fills State.Servers and takes
// ServerStop.
const ServersLevel = 97

// SuggestLevel is the first daemon that answers ChatSuggest.
const SuggestLevel = 97

// EmptyPaneChatLevel is the first daemon that answers Chat* messages for a
// pane chat before a hook named its transcript, with an empty chat; a
// window shows such a pane as a chat only then.
const EmptyPaneChatLevel = 92

// AntigravityLevel is the first daemon that answers Chat* messages for a
// pane running Antigravity CLI's TUI and knows the antigravity chat
// provider; a window shows such a pane as a chat, and starts agy as one,
// only then.
const AntigravityLevel = 90

// CodexPaneChatLevel is the first daemon that answers Chat* messages for a
// pane running Codex's TUI; a window shows such a pane as a chat only then.
const CodexPaneChatLevel = 87

// PaneChatLevel is the first daemon that answers Chat* messages for a pane
// running Claude Code's TUI; a window shows such a pane as a chat only then.
const PaneChatLevel = 85

// ChatTerminalLevel added ChatTerminal and model.Chat.Terminal.
const ChatTerminalLevel = 84

// StartHistoryLevel retains start identities across a daemon handoff.
const StartHistoryLevel = 81

// SectorDiskLevel is sector v0.1.9, whose samples and process table carry
// DiskBps; an older peer drops the field.
const SectorDiskLevel = 80

// HostCheckLevel added HostCheck and HostCheckResult.
const HostCheckLevel = 79

// HostCheck asks whether a worker would start here with Cmd and Env, as
// NewSession or NewWorkspace would start it: Cmd on the daemon's PATH,
// pitwall's hooks and the agent's login in the config dir Env over the
// daemon's environment names, and with Repo set, a git work tree there
// whose origin git can read and, unless Local, attempt a dry-run push to, and
// gh can open a pull request on when it is on GitHub. A leading ~/ in Repo is
// the daemon's home folder. Clone, origin's URL on the asking machine, goes in
// the clone command a missing Repo's fix gives. The daemon answers this client
// alone with a HostCheckResult.
type HostCheck struct {
	Cmd, Env    []string
	Repo, Clone string
	Cwd         string // the worker's launch directory, including a leading ~/
	Local       bool   // NewWorkspace.Local: the worker never pushes, so skip the push checks
}

// HostCheckResult is what would stop a HostCheck's worker, or with Warn
// set, what it would start without, each with its Fix: a command to run
// on the checked machine, or what to change there.
type HostCheckResult struct {
	Problems []HostProblem
}

// HostProblem is one line of a HostCheckResult.
type HostProblem struct {
	What, Fix string
	Warn      bool
}

// WorktreeHostLevel added NewWorkspace.Timebox and Nudge, model.Lane.Timebox
// and Nudge, and ~/ expansion in NewWorkspace.Root.
const WorktreeHostLevel = 78

// RemoteWorkerLevel added NewSession.ID and ParentTab, NewWorkspace.ID,
// ParentTab and SessionID, Workspace.RemoteParent and ClientID,
// ClosedTab.Origin, Session.Workers,
// RemoteWorkers and Reparent.
const RemoteWorkerLevel = 77

// OriginLevel added State.Daemon, Session.Origin, SessionNew.Origin and
// SetOrigin.
const OriginLevel = 76

// GuardGateLevel refuses to start a pane with the guard on unless it runs
// an agent with pitwall's checked hook, extension or plugin in the config
// dir it reads. A client sends a guarded start only to a daemon at this
// level or above.
const GuardGateLevel = 75

// CloseDoneWorkersLevel adds finished-worker cleanup and retained result metadata.
const CloseDoneWorkersLevel = 73

// MonitorTabLevel added NewSession.Monitor and model.Workspace.Monitor.
const MonitorTabLevel = 70

// MonitorLevel added MonitorWatch and MonitorSample.
const MonitorLevel = 69

// MonitorWatch asks for a MonitorSample every Interval while the Monitor
// tab WorkspaceID is on screen. Interval 0 stops this client's watch, for a
// paused view or a tab that left the screen.
type MonitorWatch struct {
	WorkspaceID string
	Interval    time.Duration
}

// MonitorSample is one reading of the daemon's machine. Err is set, and
// the reading empty, where sector cannot sample, such as on macOS. Tabs
// maps the Key of each procs.Agent group to the pane its agent runs in.
// It carries no command line, environment or folder beyond what sector's
// Snapshot and Table hold.
type MonitorSample struct {
	Snapshot sample.Snapshot
	Table    procs.Table
	Tabs     map[string]string
	Err      string
}

// SharedLevel added SessionLink and SessionOrder.
const SharedLevel = 68

// SessionLink makes the session Remote on host Host part of the shared
// session SessionID, or with Remote "" no longer part of it, which ends
// SessionID when it has no tab here then. Forget adds ids to
// model.RemoteSession's Forget and Unforget takes them out; a part that
// changes its Remote starts with Forget alone. Kill instead only sets
// model.Session's Killing. A window sends it; the daemon only keeps it
// (docs/remote.md).
type SessionLink struct {
	SessionID, Host, Remote string
	Forget, Unforget        []string
	Kill                    bool
}

// SessionOrder sets SessionID's Order as given, other hosts' tabs and
// groups included, for a window that moved an item of a shared session.
type SessionOrder struct {
	SessionID string
	Order     []string
}

// PopupPathLevel added OpenPopup.Path.
const PopupPathLevel = 60

// ForkLevel added ForkPane, including caller-based parenting.
const ForkLevel = 62

// ForkPane opens a terminal fork beside Pane, in its group.
// ParentPane is the calling pane, empty for a fork from the menu or outside pitwall.
// Worktree creates a branch and worktree from the source checkout's HEAD.
type ForkPane struct{ Pane, Worktree, Name, ParentPane string }

// TeardownLevel adds approval of the exact repo command before worktree removal.
const TeardownLevel = 63

// PopupLevel added OpenPopup.
const PopupLevel = 54

// ChatAttachLevel added ChatSend.Attachments: images sent with a chat
// message.
const ChatAttachLevel = 42

// CommandsLevel adds OSC 133 command blocks.
const CommandsLevel = 57

// ClosedLevel added State.Closed, ReopenTab and ForgetTab.
const ClosedLevel = 50

// FormLevel added OpenForm, FormAnswer and State.Forms.
const FormLevel = 53

// InboxLevel added SetTabInbox.
const InboxLevel = 49

// InboxPatchLevel added SetTabInbox.Only.
const InboxPatchLevel = 146

// ImageLevel added images: Image, ImageResult and the placements on frames.
const ImageLevel = 48

// ChatSkillLevel added the provider Skill on ChatNew and ChatSend.
const ChatSkillLevel = 47

// ChatUnarchiveLevel added ChatUnarchive.
const ChatUnarchiveLevel = 46

// ChatPinLevel added ChatRename and ChatPin.
const ChatPinLevel = 45

// ChatForkLevel added ChatFork and ChatRewind.
const ChatForkLevel = 40

// ChatProvidersLevel added provider discovery for managed chats.
const ChatProvidersLevel = 39

// ChatLevel added chats and the Chat* messages.
const ChatLevel = 37

// ProfileLevel added account profiles on NewSession, NewTab and Task.
const ProfileLevel = 35

// Since is the Level needed by msg, 0 for one every daemon of this Version
// knows. A client sends msg only to a daemon at that Level or above.
func Since(msg any) int {
	switch m := msg.(type) {
	case PageWindow, OpenPage, PageOpened:
		return OpenPageLevel
	case LoadMsg:
		return LoadMsgLevel
	case WorkspaceImage, WorkspaceImageResult:
		return WorkspaceImageLevel
	case ReadFile, ReadFileResult:
		return ReadFileLevel
	case CouncilStart:
		if m.Mode != "" {
			return ParliamentLevel
		}
		return CouncilLevel
	case CouncilStop, CouncilSend:
		return CouncilLevel
	case SyncRemoteDev:
		return RemoteDevProxyLevel
	case AgentAvatar, AgentAvatarResult:
		return FacesLevel
	case CacheRecap:
		return CacheRecapLevel
	case MoveToWorktree, ChatHandoff:
		return HandoffLevel
	case ReopenSignOff:
		return StagesLevel
	case AskStatus:
		return AskStatusLevel
	case RespawnAs:
		return FleetViewActionsLevel
	case FleetMessages:
		if m.Session != "" || m.AfterID != "" || m.AfterSeq != 0 {
			return FleetViewActionsLevel
		}
		return FleetViewLevel
	case FleetMessagesResult:
		return FleetViewLevel
	case HostCheck, HostCheckResult:
		return HostCheckLevel
	case RemoteWorkers, Reparent:
		return RemoteWorkerLevel
	case NewWorkspace:
		if m.Local {
			return LocalLevel
		}
		if m.Agent != "" {
			return NamedAgentsLevel
		}
		if m.FleetMeta != (model.FleetMeta{}) || m.Routing != "" {
			return FleetLaunchOptionsLevel
		}
		if m.LaneContract != "" || len(m.LanePrograms) > 0 {
			return FleetLaunchPathsLevel
		}
		if m.LaneBrief != "" || m.DriverOverride != "" || m.DriverReason != "" || m.Guard {
			return FleetRoutingLevel
		}
		if m.Task != "" {
			return FleetPlanLevel
		}
		if m.ID != "" || m.ParentTab != "" || m.SessionID != "" {
			return RemoteWorkerLevel
		}
	case SetOrigin:
		return OriginLevel
	case SessionNew:
		if m.Origin != (model.Origin{}) {
			return OriginLevel
		}
	case Skillshare, SkillshareResult:
		return SkillshareLevel
	case CloseDoneWorkers:
		return CloseDoneWorkersLevel
	case AllowWebAccess:
		return TrustLevel
	case MergeWhenGreen:
		return MergeWhenGreenLevel
	case NewSession:
		if m.ID != "" || m.ParentTab != "" {
			return RemoteWorkerLevel
		}
		if m.Monitor {
			return MonitorTabLevel
		}
	case MonitorWatch, MonitorSample:
		return MonitorLevel
	case SessionLink, SessionOrder:
		return SharedLevel
	case Press:
		return 61
	case Deliver:
		return 59
	case ForkPane:
		return ForkLevel
	case OpenPopup:
		if m.Path != "" {
			return PopupPathLevel
		}
		return PopupLevel
	case ClearPane:
		return ClearPaneLevel
	case EditScrollback, Scrollback, ScrollbackResult:
		return 56
	case ReopenTab, ForgetTab:
		return ClosedLevel
	case Tmux, TmuxResult:
		return TmuxLevel
	case OpenForm, FormAnswer:
		return FormLevel
	case Commands, CommandResult:
		return CommandsLevel
	case SetTabInbox:
		if m.Only != 0 {
			return InboxPatchLevel
		}
		return InboxLevel
	case Image, ImageResult:
		return ImageLevel
	case ChatRewindCheck, ChatRewindFiles:
		return RewindFilesLevel
	case ChatFind, ChatFindResult:
		return ChatFindLevel
	case ChatAside, ChatAsideResult:
		return ChatAsideLevel
	case OpenRequest, RequestAnswer:
		return AgentRequestLevel
	case SecretSave, SecretSaved:
		return SecretLevel
	case ServerStop, ServerStopResult:
		return ServersLevel
	case ChatSuggest, ChatSuggestResult:
		return SuggestLevel
	case ChatAwayDismiss:
		return AwayLevel
	case ChatSubscribe:
		return SubscribeLevel
	case ChatTerminal:
		return ChatTerminalLevel
	case ChatUnarchive:
		return ChatUnarchiveLevel
	case ChatRename, ChatPin:
		return ChatPinLevel
	case ChatFork, ChatRewind:
		return ChatForkLevel
	case ChatProviders, ChatProviderList:
		return ChatProvidersLevel
	case ChatAnswer:
		if m.Step != "" {
			return QuestionStepLevel
		}
		return ChatLevel
	case ChatNew, ChatSend, ChatInterrupt, ChatApprove, ChatSet, ChatQueue, ChatRead, ChatArchive, ChatResult, ChatDeltas:
		return ChatLevel
	case SearchAll, SearchAllResult:
		return 34
	case PasteImage, PasteImageResult:
		return 32
	case Favicon, FaviconResult:
		return 31
	case SetStatus:
		return 28
	case SecondOpinion:
		return 26
	case CancelResume:
		return 22
	case FocusDir:
		return 19
	case SetTabOptions:
		return 18
	case Send:
		if m.Wait || m.Timeout > 0 {
			return SendResultLevel
		}
		return 16
	case SendResult:
		return SendResultLevel
	case Prompt, Read, ReadResult:
		return 15
	case View, FrameRows:
		return 14
	case Text, TextResult:
		return 13
	case TriggerAutomation:
		return AutomationLevel
	case NewTask:
		if m.Task.FreshWorktree {
			return TaskWorktreeLevel
		}
		return 12
	case DropTask:
		return 12
	case WorktreeQuery, WorktreeInfo, DeleteWorktree:
		return 11
	case Answer:
		return 8
	case Search, SearchResult:
		return 4
	case DismissNotice:
		return 2
	}
	return 0
}

// Client to daemon.

type Hello struct {
	Version int
	// Level is the client's proto.Level, 0 from clients before level 1.
	Level int
	// Kind is "gui", "hook", "cli" or "watch". A watch client gets the
	// StateMsg and PaneExited pushes a GUI gets, but no frames, and counts
	// as no window. StateMsg pushes coalesce: close changes arrive as one.
	Kind string
	// Cwd is where the GUI was launched. When no session exists yet, the
	// daemon opens one there with a shell, so pitwall starts like tmux.
	Cwd string
	// Session is the name of the session a GUI opens on, made (with a
	// shell in Cwd) when missing; "" means the most recently used one.
	// The daemon also gives that session a shell when all its tabs are
	// detached.
	Session string
}

// NewSession opens an ungrouped tab (or one in GroupID) with a shell pane
// in Cwd ("" means $HOME), last at the top level of session SessionID.
// SessionID "" means FromPane's session, else the most recently used one;
// with no session at all the daemon makes one. An empty Name leaves the tab
// unnamed.
type NewSession struct {
	Profile   string
	Name      string // "" leaves it unnamed
	Cwd       string
	GroupID   string
	SessionID string
	// Cmd, when set, runs in the pane instead of the shell. The pane is
	// Held: it stays after the command exits, Exited with its ExitCode,
	// until closed, across daemon restarts too (see daemon.NewWith).
	Cmd []string
	// FromPane, when set, starts the session in that pane's current
	// directory (where its shell is now), falling back to Cwd.
	FromPane string
	// Loose keeps the tab out of every group, even one for its folder.
	Loose bool
	// ParentPane, when set, is the pane whose agent asked for the tab (the
	// CLI's PITWALL_PANE): its tab becomes the new tab's Parent when both
	// are in one session.
	ParentPane string
	// Env is added to Cmd's environment, now and after a restart
	// (model.Pane.Env). A daemon below EnvLevel ignores it.
	Env []string
	// Monitor opens a Monitor tab (model.Workspace.Monitor) and ignores
	// Cwd, Cmd and Env. When SessionID has one already, the daemon shows
	// that one instead: one per session and machine.
	Monitor bool
	// ID, when set, is the new tab's id: 16 hex digits the client chose, so
	// it can repeat a start whose answer it lost. A tab, live or closed,
	// that already has it with the same session and parent makes the
	// request succeed with nothing started; any other owner refuses it.
	ID string
	// ParentTab is the parent's tab id on another machine's daemon, for a
	// tab whose ParentPane is not on this one (model.Workspace.RemoteParent).
	ParentTab string
}

// SetSessionGroup moves a session into a group; "" ungroups it right after
// the group it was in.
type SetSessionGroup struct {
	WorkspaceID string
	GroupID     string
}

// NewGroup makes a group from sessions picked after the fact.
type NewGroup struct {
	Name         string
	WorkspaceIDs []string
}

type RenameGroup struct {
	GroupID string
	Name    string
}

// DeleteGroup removes the group and ungroups its sessions; nothing closes.
type DeleteGroup struct {
	GroupID string
}

type Input struct {
	Pane string
	Data []byte
}

type Resize struct {
	Pane       string
	Cols, Rows int
	// CellW and CellH are a cell's size in the window's pixels, which
	// size images and go to the PTY as its pixel size; 0 from windows
	// below ImageLevel.
	CellW, CellH int
}

type AddProject struct {
	Path      string
	SessionID string // "" means the most recently used session
}

type NewWorkspace struct {
	ProjectID string
	// Name names the tab and, in a git group, the worktree's folder and a
	// new branch. "" takes the branch From checks out, else a generated name.
	Name string
	// From is what a git group's worktree checks out; a daemon below Level
	// 8 ignores it and makes a new branch off the default one.
	From model.WorktreeFrom
	// Cmd, when set, runs in the tab's first pane, held as NewSession.Cmd
	// is; else the tab starts with no pane.
	Cmd []string
	// ParentPane is NewSession.ParentPane. With it the tab joins its
	// parent's group, whatever ProjectID names.
	ParentPane string
	// Root, with ProjectID "" and a ParentPane, is the repository the
	// worktree comes from, so a parent outside the repo's group needs no
	// group made for it.
	Root string
	// Env is NewSession.Env.
	Env []string
	// Lane is the fleet lane Cmd starts, "small", "normal" or "big", for
	// its timebox; "" for none. A daemon below LaneLevel ignores it.
	Lane string
	// ID and ParentTab are NewSession's.
	ID, ParentTab string
	// SessionID, with ProjectID "" and Root, is the session the worktree's
	// tab opens in when its parent is on another machine.
	SessionID string
	// Timebox and Nudge are the lane's rules from the machine that sent
	// the worker, kept in model.Lane: this daemon nudges it after Timebox
	// whether its own fleet mode is on or off. Nudge is nonempty for carried
	// rules, including when Timebox is 0 to disable the timer. Both empty
	// uses this daemon's lane.
	Timebox time.Duration
	Nudge   string
	// Driver names the preset selected by the caller.
	Driver string
	// Task is the id of the fleet task in the parent tab's plan this worker
	// runs. With no ID, the tab's id derives from it, so a retried start
	// makes no second tab.
	Task string
	// LaneBrief asks the daemon to build the lane command from this brief.
	LaneBrief string
	// DriverOverride selects a preset directly. DriverReason records why.
	DriverOverride, DriverReason string
	// Routing overrides the daemon's fleet routing policy for this launch.
	Routing   string
	FleetMeta model.FleetMeta
	Guard     bool
	// Agent names a company agent role (pitwall worktree new --as <agent>).
	Agent string
	// LaneContract and LanePrograms carry absolute paths from a local CLI.
	// LanePrograms maps a preset's agent command to the executable on the caller's PATH.
	LaneContract string
	LanePrograms map[string]string
	// Local is model.Lane.Local. It needs Agent or Lane, whose prompt the
	// daemon writes.
	Local bool
}

type RenameWorkspace struct {
	WorkspaceID string
	Name        string
}

type ArchiveWorkspace struct {
	WorkspaceID string
	Archived    bool
}

type DeleteWorkspace struct {
	WorkspaceID  string
	RemoveBranch bool
	// Force removes a worktree with changes and an unmerged branch, which
	// git refuses otherwise. A daemon below Level 8 ignores it.
	Force bool
	// Teardown approves this exact repo command for this removal only.
	Teardown string
	// SkipTeardown is worktree rm --force: remove without running teardown.
	SkipTeardown bool
}

// WorktreeQuery asks about worktrees. The daemon answers this client
// alone with a WorktreeInfo: with ProjectID, what a new worktree of that
// git group can start from; with WorkspaceID, what deleting that tab's
// worktree would lose; with Orphans, after git worktree prune in every git
// group's repo, the worktrees no tab uses; with Move, a chat's or an agent
// pane's id, what a MoveToWorktree of it would carry (MovePreviewLevel).
type WorktreeQuery struct {
	ProjectID   string
	WorkspaceID string
	Orphans     bool
	Move        string
}

// WorktreeInfo answers Query. Err is why the daemon could not.
type WorktreeInfo struct {
	Query WorktreeQuery
	Err   string
	// For ProjectID, as gitstat.Refs: the default branch ("origin/main"),
	// the local and remote branches, and whether origin is on GitHub.
	Default       string
	Local, Remote []string
	GitHub        bool
	// For WorkspaceID: what git status lists, and whether the tab's branch
	// has commits the default branch lacks.
	Changed  []string
	Unmerged bool
	UsedBy   []string // other tabs whose folders are in this worktree
	// For Move: Changed is the checkout's uncommitted files, which move;
	// Others the other tabs working in the checkout, whose earlier changes
	// move too. Err is why the checkout cannot move; a busy agent is
	// refused only when the move is sent.
	Others []MoveTab
	// For Orphans, every git group's in the daemon.
	Orphans []model.Orphan
	// Teardown is the repo command that needs approval for WorkspaceID.
	Teardown string
}

// MoveTab is another tab working in the checkout a move leaves: its id
// and name, whether it has a transcript pitwall reads (a chat or an agent
// pane), and those of the moving files that transcript edited.
type MoveTab struct {
	ID, Name   string
	Transcript bool
	Touched    []string
}

// DeleteWorktree removes the worktree at Path under <Root>/.worktrees/,
// where Root is a git group's, when no tab uses it, keeping its branch.
// Force removes it with changes.
type DeleteWorktree struct {
	Root, Path   string
	Force        bool
	Teardown     string
	SkipTeardown bool
}

// OpenPane splits Target (or creates the first pane when Target is "").
type OpenPane struct {
	WorkspaceID string
	TabID       string // "" means the session's active tab
	Target      string
	Dir         layout.Dir
	Cmd         []string // empty means the user's shell
}

// OpenPopup opens a floating pane over WorkspaceID's splits, running Cmd
// (the user's shell when empty) in Dir, else the tab's live folder. Pane is
// the id the caller picks for it, so it can wait for the PaneExited, "" for
// one the daemon picks. Width, Height and Title are as model.Popup's. The
// popup closes when its command exits. The daemon answers Error while the
// tab has a popup open already: it never replaces one a script waits on.
type OpenPopup struct {
	WorkspaceID   string
	Pane          string
	Cmd           []string
	Dir           string
	Width, Height string
	Title         string
	// Path is a file to append as one absolute argument to Cmd, resolving
	// ~/ on the daemon's machine and relative paths from Dir.
	Path string
}

// Scroll moves the pane's view into scrollback. Lines > 0 goes back in
// history; the daemon clamps the offset and snaps to 0 on new input.
// Prompts then moves it that many shell prompts (OSC 133 marks) back, or
// forward when negative, putting the prompt at the top; a daemon below
// Level 5 ignores it and the view stays.
type Scroll struct {
	Pane    string
	Lines   int
	Prompts int
}

// Search asks for every match of Query in Pane's scrollback and screen
// (vt.Emulator.Search). The daemon answers this client alone with a
// SearchResult.
type Search struct {
	Pane  string
	Query string
}

// Text asks for the text of Sel in Pane's scrollback and screen
// (vt.Emulator.Text), for a copy of a selection that runs past what the
// client's frame shows. The daemon answers this client alone with a
// TextResult.
type Text struct {
	Pane string
	Sel  vt.Selection
}

// View names the panes a GUI draws now. The daemon sends that GUI frames
// of these panes alone, and a full Frame of each one it adds, so a pane
// shows current once it is drawn again; the others keep running unseen. A
// GUI of this Level gets no frames until its first View. Live are the
// panes of Panes it gets at the live screen, whatever the scroll position
// every client shares; a daemon below Level 55 ignores it.
type View struct {
	Panes []string
	Live  []string
}

type ClosePane struct {
	Pane string
}

type SetLayout struct {
	WorkspaceID string
	TabID       string
	Layout      *layout.Node // ratio changes from dragging dividers
}

// AgentEvent comes from `pitwall hook <provider>`, run by an agent's hook or
// notify config inside a pane. Pane comes from $PITWALL_PANE. Its fields
// never change; see Version.
type AgentEvent struct {
	Pane     string
	Provider model.Provider
	Payload  []byte // the hook's JSON, untouched
}

// Daemon to client.

type StateMsg struct {
	State model.State
	// Level is the daemon's proto.Level, 0 from daemons before level 1.
	Level int
	// Build is the daemon's `pitwall --version`, empty below Level 25.
	Build string
}

type Frame struct {
	Pane  string
	Grid  vt.Grid
	Modes vt.Modes
	// ScrollOffset is how many lines above the live screen the view starts;
	// ScrollMax is the scrollback length. Both 0 when there is no history.
	ScrollOffset, ScrollMax int
	// ScrollPushed counts lines that ever entered the pane's history: row y
	// of Grid shows line ScrollPushed-ScrollOffset+y, as vt.Match numbers
	// lines. 0 from daemons below Level 4.
	ScrollPushed uint64
	// PromptMarks reports retained OSC 133 prompts, from Level 57.
	PromptMarks bool
}

// FrameRows brings the client's last Frame of Pane up to date: row Rows[i]
// of its Grid becomes Cells[i*Cols:(i+1)*Cols], and the other fields
// replace the Frame's. A daemon sends it to GUIs of its Level in place of a
// Frame of the same size, screen and scroll offset; see Diff.
type FrameRows struct {
	Pane         string
	Rows         []int
	Cells        []vt.Cell
	Wrapped      []bool // the whole Grid's
	Cursor       vt.Cursor
	Title        string
	Modes        vt.Modes
	ScrollMax    int
	ScrollPushed uint64
	Images       []vt.Placement // the whole Grid's
}

// SearchResult answers a Search: the newest matches of Query, oldest
// first, and More when older ones were left out.
type SearchResult struct {
	Pane    string
	Query   string
	Matches []vt.Match
	More    bool
}

// Favicon asks for the repo root at or above Dir and that repo's icon
// files, for a window whose daemon runs on another machine. The daemon
// answers this client alone with a FaviconResult.
type Favicon struct {
	Dir string
}

// FaviconResult answers Favicon. Root is "" outside a repo. Files are
// the root's icon files, best first (repoicon.Files), repoicon.Max bytes
// in all; the window decodes them.
type FaviconResult struct {
	Dir, Root string
	Files     []FaviconFile
}

// FaviconFile is one icon file: its path, whose extension marks an SVG,
// and its bytes.
type FaviconFile struct {
	Name string
	Data []byte
}

// AgentAvatar asks the daemon for a named agent's portrait bytes by content
// hash (from model.AgentFace.Avatar). The daemon answers this client alone
// with an AgentAvatarResult.
type AgentAvatar struct {
	Hash string
}

// AgentAvatarResult answers AgentAvatar with the portrait base filename (for
// format detection) and its bytes, or empty Data when Hash is unknown.
type AgentAvatarResult struct {
	Hash string
	Name string
	Data []byte
}

// WorkspaceImage asks the daemon that owns Workspace for an image at Path
// (relative to the workspace's folder, or within it), downscaled to at most
// MaxWidth pixels wide (default and cap 1280). When ModTime is non-zero and
// matches the file's modification time (UnixNano), the daemon replies with
// Unchanged true and no Data. The daemon answers this client alone with a
// WorkspaceImageResult.
type WorkspaceImage struct {
	Workspace string
	Path      string
	MaxWidth  int
	ModTime   int64
}

// WorkspaceImageResult answers WorkspaceImage with re-encoded PNG bytes in
// Data and the file's ModTime (UnixNano), Unchanged when ModTime matched,
// or Err when the image cannot be served.
type WorkspaceImageResult struct {
	Workspace string
	Path      string
	MaxWidth  int
	Data      []byte
	ModTime   int64
	Unchanged bool
	Err       string
}

// ReadFile asks for the file at Path on the daemon's machine, absolute or
// below ~/, for the window's reader: a file link was clicked there. The
// daemon answers this client alone with a ReadFileResult of the same ID.
type ReadFile struct {
	ID   uint64
	Path string
}

// ReadFileResult answers ReadFile with a text file's or a picture's bytes,
// or with Err: not there, too large, not text, not a regular file.
type ReadFileResult struct {
	ID   uint64
	Data []byte
	Err  string
}

// Image asks for the pixels of an image a frame of Pane places
// (vt.Placement.Image). The daemon answers this client alone with an
// ImageResult. A window asks once per key: keys never name other pixels.
type Image struct {
	Pane string
	Key  uint64
}

// ImageResult answers Image. Image.W is 0 when the pane no longer has it.
type ImageResult struct {
	Pane  string
	Image vt.Image
}

// MaxPasteImage is the largest image a PasteImage carries.
const MaxPasteImage = 20 << 20

// PasteImage is an image from the clipboard of a window whose daemon runs
// on another machine, for Pane's agent: PNG, JPEG, GIF or WebP bytes, at
// most MaxPasteImage. The daemon saves it to a file only the user can read
// and answers this client alone with a PasteImageResult.
type PasteImage struct {
	Pane string
	Data []byte
}

// PasteImageResult answers PasteImage with the saved file's path on the
// daemon's machine, or Err.
type PasteImageResult struct {
	Pane, Path, Err string
}

// MaxSecret is the longest value a SecretSave carries, in bytes.
const MaxSecret = session.MaxSecret

// OpenRequest shows Request, a card of the agent of managed chat Chat, to
// the web clients that may answer it. The connection that opened it owns
// it: the daemon sends it the RequestAnswer, and drops the card, and the
// secret file it wrote, when it disconnects.
type OpenRequest struct {
	Chat    string
	Request session.AgentRequest // its ID is the caller's, for RequestAnswer; clients see an ID and CreatedAt of the daemon's
}

// RequestAnswer ends request ID, the caller's own, for its owner alone. An accepted secret
// is in Answer.Secret, or in the file at Path for delivery file. Closed
// means the chat closed first.
type RequestAnswer struct {
	ID     string
	Answer session.AgentAnswer
	Path   string
	Closed bool
}

// SecretSave gives the agent of Chat, a chat or a pane, a secret without
// putting it in a message. The daemon writes Value to a file only the
// user can read and answers this client alone with SecretSaved ID. The
// file goes when the tab closes, and 24 hours after it was saved.
type SecretSave struct{ Chat, ID, Value string }

// SecretSaved answers SecretSave ID with the file's path on the daemon's
// machine, or Err, which never holds the value.
type SecretSaved struct{ Chat, ID, Path, Err string }

// TextResult answers a Text with Sel's text.
type TextResult struct {
	Pane string
	Sel  vt.Selection
	Text string
}

type PaneExited struct {
	Pane     string
	ExitCode int
}

type Error struct {
	Message string
}

// Unknown is what Recv returns for a message of a type this build does not
// know, from a peer at a higher Level. It never crosses the socket.
type Unknown struct {
	Name string // the type's gob name, such as "<module>/internal/proto.Thing"
}

// refusal is the daemon's answer to a Hello of another Version, unchanged
// since Version 2 so that clients of any Version can read it.
const refusal = "daemon speaks protocol version %d; send Hello{Version: %d} first"

// Refusal is the Error a daemon sends to a Hello of another Version.
func Refusal() Error { return Error{Message: fmt.Sprintf(refusal, Version, Version)} }

// RefusedVersion reports whether e refused a Hello for its Version, and the
// daemon's Version when it did.
func RefusedVersion(e Error) (int, bool) {
	var v, again int
	n, _ := fmt.Sscanf(e.Message, refusal, &v, &again)
	return v, n == 2
}

// NewTab opens a tab, which is a session of its own: right after
// WorkspaceID (or FromPane's session when WorkspaceID is "") in its group,
// or in its session's Order when it is ungrouped, unnamed, with a shell in FromPane's current
// directory when set, else Cwd, else that session's Path. A GUI shows the
// newest session.
type NewTab struct {
	Profile     string
	WorkspaceID string
	Cwd         string
	FromPane    string
}

// CloseTab kills the session WorkspaceID, as KillSession does. TabID is
// ignored.
type CloseTab struct {
	WorkspaceID string
	TabID       string
}

// RenameTab names the session WorkspaceID, or Pane's session when Pane
// is set (from `pitwall tab rename` inside a pane), as RenameWorkspace does.
// An empty Name clears the name, back to the automatic title. TabID
// is ignored.
type RenameTab struct {
	WorkspaceID string
	TabID       string
	Pane        string
	Name        string
}

// SelectTab does nothing: a session has one tab. Kept so older GUIs need no
// change.
type SelectTab struct {
	WorkspaceID string
	TabID       string
}

// DetachSession hides a running session from the sidebar, or brings it back.
// Its processes keep running either way. It replaces ArchiveWorkspace.
type DetachSession struct {
	WorkspaceID string
	Detached    bool
}

// KillSession closes a session's panes and forgets it. It never touches the
// disk, unlike DeleteWorkspace, which removes a worktree pitwall made.
type KillSession struct {
	WorkspaceID string
}

// CloseDoneWorkers closes only the finished children of WorkspaceID.
type CloseDoneWorkers struct {
	WorkspaceID string
}

// GroupByFolder puts every ungrouped session with the same RepoRoot as
// WorkspaceID into one group: the group whose Root is that folder, or a new
// one named after it.
type GroupByFolder struct {
	WorkspaceID string
}

// MoveSession drags a session into GroupID and places it before the session
// Before of that group, or last when Before is "". With GroupID "" it goes
// to the top level, before the group or ungrouped tab Before in
// the session's Order, or last.
type MoveSession struct {
	WorkspaceID string
	GroupID     string
	Before      string
}

// MoveGroup places a group in its session's Order before the group or ungrouped tab
// Before, or last when "".
type MoveGroup struct {
	GroupID string
	Before  string
}

// Sync asks the daemon to reply with a StateMsg once every request before it
// on this connection is handled. CLI clients use it as an acknowledgement.
type Sync struct{}

// FocusSession tells the GUIs showing a tab's session to show the tab
// (un-detaching it) and raise their window, from `pitwall attach`. With
// WorkspaceID "" it raises the windows showing session SessionID.
type FocusSession struct {
	WorkspaceID string
	TabID       string
	SessionID   string
	Pane        string // focus this split pane; ignored below TmuxLevel
}

// FocusDir asks the GUIs that show Pane focused to focus the pane next to
// it in direction Dir, if there is one, without wrapping around.
type FocusDir struct {
	Pane string
	Dir  layout.Direction
}

// SessionNew makes a session with one tab, a shell in FromPane's current
// directory when set, else Cwd, else $HOME. Name "" gets a generated name.
//
// With Origin set it makes the part of another machine's session Origin
// names, or does nothing when a session already has that Origin. A name
// another session has then gets "-2", "-3" and so on.
type SessionNew struct {
	Name     string
	Cwd      string
	FromPane string
	Origin   model.Origin
}

// SetOrigin sets the Origin of SessionID, a part of another machine's
// session that was made before Origin existed. The daemon refuses it when
// the session has another Origin, or another session has this one.
type SetOrigin struct {
	SessionID string
	Origin    model.Origin
}

// RemoteWorkers edits SessionID's Workers, the tabs its tabs started on
// other machines: Add records ones it does not have yet, Set replaces the
// ones it has, by ID, and Drop removes ids.
type RemoteWorkers struct {
	SessionID string
	Add, Set  []model.RemoteWorker
	Drop      []string
}

// Reparent makes ParentTab, a tab on another machine, the parent of live
// or closed tab WorkspaceID, after that tab's parent reopened with a new id. The
// daemon refuses it unless WorkspaceID's session is the part made for
// Origin. With an empty Origin it instead adopts a local orphan into a
// live parent's tab in the same session, without making it remote.
type Reparent struct {
	WorkspaceID, ParentTab string
	Origin                 model.Origin
}

// SessionRename renames a session. Names are unique and not empty.
type SessionRename struct {
	SessionID string
	Name      string
}

// SessionKill ends a session: its panes close and its tabs and groups go.
type SessionKill struct {
	SessionID string
}

// SessionShow tells the daemon a GUI window shows SessionID now, which
// counts it in Session.Windows and makes it the most recently used.
type SessionShow struct {
	SessionID string
}

// SeePane tells the daemon a GUI shows Pane focused in a focused window,
// which marks its activity seen and clears an OSC notification. A GUI of
// SeeFocusLevel or above sends it whenever that pane changes, with Pane ""
// when it shows none focused, and the daemon keeps a bell in the pane it
// shows quiet. A daemon below that Level ignores Pane "".
type SeePane struct {
	Pane string
}

// EnvLevel is the Level of daemons that take Env on NewSession,
// NewWorkspace and Task.
const EnvLevel = 29

// LaneLevel is the Level of daemons that take NewWorkspace.Lane.
const LaneLevel = 30

// WorkspaceRootLevel is the Level of daemons that take NewWorkspace.Root.
const WorkspaceRootLevel = 22

// SeeFocusLevel is the Level of GUIs whose SeePane follows their focus.
// Older ones send it only for a pane whose activity is unseen, so the
// daemon does not take it as their focus.
const SeeFocusLevel = 5

// DismissNotice clears State.Notice in every window, when it still is
// Notice, from the close button on it.
type DismissNotice struct {
	Notice string
}

// Answer presses Allow or Deny on Pane's permission prompt, as the phone
// page's buttons do: only while Pane's activity is still the one whose
// UpdatedAt, in Unix nanoseconds, is At, and its screen shows the prompt.
type Answer struct {
	Pane  string
	At    int64
	Allow bool
}

// Press presses the key of Label, one of the Activity.Buttons a row showed,
// on Pane's form. The daemon presses it only while the activity's UpdatedAt
// is still At and the form on the screen offers Label. The phone page has no
// such message.
type Press struct {
	Pane  string
	At    int64
	Label string
}

// Prompt types Text into Pane and presses Enter, as the phone page's reply
// does, from `pitwall prompt`. The daemon does it only when Pane's agent
// reports its turns through hooks, has no turn running and waits on
// nothing, and its screen shows no prompt; else it answers Error with why.
type Prompt struct {
	Pane string
	Text string
	From string // sending pane, or "" when unknown
}

// Read asks for the full last message of the latest turn Pane's agent
// finished, or with Screen the text of its screen. The daemon answers this
// client alone with a ReadResult.
type Read struct {
	Pane   string
	Screen bool
}

// ReadResult answers a Read. Err is why there is no Text, such as no turn
// having finished since the daemon started: it keeps last messages in
// memory only.
type ReadResult struct {
	Pane string
	Text string
	Err  string
}

// Send queues Text for Pane's agent, from `pitwall send`: the daemon
// types it, after a header naming From, the next time that agent sits at
// its prompt with the user not typing, one message per turn. From is the
// sending pane, "" for a script outside pitwall. The daemon answers Error
// when Pane runs no agent that reports through hooks, when From is Pane,
// and when agents have sent Pane too many messages since the user last
// typed in it. Clients at SendResultLevel or above also receive a SendResult
// reporting whether the message was typed now or queued (and why); with Wait,
// the daemon holds SendResult until the message is typed, fails, or Timeout
// passes (0 waits with no timeout).
type Send struct {
	Pane    string
	From    string
	Text    string
	Wait    bool
	Timeout time.Duration
}

// SendResult answers a Send for clients at SendResultLevel or above.
type SendResult struct {
	Pane      string
	Delivered bool
	Queued    bool
	Reason    string
	TimedOut  bool
	Err       string
	// Accepted marks the first answer to a Wait send: the daemon queued the
	// message, so it survives a restart; the final answer follows.
	Accepted bool
}

// Deliver is the window's review comments, Reply or sent checks for Pane's
// agent, which the window found ready. The daemon types each image's path,
// then Text, then Enter, once the user's draft and typing allow it. Seq grows
// with each one, and State.Delivered reports it once typed.
type Deliver struct {
	Pane   string
	Text   string
	Images []string
	Seq    uint64
}

// CancelResume drops the continue the daemon would type into Pane when
// its usage limit resets (Activity.Resumes).
type CancelResume struct {
	Pane string
}

// SecondOpinion splits Pane's tab and starts Agent, the path or name of
// claude or codex, beside it in a read-only mode, pointed at a file of
// review instructions for the tab's changes. When the reviewer's first turn
// ends, the daemon queues its reply for Pane, as Send does. The daemon
// answers Error when Agent is neither or is not on its PATH, and when Pane
// runs no agent that takes messages.
type SecondOpinion struct {
	Pane  string
	Agent string
}

// CacheRecap restarts the Claude Code session in Pane from a recap the
// daemon writes from its transcript, with no model call: /clear, then one
// prompt that points at the recap. The daemon answers Error while the
// agent works and for a pane that runs no Claude Code.
type CacheRecap struct {
	Pane string
}

// CouncilStart convenes a council on Pane's tab, Pane being the tab's
// agent: each [council] seat starts read only in a pane of the tab that no
// layout shows, on a brief of Question and Context, and the chair's
// verdict goes to Pane (see model.Council). The daemon answers Error when
// fewer than two seats can start, with each seat's reason, when Pane runs
// no agent, and when a council already sits on the tab.
type CouncilStart struct {
	Pane     string
	Question string
	Context  model.CouncilContext
	Rounds   int // 1 or 2; 0 for [council] rounds
	// Programs are seats' commands as the caller found them on its PATH,
	// absolute, by command name, as NewWorkspace.LanePrograms; a command
	// missing here is looked up on the daemon's PATH.
	Programs map[string]string
	// Mode is model.ModeParliament for a parliament, "" for a council. The
	// rest is a parliament's: Depth is auto, quick, standard or deep, ""
	// for [parliament] depth; Pins are seats by role, over [parliament]'s;
	// Roles are opening roles it must have; FollowUp goes on from the
	// tab's last ruling.
	Mode     string
	Depth    string
	Pins     map[string]string
	Roles    []string
	FollowUp bool
}

// CouncilStop stops the council on tab WorkspaceID, if it sits, and
// closes its seats' panes. Workspace.Council stays, to read.
type CouncilStop struct {
	WorkspaceID string
}

// CouncilSend queues the verdict of the council on tab WorkspaceID for the
// tab's agent: one that Council.Hold kept back. The daemon answers Error
// when there is no verdict or it went already.
type CouncilSend struct {
	WorkspaceID string
}

// SetStatus sets the line of text under a tab's row, from `pitwall
// status`; an empty Text clears it.
type SetStatus struct {
	WorkspaceID string
	Text        string
}

// OpenForm shows Spec, the markup of internal/form, as form ID over the
// tab of Pane, from `pitwall form`. The connection that opens a form owns
// it: the daemon sends it the FormAnswer and drops the form when it
// disconnects. With Update it replaces the Spec of the open form ID, from
// any connection, and Pane is unused. The daemon answers Error for a spec
// that does not parse, an ID already open without Update, and an Update of
// an ID that is not open.
type OpenForm struct {
	ID     string
	Pane   string
	Spec   string
	Update bool
}

// FormAnswer ends form ID. A window sends the user's Answers, the JSON
// of form.Answer, or Cancel; `pitwall form --close` sends Closed. The
// daemon passes the first one to the form's owner and drops the form.
type FormAnswer struct {
	ID      string
	Answers string
	Cancel  bool
	Closed  bool
}

// ReopenSignOff asks the daemon to reopen the pending stage sign-off form on
// WorkspaceID after the user dismissed it.
type ReopenSignOff struct {
	WorkspaceID string
}

// Messages lists every type that crosses the socket, for gob registration.
var Messages = []any{
	Tmux{}, TmuxResult{},
	Hello{}, Input{}, Resize{}, AddProject{}, NewWorkspace{}, RenameWorkspace{},
	ArchiveWorkspace{}, DeleteWorkspace{}, OpenPane{}, Scroll{}, ClosePane{}, SetLayout{},
	NewSession{}, SetSessionGroup{}, NewGroup{}, RenameGroup{}, DeleteGroup{},
	NewTab{}, CloseTab{}, RenameTab{}, SelectTab{}, DetachSession{}, KillSession{},
	GroupByFolder{}, Sync{}, FocusSession{}, MoveSession{}, MoveGroup{}, SeePane{},
	SessionNew{}, SessionRename{}, SessionKill{}, SessionShow{},
	AgentEvent{}, StateMsg{}, Frame{}, PaneExited{}, Error{},
	DismissNotice{},
	Search{}, SearchResult{},
	Commands{}, CommandResult{},
	RespawnAs{}, AskStatus{}, FleetMessages{}, FleetMessagesResult{},
	Answer{},
	WorktreeQuery{}, WorktreeInfo{}, DeleteWorktree{},
	Text{}, TextResult{},
	View{}, FrameRows{},
	Prompt{}, Read{}, ReadResult{},
	Send{},
	Deliver{},
	FocusDir{},
	CancelResume{},
	SecondOpinion{},
	SetStatus{},
	Favicon{}, FaviconResult{},
	PasteImage{}, PasteImageResult{},
	SearchAll{}, SearchAllResult{},
	ChatNew{}, ChatSend{}, ChatInterrupt{}, ChatApprove{}, ChatAnswer{}, ChatSet{}, ChatQueue{}, ChatRead{}, ChatArchive{},
	ChatResult{}, ChatDeltas{}, ChatProviders{}, ChatProviderList{},
	ChatFork{}, ChatRewind{},
	ChatRename{}, ChatPin{},
	ChatUnarchive{},
	ChatAside{}, ChatAsideResult{},
	SecretSave{}, SecretSaved{},
	OpenRequest{}, RequestAnswer{},
	ServerStop{}, ServerStopResult{},
	ChatSuggest{}, ChatSuggestResult{},
	ChatAwayDismiss{},
	AgentExplain{}, AgentExplanation{},
	Image{}, ImageResult{},
	OpenForm{}, FormAnswer{},
	OpenPopup{},
	EditScrollback{}, Scrollback{}, ScrollbackResult{},
	Press{},
	ForkPane{},
	SessionLink{}, SessionOrder{},
	MonitorWatch{}, MonitorSample{},
	CloseDoneWorkers{},
	AllowWebAccess{},
	Skillshare{}, SkillshareResult{},
	SetOrigin{},
	RemoteWorkers{}, Reparent{},
	HostCheck{}, HostCheckResult{},
	ChatTerminal{},
	ChatRewindCheck{}, ChatRewindFiles{},
	ChatFind{}, ChatFindResult{},
	ChatSubscribe{},
	ClearPane{},
	SyncRemoteDev{},
	SendResult{},
	ReopenSignOff{},
	CacheRecap{},
	MoveToWorktree{}, ChatHandoff{},
	AgentAvatar{}, AgentAvatarResult{},
	CouncilStart{}, CouncilStop{}, CouncilSend{},
	WorkspaceImage{}, WorkspaceImageResult{},
	MergeWhenGreen{},
	PageWindow{}, OpenPage{}, PageOpened{},
	ReadFile{}, ReadFileResult{},
}

// Chats (docs/managed-sessions.md, "Socket messages and CLI"). The daemon
// answers each Chat* request to its client alone: ChatRead with
// ChatDeltas, a failed ChatRead and every other one with ChatResult. A chat
// is named by its id.

// ChatNew opens a chat in a tab of its own: in Dir, or in a worktree made
// from the repo at Dir, as a Task's. Prompt, when set, is the first turn.
type ChatNew struct {
	SessionID, GroupID     string
	Dir                    string // the folder, or the repo a worktree is made from
	Worktree, Base, Branch string // as model.Task
	// FetchBase fetches Base, or origin's default branch, from origin first,
	// and makes the worktree from origin's copy. PR makes the worktree from
	// that pull request of origin instead.
	FetchBase           bool
	PR                  int
	Provider            model.Provider
	Model, Effort, Mode string
	ServiceTier         string
	Traits              *session.Traits
	Prompt              string
	FakeStartFailure    string               // fake providers only
	Images              []string             // paths the daemon reads and copies into images/
	Attachments         []session.Attachment // aide's, sent with Prompt
	Skill               *session.Skill       // runs Prompt, as ChatSend.Skill
	Name                string               // the tab's name, "" for none
	ParentPane          string               // as NewSession.ParentPane
	Profile             string               // a [profiles.<name>] account, "" for none
}

// ChatSend starts a turn with Text, or queues it behind the running one.
// How "steer" adds it to the running turn where the provider can, "now"
// does too and otherwise stops the turn and sends it first, and "queue"
// always queues. Join, with any How but "queue", takes every queued
// message that can join a prompt (not a slash or ! command, not a skill's)
// out of the queue and sends them, in order, ahead of Text, as one
// message; Text may then be empty.
type ChatSend struct {
	Chat        string
	Text        string
	Images      []string
	Attachments []session.Attachment
	Skill       *session.Skill // the provider skill the turn runs: the chat's provider, or the one a held switch moves it to
	How         string
	Join        bool
}

// ChatInterrupt stops the running turn and holds the queue until the next
// ChatSend.
type ChatInterrupt struct{ Chat string }

// ChatTerminal flips a Claude chat's tab between the chat and Claude's own
// TUI on the same conversation, and from ChatTerminalAgentsLevel a Codex or
// Antigravity chat's too: On interrupts a running turn, closes the driver
// and resumes the session in the TUI in a pane of the tab; off quits that
// TUI, adds the turns it ran to the chat and resumes the driver. One
// process holds the session at a time.
type ChatTerminal struct {
	Chat string
	On   bool
}

// ChatApprove answers a pending approval: first answer wins.
type ChatApprove struct {
	Chat, Request string
	Decision      string // allow, allow-session, allow-always, deny, cancel
	Reason        string
	Content       string // JSON answers to an MCP form elicitation
	Option        string // an Approval.Options ID: the choice to pick, which wins over Decision
}

// ChatAnswer answers a pending input request. For a TUI pane chat, Step
// drives one step of the agent's question screen ("answer", "goto", "submit")
// at Target (0-based step index); empty Step answers the whole request.
type ChatAnswer struct {
	Chat, Request string
	Answers       map[string][]string // question id to the chosen labels or typed text
	Attachments   []session.Attachment
	Step          string // "", "answer", "goto", "submit" (QuestionStepLevel)
	Target        int    // 0-based step index
}

// ChatSet changes the model, effort or permission mode; "" leaves one as it
// is. A Provider other than the chat's switches the chat to it, between
// turns, with Model and Effort for the new one ("" is its default).
type ChatSet struct {
	Chat, Model, Effort, Mode string
	Provider                  model.Provider
	ServiceTier               string
	Traits                    *session.Traits
}

// ChatQueue reorders, edits or drops queued messages.
type ChatQueue struct {
	Chat             string
	Queue            []session.QueuedMessage // whole queue when Action is empty; unknown ids are refused
	Action, ID, Text string                  // edit, move, remove, steer, now (QueueLevel) or resume
	Index            int                     // move destination
	Attachments      []session.Attachment    // replacement attachments for edit when HasAttachments is true
	HasAttachments   bool
}

// ChatRead asks for a chat's transcript. A snapshot holds its recent
// history, its items cut by session.Clip; Before asks for the page before
// it and Item for one item whole.
type ChatRead struct {
	Chat  string
	After int64 // 0: a snapshot; else the deltas after seq After, or a snapshot when they are gone
	// Before, when set, asks for the history before cursor Before, a
	// ChatDeltas.Older, as a snapshot of those items alone.
	Before int64
	// Item, when set, asks for that item whole, as ChatDeltas.Item.
	Item string
}

// ChatArchive closes a chat and its tab, as CloseTab does; refused for a
// pinned tab. Delete removes it for good.
type ChatArchive struct {
	Chat   string
	Delete bool
}

// ChatUnarchive moves an archived chat back to a tab in its Cwd, with
// its id and provider session. Its result's Chat is the chat.
type ChatUnarchive struct{ Chat string }

// ChatRename names the chat's tab, as RenameTab does, which names the
// chat; an empty Title goes back to the first prompt. Refused with
// conflict when another tab of the session has the name.
type ChatRename struct{ Chat, Title string }

// ChatPin pins the chat in aide's task history. It is the chat's, kept
// in config.json through archive, and not the tab's pin, which refuses
// archive.
type ChatPin struct {
	Chat   string
	Pinned bool
}

// ChatFork opens a new chat that continues Chat from the end of Turn (its
// id, or its number from 1), through the provider, in a new tab beside
// Chat's, or in a new worktree named Worktree made from Chat's branch.
// Chat does not change. The result names the new chat.
type ChatFork struct{ Chat, Turn, Worktree string }

// MoveToWorktree moves the idle chat, or agent pane, Chat (a chat's id or
// a pane's) out of a repository's main checkout into a new worktree named
// Name, made from the checkout's HEAD. The checkout's uncommitted changes,
// staged, unstaged and untracked, go along (gitstat.MoveChanges), and the
// checkout is left clean, with its changes also kept in a git stash entry.
// The chat or the pane's agent then forks into a new tab in the worktree,
// as ChatFork and ForkPane with a Worktree do; the source tab stays. The
// daemon answers a ChatResult, which names the new chat for a chat, and
// Chat when it refuses; its Message says where the checkout's copy went. A conflict, a changed
// submodule or a nested repository refuses the move, changing nothing.
// With Previewed, Changed is the files the confirmation listed (a
// WorktreeInfo's Changed), and the move is refused, changing nothing,
// when the checkout's uncommitted files are no longer those.
type MoveToWorktree struct {
	Chat, Name string
	Changed    []string
	Previewed  bool
}

// ChatHandoff opens a new chat in the folder of Chat (a chat's id or an
// agent pane's) on Provider, Model and Effort, whose first message is a
// recap of Chat that the daemon writes with no model call: what the user
// asked, the open tasks, the files changed, the last reply, the branch,
// HEAD and the uncommitted files. An empty Provider keeps Chat's, with
// its model and effort when those are empty too ("continue in a fresh
// thread"). Chat does not change. The result names the new chat, or
// Chat when the daemon refuses.
type ChatHandoff struct {
	Chat          string
	Provider      model.Provider
	Model, Effort string
}

// ChatRewind drops Turn (its id, or its number from 1) and every turn
// after it: the files go back to Turn's checkpoint, refused as Undo turn
// refuses, and the provider continues from the turn before. KeepFiles
// leaves the files as they are; a daemon below Level 44 ignores it. From
// RewindFilesLevel, a rewind of the files is refused while files changed
// after the agent's last turn, unless Stash, which keeps them in the
// backup the daemon takes before it writes a file.
type ChatRewind struct {
	Chat, Turn string
	KeepFiles  bool
	Stash      bool
}

// ChatRewindCheck asks what rewinding Chat to before Turn would do to the
// files. The daemon answers ChatRewindFiles to the asking client alone.
type ChatRewindCheck struct{ Chat, Turn string }

// ChatRewindFiles answers ChatRewindCheck. Files is what a rewind of the
// files changes, each with what it does to the file; Unsaved is the files
// changed after the agent's last turn, which no checkpoint holds and the
// rewind stashes first. Refused says why the files cannot go back, ""
// when they can.
type ChatRewindFiles struct {
	Chat, Turn     string
	Files, Unsaved []RewindFile
	Refused        string
}

// RewindFile is a file a rewind changes. Status is what the rewind does:
// added, deleted, modified, renamed, copied or type-changed; From is a
// renamed file's path before the rewind.
type RewindFile struct{ Path, From, Status string }

// ChatAside asks a side question about Chat: a one-off agent reads the
// conversation through a fork of its session that is never saved, so the
// chat's own agent neither stops nor sees it. The daemon answers with
// ChatAsideResult ID once the agent is done.
type ChatAside struct{ Chat, ID, Question string }

// ChatAsideResult answers ChatAside ID: Answer, or Err when there is none.
type ChatAsideResult struct{ Chat, ID, Answer, Err string }

// ChatFind finds Query in all of Chat, the history a window has not
// read yet and the long fields a snapshot cuts too, case folded as
// session.Fold folds: its prompts, the assistant's text and reasoning,
// and plans (session.FindText). The daemon answers with ChatFindResult.
type ChatFind struct{ Chat, Query string }

// ChatFindResult answers ChatFind Query: the matches by item, oldest
// first; More says it left older ones out. Err says why there are none.
type ChatFindResult struct {
	Chat, Query string
	Hits        []session.FindHit
	More        bool
	Err         string
}

// ChatSuggest asks for a predicted next message in Chat after its turn
// Turn ended: a one-off run of the chat's agent, headless, on its cheapest
// model. The daemon answers ChatSuggestResult to the asking client once,
// and runs at most once per turn whoever asks. It refuses while the
// agent works, in a guarded tab, and with [chat] suggest_next off.
type ChatSuggest struct{ Chat, Turn string }

// ChatSuggestResult answers ChatSuggest: Text, "" when the agent sees no
// clear next step, or Err when there is none (Code: off, busy, guarded,
// stale, unsupported, not-found or provider).
type ChatSuggestResult struct{ Chat, Turn, Text, Code, Err string }

// ChatAwayDismiss removes Chat's Since you left card (State.Away): the
// user closed it or scrolled through what they missed.
type ChatAwayDismiss struct{ Chat string }

// ServerStop stops PID, one of State.Servers[Workspace] listening on
// Port: SIGTERM to its job, or with Force SIGKILL. The daemon signals
// only a process it lists for that tab now.
type ServerStop struct {
	Workspace string
	PID, Port int
	Force     bool
}

// ServerStopResult answers ServerStop once the process is gone or the
// grace after SIGTERM ran out: Running when it still runs (the window
// then asks before Force), Err when it was not signalled.
type ServerStopResult struct {
	Workspace string
	PID, Port int
	Force     bool
	Running   bool
	Err       string
}

// ChatResult answers a Chat* request.
type ChatResult struct {
	Chat    string
	Turn    string // ChatSend: the turn it started, "" when queued
	Code    string // "" on success; not-found, conflict, busy, unsupported, provider, invalid
	Message string
	// Source is the Chat of the MoveToWorktree or ChatHandoff this
	// answers, whose success names another chat (MovePreviewLevel).
	Source string
}

// ChatDeltas carries a chat's contents as session.Snapshot and
// session.Delta JSON.
type ChatDeltas struct {
	Chat     string
	Snapshot []byte   // JSON Snapshot when the client needs a new base, else nil
	Seq      int64    // Snapshot's seq
	Deltas   [][]byte // JSON Deltas, in seq order, after Seq
	// Older is the cursor of the history before Snapshot's items, for a
	// ChatRead Before; 0 when there is none.
	Older int64
	Page  int64  // the ChatRead Before this answers; Snapshot is that page
	Item  []byte // the JSON session.Item a ChatRead Item asked for
	// Push marks deltas a ChatSubscribe pushed, which answer no request.
	// One with no Snapshot and no Deltas whose Seq is past the client's
	// says it missed some: it reads a snapshot again.
	Push bool
}

// ChatSubscribe has the daemon push the chat's deltas as they happen, as
// ChatDeltas with Push, until Off or the connection closes. Its answer is
// what ChatRead After would answer; Off has none.
type ChatSubscribe struct {
	Chat  string
	After int64
	Off   bool
}

// ChatProviders lists the managed providers available to every client.
type ChatProviders struct{}

// ChatProviderList answers ChatProviders. It never contains commands or env.
type ChatProviderList struct{ Providers []ChatProvider }

// ChatProvider is a selectable provider. Runtime capabilities are negotiated
// at Start, so this list makes no promise about support for session/load.
// SignedIn is "yes", "no", "unknown", or "" when not probed.
type ChatProvider struct {
	ID       model.Provider `json:"id"`
	Name     string         `json:"name"`
	Path     string         `json:"path,omitempty"`
	Version  string         `json:"version,omitempty"`
	SignedIn string         `json:"signed_in,omitempty"`
	Fix      string         `json:"fix,omitempty"`
}

// RemoteDevTab is a remote worktree tab's dev-proxy routing entry.
type RemoteDevTab struct {
	ID        string          // tab id on Host
	DevHost   string          // folder.repo.localhost
	Ports     model.PortBlock // allocated port block on Host
	Listening []int           // open ports inside Ports on Host
}

// RemoteDevHost is one remote host's tabs and extra allowed ports for the
// local dev proxy.
type RemoteDevHost struct {
	Host  string         // [[hosts]] name or --host argument
	SSH   string         // ssh destination; empty resolves from config
	Tabs  []RemoteDevTab // worktree tabs with ports on Host
	Ports []int          // extra allowed ports (scanned servers or clicked links)
}

// SyncRemoteDev updates the local daemon's dev-proxy routes for remote hosts.
// When Merge is false, each host's tabs and scanned ports replace its previous
// snapshot while keeping merged ports. When Merge is true, listed tabs and
// ports are added to the host's existing entries.
type SyncRemoteDev struct {
	Hosts []RemoteDevHost
	Merge bool
}
