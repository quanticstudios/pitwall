package session

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Snapshot is aide's ManagedSessionSnapshot. Fields aide marks optional
// and pitwall rarely sets (fleet, agents, jevGates, orchestratorSelection,
// pendingProviderSelection, preparingActivityId) are not fields; a
// snapshot or session.patch that carries them keeps them in Extra, so
// they round-trip. The daemon holds a provider switch in
// pendingProviderSelection that way.
type Snapshot struct {
	SessionID         string          `json:"sessionId"`   // the chat id
	PaneID            string          `json:"paneId"`      // the chat id too; aide's bridge (M6) maps it
	WorkspaceID       string          `json:"workspaceId"` // the tab (model.Workspace.ID)
	Provider          model.Provider  `json:"provider"`
	Content           []Item          `json:"content"`
	Turns             []TurnSummary   `json:"turns"`
	PendingApprovals  []Approval      `json:"pendingApprovals"`
	ChildApprovals    []ChildApproval `json:"childApprovals,omitempty"`
	PendingUserInputs []InputRequest  `json:"pendingUserInputs"`
	// AgentRequests are what the chat's agent asks the person for and nobody
	// answered yet (AgentRequest); pitwall's.
	AgentRequests     []AgentRequest `json:"agentRequests,omitempty"`
	PlanApproval      *PlanApproval  `json:"planApproval"`
	SessionState      string         `json:"sessionState"`
	Running           bool           `json:"running"`
	Detail            *string        `json:"detail"`
	LastCompletedAt   *string        `json:"lastCompletedAt"`
	LastError         *string        `json:"lastError"`
	LastErrorAt       *string        `json:"lastErrorAt"`
	Model             *string        `json:"model"`
	Effort            *string        `json:"effort"`
	ServiceTier       *string        `json:"serviceTier"`
	PermissionMode    string         `json:"permissionMode"`
	InteractionMode   string         `json:"interactionMode"` // build, plan
	SelectionNotice   *string        `json:"selectionNotice"`
	RuntimeGeneration int            `json:"runtimeGeneration"` // +1 each time a process starts
	Revision          int64          `json:"revision"`
	UpdatedAt         string         `json:"updatedAt"`
	QueuedInputs      []QueuedInput  `json:"queuedInputs,omitempty"`
	QueuePaused       bool           `json:"queuePaused,omitempty"`
	// QueueReason says why the queue waits although the turn ended, as
	// "Waiting for your answer"; "" while it waits only for the turn.
	// With QueuePaused it waits for Send (ChatQueue Action "resume").
	QueueReason string `json:"queueReason,omitempty"`
	// QueueTurn is the running turn a queue waits behind, while
	// QueueReason is "" and nothing holds it; pitwall's.
	QueueTurn    *QueueTurn    `json:"queueTurn,omitempty"`
	UsageLimit   *UsageLimit   `json:"usageLimit,omitempty"`
	Usage        *Usage        `json:"usage,omitempty"`
	UsageReports []UsageReport `json:"usageReports,omitempty"`
	UsageSummary *UsageSummary `json:"usageSummary,omitempty"`
	Commands     []Command     `json:"commands,omitempty"` // the provider's slash commands, pitwall's
	Goal         *string       `json:"goal,omitempty"`     // active /goal objective, pitwall's
	// Live is what a pane chat's agent shows on screen before its
	// transcript has it: the prompt the chat sent, the reply it streams,
	// and Antigravity's thought and running command. A reader draws it
	// after Content; the transcript's own items replace it as they land.
	// Pitwall's; a DeltaLive sets it.
	Live []Item `json:"live,omitempty"`
	// Managed marks a chat tab driven by a session.Driver (such as
	// claude -p), as opposed to a terminal pane chat; pitwall's.
	Managed bool `json:"managed,omitempty"`

	// Extra holds the keys of aide's snapshot that pitwall has no field for.
	Extra map[string]json.RawMessage `json:"-"`
}

// snapshotKeys are the JSON keys Snapshot has fields for.
var snapshotKeys = func() map[string]bool {
	keys := map[string]bool{}
	t := reflect.TypeFor[Snapshot]()
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}()

type snapshotFields Snapshot

