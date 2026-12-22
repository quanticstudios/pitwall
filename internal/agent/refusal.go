package agent

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Refusal is a tool call that a hook refused. No hook event reports one:
// it comes from the agent's session file.
type Refusal struct {
	ID                         string    // the agent's id for the call
	At                         time.Time // zero when the line has no time
	Hook                       string    // the file name of the hook's program, "" when the agent does not say
	Tool, Command, Reason, Cwd string
}

// maxOpenCalls is how many of the latest calls Refusals remembers, more
// than an agent makes at once.
const maxOpenCalls = 128

// Refusals finds the refused calls in a session file, fed a line at a
// time. A refusal's line names only the call's id, so it keeps the latest
// calls between lines.
type Refusals struct {
	calls []madeCall
}

type madeCall struct{ id, tool, command string }

func (r *Refusals) made(id, tool, command string) {
	if len(r.calls) >= maxOpenCalls {
		r.calls = append(r.calls[:0], r.calls[1:]...)
	}
	r.calls = append(r.calls, madeCall{id, tool, command})
}

func (r *Refusals) call(id string) madeCall {
	for i := len(r.calls) - 1; i >= 0; i-- {
		if r.calls[i].id == id {
			return r.calls[i]
		}
	}
	return madeCall{}
}

// ReadsRefusals reports whether provider's session file says which calls
// a hook refused.
func ReadsRefusals(provider model.Provider) bool {
	return provider == model.ProviderClaude || provider == model.ProviderCodex || provider == model.ProviderGemini
}

// Line is the refusals that line of provider's session file records. The
// same refusal can come more than once, as Gemini writes a message again
// when it changes; ID tells.
func (r *Refusals) Line(provider model.Provider, line []byte) []Refusal {
	switch provider {
	case model.ProviderClaude:
		return r.claude(line)
	case model.ProviderCodex:
		return r.codex(line)
	case model.ProviderGemini:
		return geminiRefusals(line)
	}
	return nil
}

var (
	// claudeRefusal is a refused call's result: the hook's command in
	// brackets when Claude Code names it, then the reason.
	claudeRefusal = regexp.MustCompile(`(?s)^PreToolUse:(\S+) hook error: ?(?:\[(.*?)\]: )?(.*)$`)
	// numberedHook is what Claude Code calls a hook it does not name.
	numberedHook = regexp.MustCompile(`^\w+ hook \d+$`)
	codexRefusal = regexp.MustCompile(`(?s)^(?:Script error:\n)?(?:Command|Tool call) blocked by PreToolUse hook: (.*)$`)
	// geminiRefusal starts the error of a call a BeforeTool hook blocked.
	geminiRefusal = "Tool execution blocked: "
)

func (r *Refusals) claude(line []byte) []Refusal {
	call, refused := bytes.Contains(line, []byte(`"tool_use"`)), bytes.Contains(line, []byte(` hook error:`))
	if !call && !refused {
		return nil
	}
	var l struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Cwd       string `json:"cwd"`
		Denial    string `json:"toolDenialKind"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	var blocks []struct {
		Type    string          `json:"type"`
		ID      string          `json:"id"`
		Name    string          `json:"name"`
		Input   map[string]any  `json:"input"`
		UseID   string          `json:"tool_use_id"`
		IsError bool            `json:"is_error"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(line, &l) != nil || json.Unmarshal(l.Message.Content, &blocks) != nil {
		return nil
	}
	var out []Refusal
	for _, b := range blocks {
		switch {
		case l.Type == "assistant" && b.Type == "tool_use":
			target, _ := callTarget(b.Input)
			r.made(b.ID, b.Name, target)
		// why: an api-request-blob line repeats results that have lines of their own.
		case l.Type == "user" && b.Type == "tool_result" && b.IsError && l.Denial != "user-rejected":
			m := claudeRefusal.FindStringSubmatch(strings.Join(texts(b.Content), ""))
			if m == nil {
				continue
			}
			at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
			out = append(out, Refusal{ID: b.UseID, At: at, Hook: hookName(m[2]), Tool: m[1], Command: r.call(b.UseID).command, Reason: strings.TrimSpace(m[3]), Cwd: l.Cwd})
		}
	}
	return out
}

