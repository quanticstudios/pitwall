package flow

import (
	"cmp"
	"encoding/json"
	"path"
	"strings"

	managed "github.com/quanticstudios/pitwall/internal/session" // flow has a session type of its own
)

// Chat is the Feed of a managed session's snapshot, so the side panel
// shows a chat as it shows an agent pane: turns with their calls and
// reply, subagents, and the latest task list as the plan.
func Chat(s managed.Snapshot) Feed {
	f := Feed{Provider: s.Provider}
	at := map[string]int{} // turn id to its index in f.Turns
	for _, t := range s.Turns {
		at[t.ID] = len(f.Turns)
		turn := Turn{Prompt: cut(firstLine(t.RequestText), 200), Start: parseTime(t.StartedAt)}
		if t.CompletedAt != nil {
			turn.End = parseTime(*t.CompletedAt)
		}
		f.Turns = append(f.Turns, turn)
	}
	for _, it := range s.Content {
		i, ok := -1, false
		if it.TurnID != nil {
			i, ok = at[*it.TurnID]
		}
		switch {
		case it.Kind == managed.KindToolCall && it.Tool != nil:
			if it.Tool.Tasks != nil {
				f.Plan = make([]Step, 0, len(it.Tool.Tasks))
				for _, t := range it.Tool.Tasks {
					f.Plan = append(f.Plan, Step{Text: t.Subject, State: stepState(t.Status)})
				}
			}
			if sa, isSub := chatSubagent(it); isSub {
				f.Subagents = append(f.Subagents, sa)
				if ok {
					f.Turns[i].Subagents = append(f.Turns[i].Subagents, len(f.Subagents)-1)
				}
			}
			if ok {
				when := it.CreatedAt
				if when == "" {
					when = it.UpdatedAt
				}
				f.Turns[i].Calls = append(f.Turns[i].Calls, Call{Time: parseTime(when), Tool: it.Tool.ToolName, Arg: cut(ToolArg(*it.Tool), 120),
					Running: it.Tool.Status == "running", Failed: it.Tool.Status == "failed"})
			}
		case it.Kind == managed.KindAssistantText && ok:
			f.Turns[i].Reply = cut(it.Text, 600)
		case it.Kind == managed.KindUserPrompt && ok && f.Turns[i].Prompt == "":
			f.Turns[i].Prompt = cut(firstLine(it.Text), 200)
		}
	}
	if n := len(f.Turns); n > maxTurns {
		f.Turns = f.Turns[n-maxTurns:]
	}
	return f
}

func chatSubagent(it managed.Item) (Subagent, bool) {
	c := it.Tool
	switch c.ToolName {
	case "Task", "Agent", "invoke_subagent":
	default:
		return Subagent{}, false
	}
	var in struct {
		Description string `json:"description"`
		Role        string `json:"Role"`
		Type        string `json:"subagent_type"`
		TypeName    string `json:"TypeName"`
		Model       string `json:"model"`
		ModelCap    string `json:"Model"`
		Prompt      string `json:"prompt"`
		PromptCap   string `json:"Prompt"`
	}
	_ = json.Unmarshal(c.Input, &in)
	start := parseTime(cmp.Or(c.StartedAt, it.CreatedAt, it.UpdatedAt))
	mdl := strings.TrimSpace(cmp.Or(in.Model, in.ModelCap))
	if strings.EqualFold(mdl, "inherit") {
		mdl = ""
	}
	sa := Subagent{
		ID:     cmp.Or(c.CallID, it.ID),
		Name:   cut(firstLine(cmp.Or(in.Description, in.Role, c.ToolName)), 200),
		Type:   cmp.Or(in.Type, in.TypeName),
		Model:  mdl,
		Prompt: cut(cmp.Or(in.Prompt, in.PromptCap), 2000),
		Start:  start,
		Failed: c.Status == "failed",
		Latest: cut(cmp.Or(c.Output, c.Progress), 2000),
	}
	if c.Status != "running" {
		sa.End = parseTime(cmp.Or(c.EndedAt, it.UpdatedAt, it.CreatedAt))
		if sa.End.IsZero() {
			sa.End = start
		}
	}
	for _, sc := range c.SubagentCalls {
		sa.Calls = append(sa.Calls, Call{
			Time:    parseTime(cmp.Or(sc.StartedAt, sc.EndedAt)),
			Tool:    sc.ToolName,
			Arg:     cut(ToolArg(sc), 120),
			Running: sc.Status == "running",
			Failed:  sc.Status == "failed",
		})
	}
	return sa, true
}

// ToolPath is a chat's file tool call's file in full, "" for another
// call.
func ToolPath(t managed.ToolCall) string {
	if p := filePath(t.ToolName, t.Input); p != "" {
		return p
	}
	if len(t.Files) > 0 && t.Command == "" {
		return t.Files[0].Path
	}
	return ""
}

// ToolArg is a short label for a chat's tool call: its command's first
// line, else what Call.Arg shows for its input, else its first file's base
// name.
func ToolArg(t managed.ToolCall) string {
	if t.Command != "" {
		return firstLine(t.Command)
	}
	if a := arg(t.ToolName, t.Input); a != "" {
		return a
	}
	if len(t.Files) > 0 {
		return path.Base(strings.ReplaceAll(t.Files[0].Path, `\`, "/"))
	}
	return ""
}
