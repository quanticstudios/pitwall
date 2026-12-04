package claude

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/session"
)

// Transcript turns the lines of Claude Code's own transcript file into chat
// events, for a chat that mirrors a Claude Code TUI running in a pane. The
// assistant and tool lines have stream-json's shapes, so the stream reads
// them; Transcript adds what only stream-json's result and control lines
// say there: where turns start and end, and what Claude asks.
type Transcript struct {
	s     *stream
	turn  string // the running turn's id, its prompt line's uuid; "" while idle
	model string
	last  string // the latest tool call's id
	asked string // the open request's id, "" for none
	bare  bool   // the open request came with no tool call to show
	// cmd is a /model, /effort or /recap command waiting for its output,
	// which turns the two into one divider, or a chip and a recap card;
	// cmdID is its line's uuid.
	cmd, cmdID string
	compacted  bool              // a compaction since the last prompt: its /compact needs no chip
	promptID   string            // the last prompt line's promptId
	used       map[string]msgUse // the running turn's API messages' usage, by message id
	usedOrder  []string
	total      map[string]flow.Tokens // the ended turns' tokens, by model
	info       statusInfo             // what the lines so far said, for /status
	// synthed is a /usage, /cost or /status whose output the transcript
	// wrote itself: what Claude Code writes after it, its dialog's
	// "dismissed" say, shows nothing.
	synthed bool
	// Limit is Claude's plan limit as last reported, for /usage; nil or
	// false for none.
	Limit func() (flow.Limit, bool)
}

// msgUse is one API message's usage, which each of its lines repeats.
type msgUse struct {
	model string
	t     flow.Tokens
}

func NewTranscript() *Transcript {
	return &Transcript{s: newStream(""), used: map[string]msgUse{}, total: map[string]flow.Tokens{}}
}

