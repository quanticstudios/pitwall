package daemon

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// The lifetimes of Claude's prompt cache: an hour when the last reply
// wrote to the one-hour cache, else five minutes.
const (
	cacheShort = 5 * time.Minute
	cacheLong  = time.Hour
)

// cacheTailBytes is how much of a transcript's end lastCacheExpiry reads.
// shortcut: a last reply longer than this reads as no reply; read further back if one ever is.
const cacheTailBytes = 2 << 20

// cacheLine is a main-thread assistant line of a Claude transcript: its
// time, and the cache lifetime its writes say, 0 for a line that wrote
// none (a pure cache read keeps the lifetime the entry had). ok false for
// any other line.
func cacheLine(line []byte) (at time.Time, ttl time.Duration, ok bool) {
	var l struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		Timestamp   string `json:"timestamp"`
		Message     struct {
			Usage *struct {
				Creation *struct {
					Short int64 `json:"ephemeral_5m_input_tokens"`
					Hour  int64 `json:"ephemeral_1h_input_tokens"`
				} `json:"cache_creation"`
				Written int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if !bytes.Contains(line, []byte(`"usage"`)) || json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.IsSidechain || l.Message.Usage == nil {
		return time.Time{}, 0, false
	}
	t, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	if err != nil {
		return time.Time{}, 0, false
	}
	switch u := l.Message.Usage; {
	case u.Creation != nil && u.Creation.Hour > 0:
		ttl = cacheLong
	case u.Creation != nil && u.Creation.Short > 0 || u.Creation == nil && u.Written > 0:
		ttl = cacheShort
	}
	return t, ttl, true
}

// lastCacheExpiry is when the prompt cache of the transcript at path runs
// out, and whether it is the one-hour cache: its last main-thread reply's
// time plus the lifetime the last reply that wrote to the cache gave,
// five minutes when none did.
func lastCacheExpiry(path string) (at time.Time, hour, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, false, false
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return time.Time{}, false, false
	}
	from := max(0, end-cacheTailBytes)
	b := make([]byte, end-from)
	if _, err := f.ReadAt(b, from); err != nil && err != io.EOF {
		return time.Time{}, false, false
	}
	for len(b) > 0 {
		i := bytes.LastIndexByte(b[:len(b)-1], '\n')
		t, ttl, ok := cacheLine(b[i+1:])
		b = b[:i+1]
		if !ok {
			continue
		}
		if at.IsZero() {
			at = t
		}
		if ttl > 0 {
			return at.Add(ttl), ttl == cacheLong, true
		}
	}
	if at.IsZero() {
		return time.Time{}, false, false
	}
	return at.Add(cacheShort), false, true
}

// recapPromptRunes is the most of each prompt a recap keeps, and
// recapReplyRunes of the last reply.
const (
	recapPromptRunes = 280
	recapReplyRunes  = 4000
	recapPrompts     = 30
)

// cacheRecap is the recap a Claude Code session restarts from after
// /clear, built from s with no model call: the user's prompts, shortened,
// the last reply, the open tasks, the files changed, the branch, and the
// old session to resume.
func cacheRecap(s session.Snapshot, branch, oldSession string) string {
	var b strings.Builder
	b.WriteString("# Recap of an earlier Claude Code session\n\n")
	b.WriteString("pitwall wrote this from the session's transcript when it restarted the chat with /clear, so the new session starts without re-reading the old context.\n\n")
	if branch != "" {
		fmt.Fprintf(&b, "Branch: %s\n", branch)
	}
	if oldSession != "" {
		fmt.Fprintf(&b, "Earlier session: %s (claude --resume %s restores it whole)\n", oldSession, oldSession)
	}
	b.WriteString(recapBody(s))
	return b.String()
}

// editedFiles is the files s's tool calls changed, as the calls name
// them, in order, repeats included.
func editedFiles(s session.Snapshot) []string {
	var files []string
	for _, it := range s.Content {
		if it.Kind != session.KindToolCall || it.Tool == nil {
			continue
		}
		for _, f := range it.Tool.Files {
			files = append(files, f.Path)
		}
		if it.Tool.ToolName == "Edit" || it.Tool.ToolName == "Write" || it.Tool.ToolName == "MultiEdit" || it.Tool.ToolName == "NotebookEdit" {
			var in struct {
				File     string `json:"file_path"`
				Notebook string `json:"notebook_path"`
			}
			if json.Unmarshal(it.Tool.Input, &in) == nil && in.File+in.Notebook != "" {
				files = append(files, in.File+in.Notebook)
			}
		}
	}
	return files
}

// recapBody is a recap's sections from s: what the user asked, the open
// tasks, the files changed and the last reply.
func recapBody(s session.Snapshot) string {
	var prompts []string
	var tasks []session.Task
	reply := ""
	files := editedFiles(s)
	for _, it := range s.Content {
		switch it.Kind {
		case session.KindUserPrompt:
			if p := strings.Join(strings.Fields(it.Text), " "); p != "" {
				prompts = append(prompts, cut(p, recapPromptRunes))
			}
		case session.KindAssistantText:
			if strings.TrimSpace(it.Text) != "" {
				reply = strings.TrimSpace(it.Text)
			}
		case session.KindToolCall:
			if it.Tool == nil {
				continue
			}
			if it.Tool.Tasks != nil {
				tasks = it.Tool.Tasks
			}
		}
	}
	prompts = prompts[max(0, len(prompts)-recapPrompts):]
	var b strings.Builder
	if len(prompts) > 0 {
		b.WriteString("\n## What the user asked, in order\n\n")
		for _, p := range prompts {
			b.WriteString("- " + p + "\n")
		}
	}
	var open []string
	for _, t := range tasks {
		if t.Status != "completed" {
			open = append(open, fmt.Sprintf("- [%s] %s", t.Status, t.Subject))
		}
	}
	if len(open) > 0 {
		b.WriteString("\n## Open tasks\n\n" + strings.Join(open, "\n") + "\n")
	}
	if files = slices.Compact(slices.Sorted(slices.Values(files))); len(files) > 0 {
		b.WriteString("\n## Files changed\n\n")
		for _, f := range files {
			b.WriteString("- " + f + "\n")
		}
	}
	if reply != "" {
		b.WriteString("\n## The last reply\n\n" + cut(reply, recapReplyRunes) + "\n")
	}
	return b.String()
}

// cacheDelay is how long after a turn's Stop hook cacheSoon reads the
// transcript, for its last line to land.
var cacheDelay = 500 * time.Millisecond

// cacheSoon sets pane's prompt cache expiry from its transcript at path,
// once the reply that ended the turn is on disk.
func (d *Daemon) cacheSoon(pane, path string) {
	time.Sleep(cacheDelay)
	at, hour, ok := lastCacheExpiry(path)
	if !ok {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
	if i < 0 || d.st.Panes[i].Transcript != path {
		return // closed, or another session since
	}
	p := &d.st.Panes[i]
	if p.CacheExpires.Equal(at) && p.CacheHour == hour {
		return
	}
	p.CacheExpires, p.CacheHour = at, hour
	d.cacheTimer(pane, at)
	d.changed()
}

// cacheTimer pushes the state when pane's prompt cache runs out at at:
// nothing else changes then, and the push redraws the sidebar's marker.
// Callers hold d.mu.
func (d *Daemon) cacheTimer(pane string, at time.Time) {
	if d.cacheTimers == nil {
		d.cacheTimers = map[string]*time.Timer{}
	}
	if t := d.cacheTimers[pane]; t != nil {
		t.Stop()
	}
	d.cacheTimers[pane] = time.AfterFunc(time.Until(at), func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.changed()
	})
}

// recapWait is how long cacheRecapRun waits for /clear's new session.
var recapWait = time.Minute

// cacheRecapRun restarts m.Pane's Claude Code session from a recap: it
// writes the recap from the transcript pitwall already reads, sends
// /clear, and once the new session starts, a prompt that points at the
// recap. The old session stays on disk to resume.
func (d *Daemon) cacheRecapRun(m proto.CacheRecap) error {
	if _, busy, err := d.ready(m.Pane); err != nil || busy {
		if err == nil {
			err = errors.New("the agent is working")
		}
		return fmt.Errorf("restart from recap: %w", err)
	}
	d.mu.Lock()
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == m.Pane })
	if i < 0 || d.st.Panes[i].Provider != model.ProviderClaude {
		d.mu.Unlock()
		return errors.New("restart from recap: the pane runs no Claude Code")
	}
	sp := d.st.Panes[i]
	branch := ""
	if w := d.workspace(sp.WorkspaceID); w != nil {
		branch = w.Branch
	}
	d.mu.Unlock()
	pc, l, ok := d.paneChatOf(m.Pane)
	if !ok {
		return errors.New("restart from recap: pitwall reads no transcript for the pane")
	}
	pc.mu.Lock()
	_ = pc.catchUp(l) // why: a transcript that cannot be read recaps what was read
	text := cacheRecap(pc.snap, branch, sp.SessionID)
	pc.mu.Unlock()
	dir := filepath.Join(config.StateDir(), "recaps")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file := filepath.Join(dir, cmp.Or(sp.SessionID, m.Pane)+".md")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		return err
	}
	// why: a plain prompt, as typed; a send's "message from a script" header would make /clear a message.
	if err := d.prompt(proto.Prompt{Pane: m.Pane, Text: "/clear"}); err != nil {
		return fmt.Errorf("restart from recap: %w", err)
	}
	go d.recapPrompt(m.Pane, sp.SessionID, file)
	return nil
}

// recapPrompt types the prompt that points at the recap in file into
// pane once a session other than old starts there and takes it, for
// recapWait at most.
func (d *Daemon) recapPrompt(pane, old, file string) {
	text := "Your context was cleared so the next message does not re-read it uncached. " +
		"A recap of the earlier session is in " + file + ": read it, then tell me in a few lines where things were left."
	var err error
	for end := time.Now().Add(recapWait); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		d.mu.Lock()
		i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
		sid := ""
		if i >= 0 {
			sid = d.st.Panes[i].SessionID
		}
		d.mu.Unlock()
		if i < 0 {
			return
		}
		if sid == "" || sid == old {
			continue
		}
		if err = d.prompt(proto.Prompt{Pane: pane, Text: text}); err == nil {
			return
		}
	}
	log.Printf("restart from recap: pane %s: no prompt after /clear: %v", pane, cmp.Or[error](err, errors.New("no new session")))
}
