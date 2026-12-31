// Package agent maps coding-agent hook events to model.Activity.
//
// Claude Code, Codex and Gemini CLI hooks send the same JSON shape on stdin
// (hook_event_name, session_id, cwd, tool_name, tool_input, ...), so one
// decoder serves all three; Gemini's events have names of their own.
// Cursor CLI's hooks send camelCase events and conversation_id.
// pitwall's OpenCode plugin reports OpenCode's events in Claude Code's
// vocabulary. Codex's older notify program sends a different object as its
// one argv argument; Derive tells the two apart by hook_event_name.
// pitwall's pi extension sends a small object of its own keyed by "event".
package agent

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
)

// payload holds the fields Derive reads from either agent.
type payload struct {
	Event          string          `json:"hook_event_name"`
	SessionID      string          `json:"session_id"`
	AgentID        string          `json:"agent_id"`
	TranscriptPath json.RawMessage `json:"transcript_path"`
	Prompt         string          `json:"prompt"`
	ToolName       string          `json:"tool_name"`
	ToolInput      struct {
		Description string          `json:"description"`
		Command     json.RawMessage `json:"command"`
		FilePath    string          `json:"file_path"`
		Questions   []struct {
			Question    string `json:"question"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	} `json:"tool_input"`
	Message          string `json:"message"`
	NotificationType string `json:"notification_type"`
	LastMessage      string `json:"last_assistant_message"`
	Error            string `json:"error"`
	ErrorDetails     string `json:"error_details"`
	PermissionMode   string `json:"permission_mode"`
	BackgroundTasks  []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Server string `json:"server"`
	} `json:"background_tasks"`

	// Gemini CLI fields: AfterAgent's reply, and what a ToolPermission
	// notification asks about.
	PromptResponse string `json:"prompt_response"`
	Details        struct {
		Type        string `json:"type"`
		Title       string `json:"title"`
		RootCommand string `json:"rootCommand"`
		FileName    string `json:"fileName"`
		ToolName    string `json:"toolName"`
	} `json:"details"`

	// Cursor CLI fields: its session id, and how a stop ended the turn.
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`

	// Codex legacy notify fields.
	Type            string `json:"type"`
	ThreadID        string `json:"thread-id"`
	LastMessageDash string `json:"last-assistant-message"`

	// pi extension fields; it also sends session_id, prompt, tool_name,
	// message and error.
	PiEvent     string `json:"event"`
	StopReason  string `json:"stop_reason"`
	Ephemeral   bool   `json:"ephemeral"` // a --no-session session, which cannot be resumed
	Runtime     string `json:"runtime"`   // random per loaded extension; /reload makes a new one
	SessionFile string `json:"session_file"`
}

// Derive maps one hook payload to the pane's next activity. ok is false when
// the event changes nothing. ok is true with a zero State when the pane's
// activity should be removed: the session ended (SessionEnd) or a Codex turn
// was interrupted, so the agent sits idle at its prompt.
//
// Event to state, for both providers unless noted:
//
//	UserPromptSubmit, PreToolUse, PostToolUse,
//	PostToolUseFailure (Claude)             working
//	UserPromptSubmit of a /command          no change: /compact and /model end with no Stop
//	PreToolUse/PermissionRequest of
//	  AskUserQuestion                       awaiting-input, Detail = first question
//	  ExitPlanMode                          plan-ready
//	PermissionRequest (other tools)         pending-approval, Detail = tool and command, file or description
//	Notification permission_prompt          pending-approval, keeps a known request,
//	                                        unless the pane already shows a question or plan
//	Notification elicitation_dialog,
//	  elicitation_url_dialog                awaiting-input, Detail = message
//	Notification idle_prompt, others        no change (an idle reminder must not undo completed)
//	Stop                                    completed, Detail = the start of the last message,
//	                                        even when the turn ends on a question;
//	                                        working, Detail the same, while a background
//	                                        task that wakes the agent runs (wakesAgent)
//	StopFailure (Claude)                    error, Detail = the API error text
//	SubagentStop                            no change (the main turn is still going)
//	SessionStart                            no change: Claude and Codex fire it when
//	                                        the agent is idle at its prompt, which is no activity
//	                                        (source "compact" fires mid-turn, where working must stay)
//	SessionEnd, Interrupt (Codex)           remove
//	Codex notify agent-turn-complete        completed, Detail = the start of the last message
//
// pi, from the extension PiExtension writes, and omp from OmpExtension's:
//
//	before_agent_start, agent_start         working
//	tool_call                               working, Detail = tool name
//	agent_settled (omp: its last agent_end) completed, Detail = start of the last reply;
//	                                        error when the run failed, Detail = the error,
//	                                        both redacted like Stop's;
//	                                        remove when the user aborted it
//	session_start                           no change (pi is idle at its prompt)
//	session_shutdown                        remove, unless prev belongs to another pi
//	                                        session: a late report from one pi ended
//	                                        by /new, /resume or /reload. One that
//	                                        carries stop_reason holds the run's result:
//	                                        the daemon applies PiSettled first
//
// pi has no permission prompts of its own, so it never reports
// pending-approval, awaiting-input or plan-ready.
//
// Gemini CLI:
//
//	BeforeAgent, BeforeTool, AfterTool      working
//	Notification ToolPermission, by details.type:
//	  ask_user                              awaiting-input, Detail = "question"
//	  exit_plan_mode                        plan-ready
//	  others                                pending-approval, Detail = the command,
//	                                        file or tool it asks about
//	AfterAgent                              completed, Detail = the start of the reply
//	SessionStart, SessionEnd                as above
//
// Gemini fires no hook when a turn fails or the user cancels it, so it never
// reports error; the daemon ends a cancelled turn as it does Claude's.
//
// Cursor CLI, from the events CursorHooks registers:
//
//	afterAgentThought, postToolUse, postToolUseFailure,
//	afterShellExecution, afterMCPExecution,
//	afterFileEdit                           working
//	stop                                    by status: completed, error, or
//	                                        remove when aborted
//	sessionEnd                              remove
//
// Its prompt and permission hooks decide for the agent, so pitwall does not
// register them, and a hooked Cursor tab never shows pending-approval.
//
// OpenCode reports through the plugin OpenCodePlugin writes, in Claude's
// event names: UserPromptSubmit and PreToolUse (working), Notification
// permission_prompt (pending-approval) and elicitation_dialog (its question
// tool, awaiting-input), PostToolUse once the user answered (working), Stop
// (completed), StopFailure (error) and Interrupt for a run the user aborted
// (remove). The question plan_exit asks, whether to switch to the build
// agent, comes as PreToolUse of ExitPlanMode (plan-ready); OpenCode 1 has
// that tool only with OPENCODE_EXPERIMENTAL_PLAN_MODE set, and OpenCode 2
// not at all.
//
// Tool failures stay working: an agent recovers from a failed command inside
// the same turn, so error is reserved for turns the API ended. A Claude turn
// the user interrupts fires no hook; the daemon ends it from the keys it
// forwards and ReadScreen.
func Derive(prev *model.Activity, provider model.Provider, payload []byte, now time.Time) (next model.Activity, ok bool) {
	if model.ReportedName(provider) != "" {
		r, err := DecodeReport(payload)
		if err != nil || r.State == "" {
			return model.Activity{}, false
		}
		state := map[string]model.AgentState{"working": model.StateWorking, "blocked": model.StateAwaitingInput, "done": model.StateCompleted}[r.State]
		detail := Summary(r.Message)
		if prev != nil && prev.Provider == provider && prev.State == state && prev.Detail == detail {
			return model.Activity{}, false
		}
		return model.Activity{Provider: provider, State: state, Detail: detail, UpdatedAt: now}, true
	}
	p, err := decode(payload)
	if err != nil {
		return model.Activity{}, false
	}
	state, detail, remove, ok := mapEvent(p, prev)
	if !ok {
		return model.Activity{}, false
	}
	if remove {
		stale := p.PiEvent != "" && prev != nil && p.SessionID != "" && prev.SessionID != "" && p.SessionID != prev.SessionID
		return model.Activity{}, prev != nil && !stale
	}
	sid := sessionID(p)
	if prev != nil {
		if prev.State == state && prev.Detail == detail && (sid == "" || sid == prev.SessionID) {
			return model.Activity{}, false
		}
		next = *prev
	}
	next.Provider = provider
	if sid != "" {
		next.SessionID = sid
	}
	next.State = state
	next.Detail = detail
	next.UpdatedAt = now
	next.ReportStatus = ""
	next.Options, next.OptionNotes = questionOptions(p)
	// why: the hook fires before its form is drawn, and a reply in between would land on it.
	next.Buttons, next.Menu = nil, state == model.StateAwaitingInput && p.ToolName == "AskUserQuestion"
	return next, true
}

// questionOptions is the option labels and descriptions of an AskUserQuestion
// that asks one single-choice question. Several questions or a multi-select
// need more than one key on the form, so those have none.
func questionOptions(p payload) (labels, notes []string) {
	if p.ToolName != "AskUserQuestion" || len(p.ToolInput.Questions) != 1 || p.ToolInput.Questions[0].MultiSelect {
		return nil, nil
	}
	for _, o := range p.ToolInput.Questions[0].Options {
		l := strings.Join(strings.Fields(o.Label), " ")
		if l == "" {
			return nil, nil
		}
		labels, notes = append(labels, l), append(notes, o.Description)
	}
	return labels, notes
}

func mapEvent(p payload, prev *model.Activity) (state model.AgentState, detail string, remove, ok bool) {
	if p.PiEvent != "" {
		return mapPi(p)
	}
	if p.Event == "" {
		// Codex notify program: agent-turn-complete is its only type.
		return model.StateCompleted, summary(p.LastMessageDash), false, p.Type == "agent-turn-complete"
	}
	if sideFork(p) {
		return "", "", false, false
	}
	if state, detail, ok := mapGemini(p); ok {
		return state, detail, false, true
	}
	if state, remove, ok := mapCursor(p); ok {
		return state, "", remove, true
	}
	switch p.Event {
	case "UserPromptSubmit":
		// why: built-in commands (/compact, /model) fire this but no Stop, so
		// working would never end. A command that runs a turn reports working
		// at its first tool call.
		if slashCommand(p) {
			return "", "", false, false
		}
		return model.StateWorking, "", false, true
	case "PostToolUse", "PostToolUseFailure":
		return model.StateWorking, "", false, true
	case "PreToolUse", "PermissionRequest":
		switch p.ToolName {
		case "AskUserQuestion":
			q := "question"
			if len(p.ToolInput.Questions) > 0 && p.ToolInput.Questions[0].Question != "" {
				q = p.ToolInput.Questions[0].Question
			}
			return model.StateAwaitingInput, q, false, true
		case "ExitPlanMode":
			return model.StatePlanReady, "", false, true
		}
		if p.Event == "PreToolUse" {
			return model.StateWorking, "", false, true
		}
		d := p.ToolName
		var command string
		_ = json.Unmarshal(p.ToolInput.Command, &command)
		if command == "" {
			var argv []string
			if json.Unmarshal(p.ToolInput.Command, &argv) == nil {
				command = strings.Join(argv, " ")
			}
		}
		if target := firstNonEmpty(command, p.ToolInput.FilePath, p.ToolInput.Description); target != "" {
			d += "\n" + logs.Redact(target)
		}
		return model.StatePendingApproval, d, false, true
	case "Notification":
		switch p.NotificationType {
		case "permission_prompt":
			if prev != nil && (prev.State == model.StateAwaitingInput || prev.State == model.StatePlanReady || prev.State == model.StatePendingApproval && (p.SessionID == "" || prev.SessionID == "" || prev.SessionID == p.SessionID)) {
				return "", "", false, false
			}
			return model.StatePendingApproval, p.Message, false, true
		case "elicitation_dialog", "elicitation_url_dialog":
			return model.StateAwaitingInput, p.Message, false, true
		}
		return "", "", false, false
	case "Stop":
		if p.backgroundRunning() {
			// why: a Working card with no Detail shows the tab's old status line instead of this reply.
			return model.StateWorking, summary(p.LastMessage), false, true
		}
		return model.StateCompleted, summary(p.LastMessage), false, true
	case "StopFailure":
		d := firstNonEmpty(p.LastMessage, p.ErrorDetails, p.Error)
		return model.StateError, d, false, true
	case "SessionEnd", "Interrupt":
		return "", "", true, true
	}
	return "", "", false, false
}

// SubagentHook reports a hook with a subagent or in-process teammate's agent_id.
func SubagentHook(b []byte) bool {
	p, err := decode(b)
	return err == nil && p.AgentID != ""
}

// BackgroundRunning reports a Stop hook that keeps background work active.
func BackgroundRunning(b []byte) bool {
	p, err := decode(b)
	return err == nil && !sideFork(p) && p.Event == "Stop" && p.backgroundRunning()
}

// BackgroundEnded reports a SubagentStop whose background_tasks list shows
// no task that wakes the agent: background work a Stop waited on is over,
// though no new turn will say so.
func BackgroundEnded(b []byte) bool {
	p, err := decode(b)
	return err == nil && !sideFork(p) && p.Event == "SubagentStop" && p.BackgroundTasks != nil && !p.backgroundRunning()
}

// Stopped reports a Stop hook: the agent ended a turn.
func Stopped(b []byte) bool {
	p, err := decode(b)
	return err == nil && !sideFork(p) && p.Event == "Stop"
}

// BackgroundTasks is a Stop's background_tasks as type/status pairs, for the
// log; nothing else of the payload.
func BackgroundTasks(b []byte) []string {
	p, err := decode(b)
	if err != nil || p.Event != "Stop" {
		return nil
	}
	var out []string
	for _, t := range p.BackgroundTasks {
		out = append(out, t.Type+"/"+t.Status)
	}
	return out
}

func (p payload) backgroundRunning() bool {
	for _, t := range p.BackgroundTasks {
		if t.Status == "running" && wakesAgent(t.Type, t.Server) {
			return true
		}
	}
	return false
}

// wakesAgent reports a background task type whose end wakes Claude Code
// with a task notification. Seen on Claude Code 2.1.323: shell (Bash and the
// Monitor tool), subagent. Its task registry also lists workflows and MCP
// tasks as user work. It lists its own work too (dream, auto-mode scan,
// memory import, code, cloud session) and teammates, which stay running
// while idle; none of those wake the turn, and nor does an unknown type.
// A monitor counts only with an MCP server: one without is a WebSocket
// monitor, which Claude Code keeps running for itself.
func wakesAgent(typ, server string) bool {
	switch typ {
	case "shell", "subagent", "workflow", "MCP task":
		return true
	case "monitor":
		return server != ""
	}
	return false
}

// summaryLen is how much of a turn's last message a completed activity
// keeps as its Detail.
const summaryLen = 300

// summary is the start of msg, its secrets redacted first, with
// whitespace collapsed, cut between words so no token is split in half.
// It is shown in the sidebar and in desktop notifications.
func summary(msg string) string { return Summary(msg) }

// Summary is msg as a completed activity's Detail: secrets are redacted in
// the whole text, then its markdown table rows and code fence lines go,
// unless nothing else is left, before it is cut to summaryLen runes.
func Summary(msg string) string {
	r := []rune(strings.Join(strings.Fields(prose(logs.Redact(msg))), " "))
	if len(r) <= summaryLen {
		return string(r)
	}
	s := string(r[:summaryLen-1])
	if i := strings.LastIndexByte(s, ' '); i > 0 {
		s = s[:i]
	} else {
		s = "" // one long token: none of it
	}
	return s + "…"
}

// prose is msg without its markdown table rows and code fence lines, msg
// itself when they are all it has.
func prose(msg string) string {
	var keep []string
	for l := range strings.SplitSeq(msg, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "|") || strings.HasPrefix(t, "```") {
			continue
		}
		keep = append(keep, l)
	}
	if out := strings.Join(keep, "\n"); strings.TrimSpace(out) != "" {
		return out
	}
	return msg
}

// mapGemini maps the events only Gemini CLI sends; ok is false for the
// rest, its SessionStart and SessionEnd included.
func mapGemini(p payload) (state model.AgentState, detail string, ok bool) {
	switch p.Event {
	case "BeforeAgent", "BeforeTool", "AfterTool":
		return model.StateWorking, "", true
	case "AfterAgent":
		return model.StateCompleted, summary(p.PromptResponse), true
	case "Notification":
		if p.NotificationType != "ToolPermission" {
			return "", "", false
		}
		switch p.Details.Type {
		case "ask_user":
			return model.StateAwaitingInput, "question", true
		case "exit_plan_mode":
			return model.StatePlanReady, "", true
		}
		return model.StatePendingApproval, firstNonEmpty(p.Details.RootCommand, p.Details.FileName, p.Details.ToolName, p.Details.Title), true
	}
	return "", "", false
}

// mapCursor maps the Cursor CLI's hook events, all named in camelCase;
// ok is false for any other event, its sessionStart included.
func mapCursor(p payload) (state model.AgentState, remove, ok bool) {
	switch p.Event {
	case "afterAgentThought", "postToolUse", "postToolUseFailure", "afterShellExecution", "afterMCPExecution", "afterFileEdit":
		return model.StateWorking, false, true
	case "stop":
		switch p.Status {
		case "error":
			return model.StateError, false, true
		case "aborted":
			return "", true, true
		}
		return model.StateCompleted, false, true
	case "sessionEnd":
		return "", true, true
	}
	return "", false, false
}

func mapPi(p payload) (state model.AgentState, detail string, remove, ok bool) {
	switch p.PiEvent {
	case "before_agent_start", "agent_start":
		return model.StateWorking, "", false, true
	case "tool_call":
		return model.StateWorking, p.ToolName, false, true
	case "agent_settled":
		switch p.StopReason {
		case "error":
			return model.StateError, summary(firstNonEmpty(p.Error, p.Message)), false, true
		case "aborted":
			return "", "", true, true
		}
		return model.StateCompleted, summary(p.Message), false, true
	case "session_shutdown":
		return "", "", true, true
	}
	return "", "", false, false
}

func decode(b []byte) (payload, error) {
	var p payload
	err := json.Unmarshal(b, &p)
	return p, err
}

// sideFork reports a hook from Codex's /side fork, which runs with a null
// transcript; it is not the pane's main session. Cursor, which names its
// session conversation_id, sends a null transcript when transcripts are off.
func sideFork(p payload) bool { return string(p.TranscriptPath) == "null" && p.ConversationID == "" }

func sessionID(p payload) string {
	if p.Event == "" && p.PiEvent == "" {
		return p.ThreadID
	}
	return firstNonEmpty(p.SessionID, p.ConversationID)
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// SessionID returns the agent session id carried by the payload, or "".
// Claude and Codex hooks and pi's events carry session_id (a subagent's
// hooks carry the parent's); Codex notify carries thread-id, and Cursor's
// hooks conversation_id. The provider is
// not needed to tell them apart. A pi session that cannot be resumed, and
// pi's shutdown report, which may arrive after the next session started,
// return "". A /side fork's hook returns "": resuming it would lose
// the main session.
func SessionID(provider model.Provider, payload []byte) string {
	p, err := decode(payload)
	if err != nil || sideFork(p) || p.Ephemeral || p.PiEvent == "session_shutdown" {
		return ""
	}
	return sessionID(p)
}

// Transcript returns the agent session's own file a hook names: Claude's
// and Codex's transcript_path, or the session_file of pi's reports. It is ""
// unless the path is absolute and ends in .jsonl, and for a /side fork.
func Transcript(payload []byte) string {
	p, err := decode(payload)
	if err != nil || sideFork(p) {
		return ""
	}
	path := p.SessionFile
	if p.PiEvent == "" {
		_ = json.Unmarshal(p.TranscriptPath, &path)
	}
	if !filepath.IsAbs(path) || !strings.HasSuffix(path, ".jsonl") {
		return ""
	}
	return path
}

// PermissionMode returns the permission mode a Claude Code or Codex hook
// reports, both under these names, or "" for any other value. A /side
// fork's mode returns "": it is not the pane's main session.
func PermissionMode(payload []byte) string {
	p, err := decode(payload)
	if err != nil || sideFork(p) {
		return ""
	}
	switch p.PermissionMode {
	case "default", "manual", "auto", "acceptEdits", "plan", "dontAsk", "bypassPermissions":
		return p.PermissionMode
	}
	return ""
}

// NewProcess reports whether a hook is the SessionStart of an agent process
// that just started: source "startup" for a new session, "resume" for one
// it resumed (--resume, --continue or /resume). "clear" and "compact" come
// from a process that keeps running. A /side fork is never one.
func NewProcess(payload []byte) (started, resumed bool) {
	var p struct {
		Event          string          `json:"hook_event_name"`
		Source         string          `json:"source"`
		TranscriptPath json.RawMessage `json:"transcript_path"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Event != "SessionStart" || string(p.TranscriptPath) == "null" {
		return false, false
	}
	return p.Source == "startup", p.Source == "resume"
}

// Prompt returns the prompt text of a UserPromptSubmit hook, Gemini's
// BeforeAgent or a pi before_agent_start event, or "". All of them carry it
// in "prompt". A /side fork's prompt returns "": it is not the pane's main
// session.
func Prompt(provider model.Provider, payload []byte) string {
	p, err := decode(payload)
	if err != nil || !promptEvent(p) || sideFork(p) {
		return ""
	}
	// why: a slash command (/clear, /model) says nothing about the work, so
	// the first real prompt names the tab instead.
	if slashCommand(p) {
		return ""
	}
	return p.Prompt
}

// PromptSubmitted reports a prompt hook, including slash commands and empty prompts.
func PromptSubmitted(payload []byte) bool {
	p, err := decode(payload)
	return err == nil && promptEvent(p) && !sideFork(p)
}

func slashCommand(p payload) bool { return strings.HasPrefix(strings.TrimSpace(p.Prompt), "/") }

// claudeEvents are the Claude Code events Derive acts on. Notification is
// limited to the types that change state, so idle reminders never spawn the
// hook at all.
var claudeEvents = []hookEvent{
	{name: "UserPromptSubmit"},
	{name: "PreToolUse"},
	{name: "PostToolUse"},
	{name: "PostToolUseFailure"},
	{name: "PermissionRequest"},
	{name: "Notification", matcher: "permission_prompt|elicitation_dialog|elicitation_url_dialog"},
	{name: "Stop"},
	{name: "StopFailure"},
	{name: "SessionEnd"},
	{name: "SessionStart"},
}

// cursorEvents are the Cursor hook events Derive acts on, and
// sessionStart. Only events whose output Cursor ignores: a before* hook
// that prints nothing could block the action it gates.
var cursorEvents = []hookEvent{
	{name: "sessionStart"},
	{name: "afterAgentThought"},
	{name: "postToolUse"},
	{name: "postToolUseFailure"},
	{name: "afterShellExecution"},
	{name: "afterMCPExecution"},
	{name: "afterFileEdit"},
	{name: "stop"},
	{name: "sessionEnd"},
}

// codexEvents are the Codex hook events Derive acts on, and SessionStart,
// which names the session's rollout before its first prompt.
var codexEvents = []hookEvent{
	{name: "SessionStart"},
	{name: "UserPromptSubmit"},
	{name: "PreToolUse"},
	{name: "PostToolUse"},
	{name: "PermissionRequest"},
	{name: "Stop"},
	{name: "Interrupt"},
	{name: "SessionEnd"},
}

// geminiEvents are the Gemini CLI hook events Derive acts on, and
// SessionStart, so a Gemini waiting at its first prompt has reported.
var geminiEvents = []hookEvent{
	{name: "SessionStart"},
	{name: "BeforeAgent"},
	{name: "BeforeTool"},
	{name: "AfterTool"},
	{name: "Notification"},
	{name: "AfterAgent"},
	{name: "SessionEnd"},
}

type hookEvent struct{ name, matcher string }

// ClaudeHooks returns the "hooks" object for ~/.claude/settings.json that
// runs `<bin> hook claude` on every event Derive reads. The command no-ops
// when PITWALL_PANE is unset, so registering it globally is harmless for
// Claude sessions started outside pitwall.
func ClaudeHooks(bin string) []byte { return hooksJSON(bin, "claude", claudeEvents, 5) }

// CodexHooks returns the "hooks" object for ~/.codex/hooks.json that runs
// `<bin> hook codex` on every Codex hook event Derive reads. Codex runs a
// hook only after the user trusts it once with /hooks. Like ClaudeHooks, the
// command no-ops outside a pitwall pane.
func CodexHooks(bin string) []byte { return hooksJSON(bin, "codex", codexEvents, 5) }

// GeminiHooks returns the "hooks" object for ~/.gemini/settings.json that
// runs `<bin> hook gemini` on every Gemini CLI event Derive reads. Gemini
// takes timeouts in milliseconds. Like ClaudeHooks, the command no-ops
// outside a pitwall pane.
func GeminiHooks(bin string) []byte { return hooksJSON(bin, "gemini", geminiEvents, 5000) }

// CursorHooks returns the "hooks" object for ~/.cursor/hooks.json that
// runs `<bin> hook cursor` on every Cursor event Derive reads. Cursor lists
// commands per event, not matcher groups, and takes timeouts in seconds.
// Like ClaudeHooks, the command no-ops outside a pitwall pane.
func CursorHooks(bin string) []byte {
	type handler struct {
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	out := map[string][]handler{}
	for _, e := range cursorEvents {
		out[e.name] = []handler{{Command: commandPath(runtime.GOOS, bin) + " hook cursor", Timeout: 5}}
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return b
}

// CursorDir is Cursor's user directory, where its CLI reads hooks.json.
func CursorDir(home string) string { return filepath.Join(home, ".cursor") }

// GeminiDir is Gemini CLI's user directory: .gemini in $GEMINI_CLI_HOME
// when set, else in home.
func GeminiDir(home string) string {
	if h := os.Getenv("GEMINI_CLI_HOME"); h != "" {
		home = h
	}
	return filepath.Join(home, ".gemini")
}

// PiDir is pi's agent directory: $PI_CODING_AGENT_DIR, with a leading "~"
// for home, else .pi/agent in home.
func PiDir(home string) string {
	dir := os.Getenv("PI_CODING_AGENT_DIR")
	switch {
	case dir == "~":
		return home
	case strings.HasPrefix(dir, "~/"):
		return filepath.Join(home, dir[2:])
	case dir == "":
		return filepath.Join(home, ".pi", "agent")
	}
	return dir
}

// OmpDir is omp's agent directory: $PI_CODING_AGENT_DIR, which omp reads
// too, else .omp/agent in home.
func OmpDir(home string) string {
	if os.Getenv("PI_CODING_AGENT_DIR") != "" {
		return PiDir(home)
	}
	return filepath.Join(home, ".omp", "agent")
}

// CodexNotify returns the `notify = [...]` line for ~/.codex/config.toml.
// Notify reports only finished turns; CodexHooks covers every state. The
// command no-ops outside a pitwall pane.
func CodexNotify(bin string) string {
	return "notify = [" + strconv.Quote(bin) + `, "hook", "codex"]`
}

//go:embed pi_extension.ts
var piTemplate string

const piBinToken = "__PITWALL_BIN__"

// PiExtension returns the TypeScript extension pi loads from
// <agent dir>/extensions/pitwall.ts. Inside a pitwall pane, on each event it
// runs `<bin> hook pi` with a JSON payload on stdin, without a shell, one at
// a time in the background. At shutdown it drops what is still queued and
// sends one final report, with the run's result, from a detached process
// that outlives pi; pi waits at most 1s for its payload to be written.
// Outside a pane it registers nothing. bin is quoted as a JSON string, which is a
// valid TypeScript string literal for any path.
func PiExtension(bin string) []byte {
	q, _ := json.Marshal(bin)
	return []byte(strings.Replace(piTemplate, piBinToken, string(q), 1))
}

// piReleased are the SHA-256 sums of pi_extension.ts as earlier releases
// shipped it, so an install replaces those files as unedited.
var piReleased = []string{
	"6075137b80ebb0c738c88c2abca9f192e9fc3858eab4e215f4702bceb3bcca02", // v0.1.0-alpha.5
	"11f4736b693b600e21a7eb1d5336e842804cee7a5f6a5b1c0a0a2360a492a42b", // v0.1.0-alpha.6
	"66a661de319a73aa4e500c5357b694e72370138ef5bdbabc5faaead7470d647b", // v0.1.0-alpha.7 to beta.18
	"68f2cee0198007bb7d620c8eb866d0017dd9a6ed02a93621a08b6ca72d0af741", // v0.1.1
	"e498d49b0defcf672784d88bcd50c2997be90acc99633b83cb7332b2366e7d0a", // v0.1.2
	"bbe1dd8f8a3d311cf49789fea297d4296c660d7de2a17519a766315be3a88441", // v0.1.3 to v0.2.13, a guard that allowed what it could not check
	piBeforeSecrets,
}

// piBeforeSecrets and openCodeBeforeSecrets are the sums of v0.2.14 to
// v0.6.6, before the guard's secrets rule.
const (
	piBeforeSecrets       = "35cbf392156ff3c50719badfce85274e2b70a1d633c80cb301675b0b58e0e22c"
	openCodeBeforeSecrets = "ef461bdca196e8d83f7b2193a2c20289bd1425f753fa1e84eadce9af211527bd"
)

// IsPiExtension reports whether b is exactly what PiExtension returns for
// some binary path, now or in an earlier release: a file pitwall wrote and
// nobody edited since.
func IsPiExtension(b []byte) bool { return isGenerated(b, piTemplate, piReleased) }

const piAgent, ompAgent = `const agent: string = "pi";`, `const agent: string = "omp";`

// OmpExtension is PiExtension for omp, which loads it from
// <OmpDir>/extensions/pitwall.ts: it runs `<bin> hook omp`, and takes a
// run's last agent_end for the agent_settled omp lacks.
func OmpExtension(bin string) []byte {
	return bytes.Replace(PiExtension(bin), []byte(piAgent), []byte(ompAgent), 1)
}

// IsOmpExtension is IsPiExtension for what OmpExtension returns.
func IsOmpExtension(b []byte) bool {
	return bytes.Contains(b, []byte(ompAgent)) && IsPiExtension(bytes.Replace(b, []byte(ompAgent), []byte(piAgent), 1))
}

//go:embed opencode_plugin.js
var openCodeTemplate string

// OpenCodePlugin returns the JavaScript plugin OpenCode loads from
// <OpenCodeDir>/plugins/pitwall.js, and OpenCode 2's TUI from
// <OpenCodeDir>/plugins/pitwall/tui.js. Inside a pitwall pane it runs `<bin> hook
// opencode` with a JSON payload on stdin, without a shell, one at a time in
// the background, on each prompt, tool call, permission or question, and
// finished, failed or aborted run of the main session; subagents' sessions
// are left out. It sends a tool's name, and only for a failed call its
// command or file path and the end of its error. Outside a pane it
// registers nothing.
func OpenCodePlugin(bin string) []byte {
	q, _ := json.Marshal(bin)
	return []byte(strings.Replace(openCodeTemplate, piBinToken, string(q), 1))
}

// IsOpenCodePlugin reports whether b is exactly what OpenCodePlugin returns
// for some binary path: a file pitwall wrote and nobody edited since.
func IsOpenCodePlugin(b []byte) bool { return isGenerated(b, openCodeTemplate, openCodeReleased) }

// openCodeReleased are the SHA-256 sums of opencode_plugin.js as earlier
// releases shipped it, so an install replaces those files as unedited.
var openCodeReleased = []string{
	"5e48c0f9ff7ae39bf0153001d3f7df57b4f5f9e0a6b9726b5fea39186a9d62c6", // v0.1.0-alpha.23
	"765995ca8593576244fd4d147bd7d69497ae7cf6f5ee9f173333455c28534da1", // v0.1.0-beta.3 to v0.1.1
	"3dc21c6709b78b409a79ba301932553bb1e9ff3484ed1e50ea74b48873c7f280", // main after v0.1.1, before OpenCode 2, and v0.1.2
	"a40d8dde4d811c98b7b4eceb52476cffd8669b6ea129a3b2ed5fe3129b3c5bdf", // main after v0.1.2, OpenCode 2
	"527e7f4227e44fcd3274947713d1f1f40ee93354cd89e5a8f5245f4267225f22", // v0.1.3 to v0.2.13, a guard that allowed what it could not check
	openCodeBeforeSecrets,
}

//go:embed pitwall_skill.md
var skill string

// Skill returns the SKILL.md pitwall installs for Claude Code, at
// ~/.claude/skills/pitwall/SKILL.md, and Codex, at
// <CodexDir>/skills/pitwall/SKILL.md: how to message another agent in a
// pane with pitwall send and prompt, and start workers and wait on them.
func Skill() []byte { return []byte(skill) }

// skillReleased are the SHA-256 sums of pitwall_skill.md as earlier
// releases shipped it, so an install replaces those files as unedited.
var skillReleased = []string{
	"6cec294845de6ae3ad05aca4bd70a1f9a847ac7edbfc4266862286d3393bccf8", // v0.1.0-beta.7 to beta.12
	"c40961dc6743e5554a13827da3d6ac37ae6de3969204bbbf8ede46d19e3b4a8e", // v0.1.0-beta.13
	"085da77c31907a35ca1b29f504d224df1bf8e9218684e0ac354e7ea654031961", // v0.1.0-beta.14 to v0.1.2
	"2cef04b6e5ab13d8bdbaa36f33814714339c45490501684ad21d03988a4366f3", // v0.1.3
	"85247a491eeecb631939fec1f5e15942dd31457945b4180a027a0ad050c4ab75", // v0.1.4 to v0.1.10
	"5076b71e7961cad9411675c4e5f1e02031046c099f30e2fc4cfff15bd0673f1a", // v0.1.11 to v0.2.10
	"e185fea29052917e82cb05f04ff993022a688a892b9d05e95b848554c0734da4", // v0.2.11 to v0.2.12
	"c42d7debf885337dc2c5c99703ce7a3ea64b4e68109c0892632dc569c8cf0411", // v0.2.13
	"eb03cc680a19f621b615b073481e58617bde195932159f696cf94e62aaf63202", // v0.2.14 to v0.3.18
	"75f499aff7a17d24793147b1eaceddc199eec45c9bedcf87f94aa811d301885a",
	"b1514aa4b0e96ad553e520c9c1ac891f4f268132e2ebb05c037f20ffe5f0ac5d", // v0.3.26
	"471bf0078a3aac04a1a47531a51bdc9207d7f21e886a07e4cd02916ff5a35043", // v0.4.0 to v0.5.2
	"e329368fe9631bdededb392fbce4a750633b3ef63781493c1d7c4cdc5fc75a00", // v0.5.5 to v0.6.5
	"9a2bd8b2a44973cac4eeb8bbb4bb14483dc829570190d048d79c98bdaa04c102", // v0.6.6
	"1263331b27974f311af952e77b2e67533244c14959bc81d541d571273933c575", // v0.6.7
	"64d18b50328801f100cbdddc3e2f39b80e3cbb0d41ebda00c566e7d8c24a9d81", // v0.6.8
	"e355df75faa9cc379e1d4d52c453d3faebb8e24843070e059b1794a7ddf57be6", // v0.6.9 to v0.6.16
}

// IsSkill reports whether b is what Skill returns, now or in an earlier
// release: a file pitwall wrote and nobody edited since.
func IsSkill(b []byte) bool {
	sum := sha256.Sum256(b)
	return string(b) == skill || slices.Contains(skillReleased, hex.EncodeToString(sum[:]))
}

// RefreshSkill brings pitwall's skill for Claude Code and Codex under home
// up to date where an earlier release installed it and nobody edited it
// since, so an upgrade reaches the agents without pitwall hooks install. It
// returns the files it rewrote.
func RefreshSkill(home string) []string {
	var out []string
	for _, dir := range []string{ClaudeDir(home), CodexDir(home)} {
		path := filepath.Join(dir, "skills", "pitwall", "SKILL.md")
		if b, err := os.ReadFile(path); err == nil && IsSkill(b) && string(b) != skill {
			if os.WriteFile(path, Skill(), 0o644) == nil {
				out = append(out, path)
			}
		}
	}
	return out
}

// ClaudeDir is Claude Code's config directory, $CLAUDE_CONFIG_DIR or ~/.claude.
func ClaudeDir(home string) string {
	if h := os.Getenv("CLAUDE_CONFIG_DIR"); h != "" {
		return h
	}
	return filepath.Join(home, ".claude")
}

// CodexDir is Codex's home directory, $CODEX_HOME or ~/.codex.
func CodexDir(home string) string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	return filepath.Join(home, ".codex")
}

// CodexRollout is the rollout of Codex session sid under dir, a
// CODEX_HOME: the one file sessions/<yyyy>/<mm>/<dd>/rollout-<time>-<sid>.jsonl,
// as Codex names it and its hooks' transcript_path gives it. It is "" when
// sid is no session id or no single file has it in its name.
func CodexRollout(dir, sid string) string {
	if len(sid) < 8 || strings.Trim(sid, "0123456789abcdefABCDEF-") != "" {
		return ""
	}
	m, _ := filepath.Glob(filepath.Join(dir, "sessions", "*", "*", "*", "rollout-*-"+sid+".jsonl"))
	if len(m) != 1 {
		return ""
	}
	return m[0]
}

// OpenCodeDir is the custom discovery directory when OPENCODE_CONFIG_DIR
// is set, else $XDG_CONFIG_HOME/opencode or ~/.config/opencode.
func OpenCodeDir(home string) string {
	if dir := os.Getenv("OPENCODE_CONFIG_DIR"); dir != "" {
		return dir
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "opencode")
	}
	return filepath.Join(home, ".config", "opencode")
}

// isGenerated reports whether b is template, or one of the released
// templates by SHA-256, with some binary path in place of the bin token.
func isGenerated(b []byte, template string, released []string) bool {
	// why: JSON escapes newlines, so the bin literal ends at the first ";\n".
	pre, rest, ok := strings.Cut(string(b), "const bin = ")
	lit, post, ok2 := strings.Cut(rest, ";\n")
	var bin string
	if !ok || !ok2 || json.Unmarshal([]byte(lit), &bin) != nil {
		return false
	}
	if q, _ := json.Marshal(bin); string(q) != lit {
		return false
	}
	tmpl := pre + "const bin = " + piBinToken + ";\n" + post
	sum := sha256.Sum256([]byte(tmpl))
	return tmpl == template || slices.Contains(released, hex.EncodeToString(sum[:]))
}

func hooksJSON(bin, provider string, events []hookEvent, timeout int) []byte {
	type handler struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type group struct {
		Matcher string    `json:"matcher,omitempty"`
		Hooks   []handler `json:"hooks"`
	}
	// Hooks run synchronously so events reach pitwall in order; the short
	// timeout keeps a stuck daemon from stalling the agent.
	cmd := commandPath(runtime.GOOS, bin) + " hook " + provider
	out := map[string][]group{}
	for _, e := range events {
		out[e.name] = []group{{Matcher: e.matcher, Hooks: []handler{{Type: "command", Command: cmd, Timeout: timeout}}}}
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return b
}

// ClaudeStatusline is the statusLine command for ~/.claude/settings.json
// that runs `<bin> statusline`, which records Claude Code's plan limits
// and hands its JSON on to wrapped, the user's own statusline command,
// when there is one. Claude Code runs it in sh, Git Bash on Windows.
func ClaudeStatusline(bin, wrapped string) string {
	cmd := commandPath(runtime.GOOS, bin) + " statusline"
	if wrapped != "" {
		cmd += " '" + strings.ReplaceAll(wrapped, "'", `'\''`) + "'"
	}
	return cmd
}

// StatuslineWrapped reports whether command is ClaudeStatusline(bin, w),
// and returns w.
func StatuslineWrapped(bin, command string) (wrapped string, ok bool) {
	rest, ok := strings.CutPrefix(command, ClaudeStatusline(bin, ""))
	if !ok {
		return "", false
	}
	if rest == "" {
		return "", true
	}
	if rest, ok = strings.CutPrefix(rest, " "); !ok || rest == "" {
		return "", false
	}
	// Single-quoted runs with \' between them, as ClaudeStatusline writes.
	var b strings.Builder
	for rest != "" {
		if after, ok := strings.CutPrefix(rest, `\'`); ok {
			b.WriteByte('\'')
			rest = after
			continue
		}
		i := strings.IndexByte(rest[1:], '\'')
		if rest[0] != '\'' || i < 0 {
			return "", false
		}
		b.WriteString(rest[1 : 1+i])
		rest = rest[i+2:]
	}
	return b.String(), true
}

// commandPath quotes bin for the shell an agent runs its hooks in: sh on
// Unix. On Windows that is Git Bash for Claude Code and may be cmd or
// PowerShell elsewhere, so the path gets forward slashes, which all three
// take, and double quotes only when it needs them, which PowerShell would
// read as a string instead of a command.
func commandPath(goos, bin string) string {
	if goos != "windows" {
		return "'" + strings.ReplaceAll(bin, "'", `'\''`) + "'"
	}
	bin = strings.ReplaceAll(bin, `\`, "/")
	if strings.ContainsAny(bin, " &()[]{}^=;!'+,`~$%@#") {
		return `"` + bin + `"`
	}
	return bin
}

// Request is the tool call a PreToolUse or PermissionRequest hook is
// about: the event, the tool's name and raw input, and the agent's cwd.
// ok is false for other payloads and for a /side fork.
func Request(payload []byte) (event, tool string, input json.RawMessage, cwd string, ok bool) {
	var p struct {
		Event          string          `json:"hook_event_name"`
		TranscriptPath json.RawMessage `json:"transcript_path"`
		ToolName       string          `json:"tool_name"`
		ToolInput      json.RawMessage `json:"tool_input"`
		Cwd            string          `json:"cwd"`
	}
	if json.Unmarshal(payload, &p) != nil || string(p.TranscriptPath) == "null" || p.ToolName == "" {
		return "", "", nil, "", false
	}
	if p.Event != "PreToolUse" && p.Event != "PermissionRequest" {
		return "", "", nil, "", false
	}
	return p.Event, p.ToolName, p.ToolInput, p.Cwd, true
}

// AskedCommand is the shell command a PermissionRequest hook asks to run. ok is
// true for any permission request, with "" when it names no command: another
// tool, or a command sent as argv. It is false for other payloads and for a
// question or plan, which Allow and Deny do not answer.
func AskedCommand(payload []byte) (command string, ok bool) {
	ev, tool, input, _, ok := Request(payload)
	if !ok || ev != "PermissionRequest" || NeedsInteraction(tool) {
		return "", false
	}
	// why: apply_patch's command is a patch, and its prompt shows a diff.
	if tool == "Bash" {
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(input, &in)
		command = in.Command
	}
	return command, true
}

// ToolRun is the shell command a PostToolUse or PostToolUseFailure hook
// reports, with its output (stdout then stderr, or the failure's error)
// and whether it failed: a failure event or a non-zero exit code. ok is
// false for other payloads, other tools and a /side fork.
func ToolRun(payload []byte) (command, output string, failed, ok bool) {
	var p struct {
		Event          string          `json:"hook_event_name"`
		TranscriptPath json.RawMessage `json:"transcript_path"`
		ToolName       string          `json:"tool_name"`
		ToolInput      struct {
			Command json.RawMessage `json:"command"`
		} `json:"tool_input"`
		ToolResponse json.RawMessage `json:"tool_response"`
		Error        string          `json:"error"`
	}
	if json.Unmarshal(payload, &p) != nil || string(p.TranscriptPath) == "null" || (p.Event != "PostToolUse" && p.Event != "PostToolUseFailure") {
		return "", "", false, false
	}
	var argv []string
	if json.Unmarshal(p.ToolInput.Command, &command) != nil && json.Unmarshal(p.ToolInput.Command, &argv) == nil {
		command = strings.Join(argv, " ") // Codex sends argv
	}
	if command == "" {
		return "", "", false, false
	}
	var r struct {
		Stdout, Stderr, Output string
		Aggregated             string `json:"aggregated_output"`
		ExitCode               *int   `json:"exit_code"`
	}
	if json.Unmarshal(p.ToolResponse, &output) != nil && json.Unmarshal(p.ToolResponse, &r) == nil {
		output = strings.TrimSpace(firstNonEmpty(r.Aggregated, r.Output, strings.TrimSpace(r.Stdout+"\n"+r.Stderr)))
	}
	if p.Error != "" {
		output = strings.TrimSpace(output + "\n" + p.Error)
	}
	failed = p.Event == "PostToolUseFailure" || r.ExitCode != nil && *r.ExitCode != 0
	return command, output, failed, true
}

// Failure is a failed tool call as ToolFailure reads it. Shell marks a
// shell command; Exit is its exit code, 0 when unknown. Quiet marks a
// command that exited 1 because its last part, Probe, found nothing, and
// Interrupted one the user stopped. Ms is how long it ran, 0 when unknown.
type Failure struct {
	Tool, Command, Output, Cwd string
	Exit                       int
	Ms                         int64
	Shell, Quiet, Interrupted  bool
	Probe                      string // the search or test that found nothing, see foundNothing
	Refused                    bool   // a hook refused the call; Output is its reason
	Hook                       string // the hook that refused, when the agent says
}

var (
	// exitLine is how Claude starts a failed command's error, and Cursor
	// says one failed with no output.
	exitLine = regexp.MustCompile(`^(?:Exit code|Command failed with exit code) (\d+)\s*`)
	// geminiExit is the line Gemini's shell tool adds for a non-zero exit.
	geminiExit = regexp.MustCompile(`(?m)^Exit Code: (\d+)$`)
	// geminiMeta are the lines Gemini adds around a command's output.
	geminiMeta = regexp.MustCompile(`(?m)^(?:Exit Code|Signal|Background PIDs|Process Group PGID): .*$`)
	// codexShellError is the last line of a Codex command that failed in a
	// way the output says, as Codex's hooks carry no exit code.
	// ponytail: a pattern, not the exit code; a failure that prints none of
	// these is missed. Reading the exit from Codex's rollout file would
	// catch every one.
	codexShellError = regexp.MustCompile(`(?i)^(?:(?:zsh|bash|sh|fish|dash)(?::\d+)?: .*|.*\b(?:command not found|no such file or directory|permission denied|no matches found|(?:unknown|invalid|unrecognized|illegal) option)\b.*|(?:error|fatal): .*)$`)
	// aborted is the last line pi and omp give a command the user stopped.
	aborted = regexp.MustCompile(`^\[?Command (?:aborted|cancelled)\]?$`)
)

// ToolFailure is the failed tool call a hook reports, whatever made it fail
// (see Failure for the marks):
//
//	Claude Code   PostToolUseFailure; PostToolUse of a Bash run that exited non-zero
//	Codex         PostToolUse of a Bash run whose last line reads as a shell
//	              error (codexShellError): Codex sends no exit code, and fires
//	              no hook for a failed apply_patch or MCP call
//	Cursor        postToolUseFailure
//	Gemini CLI    AfterTool with an error, or a shell run with Exit Code
//	OpenCode      PostToolUseFailure from pitwall's plugin
//	pi, omp       tool_error from pitwall's extension
//
// ok is false for other payloads and for a Claude or Codex /side fork.
func ToolFailure(provider model.Provider, payload []byte) (f Failure, ok bool) {
	var p struct {
		Event          string          `json:"hook_event_name"`
		PiEvent        string          `json:"event"`
		TranscriptPath json.RawMessage `json:"transcript_path"`
		ToolName       string          `json:"tool_name"`
		ToolInput      map[string]any  `json:"tool_input"`
		ToolResponse   json.RawMessage `json:"tool_response"`
		Error          string          `json:"error"`
		ErrorMessage   string          `json:"error_message"` // Cursor
		Interrupt      bool            `json:"is_interrupt"`
		Cwd            string          `json:"cwd"`
		DurationMs     int64           `json:"duration_ms"` // Claude, and pitwall's plugins
		Duration       float64         `json:"duration"`    // Cursor, in ms
		ExitCode       *int            `json:"exit_code"`   // pitwall's plugins
	}
	if json.Unmarshal(payload, &p) != nil {
		return Failure{}, false
	}
	f = Failure{Tool: p.ToolName, Cwd: p.Cwd, Interrupted: p.Interrupt, Ms: cmp.Or(p.DurationMs, int64(p.Duration))}
	f.Command, f.Shell = callTarget(p.ToolInput)
	if p.ExitCode != nil {
		f.Exit = *p.ExitCode
	}
	switch {
	case p.Event == "PostToolUse" || p.Event == "PostToolUseFailure":
		if string(p.TranscriptPath) == "null" {
			return Failure{}, false // a /side fork
		}
		var r struct {
			Interrupted bool `json:"interrupted"`
			ExitCode    *int `json:"exit_code"`
		}
		if json.Unmarshal(p.ToolResponse, &r); r.Interrupted {
			f.Interrupted = true
		}
		if r.ExitCode != nil {
			f.Exit = *r.ExitCode
		}
		cmd, out, failed, shell := ToolRun(payload)
		if shell {
			f.Command, f.Output, f.Shell = cmd, out, true
			if provider == model.ProviderCodex && !failed && p.ToolName == "Bash" {
				failed = codexShellError.MatchString(lastLine(out))
			}
		} else {
			f.Output, failed = strings.TrimSpace(p.Error), p.Event == "PostToolUseFailure" && p.ToolName != ""
		}
		if !failed && !f.Interrupted {
			return Failure{}, false
		}
	case p.Event == "postToolUseFailure": // Cursor
		f.Output = strings.TrimSpace(p.ErrorMessage)
	case p.Event == "AfterTool": // Gemini
		var r struct {
			LLM   json.RawMessage `json:"llmContent"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(p.ToolResponse, &r)
		var text string
		json.Unmarshal(r.LLM, &text) // a string for the shell tool; parts otherwise
		switch m := geminiExit.FindStringSubmatch(text); {
		case strings.HasPrefix(text, "Command was cancelled by user"):
			f.Interrupted, f.Output = true, text
		case r.Error != nil:
			f.Output = r.Error.Message
		case m != nil:
			f.Exit, _ = strconv.Atoi(m[1])
			f.Output = strings.TrimSpace(geminiMeta.ReplaceAllString(text, ""))
			f.Output = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(f.Output, "Output: "), "(empty)"))
		default:
			return Failure{}, false
		}
	case p.PiEvent == "tool_error": // pi, omp
		f.Output = strings.TrimSpace(p.Error)
		f.Shell = p.ToolName == "bash"
		if aborted.MatchString(lastLine(f.Output)) {
			f.Interrupted = true
		}
	default:
		return Failure{}, false
	}
	if m := exitLine.FindStringSubmatch(f.Output); m != nil {
		f.Exit, _ = strconv.Atoi(m[1])
		f.Output = f.Output[len(m[0]):]
	}
	if hook, reason, ok := refusedBy(provider, f.Output); ok {
		f.Refused, f.Hook, f.Output = true, hook, reason
		return f, true
	}
	if f.Shell && f.Exit == 1 && !f.Interrupted {
		f.Probe = foundNothing(f.Command, f.Output)
		f.Quiet = f.Probe != ""
	}
	return f, true
}

// callTarget is what a tool call's input acts on: its shell command, or
// else its file, pattern, address or query.
func callTarget(input map[string]any) (target string, shell bool) {
	if c, _ := input["command"].(string); c != "" {
		return c, true
	}
	for _, k := range []string{"file_path", "path", "filePath", "pattern", "url", "query"} {
		if s, _ := input[k].(string); s != "" {
			return s, false
		}
	}
	return "", false
}

// Call is the start or end of a tool call, as ToolCall reads it. ID is
// the agent's id for the call, "" when it sends none; Ms is how long it
// ran, on an end, when the agent says.
type Call struct {
	End               bool
	ID, Tool, Command string
	Ms                int64
}

// ToolCall reads a hook that starts or ends a tool call:
//
//	start   PreToolUse (Claude, Codex, OpenCode), BeforeTool (Gemini), tool_call (pi, omp)
//	end     PostToolUse, PostToolUseFailure, AfterTool, Cursor's postToolUse and
//	        postToolUseFailure, tool_error (pi, omp)
//
// Claude Code and Codex send an id for each call; the others do not. pi
// and omp report only a call that failed, and Cursor only the end, with
// how long it ran. ok is false for other payloads and a /side fork.
func ToolCall(payload []byte) (c Call, ok bool) {
	var p struct {
		Event     string `json:"hook_event_name"`
		PiEvent   string `json:"event"`
		ToolName  string `json:"tool_name"`
		ToolUseID string `json:"tool_use_id"`
		ToolInput struct {
			Command json.RawMessage `json:"command"`
		} `json:"tool_input"`
		DurationMs int64   `json:"duration_ms"`
		Duration   float64 `json:"duration"` // Cursor, in ms
	}
	if json.Unmarshal(payload, &p) != nil {
		return Call{}, false
	}
	if pp, _ := decode(payload); sideFork(pp) {
		return Call{}, false
	}
	switch cmp.Or(p.Event, p.PiEvent) {
	case "PreToolUse", "BeforeTool", "tool_call":
	case "PostToolUse", "PostToolUseFailure", "AfterTool", "postToolUse", "postToolUseFailure", "tool_error":
		c.End = true
	default:
		return Call{}, false
	}
	var argv []string
	if json.Unmarshal(p.ToolInput.Command, &c.Command) != nil && json.Unmarshal(p.ToolInput.Command, &argv) == nil {
		c.Command = strings.Join(argv, " ") // Codex sends argv
	}
	c.ID, c.Tool, c.Ms = p.ToolUseID, p.ToolName, cmp.Or(p.DurationMs, int64(p.Duration))
	return c, true
}

// lastLine is s's last non-empty line, trimmed.
func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:])
}

// PiEvent returns the event of a pi extension report, such as
// "session_shutdown", and "" for other payloads.
func PiEvent(payload []byte) string {
	p, err := decode(payload)
	if err != nil {
		return ""
	}
	return p.PiEvent
}

// PiSettled returns the agent_settled a pi session_shutdown carries: the
// same report as agent_settled, when it has a stop_reason. The extension
// sends its last run's result with its shutdown, because reports queued
// behind a slow hook do not outlive pi.
func PiSettled(payload []byte) ([]byte, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(payload, &m) != nil || string(m["event"]) != `"session_shutdown"` {
		return nil, false
	}
	var reason string
	if json.Unmarshal(m["stop_reason"], &reason) != nil || reason == "" {
		return nil, false
	}
	m["event"] = json.RawMessage(`"agent_settled"`)
	b, err := json.Marshal(m)
	return b, err == nil
}

// PiRuntime returns the runtime nonce of a pi extension report, "" for
// other payloads, and whether the report is a session_start, which every
// runtime sends first. A pi extension loaded again by /reload keeps the
// session id but not the nonce, so the old one's late reports can be told
// from the new one's.
func PiRuntime(payload []byte) (runtime string, start bool) {
	p, err := decode(payload)
	if err != nil || p.PiEvent == "" {
		return "", false
	}
	return p.Runtime, p.PiEvent == "session_start"
}

func promptEvent(p payload) bool {
	return p.Event == "UserPromptSubmit" || p.Event == "BeforeAgent" || p.PiEvent == "before_agent_start"
}

// LastMessage is the agent's final message of a finished turn: Stop's
// last_assistant_message, Codex notify's last-assistant-message, Gemini's
// prompt_response, or the message of pi's agent_settled (whole, up to
// 16000 runes).
func LastMessage(payload []byte) string {
	p, err := decode(payload)
	if err != nil {
		return ""
	}
	if p.PiEvent == "agent_settled" {
		return p.Message
	}
	return firstNonEmpty(p.LastMessage, p.LastMessageDash, p.PromptResponse)
}

// NeedsInteraction reports tools whose permission request is really a
// question for the user (AskUserQuestion) or a plan to approve
// (ExitPlanMode); no model may answer those for the user.
func NeedsInteraction(tool string) bool {
	return tool == "AskUserQuestion" || tool == "ExitPlanMode"
}
