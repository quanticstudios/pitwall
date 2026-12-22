package claude

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/session"
)

// maxImages is how many pictures a call's result keeps.
// shortcut: the rest of a result's images are dropped; carry them all if a
// tool that returns many (a gallery, a PDF's pages) needs to show them.
const maxImages = 4

var (
	exitCodeLine = regexp.MustCompile(`^Exit code (-?\d+)`)
	backgroundID = regexp.MustCompile(`running in background with ID: ([A-Za-z0-9_-]+)`)
	noticeTool   = regexp.MustCompile(`<tool-use-id>([^<]+)</tool-use-id>`)
	noticeStatus = regexp.MustCompile(`<status>([^<]+)</status>`)
)

// toolUseResult is the fields of the CLI's own result beside a
// tool_result that the chat shows.
type toolUseResult struct {
	Interrupted      bool   `json:"interrupted"`
	BackgroundTaskID string `json:"backgroundTaskId"`
	TaskID           string `json:"taskId"` // Monitor: the watch it started
	Type             string `json:"type"`   // Write: create or update
	FilePath         string `json:"filePath"`
	StructuredPatch  []struct {
		OldStart int      `json:"oldStart"`
		OldLines int      `json:"oldLines"`
		NewStart int      `json:"newStart"`
		NewLines int      `json:"newLines"`
		Lines    []string `json:"lines"`
	} `json:"structuredPatch"`
}

// finish fills in what a finished call's result says beyond its text: the
// pictures it returned, a shell's exit code or the shell it left running,
// and an edit's patch with its line numbers.
func (s *stream) finish(t *session.ToolCall, b block, raw json.RawMessage) {
	t.Images = resultImages(b.Content)
	var r toolUseResult
	_ = json.Unmarshal(raw, &r) // a string for errors and rejections
	switch t.ToolName {
	case "Bash":
		var in struct {
			Background bool `json:"run_in_background"`
		}
		_ = json.Unmarshal(t.Input, &in)
		switch {
		case r.BackgroundTaskID != "" || in.Background && backgroundID.MatchString(t.Output):
			t.Background = "running"
			if s.bg == nil {
				s.bg = map[string]session.ToolCall{}
			}
			if s.tasks == nil { // task_started may have made it already
				s.tasks = map[string]string{}
			}
			s.bg[t.CallID] = *t
			task := r.BackgroundTaskID
			if m := backgroundID.FindStringSubmatch(t.Output); task == "" && m != nil {
				task = m[1]
			}
			s.tasks[task] = t.CallID
			s.followTask(t.CallID, r.BackgroundTaskID)
		case t.Status == "failed":
			if m := exitCodeLine.FindStringSubmatch(t.Output); m != nil {
				n, _ := strconv.Atoi(m[1])
				t.ExitCode = &n
			}
		case !r.Interrupted:
			t.ExitCode = new(int) // Claude Code fails a call that exits non-zero
		}
	case "Monitor":
		// A watch runs on like a background shell: its notices end it, and
		// its events go on its row.
		if r.TaskID != "" && t.Status == "completed" {
			t.Background = "running"
			if s.bg == nil {
				s.bg = map[string]session.ToolCall{}
			}
			if s.tasks == nil { // task_started may have made it already
				s.tasks = map[string]string{}
			}
			s.bg[t.CallID] = *t
			s.tasks[r.TaskID] = t.CallID
		}
	case "Edit", "MultiEdit", "Write":
		var d strings.Builder
		for _, h := range r.StructuredPatch {
			d.WriteString("@@ -" + strconv.Itoa(h.OldStart) + "," + strconv.Itoa(h.OldLines) +
				" +" + strconv.Itoa(h.NewStart) + "," + strconv.Itoa(h.NewLines) + " @@\n")
			for _, l := range h.Lines {
				d.WriteString(l + "\n")
			}
		}
		t.Diff = d.String()
		if r.Type == "create" && r.FilePath != "" {
			t.Files = []session.ToolFile{{Path: r.FilePath, Status: "add"}}
		}
	}
}