func (r *Refusals) codex(line []byte) []Refusal {
	call, refused := bytes.Contains(line, []byte(`_call"`)), bytes.Contains(line, []byte(`blocked by PreToolUse hook: `))
	if !call && !refused {
		return nil
	}
	var l struct {
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Payload   struct {
			Type      string          `json:"type"`
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Input     string          `json:"input"`
			Arguments string          `json:"arguments"`
			Output    json.RawMessage `json:"output"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil || l.Type != "response_item" || l.Payload.CallID == "" {
		return nil
	}
	p := l.Payload
	switch p.Type {
	case "custom_tool_call", "function_call":
		r.made(p.CallID, p.Name, firstNonEmpty(p.Input, p.Arguments))
	case "custom_tool_call_output", "function_call_output":
		// why: a script's output comes in parts, and only one that starts as a refusal is one; others may quote it.
		for _, s := range texts(p.Output) {
			m := codexRefusal.FindStringSubmatch(s)
			if m == nil {
				continue
			}
			c := r.call(p.CallID)
			f := Refusal{ID: p.CallID, Tool: c.tool, Command: c.command, Reason: m[1]}
			// Codex ends the reason with the command, or with the tool when it is no command.
			if reason, cmd, ok := strings.Cut(m[1], ". Command: "); ok {
				f.Reason, f.Command, f.Tool = reason, cmd, "Bash"
				if strings.HasPrefix(cmd, "*** Begin Patch") {
					f.Tool = "apply_patch"
				}
			} else if i := strings.LastIndex(m[1], ". Tool: "); i >= 0 {
				f.Reason, f.Tool = m[1][:i], strings.TrimSpace(m[1][i+len(". Tool: "):])
			}
			f.Reason = strings.TrimSpace(f.Reason)
			f.At, _ = time.Parse(time.RFC3339Nano, l.Timestamp)
			return []Refusal{f}
		}
	}
	return nil
}

func geminiRefusals(line []byte) []Refusal {
	if !bytes.Contains(line, []byte(geminiRefusal)) {
		return nil
	}
	var l struct {
		ToolCalls []struct {
			ID        string         `json:"id"`
			Name      string         `json:"name"`
			Args      map[string]any `json:"args"`
			Status    string         `json:"status"`
			Timestamp string         `json:"timestamp"`
			Result    []struct {
				Response struct {
					Response struct {
						Error string `json:"error"`
					} `json:"response"`
				} `json:"functionResponse"`
			} `json:"result"`
		} `json:"toolCalls"`
	}
	if json.Unmarshal(line, &l) != nil {
		return nil
	}
	var out []Refusal
	for _, c := range l.ToolCalls {
		for _, res := range c.Result {
			reason, ok := strings.CutPrefix(res.Response.Response.Error, geminiRefusal)
			if !ok || c.Status != "error" {
				continue
			}
			target, _ := callTarget(c.Args)
			at, _ := time.Parse(time.RFC3339Nano, c.Timestamp)
			out = append(out, Refusal{ID: c.ID, At: at, Tool: c.Name, Command: target, Reason: strings.TrimSpace(reason)})
			break
		}
	}
	return out
}

// texts is the text of a tool result's content: a string, or parts.
func texts(content json.RawMessage) []string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return []string{s}
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return nil
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = p.Text
	}
	return out
}

var (
	// hookWord is one word of a hook's command, quotes and all.
	hookWord = regexp.MustCompile(`(?:"[^"]*"|'[^']*'|[^\s"';|&()])+`)
	// scriptName ends in an extension, which a version number does not have.
	scriptName = regexp.MustCompile(`\.[A-Za-z]\w*$`)
	// launchers come before the program that a later word names.
	launchers = regexp.MustCompile(`^(?:python[\d.]*|node|deno|bun|bunx|npx|tsx|uv|uvx|run|exec|env|ruby|perl|php|bash|sh|zsh|dash|fish|pwsh|cd|time|timeout|nice|sudo|command|if|then|test|\[|\[\[)(?:\.exe)?$`)
)

// hookName is the file name of the program a hook's command runs: its
// first word, or the script that a launcher such as python3 is given.
func hookName(command string) string {
	if numberedHook.MatchString(command) {
		return ""
	}
	first, plain, prev := "", "", ""
	for _, w := range hookWord.FindAllString(command, -1) {
		before := prev
		w = strings.NewReplacer(`"`, "", "'", "").Replace(w)
		prev = w
		if before == "cd" || strings.HasSuffix(before, ">") || strings.Contains(w, ">") || strings.HasPrefix(w, "-") || assignment.MatchString(w) {
			continue
		}
		if before == "-c" && strings.Contains(w, " ") {
			return hookName(w) // sh -c '...'
		}
		base := w[strings.LastIndexAny(w, `/\`)+1:]
		switch {
		case launchers.MatchString(base):
			first = firstNonEmpty(first, base)
		case first == "", base != w, scriptName.MatchString(base):
			return base
		default:
			plain = firstNonEmpty(plain, base)
		}
	}
	return firstNonEmpty(plain, first)
}

// errorRefusals are the refusals an agent reports as a call's plain error:
// one by pitwall's own guard, and agy's for any hook.
var (
	guardRefusal = regexp.MustCompile(`(?s)^(?:Error: )?((pitwall (?:secrets )?guard)\b.*)`)
	agyRefusal   = regexp.MustCompile(`(?s)^.{0,200}? denied by pre-tool hook: (.*)$`)
)

// refusedBy is the hook and reason when output, a failed call's error, is
// a refusal.
func refusedBy(provider model.Provider, output string) (hook, reason string, ok bool) {
	if m := guardRefusal.FindStringSubmatch(output); m != nil {
		return m[2], m[1], true
	}
	if provider == model.ProviderAntigravity {
		if m := agyRefusal.FindStringSubmatch(output); m != nil {
			return "", m[1], true
		}
	}
	return "", "", false
}

// SubagentTranscript is the file of the Claude Code subagent whose hook
// payload is, "" for the main session's hook: Claude names the session's
// file and the subagent's id.
func SubagentTranscript(payload []byte) string {
	p, err := decode(payload)
	main := Transcript(payload)
	if err != nil || main == "" || p.AgentID == "" || strings.ContainsAny(p.AgentID, `/\`) {
		return ""
	}
	return filepath.Join(SubagentDir(main), "agent-"+p.AgentID+".jsonl")
}

// SubagentDir is the folder of a Claude Code session's subagents' files.
func SubagentDir(transcript string) string {
	return filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
}
