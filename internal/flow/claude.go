package flow

import (
	"encoding/json"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// claude reads a Claude Code transcript. Every entry has a type; most have
// a timestamp, and one without gets the zero time. User and assistant
// entries carry a message whose content is a
// string or a list of blocks. A subagent writes its own transcript under
// <transcript without .jsonl>/subagents/, with a meta.json naming the
// toolUseId of the Agent call that spawned it. A workflow's agents write
// theirs under subagents/workflows/<run id>/, each meta.json naming the
// Workflow call.
type claude struct {
	path    string
	child   bool                  // a subagent's file, whose entries are all sidechain
	metas   map[string]claudeMeta // by meta.json file name
	tasks   map[string]int        // a TaskCreate call's id to its plan index, until its result
	created int                   // TaskCreate calls since the Task tools took the plan
	msg     string                // the latest assistant message's id
	msgUse  Tokens                // and the usage already counted for it
}

type claudeMeta struct {
	ToolUseID   string `json:"toolUseId"`
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
}

type claudeEntry struct {
	Type             string `json:"type"`
	Subtype          string `json:"subtype"`
	Timestamp        string `json:"timestamp"`
	IsMeta           bool   `json:"isMeta"`
	IsSidechain      bool   `json:"isSidechain"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	APIError         bool   `json:"isApiErrorMessage"`
	Origin           *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message struct {
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		Usage      *claudeUsage    `json:"usage"`
	} `json:"message"`
	Attachment struct {
		Type   string          `json:"type"`
		Prompt json.RawMessage `json:"prompt"`
		Origin *struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	} `json:"attachment"`
	ToolUseResult   json.RawMessage `json:"toolUseResult"`
	CompactMetadata *struct {
		PostTokens  int64 `json:"postTokens"`
		PostTokens2 int64 `json:"post_tokens"`
	} `json:"compactMetadata"`
}

type claudeUsage struct {
	Input         int64 `json:"input_tokens"`
	Output        int64 `json:"output_tokens"`
	CacheRead     int64 `json:"cache_read_input_tokens"`
	CacheWrite    int64 `json:"cache_creation_input_tokens"`
	CacheCreation struct {
		Hour int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	Speed string `json:"speed"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

func (c *claude) line(b *builder, line []byte) {
	var e claudeEntry
	if json.Unmarshal(line, &e) != nil || e.IsSidechain && !c.child {
		return
	}
	ts := parseTime(e.Timestamp)
	switch e.Type {
	case "attachment":
		if text := e.queuedPrompt(); text != "" {
			b.prompt(ts, text)
		}
	case "user":
		c.user(b, e)
	case "assistant":
		c.usage(b, ts, e)
		var blocks []claudeBlock
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			return
		}
		for _, bl := range blocks {
			switch bl.Type {
			case "text":
				b.reply(ts, bl.Text)
			case "tool_use":
				b.call(ts, bl.ID, bl.Name, arg(bl.Name, bl.Input))
				c.toolUse(b, e, bl)
			}
		}
		b.active(ts)
		if (e.Message.StopReason == "end_turn" || e.Message.StopReason == "stop_sequence") && !b.pending() {
			b.end(ts, false)
		}
	case "system":
		switch e.Subtype {
		case "turn_duration":
			b.end(ts, false)
		case "compact_boundary":
			var post int64
			if m := e.CompactMetadata; m != nil {
				post = max(m.PostTokens, m.PostTokens2)
			}
			b.usage.Context = max(0, post)
		}
	}
}

// usage counts an assistant entry's tokens. Claude Code writes each
// content block of a reply as its own entry, every one with the reply's
// usage so far, so an entry of the same message counts only what it adds.
func (c *claude) usage(b *builder, ts time.Time, e claudeEntry) {
	u, m := e.Message.Usage, e.Message.Model
	if u == nil || m == "" || m == "<synthetic>" {
		return
	}
	if u.Speed == "fast" {
		m += " (fast)"
	}
	t := Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, CacheWrite1h: u.CacheCreation.Hour}
	if id := e.Message.ID; id != "" && id == c.msg {
		t, c.msgUse = t.minus(c.msgUse), t
	} else {
		c.msg, c.msgUse = id, t
	}
	b.use(ts, m, t, u.Input+u.CacheRead+u.CacheWrite, 0)
}

