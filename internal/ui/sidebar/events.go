package sidebar

import "github.com/quanticstudios/pitwall/internal/model"

// Event is one of SelectWorkspace, NewTab, CloseTab, RenameTab, AddProject,
// DetachSession, AttachSession, KillSession, GroupByFolder, DeleteWorkspace,
// OpenSettings, SetProjectAppearance, MoveToGroup, NewGroup, RenameGroup,
// Ungroup, NewWorktreeSession, MoveSession, MoveGroup, OpenSessions,
// RunUpdate, ViewDiff, ViewFileDiff, CreatePR, Answer, OpenPR, MergePR, MergeWhenGreen,
// ClearMergeGreen,
// RerunChecks, SendFailures, SendReview, Archive, NewTaskIn, DropTask,
// OpenPort, OpenCompare, CancelResume, RestartRecap, SecondOpinion, RequestChanges,
// PictureInPicture, Peek, MoveToWorktree.
type Event any

// CancelResume drops the resume after a usage limit of the tab's agents.
type CancelResume struct{ WorkspaceID string }

// RestartRecap restarts the Claude Code session in Pane from a recap
// (proto.CacheRecap).
type RestartRecap struct{ Pane string }

// OpenSessions is a click on the session name in the header: show the
// session switcher.
type OpenSessions struct{}

// SelectWorkspace shows a tab.
type SelectWorkspace struct{ WorkspaceID, PaneID string }

// OpenForm asks to reopen a dismissed pending sign-off form on WorkspaceID.
type OpenForm struct{ WorkspaceID string }

// Peek shows a tab's pane, PaneID or else the one it has focused, over
// the shown tab without leaving it: an Alt+click on its row or card, or
// Space on the board's cursor.
type Peek struct{ WorkspaceID, PaneID string }

// NewTab opens a tab below After (a row's "+"), or with After "" below the
// open tab: the header's "+" (GroupID "") or a group's "+", which puts it
// last in GroupID when the open tab is elsewhere.
type NewTab struct {
	After, GroupID string
	Loose          bool // outside every group, in the active tab's folder
}

// ForkPane opens a terminal fork of Pane in a new tab.
type ForkPane struct{ Pane string }

// MoveToWorktree asks to move tab WorkspaceID out of its main checkout
// into a new worktree, after a confirmation.
type MoveToWorktree struct{ WorkspaceID string }

// PictureInPicture shows the tab's focused pane in picture in picture, or
// closes it when it shows that tab's pane already.
type PictureInPicture struct{ WorkspaceID string }

// CloseTab closes a tab and all its panes.
type CloseTab struct{ WorkspaceID string }

// CloseDoneWorkers closes the finished children of a parent tab.
type CloseDoneWorkers struct{ WorkspaceID string }

// AllowWebAccess trusts a tab's repo for web access (proto.AllowWebAccess).
type AllowWebAccess struct{ WorkspaceID string }

// SetTabOptions pins or unpins a tab and sets its color id, "" for none.
type SetTabOptions struct {
	WorkspaceID string
	Pinned      bool
	Color       string
}

// RenameTab names a tab; "" goes back to the automatic title.
type RenameTab struct{ WorkspaceID, Name string }
type AddProject struct{}
type DetachSession struct{ WorkspaceID string }
type AttachSession struct{ WorkspaceID string }

// KillSession comes from the detached list after its inline confirm.
type KillSession struct{ WorkspaceID string }

// GroupByFolder groups the ungrouped tabs sharing WorkspaceID's RepoRoot.
type GroupByFolder struct{ WorkspaceID string }
type DeleteWorkspace struct{ WorkspaceID string }
type OpenSettings struct{}

// ViewDiff shows the tab's diff from its default branch.
type ViewDiff struct{ WorkspaceID string }

// ViewFileDiff shows one file's diff from the default branch, Path
// relative to the repo root: a file in the conflict radar of the tab's
// hover card.
type ViewFileDiff struct{ WorkspaceID, Path string }

// CreatePR opens a pull request for the tab's branch.
type CreatePR struct{ WorkspaceID string }

// Answer is a click on a row's Allow or Deny: proto.Answer for its
// pending approval.
type Answer struct {
	PaneID string
	At     int64 // the activity's UpdatedAt in Unix nanoseconds
	Allow  bool
}