func (s Snapshot) MarshalJSON() ([]byte, error) {
	// aide reads these as arrays, never null.
	s.Content = nonNil(s.Content)
	s.Turns = nonNil(s.Turns)
	s.PendingApprovals = nonNil(s.PendingApprovals)
	s.PendingUserInputs = nonNil(s.PendingUserInputs)
	b, err := json.Marshal(snapshotFields(s))
	if err != nil || len(s.Extra) == 0 {
		return b, err
	}
	var buf bytes.Buffer
	buf.Write(b[:len(b)-1])
	for _, k := range slices.Sorted(maps.Keys(s.Extra)) {
		if snapshotKeys[k] {
			continue
		}
		key, _ := json.Marshal(k)
		buf.WriteByte(',')
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(s.Extra[k])
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (s *Snapshot) UnmarshalJSON(b []byte) error {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	var f snapshotFields
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	f.Extra = nil
	for k, v := range all {
		if !snapshotKeys[k] {
			if f.Extra == nil {
				f.Extra = map[string]json.RawMessage{}
			}
			f.Extra[k] = v
		}
	}
	*s = Snapshot(f)
	return nil
}

// LiveStatus is the ID of the Live item that holds the agent's spinner
// row, its verb and detail as "Nesting… 9s · ↓ 232 tokens". With a TurnID
// it is that running turn's line; without one, a compaction's own row.
const LiveStatus = "live-status"

// Item is aide's ManagedSessionContentItem: one entry of the transcript.
type Item struct {
	Attachments []Attachment    `json:"attachments,omitzero"`
	CreatedAt   string          `json:"createdAt,omitempty"` // the item's first event; absent on older items
	ID          string          `json:"id"`
	Kind        ItemKind        `json:"kind"`
	Phase       string          `json:"phase,omitempty"`
	Model       *string         `json:"model,omitempty"`
	Provider    *model.Provider `json:"provider"`
	Text        string          `json:"text"`
	Tool        *ToolCall       `json:"tool,omitempty"` // tool-call items only
	TurnID      *string         `json:"turnId"`
	UpdatedAt   string          `json:"updatedAt"`
	// Cut marks an item Clip cut for a snapshot: ChatRead Item has it whole.
	Cut bool `json:"cut,omitempty"`
}

// Attachment is aide's ManagedSessionAttachment: an image (Data, MimeType,
// Name, SizeBytes), a workspace file (Path) or pasted text (Name, Text).
type Attachment struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // image, document, uploaded, workspace-file, pasted-text
	Data      string `json:"data,omitempty"`
	MimeType  string `json:"mimeType,omitempty"`
	Name      string `json:"name,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	Path      string `json:"path,omitempty"`
	Text      string `json:"text,omitempty"`
	UploadID  string `json:"uploadId,omitempty"`
}

// ToolCall is aide's ManagedProviderRuntimeToolCall.
type ToolCall struct {
	CallID    string          `json:"callId"`
	Command   string          `json:"command,omitempty"`
	Diff      string          `json:"diff,omitempty"`
	EndedAt   string          `json:"endedAt,omitempty"` // set by tool.end
	ExitCode  *int            `json:"exitCode,omitempty"`
	Files     []ToolFile      `json:"files,omitzero"`
	Input     json.RawMessage `json:"input"`
	Output    string          `json:"output,omitempty"`
	Progress  string          `json:"progress,omitempty"`  // a one-line status while the call runs
	StartedAt string          `json:"startedAt,omitempty"` // set by tool.end
	Status    string          `json:"status"`              // running, completed, failed
	Tasks     []Task          `json:"tasks,omitzero"`      // task-list calls only: the whole list after the call
	// SubagentTools names the calls a Task's subagent made, in order.
	SubagentTools []string `json:"subagentTools,omitzero"`
	// SubagentCalls are those calls, without their output; pitwall's.
	SubagentCalls []ToolCall `json:"subagentCalls,omitzero"`
	ToolName      string     `json:"toolName"`

	// Images are the pictures the call's result returned, such as a Read of
	// a PNG or a screenshot.
	Images []Attachment `json:"images,omitzero"`
	// Background is a shell the call left running: running, completed,
	// failed or killed; "" for a call that ran in the foreground.
	Background string `json:"background,omitempty"`
}

type ToolFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// Task is aide's ManagedProviderRuntimeTask.
type Task struct {
	Status  string `json:"status"` // pending, in_progress, completed
	Subject string `json:"subject"`
	// ActiveForm is what an in-progress task shows: "Running tests" for
	// "Run tests"; pitwall's.
	ActiveForm string `json:"activeForm,omitempty"`
	ID         string `json:"id,omitempty"` // TaskCreate's number, which TaskUpdate names
}

// TurnSummary is aide's ManagedSessionTurnSummary. CheckpointID is
// pitwall's turn checkpoint commit.
type TurnSummary struct {
	CheckpointID   string         `json:"checkpointId,omitempty"`
	RecipientAlias string         `json:"recipientAlias,omitempty"`
	RequestText    string         `json:"requestText,omitempty"`
	CompletedAt    *string        `json:"completedAt"`
	ID             string         `json:"id"`
	Provider       model.Provider `json:"provider"`
	StartedAt      string         `json:"startedAt"`
	State          string         `json:"state"`
}

// Approval is aide's ManagedSessionPendingApproval.
type Approval struct {
	Detail      *string      `json:"detail"`
	ID          string       `json:"id"`
	Request     *ToolRequest `json:"request,omitempty"`
	RequestType RequestType  `json:"requestType"`
	// NoSession is pitwall's: the prompt offers no Allow for this session,
	// as a TUI's prompt from a hook that asks does not, so allow-session
	// would fail.
	NoSession bool `json:"noSession,omitempty"`
	// Options is pitwall's: every choice the prompt offers, in its order,
	// for a card that shows them all. Clients without it read the
	// allow/deny shape above.
	Options []ApprovalOption `json:"options,omitempty"`
	// FullAccessOverride explains why an approval appeared under bypassPermissions
	// (e.g. "dangerous_rm", "provider_check", "ask_rule").
	FullAccessOverride string `json:"fullAccessOverride,omitempty"`
	// AppName names the MCP server or app behind an elicitation or permission prompt.
	AppName string `json:"appName,omitempty"`
	// PushHooks holds structured git pre-push hook details when approving a git push.
	PushHooks *PushHooks `json:"pushHooks,omitempty"`
}

// PlanApproval is aide's ManagedSessionPlanApproval.
type PlanApproval struct {
	Detail *string `json:"detail"`
	ID     string  `json:"id"`
}

// ToolRequest is aide's ManagedProviderRuntimeToolRequest: the tool call
// behind an approval.
type ToolRequest struct {
	Command  string          `json:"command,omitempty"`
	Cwd      string          `json:"cwd,omitempty"`
	Diff     string          `json:"diff,omitempty"`
	FilePath string          `json:"filePath,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"`
	ToolName string          `json:"toolName"`
}

// InputRequest is aide's ManagedSessionPendingUserInput.
type InputRequest struct {
	Detail    *string    `json:"detail"`
	ID        string     `json:"id"`
	Questions []Question `json:"questions"`
	// Step, Review, Done and Answered are pitwall's live TUI sync fields
	// (omitted for non-TUI chats): Step is the 0-based active question index
	// (len(Questions) on Claude Code's Review/Submit screen), Review marks
	// that the TUI has a final Review/Submit step, Done marks answered steps
	// and Answered carries answers known from the TUI.
	Step        *int                `json:"step,omitempty"`
	Review      bool                `json:"review,omitempty"`
	Done        []bool              `json:"done,omitempty"`
	Answered    map[string][]string `json:"answered,omitempty"`
	Dismissible bool                `json:"dismissible,omitempty"` // user may dismiss without answering; pitwall's
}

// Question is aide's ManagedSessionUserQuestion.
type Question struct {
	Header            string         `json:"header,omitempty"`
	ID                string         `json:"id"`
	Options           []PromptOption `json:"options"`
	Prompt            string         `json:"prompt"`
	Multi             bool           `json:"multiSelect,omitempty"`       // several options may be picked; pitwall's
	AllowCustomAnswer *bool          `json:"allowCustomAnswer,omitempty"` // false disables custom text input; pitwall's
	InitialAnswer     string         `json:"initialAnswer,omitempty"`     // pre-filled literal answer; pitwall's
}

type PromptOption struct {
	Description string `json:"description,omitempty"`
	ID          string `json:"id"`
	Label       string `json:"label"`
	Preview     string `json:"preview,omitempty"` // a mockup or snippet to show beside the options; pitwall's
}

// Command is a slash command the provider offers, without its slash.
// Source is built-in, project, user or plugin when the provider says, else
// "". Terminal marks a command that needs the provider's own TUI.
type Command struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Hint        string `json:"hint,omitempty"` // what to type after the name
	Source      string `json:"source,omitempty"`
	Terminal    bool   `json:"terminal,omitempty"`
	// Aliases are other names the provider takes for it, such as Claude
	// Code's /cost for /usage; pitwall's.
	Aliases []string `json:"aliases,omitempty"`
	// Path is the skill's SKILL.md path on disk when known (for Codex send.skill.path); pitwall's.
	Path string `json:"path,omitempty"`
}

// Equal reports whether c and o are the same command, aliases included.
func (c Command) Equal(o Command) bool {
	return c.Name == o.Name && c.Description == o.Description && c.Hint == o.Hint && c.Source == o.Source &&
		c.Terminal == o.Terminal && c.Path == o.Path && slices.Equal(c.Aliases, o.Aliases)
}

// Is reports whether name is c's name or one of its aliases.
func (c Command) Is(name string) bool { return c.Name == name || slices.Contains(c.Aliases, name) }

// terminalCommands are Claude Code's slash commands that open a screen of
// their own in its TUI. A chat has no TUI to show them in, so the chat
// window opens the terminal for them. /model and /effort are the
// composer's chips, and /usage, /context and /status the chat's cards, so
// they stay out.
var terminalCommands = []string{
	"add-dir", "agents", "allowed-tools", "artifacts", "background", "bashes", "bug", "daemon", "diff", "config", "doctor", "export", "feedback", "hooks", "ide",
	"install-github-app", "login", "mcp", "memory", "output-style", "permissions", "plugin", "plugins",
	"powerup", "privacy-settings", "remote-control", "remote-env", "resume", "rewind", "settings", "tasks", "teleport",
	"terminal-setup", "theme", "tui", "workflows",
}

// TerminalCommand reports whether the slash command name needs the TUI.
func TerminalCommand(name string) bool { return slices.Contains(terminalCommands, name) }

// QueuedInput is aide's ManagedSessionQueuedInput.
type QueuedInput struct {
	ID          string       `json:"id"`
	Text        string       `json:"text"`
	CreatedAt   string       `json:"createdAt"`
	Attachments []Attachment `json:"attachments"`
	Recipients  []string     `json:"recipients"`
	// Error is why the message could not be sent when its turn came; it
	// waits for Send now (proto.ChatQueue Action "now") instead.
	Error string `json:"error,omitempty"`
	// Alone keeps the message out of the prompt the queue joins when a
	// turn ends: it goes as a turn of its own (ChatQueue "separate").
	Alone bool `json:"alone,omitempty"`
}

// UsageLimit is the rejected limit aide's thread banner displays.
type UsageLimit struct {
	Provider    model.Provider `json:"provider"`
	LimitID     string         `json:"limitId"`
	Label       string         `json:"label"`
	ResetsAt    *string        `json:"resetsAt"`
	ContinuesAt *string        `json:"continuesAt,omitempty"` // scheduled auto-resume timestamp; pitwall's
}

// Usage is aide's ManagedSessionUsage.
type Usage struct {
	CachedInputTokens *int64 `json:"cachedInputTokens,omitempty"`
	ContextTokens     *int64 `json:"contextTokens,omitempty"`
	InputTokens       int64  `json:"inputTokens"`
	MaxTokens         *int64 `json:"maxTokens,omitempty"`
	OutputTokens      int64  `json:"outputTokens"`
}

// UsageReport is aide's ManagedUsageReport. Provider is claude, codex or
// jev. RuntimeGeneration is absent in an event's report; Reduce fills it.
type UsageReport struct {
	ID                string       `json:"id"`
	ScopeID           string       `json:"scopeId"`
	Provider          string       `json:"provider"`
	RuntimeGeneration int          `json:"runtimeGeneration,omitempty"`
	TurnID            *string      `json:"turnId"`
	CreatedAt         string       `json:"createdAt"`
	Models            []ModelUsage `json:"models"`
	EstimatedCostUSD  *float64     `json:"estimatedCostUsd"`
}

// ModelUsage is aide's ManagedModelUsage.
type ModelUsage struct {
	Model                    *string  `json:"model"`
	InputTokens              int64    `json:"inputTokens"`
	OutputTokens             int64    `json:"outputTokens"`
	CachedInputTokens        *int64   `json:"cachedInputTokens"`
	CacheCreationInputTokens *int64   `json:"cacheCreationInputTokens"`
	EstimatedCostUSD         *float64 `json:"estimatedCostUsd"`
}

// UsageSummary is aide's ManagedUsageSummary.
type UsageSummary struct {
	InputTokens              int64               `json:"inputTokens"`
	OutputTokens             int64               `json:"outputTokens"`
	CachedInputTokens        *int64              `json:"cachedInputTokens"`
	CacheCreationInputTokens *int64              `json:"cacheCreationInputTokens"`
	EstimatedCostUSD         float64             `json:"estimatedCostUsd"`
	IsCostComplete           bool                `json:"isCostComplete"`
	Models                   []UsageSummaryModel `json:"models"`
}

type UsageSummaryModel struct {
	ModelUsage
	Provider string `json:"provider"`
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Busy reports a turn running or about to: the loop sent one, the driver
// started one, or it waits on an answer.
func (s Snapshot) Busy() bool {
	return s.SessionState == StateRunning || s.SessionState == StateWaiting ||
		slices.ContainsFunc(s.Turns, func(t TurnSummary) bool { return t.State == TurnRunning })
}

// ApprovalOption is one choice on a permission prompt. ID answers it
// (Decision.OptionID): a TUI's option number, an ACP optionId. Kind is
// allow or deny, with -session or -always when the choice outlasts this
// call.
type ApprovalOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

// ContextWarning reports whether the context meter has reached 75%.
func ContextWarning(used, total int64) bool {
	return total > 0 && used >= total-total/4
}