func (c *claude) user(b *builder, e claudeEntry) {
	ts := parseTime(e.Timestamp)
	var text string
	if json.Unmarshal(e.Message.Content, &text) != nil {
		var blocks []claudeBlock
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			return
		}
		for _, bl := range blocks {
			switch bl.Type {
			case "tool_result":
				b.result(bl.ToolUseID, bl.IsError)
				c.toolResult(b, e, bl)
				// A subagent's handback ends the subagent, not a turn.
				if c := b.callByID(bl.ToolUseID); c != nil && c.Tool == "SubagentHandback" && b.handback.IsZero() {
					b.handback = ts
				}
			case "text":
				if text == "" {
					text = bl.Text
				}
			}
		}
		if text == "" || slices.ContainsFunc(blocks, func(bl claudeBlock) bool { return bl.Type == "tool_result" }) {
			return
		}
	}
	trimmed := strings.TrimSpace(text)
	switch {
	case e.IsMeta || e.IsCompactSummary:
	case e.Origin != nil && e.Origin.Kind == "task-notification" || strings.HasPrefix(trimmed, "<task-notification>"):
		c.notification(b, ts, trimmed)
	case strings.HasPrefix(trimmed, "[Request interrupted by user"):
		b.end(ts, true)
	case strings.HasPrefix(trimmed, "<command-"), strings.HasPrefix(trimmed, "<local-command-"), strings.HasPrefix(trimmed, "<bash-"):
		// A slash command's echo or a ! shell command's, not a prompt.
	case e.Origin != nil && e.Origin.Kind != "human":
		// A message from another agent or the harness.
	default:
		b.prompt(ts, text)
	}
}

func (c *claude) toolUse(b *builder, e claudeEntry, bl claudeBlock) {
	ts := parseTime(e.Timestamp)
	switch bl.Name {
	case "SubagentHandback":
		// A subagent's last call: its report is the reply.
		var in struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(bl.Input, &in)
		b.reply(ts, in.Message)
	case "Agent", "Task":
		var in struct {
			Description string `json:"description"`
			Type        string `json:"subagent_type"`
			Model       string `json:"model"`
			Prompt      string `json:"prompt"`
		}
		_ = json.Unmarshal(bl.Input, &in)
		sa := b.spawn(ts, bl.ID, in.Description, in.Type, in.Prompt)
		sa.Model = cleanSubagentModel(in.Model)
	case "Workflow":
		// The run's own row; resolve adds its agents.
		var in struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(bl.Input, &in)
		b.spawn(ts, bl.ID, in.Name, "workflow", "")
	case "TodoWrite":
		var in struct {
			Todos []struct {
				Content string `json:"content"`
				Status  string `json:"status"`
			} `json:"todos"`
		}
		if json.Unmarshal(bl.Input, &in) != nil {
			return
		}
		var steps []Step
		for _, t := range in.Todos {
			steps = append(steps, Step{Text: t.Content, State: stepState(t.Status)})
		}
		b.setPlan(steps)
		c.tasks = nil // a TaskCreate result still to come names a task of the old plan
	case "TaskCreate":
		var in struct {
			Subject string `json:"subject"`
		}
		if json.Unmarshal(bl.Input, &in) != nil {
			return
		}
		// The Task tools own the plan from their first call after a TodoWrite.
		if b.planIDs == nil {
			b.plan, b.planIDs, c.created = []Step{}, []string{}, 0
		}
		// why: Claude Code numbers a task list from 1; the result names the
		// real id when it comes.
		c.created++
		b.plan = append(b.plan, Step{Text: in.Subject})
		b.planIDs = append(b.planIDs, strconv.Itoa(c.created))
		c.taskCalls()[bl.ID] = len(b.plan) - 1
	case "TaskUpdate":
		var in struct {
			ID      json.RawMessage `json:"taskId"`
			Status  string          `json:"status"`
			Subject string          `json:"subject"`
		}
		if json.Unmarshal(bl.Input, &in) != nil {
			return
		}
		i := slices.Index(b.planIDs, idString(in.ID))
		if i < 0 || i >= len(b.plan) {
			return
		}
		switch {
		case in.Status == "deleted":
			b.plan, b.planIDs = slices.Delete(b.plan, i, i+1), slices.Delete(b.planIDs, i, i+1)
			return
		case in.Status != "":
			b.plan[i].State = stepState(in.Status)
		}
		if in.Subject != "" {
			b.plan[i].Text = in.Subject
		}
	}
}

func (c *claude) taskCalls() map[string]int {
	if c.tasks == nil {
		c.tasks = map[string]int{}
	}
	return c.tasks
}

