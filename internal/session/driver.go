package session

import (
	"context"
	"encoding/json"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Provider starts drivers of one kind. The daemon holds one per
// model.Provider it can drive.
type Provider interface {
	// Start runs the provider for one chat and returns once it takes
	// commands. emit gets every event, from one goroutine, in order, until
	// Close returns; never after.
	Start(ctx context.Context, cfg Config, from Origin, emit func(Event)) (Driver, error)
}

// Origin is where a started provider session comes from.
type Origin struct {
	Resume string `json:"resume,omitempty"` // a provider session to continue; "" starts a new one
	At     string `json:"at,omitempty"`     // a Config.Points value: continue from there, dropping what came after
	Fork   bool   `json:"fork,omitempty"`   // continue under a new provider id, leaving Resume as it was
}

// Driver is one running provider process for one chat. Every method is
// safe to call from any goroutine and returns once the provider took or
// refused the command, not when the work is done.
type Driver interface {
	// Send starts a turn with m and returns its turn id. ErrBusy while a
	// turn runs: the chat loop queues instead.
	Send(ctx context.Context, m Message) (turnID string, err error)
	// Steer adds m to the running turn. ErrUnsupported when the provider
	// cannot (the loop queues), ErrIdle with no turn.
	Steer(ctx context.Context, m Message) error
	// Interrupt stops the running turn; a no-op while idle. The turn's end
	// arrives as turn.completed with state interrupted.
	Interrupt(ctx context.Context) error
	// Approve answers request.opened requestID.
	Approve(ctx context.Context, requestID string, d Decision) error
	// Answer answers user-input.requested requestID, by question id.
	Answer(ctx context.Context, requestID string, answers map[string][]string) error
	// Set changes model, effort or permission mode; "" leaves one as it is.
	Set(ctx context.Context, s Settings) error
	// Close ends the process: politely, then killed when ctx ends.
	Close(ctx context.Context) error
}

type Message struct {
	ID        string // the user-prompt item id; Claude's stdin uuid, Codex's clientUserMessageId
	Text      string
	Images    []Image
	Documents []Document
	// Attachments are aide's, for the transcript and the queue. The daemon
	// turns them into Images, Documents and Text before a driver sees the message.
	Attachments []Attachment
	Skill       *Skill // the provider skill the turn runs, nil for none
}

// Skill is a provider skill aide resolved for one message: Claude gets
// "/Name" ahead of the text, Codex a skill input item for Path.
type Skill struct {
	Provider model.Provider `json:"provider"`
	ID       string         `json:"id"`             // aide's id, which the fake providers echo
	Name     string         `json:"name"`           // the native name: Claude's command, Codex's skill
	Path     string         `json:"path,omitempty"` // Codex's SKILL.md
}

type Image struct {
	MimeType string // image/png, image/jpeg, image/webp, image/gif
	Name     string
	Path     string // optional local path on disk (for Codex localImage)
	Data     []byte
}

// Document is a PDF or document attachment passed to a driver (PG-9).
type Document struct {
	MimeType string // application/pdf, text/plain
	Name     string
	Path     string // saved path on disk when available
	Data     []byte
}

type Decision struct {
	Allow      bool
	ForSession bool            // allow this kind of call for the rest of the session
	Always     bool            // allow persistently across sessions
	Cancel     bool            // deny and interrupt the turn
	Reason     string          // deny: what the model reads
	Input      json.RawMessage // allow: edited tool input, nil for unchanged
	Content    json.RawMessage // allow: structured MCP form answers
	OptionID   string          // the prompt's own option to pick, one of Approval.Options; it wins over the fields above
	// Plan approvals: Allow is Implement, a deny with Reason is Refine.
}

// Traits are optional provider model traits passed on start and set (PG-8).
type Traits struct {
	Thinking           *bool  `json:"thinking,omitempty"`
	ContextWindow      string `json:"contextWindow,omitempty"`
	Ultracode          *bool  `json:"ultracode,omitempty"`
	CyberAccessProgram *bool  `json:"cyberAccessProgram,omitempty"`
}

type Settings struct {
	Model, Effort, Mode, ServiceTier string
	Traits                           *Traits
}

// Config is a chat's config.json (see Storage).
type Config struct {
	Format      int            `json:"format"` // 1
	ID          string         `json:"id"`
	Provider    model.Provider `json:"provider"`
	Workspace   string         `json:"workspace"`
	Cwd         string         `json:"cwd"`
	Model       string         `json:"model,omitempty"`
	Effort      string         `json:"effort,omitempty"`
	Mode        string         `json:"mode,omitempty"`
	PrePlanMode string         `json:"prePlanMode,omitempty"`
	ServiceTier string         `json:"serviceTier,omitempty"`
	Traits      *Traits        `json:"traits,omitempty"`
	Goal        string         `json:"goal,omitempty"`
	// UsesNewProvider records history that requires the web allProviders capability.
	UsesNewProvider bool `json:"usesNewProvider,omitempty"`
	// Resume is the provider session id: Claude's session_id, Codex's
	// thread id. A fork's new id replaces it as soon as the driver says.
	Resume string `json:"resume,omitempty"`
	// From is where the next start continues instead of Resume: a fork or
	// rewind whose new provider id has not arrived yet (Claude reports it
	// with the first turn). The new id clears it.
	From *Origin `json:"from,omitempty"`
	// Points maps a turn id to Event.Point, for fork and rewind.
	Points           map[string]string `json:"points,omitempty"`
	RecentPrompt     string            `json:"recentPrompt,omitempty"`
	FakeStartFailure string            `json:"-"` // fake provider only; never persisted
	Queue            []QueuedMessage   `json:"queue,omitempty"`
	Held             bool              `json:"held,omitempty"` // the queue waits for the next send (after an interrupt)
	// FailedOK is the failed turn whose hold Send let go.
	FailedOK string `json:"failedOK,omitempty"`
	// Continued is when the loop sent "Continue where you left off" after
	// a restart, for the limit on those sends.
	Continued []time.Time `json:"continued,omitempty"`
	Created   time.Time   `json:"created"`
	// Title and Updated keep an archived chat's title and last change,
	// which a live chat's tab and snapshot hold; archive and import set them.
	Title   string    `json:"title,omitempty"`
	Updated time.Time `json:"updated,omitzero"`
	// Pinned is ChatPin's, kept through archive.
	Pinned bool `json:"pinned,omitempty"`
	// Imported marks a chat imported from aide's own store (ENG-2707);
	// while it stays archived, a later import replaces it.
	Imported bool `json:"imported,omitempty"`
	// ImportedCwd marks a Cwd an import named, kept through unarchive:
	// its repo is not one a web client may name (daemon web_worktree.go).
	ImportedCwd bool `json:"importedCwd,omitempty"`
	// Profile names the account profile the chat runs under, "" for the
	// default account; ProfileEnv holds its folders once known.
	Profile string `json:"profile,omitempty"`
	// ProfileEnv is the account profile's variables (CLAUDE_CONFIG_DIR,
	// CODEX_HOME, PITWALL_PROFILE) the chat started with, kept so a restart
	// or an unarchive resumes it under the same account even after config
	// edits; nil for the default account.
	ProfileEnv []string `json:"profileEnv,omitempty"`
	// Env is what the process gets on top of the daemon's environment;
	// rebuilt from the tab and ProfileEnv on every start, never saved.
	Env []string `json:"-"`
	// Command is the daemon-resolved executable for a built-in provider.
	Command string `json:"-"`
}

type QueuedMessage struct {
	CreatedAt string   `json:"createdAt,omitempty"`
	ID        string   `json:"id"`
	Text      string   `json:"text"`
	Images    []string `json:"images,omitempty"` // paths under the chat's images/ folder
	// shortcut: images ride inline in config.json; move them to images/ if big queued images make config writes slow.
	Attachments []Attachment `json:"attachments,omitempty"`
	Skill       *Skill       `json:"skill,omitempty"`
	Error       string       `json:"error,omitempty"` // as QueuedInput.Error
	Alone       bool         `json:"alone,omitempty"` // as QueuedInput.Alone
	// Sending marks a message the driver was handed and the transcript
	// does not show yet: one a restart finds is shown as maybe sent, never
	// sent again.
	Sending bool `json:"sending,omitempty"`
}