// resultImages are a tool_result's image blocks as attachments.
func resultImages(c json.RawMessage) []session.Attachment {
	var blocks []struct {
		Type   string `json:"type"`
		Source struct {
			Type      string `json:"type"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
		} `json:"source"`
	}
	if json.Unmarshal(c, &blocks) != nil {
		return nil
	}
	var out []session.Attachment
	for _, b := range blocks {
		if b.Type != "image" || b.Source.Type != "base64" || b.Source.Data == "" || len(out) == maxImages {
			continue
		}
		out = append(out, session.Attachment{ID: "image-" + strconv.Itoa(len(out)+1), Kind: "image",
			MimeType: b.Source.MediaType, Data: b.Source.Data})
	}
	return out
}

// notice is a task notification's text, which Claude Code adds as a user
// line or queues when a background shell ends: the shell's call with its
// state.
func (s *stream) notice(text string) []session.Event {
	id, st := noticeTool.FindStringSubmatch(text), noticeStatus.FindStringSubmatch(text)
	if id == nil || st == nil {
		return nil
	}
	return s.background(id[1], st[1])
}

// background is background shell call id in state: completed, failed or
// killed. A call that is not a background shell, or that ended before, gives
// nothing: an ended call never changes its state.
func (s *stream) background(id, state string) []session.Event {
	t, ok := s.bg[id]
	state = strings.TrimSpace(state)
	if !ok || t.Background != "running" || state == "" || state == "running" || state == "pending" {
		return nil
	}
	if cur, ok := s.tools[id]; ok {
		t = cur
	}
	t.Background = state
	if _, ok := s.tools[id]; ok {
		s.tools[id] = t
	}
	f := s.outs[id]
	if f != nil {
		f.ended = true
	}
	if f != nil || t.ToolName == "Monitor" {
		s.bg[id] = t // its last output can come after its end
	} else {
		delete(s.bg, id)
	}
	return []session.Event{{Type: session.EventContent, ItemID: id, Kind: session.KindToolCall, Tool: &t}}
}

// outputKeep is how much of a Monitor's or a background command's output its
// call keeps: its newest whole lines up to that many bytes, as each event's
// delta can carry the call.
const outputKeep = 64 << 10

// monitorEvent is a Monitor watch's event, which Claude Code notifies as
// it happens: a line more of its call's output, after the line that
// started it.
func (s *stream) monitorEvent(task, event string) []session.Event {
	event = strings.TrimSpace(event)
	if event == "" {
		return nil
	}
	return s.grow(s.tasks[task], event, true)
}

// grow adds text to the output of background call id, on a line of its own
// when line is set.
func (s *stream) grow(id, text string, line bool) []session.Event {
	t, ok := s.bg[id]
	if !ok {
		return nil
	}
	if cur, ok := s.tools[id]; ok {
		t = cur
	}
	if line {
		t.Output = strings.TrimRight(t.Output, "\n") + "\n"
	}
	t.Output = newest(t.Output + text)
	s.bg[id] = t
	if _, ok := s.tools[id]; ok {
		s.tools[id] = t
	}
	return []session.Event{{Type: session.EventContent, ItemID: id, Kind: session.KindToolCall, Tool: &t}}
}

// newest is the end of s that a call keeps: whole lines, or whole
// characters of a last line that is too long.
func newest(s string) string {
	if len(s) <= outputKeep {
		return s
	}
	s = s[len(s)-outputKeep:]
	if i := strings.IndexByte(s, '\n'); i >= 0 && i < len(s)-1 {
		return s[i+1:]
	}
	return wholeStart(s)
}

// wholeStart is s without the rest of a character cut before it.
func wholeStart(s string) string {
	for range utf8.UTFMax - 1 {
		if s == "" || utf8.RuneStart(s[0]) {
			break
		}
		s = s[1:]
	}
	return s
}