func (c *claude) toolResult(b *builder, e claudeEntry, bl claudeBlock) {
	ts := parseTime(e.Timestamp)
	if i, ok := c.tasks[bl.ToolUseID]; ok {
		delete(c.tasks, bl.ToolUseID)
		var r struct {
			Task struct {
				ID json.RawMessage `json:"id"`
			} `json:"task"`
		}
		if json.Unmarshal(e.ToolUseResult, &r) == nil && idString(r.Task.ID) != "" && i < len(b.planIDs) {
			b.planIDs[i] = idString(r.Task.ID)
		}
		return
	}
	s := b.subBy(bl.ToolUseID)
	if s == nil {
		return
	}
	var r struct {
		AgentID      string        `json:"agentId"`
		Status       string        `json:"status"`
		Content      []claudeBlock `json:"content"`
		TaskID       string        `json:"taskId"`
		WorkflowName string        `json:"workflowName"`
	}
	_ = json.Unmarshal(e.ToolUseResult, &r)
	if s.Type == "workflow" && r.TaskID != "" {
		s.key = r.TaskID // its task notification names the task, not the call
		if r.WorkflowName != "" {
			s.Name = cut(firstLine(r.WorkflowName), 200)
		}
	}
	if r.AgentID != "" {
		s.key = r.AgentID
		s.file = filepath.Join(strings.TrimSuffix(c.path, ".jsonl"), "subagents", "agent-"+r.AgentID+".jsonl")
	}
	// An async agent's result only says it launched; it ends later.
	if r.Status == "async_launched" && !bl.IsError {
		return
	}
	s.End, s.Failed, s.final = ts, bl.IsError, true
	text := blocksText(r.Content)
	if text == "" {
		var blocks []claudeBlock
		if json.Unmarshal(bl.Content, &blocks) == nil {
			text = blocksText(blocks)
		} else {
			_ = json.Unmarshal(bl.Content, &text)
		}
	}
	s.Latest = cut(text, 2000)
}

var notifyTag = regexp.MustCompile(`(?s)<(tool-use-id|task-id|status|result)>(.*?)</(?:tool-use-id|task-id|status|result)>`)

// notification ends the background subagent a task notification is about.
func (c *claude) notification(b *builder, ts time.Time, text string) {
	tags := map[string]string{}
	for _, m := range notifyTag.FindAllStringSubmatch(text, -1) {
		if _, ok := tags[m[1]]; !ok {
			tags[m[1]] = m[2]
		}
	}
	s := b.subBy(strings.TrimSpace(tags["tool-use-id"]))
	if s == nil {
		s = b.subBy(strings.TrimSpace(tags["task-id"]))
	}
	status := strings.TrimSpace(tags["status"])
	if s == nil || s.final || status == "" {
		return
	}
	s.End, s.Failed, s.final = ts, status == "failed", true
	if r := strings.TrimSpace(tags["result"]); r != "" {
		s.Latest = cut(r, 2000)
	} else if s.kid != nil {
		s.Latest = s.kid.b.last
	}
}

// resolve finds a running foreground subagent's file by the toolUseId in
// its meta.json; the Agent call's result, which names it too, comes only
// when it is done. It adds a workflow's agents as they start.
func (c *claude) resolve(b *builder) {
	dir := filepath.Join(strings.TrimSuffix(c.path, ".jsonl"), "subagents")
	names, _ := filepath.Glob(filepath.Join(dir, "agent-*.meta.json"))
	for _, name := range names {
		m, ok := c.meta(name)
		if !ok {
			continue
		}
		s := b.subBy(m.ToolUseID)
		if s == nil || s.file != "" {
			continue
		}
		id := agentID(name)
		s.key, s.file = id, filepath.Join(dir, "agent-"+id+".jsonl")
		if s.Type == "" {
			s.Type = m.AgentType
		}
	}
	names, _ = filepath.Glob(filepath.Join(dir, "workflows", "*", "agent-*.meta.json"))
	for _, name := range names {
		m, ok := c.meta(name)
		id := agentID(name)
		if !ok || b.subBy(id) != nil {
			continue
		}
		if w := b.subBy(m.ToolUseID); w != nil && w.Type == "workflow" {
			s := b.spawnIn(w, id, m.Description, m.AgentType)
			s.file = filepath.Join(filepath.Dir(name), "agent-"+id+".jsonl")
		}
	}
}

// meta reads and keeps the meta.json at name.
func (c *claude) meta(name string) (claudeMeta, bool) {
	if m, ok := c.metas[name]; ok {
		return m, true
	}
	var m claudeMeta
	f, _, err := openRegular(name)
	if err != nil {
		return m, false
	}
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	f.Close()
	if err != nil || json.Unmarshal(data, &m) != nil {
		return m, false
	}
	if c.metas == nil {
		c.metas = map[string]claudeMeta{}
	}
	c.metas[name] = m
	return m, true
}

// agentID is the agent id in a meta.json's file name.
func agentID(name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(filepath.Base(name), "agent-"), ".meta.json")
}

func blocksText(blocks []claudeBlock) string {
	var parts []string
	for _, bl := range blocks {
		if bl.Type == "text" && bl.Text != "" {
			parts = append(parts, bl.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// idString is a JSON string or number as a string.
func idString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func (e claudeEntry) queuedPrompt() string {
	a := e.Attachment
	if a.Type != "queued_command" || a.Origin != nil && a.Origin.Kind != "human" {
		return ""
	}
	if text := claudeResult(a.Prompt); strings.TrimSpace(text) != "" {
		return text
	}
	return imageBlockMarkers(a.Prompt)
}

func imageBlockMarkers(raw json.RawMessage) string {
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, bl := range blocks {
		if bl.Type == "image" {
			parts = append(parts, "[Image #"+strconv.Itoa(len(parts)+1)+"]")
		}
	}
	return strings.Join(parts, " ")
}
