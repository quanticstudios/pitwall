package flow

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SplitAntigravityModel splits agy's model id at a trailing effort suffix, as
// "gemini-3.8-flash-low" or "claude-opus-5-5-high", into the base model id and
// effort; an id with no effort suffix returns the id alone.
func SplitAntigravityModel(id string) (model, effort string) {
	for _, e := range []string{"low", "medium", "high", "xhigh", "max"} {
		if m, ok := strings.CutSuffix(id, "-"+e); ok && m != "" {
			return m, e
		}
	}
	return id, ""
}

// agyStep is one line of agy's transcript_full.jsonl.
// input_tokens is uncached input; cache_read_tokens is separate.
type agyStep struct {
	Index           *int   `json:"step_index"`
	Type            string `json:"type"`
	Status          string `json:"status"`
	CreatedAt       string `json:"created_at"`
	Model           string `json:"model"`
	InputTokens     int64  `json:"input_tokens"`
	CacheReadTokens int64  `json:"cache_read_tokens"`
	OutputTokens    int64  `json:"output_tokens"`
	Content         string `json:"content"`
	Error           string `json:"error"`
	ToolCalls       []struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"tool_calls"`
}

// usage extracts the normalized model and token counts from a PLANNER_RESPONSE
// or CHECKPOINT step. Both historical scanning and live flow use it.
// CHECKPOINT compaction steps omit model, so they count under "unknown model"
// (unpriced) rather than being dropped.
func (s agyStep) usage() (string, Tokens, bool) {
	if s.Type != "PLANNER_RESPONSE" && s.Type != "CHECKPOINT" {
		return "", Tokens{}, false
	}
	t := Tokens{
		Input:     max(0, s.InputTokens),
		Output:    max(0, s.OutputTokens),
		CacheRead: max(0, s.CacheReadTokens),
	}
	if t.Total() == 0 {
		return "", Tokens{}, false
	}
	mdl, _ := SplitAntigravityModel(s.Model)
	if mdl == "" {
		if s.Type != "CHECKPOINT" {
			return "", Tokens{}, false
		}
		mdl = "unknown model"
	}
	return mdl, t, true
}

// agyTranscriptPath reports whether p is a main agy transcript at
// .../<conversation-id>/.system_generated/logs/transcript_full.jsonl.
// It excludes transcript.jsonl and chunks/ subfolders, which duplicate steps.
func agyTranscriptPath(p string) bool {
	clean := filepath.Clean(p)
	if filepath.Base(clean) != "transcript_full.jsonl" {
		return false
	}
	logs := filepath.Dir(clean)
	sys := filepath.Dir(logs)
	return filepath.Base(logs) == "logs" && filepath.Base(sys) == ".system_generated"
}

// agySessionID returns the conversation directory name for an agy transcript.
func agySessionID(p string) string {
	clean := filepath.Clean(p)
	if agyTranscriptPath(clean) {
		conv := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(clean))))
		if conv != "" && conv != "." && conv != string(filepath.Separator) {
			return conv
		}
	}
	if dir := filepath.Base(filepath.Dir(clean)); dir != "" && dir != "." && dir != string(filepath.Separator) {
		return dir
	}
	return strings.TrimSuffix(filepath.Base(clean), ".jsonl")
}

// antigravity reads an Antigravity (agy) transcript_full.jsonl for Watch.
type antigravity struct {
	path    string
	steps   map[int]agySeen // step_index -> usage already counted
	called  map[string]bool // tool call ids already added to builder/pending
	pending []agyPending    // tool calls waiting for their GENERIC result
	seq     int             // fallback call id counter when step_index is absent
}

type agySeen struct {
	model  string
	tokens Tokens
}

type agyPending struct {
	callID string
	sub    *sub
}

var (
	agyRequestRe = regexp.MustCompile(`(?s)<USER_REQUEST>\n?(.*?)\n?</USER_REQUEST>`)
	agyStampsRe  = regexp.MustCompile(`(?m)^(?:Created|Completed) At: .*\n?`)
	agyExitedRe  = regexp.MustCompile(`^Command exited with code (-?\d+)\.`)
	agySysMsgRe  = regexp.MustCompile(`(?s)<SYSTEM_MESSAGE>\s*\[Message\]\s+[^\n]*?\bsender=(\S+)[^\n]*?\bcontent=(.*?)\s*</SYSTEM_MESSAGE>`)
)

func (a *antigravity) line(b *builder, line []byte) {
	var s agyStep
	if json.Unmarshal(line, &s) != nil {
		return
	}
	ts := parseTime(s.CreatedAt)
	switch s.Type {
	case "USER_INPUT":
		text := s.Content
		if m := agyRequestRe.FindStringSubmatch(text); m != nil {
			text = m[1]
		}
		if text = strings.TrimSpace(text); text != "" {
			b.prompt(ts, text)
		}
	case "PLANNER_RESPONSE":
		a.recordUsage(b, ts, s, true)
		if s.Content != "" {
			b.reply(ts, s.Content)
		}
		stepKey := a.seq
		if s.Index != nil {
			stepKey = *s.Index
		} else {
			a.seq++
		}
		if len(s.ToolCalls) > 0 && a.called == nil {
			a.called = map[string]bool{}
		}
		for i, c := range s.ToolCalls {
			id := "step-" + strconv.Itoa(stepKey) + "#" + strconv.Itoa(i)
			if a.called[id] {
				continue
			}
			a.called[id] = true
			b.call(ts, id, c.Name, agyArg(c.Name, c.Args))
			var sa *sub
			if c.Name == "invoke_subagent" {
				var in struct {
					Role     string `json:"Role"`
					TypeName string `json:"TypeName"`
					Model    string `json:"Model"`
					Prompt   string `json:"Prompt"`
				}
				_ = json.Unmarshal(c.Args, &in)
				sa = b.spawn(ts, id, in.Role, in.TypeName, in.Prompt)
				if mdl := strings.TrimSpace(in.Model); mdl != "" && !strings.EqualFold(mdl, "inherit") {
					sa.Model = mdl
				}
			}
			a.pending = append(a.pending, agyPending{callID: id, sub: sa})
		}
		if len(s.ToolCalls) == 0 {
			switch s.Status {
			case "ERROR":
				b.end(ts, true)
			case "DONE":
				if !b.pending() && !a.hasRunningSub(b) {
					b.end(ts, false)
				}
			}
		}
	case "GENERIC":
		if len(a.pending) == 0 {
			return
		}
		p := a.pending[0]
		a.pending = a.pending[1:]
		text := strings.TrimSpace(agyStampsRe.ReplaceAllString(s.Content, ""))
		failed := s.Status == "ERROR" || s.Error != ""
		if !failed {
			if m := agyExitedRe.FindStringSubmatch(text); m != nil {
				if code, _ := strconv.Atoi(m[1]); code != 0 {
					failed = true
				}
			}
		}
		if p.sub != nil && !failed {
			if convID := agySubagentConvID(text); convID != "" {
				p.sub.key = convID
				b.result(p.callID, false)
				return
			}
		}
		b.result(p.callID, failed)
		if p.sub != nil && failed {
			p.sub.End, p.sub.Failed, p.sub.final = ts, true, true
		}
	case "SYSTEM_MESSAGE":
		if m := agySysMsgRe.FindStringSubmatch(s.Content); m != nil {
			sender, body := m[1], strings.TrimSpace(m[2])
			if sa := b.subBy(sender); sa != nil {
				sa.End, sa.final = ts, true
				if body != "" {
					sa.Latest = cut(body, 2000)
				}
				if !b.pending() && !a.hasRunningSub(b) {
					b.end(ts, false)
				}
			} else if sender == "system" && strings.Contains(body, "All your subagents and background tasks have been stopped") {
				a.pending = slices.DeleteFunc(a.pending, func(p agyPending) bool {
					if p.sub == nil {
						return false
					}
					b.result(p.callID, true)
					return true
				})
				for _, sa := range b.subs {
					if sa.view().Running() {
						endAt := ts
						if endAt.IsZero() {
							endAt = sa.Start
						}
						if endAt.IsZero() {
							endAt = time.Unix(1, 0)
						}
						sa.End, sa.Failed, sa.final = endAt, true, true
					}
				}
				if !b.pending() {
					b.end(ts, false)
				}
			}
		}
	case "CHECKPOINT":
		a.recordUsage(b, ts, s, false)
		b.usage.Context = 0
	}
}

func (a *antigravity) recordUsage(b *builder, ts time.Time, s agyStep, setContext bool) {
	mdl, toks, ok := s.usage()
	if !ok {
		return
	}
	ctx := int64(0)
	if setContext {
		ctx = toks.Input + toks.CacheRead
	}
	if s.Index != nil {
		if a.steps == nil {
			a.steps = map[int]agySeen{}
		}
		if prev, seen := a.steps[*s.Index]; seen {
			if prev.model == mdl {
				b.use(ts, mdl, toks.minus(prev.tokens), ctx, 0)
			} else {
				b.use(ts, prev.model, (Tokens{}).minus(prev.tokens), 0, 0)
				b.use(ts, mdl, toks, ctx, 0)
			}
		} else {
			b.use(ts, mdl, toks, ctx, 0)
		}
		a.steps[*s.Index] = agySeen{model: mdl, tokens: toks}
		return
	}
	b.use(ts, mdl, toks, ctx, 0)
}

func (a *antigravity) hasRunningSub(b *builder) bool {
	for _, sa := range b.subs {
		if sa.view().Running() {
			return true
		}
	}
	return false
}

func (a *antigravity) resolve(b *builder) {
	if !agyTranscriptPath(a.path) {
		return
	}
	brain := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Clean(a.path)))))
	for _, sa := range b.subs {
		if sa.file != "" || sa.key == "" || sa.key == "." || sa.key == ".." || strings.ContainsAny(sa.key, `/\`) {
			continue
		}
		cand := filepath.Join(brain, sa.key, ".system_generated", "logs", "transcript_full.jsonl")
		if fi, err := os.Stat(cand); err == nil && fi.Mode().IsRegular() {
			sa.file = cand
		}
	}
}

func agySubagentConvID(text string) string {
	_, rest, ok := strings.Cut(text, "Created the following subagent:")
	if !ok {
		return ""
	}
	start := strings.IndexByte(rest, '{')
	if start < 0 {
		return ""
	}
	var res struct {
		ConversationID string `json:"conversationId"`
	}
	if json.NewDecoder(strings.NewReader(rest[start:])).Decode(&res) != nil {
		return ""
	}
	if res.ConversationID == "" || res.ConversationID == "." || res.ConversationID == ".." || strings.ContainsAny(res.ConversationID, `/\`) {
		return ""
	}
	return res.ConversationID
}

// agyArg returns a short label for an agy tool call's arguments.
func agyArg(tool string, input json.RawMessage) string {
	if a := arg(tool, input); a != "" {
		return a
	}
	var in map[string]json.RawMessage
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			var s string
			if json.Unmarshal(in[k], &s) == nil && s != "" {
				return s
			}
		}
		return ""
	}
	switch tool {
	case "run_command":
		return firstLine(str("CommandLine"))
	case "read_file", "view_file", "edit_file", "write_file":
		if p := str("Path", "AbsolutePath"); p != "" {
			return path.Base(strings.ReplaceAll(p, `\`, "/"))
		}
	case "grep_search":
		return firstLine(str("Query"))
	case "search_web":
		return firstLine(str("query"))
	}
	return ""
}