// Restart is a click on an exited tab's Restart (Sidebar.Restartable).
type Restart struct{ WorkspaceID string }

// Press is a click on one of a row's other answers: proto.Press for a form's
// option, Allow always or Approve plan.
type Press struct {
	PaneID string
	At     int64 // the activity's UpdatedAt in Unix nanoseconds
	Label  string
}

// RequestChanges is a reply typed on a Plan row: the app queues Text for
// the agent in PaneID, typed once it waits at its prompt, after the user
// answered the plan dialog.
type RequestChanges struct {
	PaneID string
	Text   string
}

// OpenPR opens the tab's pull request in the browser.
type OpenPR struct{ WorkspaceID string }

// OpenCompare opens the page to open a pull request for the tab's branch
// on a host other than GitHub, its BranchStats.Compare, in the browser.
type OpenCompare struct{ WorkspaceID string }

// OpenPort opens URL, or http://localhost:<Port> when URL is empty.
type OpenPort struct {
	Port int
	URL  string
}

// MergePR asks to merge the tab's pull request, after a confirm.
type MergePR struct{ WorkspaceID string }

// MergeWhenGreen turns the tab's Merge when green on, or off while it is on.
type MergeWhenGreen struct{ WorkspaceID string }

// ClearMergeGreen forgets why pitwall turned the tab's Merge when green off,
// and with it the row's red mark.
type ClearMergeGreen struct{ WorkspaceID string }

// RerunChecks re-runs the failed checks of the tab's pull request.
type RerunChecks struct{ WorkspaceID string }

// SendFailures sends the failed checks of the tab's pull request, with
// their logs, to its agent.
type SendFailures struct{ WorkspaceID string }

// SendReview sends the unresolved review comments of the tab's pull
// request to its agent.
type SendReview struct{ WorkspaceID string }

// SecondOpinion asks Agent, Claude Code or Codex, to review the tab's
// changes; its reply goes to the tab's agent.
type SecondOpinion struct {
	WorkspaceID string
	Agent       model.Provider
}

// AskCouncil opens the tab's Council tab on Convene.
type AskCouncil struct {
	WorkspaceID string
}

// Archive asks to archive a tab whose pull request merged: close its
// panes, remove its worktree and delete its branch, after a confirm.
type Archive struct{ WorkspaceID string }

// RunUpdate is a click on the footer's update button.
type RunUpdate struct{}

// SetProjectAppearance carries the project's whole appearance: a lucide
// icon name and an aide color id.
type SetProjectAppearance struct{ ProjectID, Icon, Color string }

// MoveToGroup puts tabs in GroupID; "" takes them out of their group.
type MoveToGroup struct {
	WorkspaceIDs []string
	GroupID      string
}

// NewGroup makes a group of the picked tabs. The sidebar starts an
// inline rename on the group once it shows up in the state.
type NewGroup struct{ WorkspaceIDs []string }
type RenameGroup struct{ GroupID, Name string }

// Ungroup deletes the group; its tabs become ungrouped.
type Ungroup struct{ GroupID string }

// NewWorktreeSession asks for a tab in a fresh git worktree of the group's
// repository.
type NewWorktreeSession struct{ GroupID string }

// NewTaskIn opens the New task dialog on the group's folder.
type NewTaskIn struct{ GroupID string }

// DropTask takes a queued task off the queue, and with Start starts it.
type DropTask struct {
	ID    string
	Start bool
}

// SetHostColor sets a host's color in shared sessions, a tab color id, ""
// for the palette's turn.
type SetHostColor struct{ Host, Color string }

// SetMachineLoad changes [sidebar] machine_load ("always", "warn" or "off").
type SetMachineLoad struct{ Mode string }

// Per-tab and per-folder left sidebar settings: SidebarInherit ("") follows
// the parent tab, folder or window setting.
const (
	SidebarInherit = ""
	SidebarOpen    = "open"
	SidebarClosed  = "closed"
)

// SetTabSidebar sets a tab's left sidebar override (SidebarInherit,
// SidebarOpen or SidebarClosed).
type SetTabSidebar struct {
	WorkspaceID string
	Mode        string
}

// SetGroupSidebar sets a folder's left sidebar override (SidebarInherit,
// SidebarOpen or SidebarClosed).
type SetGroupSidebar struct {
	GroupID string
	Mode    string
}