// transcriptLine is the fields of a transcript line Transcript reads on
// top of the stream's.
type transcriptLine struct {
	Type             string `json:"type"`
	Subtype          string `json:"subtype"`
	UUID             string `json:"uuid"`
	Timestamp        string `json:"timestamp"`
	IsMeta           bool   `json:"isMeta"`
	IsSidechain      bool   `json:"isSidechain"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	PromptID         string `json:"promptId"`
	Origin           *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	// queue-operation: what Claude Code queued, such as a task notification;
	// a system line: its note
	Operation string          `json:"operation"`
	Content   json.RawMessage `json:"content"`
	Message   struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Version        string `json:"version"`
	SessionID      string `json:"sessionId"`
	Cwd            string `json:"cwd"`
	GitBranch      string `json:"gitBranch"`
	PermissionMode string `json:"permissionMode"`

	IsAPIError bool  `json:"isApiErrorMessage"`
	ThinkingMS int64 `json:"thinkingDurationMs"`

	// system lines: local_command, compact_boundary, informational,
	// api_error, stop_hook_summary
	Level         string          `json:"level"`
	Error         json.RawMessage `json:"error"`
	RetryInMS     float64         `json:"retryInMs"`
	RetryAttempt  int             `json:"retryAttempt"`
	MaxRetries    int             `json:"maxRetries"`
	HookErrors    []string        `json:"hookErrors"`
	PreventedStop bool            `json:"preventedContinuation"`
	StopReason    string          `json:"stopReason"`
	Attachment    *struct {
		Type     string          `json:"type"`
		Prompt   json.RawMessage `json:"prompt"`
		HookName string          `json:"hookName"`
		Content  json.RawMessage `json:"content"`
		Message  string          `json:"message"`
		Stderr   string          `json:"stderr"`
		ExitCode *int            `json:"exitCode"`
		Blocking *struct {
			Error string `json:"blockingError"`
		} `json:"blockingError"`
		Origin *struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	} `json:"attachment"`
}

// Line is one transcript line's events, stamped with the line's time.
func (t *Transcript) Line(b []byte) []session.Event {
	var l transcriptLine
	if json.Unmarshal(b, &l) != nil || l.IsSidechain {
		return nil
	}
	cmd := t.cmd
	t.note(l)
	var out []session.Event
	switch l.Type {
	case "user":
		if text, atts, ok := promptText(l); ok {
			// why: a message naming two skills writes a line per skill, all with the message's promptId.
			if l.PromptID != "" && l.PromptID == t.promptID && strings.HasPrefix(text, "/") {
				break
			}
			t.promptID = l.PromptID
			out = t.prompt(l, text, atts)
			break
		}
		if text, ok := userText(l); ok {
			out = t.harness(l, text)
			break
		}
		out = t.s.line(b)
	case "assistant":
		// why: Claude Code writes this placeholder as the last reply when it resumes a session; Claude said nothing, and a turn the session's end cut off (the machine shut down mid-call) is over.
		if l.Message.Model == "<synthetic>" && strings.TrimSpace(blocksText(l.Message.Content)) == "No response requested." {
			return t.End(string(session.TurnInterrupted))
		}
		if l.IsAPIError {
			out = []session.Event{{Type: session.EventContent, ItemID: l.UUID, Kind: session.KindSystem, Phase: session.PhaseError,
				Text: apiError(blocksText(l.Message.Content), time.Now())}}
			break
		}
		if m := l.Message.Model; m != "" && m != "<synthetic>" && m != t.model {
			t.model = m
			out = append(out, session.Event{Type: session.EventSettings, Model: m})
		}
		t.use(l)
		out = append(out, t.s.line(b)...)
	case "system":
		out = t.system(l)
	case "attachment":
		out = t.attachment(l)
	case "queue-operation":
		var text string
		if l.Operation != "enqueue" || json.Unmarshal(l.Content, &text) != nil || !strings.Contains(text, "<task-notification>") {
			return nil
		}
		out = t.s.notice(text) // a background shell ended
	default:
		return nil // summaries, snapshots, queue operations: nothing a chat shows
	}
	if l.Type == "user" || l.Type == "assistant" {
		t.synthed = false
	}
	// A command whose output did not follow it shows as itself; attachment
	// and system lines may come between the two.
	if cmd != "" && t.cmd == cmd && (l.Type == "user" || l.Type == "assistant") {
		t.cmd = ""
		out = append([]session.Event{t.command(t.cmdID, cmd)}, out...)
	}
	at := stamp(l.Timestamp)
	for i := 0; i < len(out); i++ {
		e := out[i]
		if e.Type == session.EventContent && e.Tool != nil && e.Tool.Status == "running" {
			t.last = e.ItemID
		}
		out[i].CreatedAt = at
		// A thinking row times the thinking: it starts that long before
		// the line that ends it.
		if e.Kind == session.KindReasoningText && l.ThinkingMS > 0 {
			start := e
			start.Text, start.CreatedAt = "", stampAt(l.Timestamp, -time.Duration(l.ThinkingMS)*time.Millisecond)
			out = slices.Insert(out, i, start)
			i++
		}
	}
	return out
}

// system is a system line: a turn's end, a local command, a compaction,
// a notice, an API error Claude Code retries, a Stop hook's verdict, a
// recap.
func (t *Transcript) system(l transcriptLine) []session.Event {
	switch l.Subtype {
	case "turn_duration":
		return t.End(session.TurnCompleted) // Claude Code's mark at the end of each turn
	case "local_command":
		return t.harness(l, str(l.Content))
	case "compact_boundary":
		t.s.compact, t.compacted = cmp.Or(l.UUID, "compact:"+l.Timestamp), true
		return []session.Event{{Type: session.EventContent, ItemID: t.s.compact, Kind: session.KindSystem, Phase: session.PhaseCompact, Text: "Conversation compacted"}}
	case "informational":
		return informational(l.UUID, str(l.Content), l.Level)
	case "api_error":
		return []session.Event{{Type: session.EventContent, ItemID: l.UUID, Kind: session.KindSystem, Phase: session.PhaseWarning,
			Text: retryLine(nil, errText(l.Error), int64(l.RetryInMS), l.RetryAttempt, l.MaxRetries)}}
	case "away_summary":
		return recap(cmp.Or(l.UUID, "recap:"+l.Timestamp), str(l.Content))
	case "stop_hook_summary":
		switch {
		case l.PreventedStop:
			return []session.Event{{Type: session.EventContent, ItemID: l.UUID, Kind: session.KindSystem, Phase: session.PhaseHook,
				Text: strings.TrimSuffix("Stop hook kept Claude going: "+l.StopReason, ": ")}}
		case len(l.HookErrors) > 0:
			return []session.Event{{Type: session.EventContent, ItemID: l.UUID, Kind: session.KindSystem, Phase: session.PhaseHook,
				Text: "Stop hook failed: " + l.HookErrors[0]}}
		}
	}
	return nil
}

// attachment is an attachment line: a notification or a message of the
// user's that Claude Code queued mid-turn, a hook's message, or a hook
// that blocked or failed. The rest (reminders, file and tool listings)
// speak to the model.
func (t *Transcript) attachment(l transcriptLine) []session.Event {
	a := l.Attachment
	if a == nil {
		return nil
	}
	switch a.Type {
	case "queued_command":
		text, atts, _, ok := promptContent(a.Prompt)
		switch {
		case !ok:
		case strings.Contains(text, "<task-notification>"):
			return t.notified(l, harness(text), text)
		case a.Origin != nil && a.Origin.Kind == "human" && (strings.TrimSpace(text) != "" || len(atts) > 0):
			// A message the user sent mid-turn, which the running turn took.
			return []session.Event{{Type: session.EventContent, ItemID: l.UUID, Kind: session.KindUserPrompt, Text: text, Attachments: atts}}
		}
	case "hook_system_message": // a hook's systemMessage, which stream-json gives as an informational line
		text := str(a.Content)
		if a.HookName != "" && text != "" {
			text = a.HookName + " says: " + text
		}
		return informational(l.UUID, text, "notice")
	case "hook_blocking_error", "hook_non_blocking_error", "hook_stopped_continuation", "hook_error_during_execution":
		msg := cmp.Or(a.Message, a.Stderr)
		if a.Blocking != nil {
			msg = cmp.Or(a.Blocking.Error, msg)
		}
		code := a.ExitCode
		if a.Type == "hook_blocking_error" {
			code = new(int)
			*code = 2
		}
		return []session.Event{{Type: session.EventContent, ItemID: l.UUID, Kind: session.KindSystem, Phase: session.PhaseHook,
			Text: hookLine(a.HookName, code, msg)}}
	}
	return nil
}

// harness is a user line, or a local command's system line, that the
// user did not type: a command and its output, a notification, a
// compaction's summary, a hook's feedback. Reminders and caveats show
// nothing.
func (t *Transcript) harness(l transcriptLine, text string) []session.Event {
	n := harness(text)
	if n.notified != "" || n.event != "" {
		return t.notified(l, n, text)
	}
	item := func(phase, text string) session.Event {
		return session.Event{Type: session.EventContent, ItemID: l.UUID, Kind: session.KindSystem, Phase: phase, Text: text}
	}
	switch n.phase {
	case session.PhaseCommand:
		switch {
		case strings.HasPrefix(n.text, "/model") || strings.HasPrefix(n.text, "/effort") || n.text == "/recap":
			t.cmd, t.cmdID = n.text, l.UUID
			return nil
		case strings.HasPrefix(n.text, "/compact") && t.compacted:
			return nil
		}
		out := []session.Event{t.command(l.UUID, n.text)}
		t.synthed = false
		at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
		if err != nil {
			at = time.Now()
		}
		if text := t.local(n.text, at); text != "" {
			t.synthed = true
			out = append(out, item(session.PhaseOutput, text))
			out[1].ItemID += ":out"
		}
		return out
	case session.PhaseOutput:
		if t.synthed {
			t.synthed = false
			return nil
		}
		cmd := t.cmd
		t.cmd = ""
		if s, ok := settingNote(n.text); ok && cmd != "" {
			return []session.Event{item(session.PhaseSetting, s)}
		}
		if cmd == "/recap" && n.text != "" {
			return append([]session.Event{t.command(t.cmdID, cmd)}, recap(l.UUID, n.text)...)
		}
		var out []session.Event
		if cmd != "" {
			out = append(out, t.command(t.cmdID, cmd))
		}
		if n.text == "" || compacted(n.text) {
			return out
		}
		return append(out, item(session.PhaseOutput, n.text))
	case session.PhaseCompact:
		if c := t.s.compact; c != "" {
			t.s.compact = ""
			return []session.Event{{Type: session.EventContent, ItemID: c, Kind: session.KindSystem, Text: "\n\n" + n.text}}
		}
		return []session.Event{item(session.PhaseCompact, "Conversation compacted\n\n"+n.text)}
	case session.PhaseHook:
		return []session.Event{item(session.PhaseHook, n.text)}
	}
	return nil
}

// command is a slash or ! command's chip item.
func (t *Transcript) command(id, text string) session.Event {
	return session.Event{Type: session.EventContent, ItemID: cmp.Or(id, "cmd:"+text), Kind: session.KindSystem, Phase: session.PhaseCommand, Text: text}
}

// notified is a <task-notification>: a background shell's or a Monitor's
// call takes its state or an event, a background subagent's card ends. One that reaches an idle
// Claude starts a turn of its own, which Claude Code runs without a
// prompt.
func (t *Transcript) notified(l transcriptLine, n note, text string) []session.Event {
	out := t.s.notice(text)
	out = append(out, t.s.monitorEvent(n.task, n.event)...)
	out = append(out, t.s.taskDone(n.notified, n.status, n.summary, n.result, n.result != "")...)
	if l.Origin != nil && l.Origin.Kind == "task-notification" {
		out = append(t.End(session.TurnCompleted), out...)
		clear(t.s.blocks)
		clear(t.s.tools)
		t.turn = cmp.Or(l.UUID, "notified:"+l.Timestamp)
		out = append(out, session.Event{Type: session.EventTurnStarted, TurnID: t.turn})
	}
	return out
}

// prompt is a prompt line: the end of the running turn, then the prompt and
// the turn it starts. An interrupt's marker ends the turn alone.
func (t *Transcript) prompt(l transcriptLine, text string, atts []session.Attachment) []session.Event {
	if strings.HasPrefix(strings.TrimSpace(text), "[Request interrupted by user") {
		return t.End(session.TurnInterrupted)
	}
	out := t.End(session.TurnCompleted)
	clear(t.s.blocks)
	clear(t.s.tools)
	t.compacted = false
	t.turn = cmp.Or(l.UUID, "prompt:"+l.Timestamp)
	return append(out,
		session.Event{Type: session.EventContent, ItemID: t.turn, Kind: session.KindUserPrompt, Text: text, Attachments: atts},
		session.Event{Type: session.EventTurnStarted, TurnID: t.turn})
}

// promptContent reads a prompt's text and base64 image blocks from raw,
// which is either a JSON string or an array of content blocks.
func promptContent(raw json.RawMessage) (text string, atts []session.Attachment, toolResult, ok bool) {
	if json.Unmarshal(raw, &text) == nil {
		return text, nil, false, true
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return "", nil, false, false
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			return "", nil, true, true
		case "text":
			parts = append(parts, b.Text)
		case "image":
			if s := b.Source; s != nil && s.Type == "base64" && s.Data != "" {
				n := strconv.Itoa(len(atts) + 1)
				atts = append(atts, session.Attachment{ID: "image-" + n, Kind: "image", MimeType: s.MediaType,
					Name: "image-" + n + "." + strings.TrimPrefix(s.MediaType, "image/"), SizeBytes: int64(len(s.Data) / 4 * 3), Data: s.Data})
			}
		}
	}
	return strings.Join(parts, "\n"), atts, false, true
}

// promptText is the text and pictures of a user line that is something the
// user said, false for a tool's result, a slash command's echo, a !
// command's output, a harness note or a compaction summary, as flow reads
// them. Each picture is an image attachment, numbered as the prompt's
// [Image #N] tokens count them, as a chat tab's are.
func promptText(l transcriptLine) (string, []session.Attachment, bool) {
	if l.IsMeta || l.IsCompactSummary || l.Origin != nil && l.Origin.Kind != "human" {
		return "", nil, false
	}
	human := l.Origin != nil && l.Origin.Kind == "human"
	text, atts, toolResult, ok := promptContent(l.Message.Content)
	if !ok || toolResult {
		return "", nil, false
	}
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, "<") && !strings.HasPrefix(t, "<pasted_content") {
		// Claude Code marks a skill's or custom command's line as the
		// human's; a built-in's, such as /model, comes unmarked and draws as
		// a command chip or a divider.
		if !human {
			return "", nil, false
		}
		if cmd, ok := slashPrompt(t); ok {
			if localCommand(cmd) {
				return "", nil, false // a built-in that runs no turn: its chip or divider
			}
			return cmd, nil, true
		}
	}
	return text, atts, t != "" || len(atts) > 0
}

// slashPrompt is a skill's or custom command's line as the user typed it,
// "/name args": Claude Code writes those with a <command-message> and runs
// a turn for them.
func slashPrompt(t string) (string, bool) {
	tag := func(name string) string {
		_, rest, ok := strings.Cut(t, "<"+name+">")
		in, _, closed := strings.Cut(rest, "</"+name+">")
		if !ok || !closed {
			return ""
		}
		return strings.TrimSpace(in)
	}
	cmd := tag("command-name")
	if !strings.HasPrefix(cmd, "/") || !strings.Contains(t, "<command-message>") {
		return "", false
	}
	if args := tag("command-args"); args != "" {
		cmd += " " + args
	}
	return cmd, true
}

// userText is a user line's text when it holds no tool result: a string,
// or text blocks one per line.
func userText(l transcriptLine) (string, bool) {
	var text string
	if json.Unmarshal(l.Message.Content, &text) == nil {
		return text, true
	}
	var blocks []block
	if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return "", false
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return "", false
		}
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n"), len(parts) > 0
}

// blocksText is a message content's text: a string, or its text blocks.
func blocksText(c json.RawMessage) string {
	var text string
	if json.Unmarshal(c, &text) == nil {
		return text
	}
	return resultText(c)
}

// use counts an assistant line's API message once toward the turn's
// usage: each of its lines repeats the message's usage.
func (t *Transcript) use(l transcriptLine) {
	u, id := l.Message.Usage, l.Message.ID
	if u == nil || id == "" || t.turn == "" {
		return
	}
	if _, ok := t.used[id]; !ok {
		t.usedOrder = append(t.usedOrder, id)
	}
	t.used[id] = msgUse{l.Message.Model, flow.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheCreation}}
}

// usage is the ending turn's usage, as the result line reports it in
// stream-json: its tokens and cost by model. The pane chat adds the
// context. ok is false when the turn made no call.
func (t *Transcript) usage() (session.Event, bool) {
	if len(t.usedOrder) == 0 {
		return session.Event{}, false
	}
	by := map[string]flow.Tokens{}
	for _, id := range t.usedOrder {
		m := t.used[id]
		k := by[m.model]
		k.Input, k.Output, k.CacheRead, k.CacheWrite = k.Input+m.t.Input, k.Output+m.t.Output, k.CacheRead+m.t.CacheRead, k.CacheWrite+m.t.CacheWrite
		by[m.model] = k
	}
	for name, k := range by {
		t.total[name] = addTokens(t.total[name], k)
	}
	clear(t.used)
	t.usedOrder = t.usedOrder[:0]
	turn := t.turn
	e := session.Event{Type: session.EventUsage, CachedInputTokens: new(int64)}
	r := &session.UsageReport{ID: "turn:" + turn, ScopeID: "SESSION", Provider: "claude", TurnID: &turn, Models: []session.ModelUsage{}}
	var total float64
	priced := true
	for _, name := range slices.Sorted(maps.Keys(by)) {
		k := by[name]
		e.InputTokens += k.Input
		e.OutputTokens += k.Output
		*e.CachedInputTokens += k.CacheRead
		mu := session.ModelUsage{Model: &name, InputTokens: k.Input, OutputTokens: k.Output, CachedInputTokens: &k.CacheRead, CacheCreationInputTokens: &k.CacheWrite}
		if c, ok := (flow.Usage{Models: map[string]flow.Tokens{name: k}}).Cost(); ok {
			mu.EstimatedCostUSD = &c
			total += c
		} else {
			priced = false
		}
		r.Models = append(r.Models, mu)
	}
	if priced {
		r.EstimatedCostUSD = &total
	}
	e.Report = r
	return e, true
}

// apiError is the text of Claude Code's synthetic API error message: a
// usage limit's "…|<unix time>" says when it resets.
func apiError(text string, now time.Time) string {
	text = strings.TrimSpace(text)
	if msg, at, ok := strings.Cut(text, "|"); ok {
		if sec, err := strconv.ParseInt(strings.TrimSpace(at), 10, 64); err == nil {
			when := time.Unix(sec, 0).Local()
			format := "15:04"
			if when.Sub(now) > 20*time.Hour {
				format = "Mon 15:04"
			}
			return strings.TrimSpace(msg) + " · resets " + when.Format(format)
		}
	}
	return text
}

// Subagents are the session's subagent calls by tool call id, and
// whether each still runs.
func (t *Transcript) Subagents() map[string]bool {
	out := map[string]bool{}
	for id, c := range t.s.agents {
		out[id] = c.Status == "running"
	}
	return out
}

// Subagent is one line of the transcript of the subagent that tool call
// call runs: its calls go on that call's card, as stream-json's lines with
// a parent_tool_use_id do.
func (t *Transcript) Subagent(call string, b []byte) []session.Event {
	var l line
	var tl transcriptLine
	if json.Unmarshal(b, &l) != nil || json.Unmarshal(b, &tl) != nil {
		return nil
	}
	l.ParentToolUseID = call
	var out []session.Event
	switch l.Type {
	case "assistant":
		out = t.s.assistant(l)
	case "user":
		out = t.s.user(l)
	}
	for i := range out {
		out[i].CreatedAt = stamp(tl.Timestamp)
	}
	return out
}

// Running reports whether a turn runs.
func (t *Transcript) Running() bool { return t.turn != "" }

// End completes the running turn as state, a session turn state; nothing
// while idle. It withdraws an open request first.
func (t *Transcript) End(state string) []session.Event {
	out := t.Resolve()
	if t.turn == "" {
		return out
	}
	out = append(out, session.Event{Type: session.EventTurnCompleted, TurnID: t.turn, State: state})
	if u, ok := t.usage(); ok {
		out = append(out, u)
	}
	t.turn = ""
	return out
}

// Ask opens request id: Claude Code waits on a permission prompt, a plan
// or a question for its latest tool call that has not finished. Without
// such a call it opens a permission request that says only detail.
func (t *Transcript) Ask(id, detail string) []session.Event {
	call, ok := t.s.tools[t.last]
	ok = ok && call.Status == "running"
	// why: the hook can come before Claude Code writes the call it asks about; once the call is read, the request takes it.
	if id == t.asked && (!t.bare || !ok) {
		return nil
	}
	out := t.Resolve()
	t.asked, t.bare = id, !ok
	if !ok {
		return append(out, bareRequest(id, detail))
	}
	var l line
	l.RequestID, l.Request.Subtype, l.Request.ToolName, l.Request.Input = id, "can_use_tool", call.ToolName, call.Input
	return append(out, t.s.canUseTool(l)...)
}

// bareRequest is a request whose call Claude Code has not written yet,
// as Write's often is: what its hook said, "Tool\ntarget", read as the
// call it names so the card says what it runs or touches.
func bareRequest(id, detail string) session.Event {
	e := session.Event{Type: session.EventRequestOpened, RequestID: id, RequestType: session.RequestUnknown, Detail: detail}
	tool, target, cut := strings.Cut(detail, "\n")
	if !cut || tool == "" || strings.ContainsAny(tool, " :") {
		return e
	}
	r := &session.ToolRequest{ToolName: tool}
	e.RequestType = requestType(tool)
	switch e.RequestType {
	case session.RequestCommand:
		r.Command = target
	case session.RequestFileChange, session.RequestFileRead:
		r.FilePath = target
	}
	e.Request, e.Detail = r, tool+": "+target
	return e
}

// Asked is the open request's id, "" for none.
func (t *Transcript) Asked() string { return t.asked }

// Resolve withdraws the open request, if any.
func (t *Transcript) Resolve() []session.Event {
	if t.asked == "" {
		return nil
	}
	id := t.asked
	t.asked = ""
	if out := t.s.withdraw(id); out != nil {
		return out
	}
	return []session.Event{{Type: session.EventRequestResolved, RequestID: id}}
}

// stamp is a transcript timestamp as session.Stamp writes it, now when
// it has none.
func stamp(ts string) string { return stampAt(ts, 0) }

// stampAt is ts moved by d, as stamp writes it.
func stampAt(ts string, d time.Duration) string {
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		at = time.Now()
	}
	return session.Stamp(at.Add(d))
}

// str is a JSON string's value, "" for anything else.
func str(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// Mark is what a transcript line is to a reader paging through it.
type Mark uint8

const (
	MarkNone    Mark = iota // a line no chat shows
	MarkItem                // a line a chat shows as an item or part of one
	MarkPrompt              // a prompt line, where a turn starts
	MarkCompact             // a compaction's boundary
)

// MarkOf is line b's Mark.
func MarkOf(b []byte) Mark {
	var l transcriptLine
	if json.Unmarshal(b, &l) != nil || l.IsSidechain || l.IsCompactSummary {
		return MarkNone
	}
	switch l.Type {
	case "user":
		if text, _, ok := promptText(l); ok && !strings.HasPrefix(strings.TrimSpace(text), "[Request interrupted by user") {
			return MarkPrompt
		}
		return MarkItem
	case "assistant":
		return MarkItem
	case "attachment":
		if l.Attachment != nil && l.Attachment.Type == "queued_command" && l.Attachment.Origin != nil && l.Attachment.Origin.Kind == "human" {
			return MarkItem
		}
	case "system":
		if l.Subtype == "compact_boundary" {
			return MarkCompact
		}
	}
	return MarkNone
}
