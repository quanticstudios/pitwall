package daemon

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/claude"
	"github.com/quanticstudios/pitwall/internal/web"
)

// maxTranscript bounds a transcript importTranscript reads whole.
const maxTranscript = 64 << 20

// transcriptFile is one Claude Code transcript or Codex rollout.
type transcriptFile struct {
	prov model.Provider
	path string
	mod  time.Time
	size int64
}

// maxHeads is how many transcripts listTranscripts opens at most.
const maxHeads = 2000

// transcriptRoots are the folders importTranscript reads from: Claude
// Code's projects and Codex's sessions, under the daemon's own homes.
// shortcut: no [profiles] account's, since a chat does not store its
// profile and would resume under the daemon's own; add them with that.
func (d *Daemon) transcriptRoots(prov model.Provider) []string {
	home, _ := os.UserHomeDir()
	var dirs []string
	switch prov {
	case model.ProviderClaude:
		dirs = append(dirs, claude.ConfigDir(nil, home))
	case model.ProviderCodex:
		dirs = append(dirs, cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex")))
	}
	sub := map[model.Provider]string{model.ProviderClaude: "projects", model.ProviderCodex: "sessions"}[prov]
	var out []string
	for _, d := range dirs {
		if d != "" && filepath.IsAbs(d) && !slices.Contains(out, filepath.Join(d, sub)) {
			out = append(out, filepath.Join(d, sub))
		}
	}
	return out
}

// transcripts lists prov's transcripts: Claude Code's
// projects/<folder>/<session>.jsonl and Codex's sessions/**/rollout-*.jsonl.
// Symlinks are skipped.
func (d *Daemon) transcripts(prov model.Provider) []transcriptFile {
	var out []transcriptFile
	add := func(path string, e fs.DirEntry) {
		if !e.Type().IsRegular() || !strings.HasSuffix(path, ".jsonl") {
			return
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, transcriptFile{prov, path, fi.ModTime(), fi.Size()})
		}
	}
	for _, root := range d.transcriptRoots(prov) {
		if prov == model.ProviderClaude {
			dirs, _ := os.ReadDir(root)
			for _, dir := range dirs {
				if !dir.IsDir() {
					continue
				}
				files, _ := os.ReadDir(filepath.Join(root, dir.Name()))
				for _, f := range files {
					add(filepath.Join(root, dir.Name(), f.Name()), f)
				}
			}
			continue
		}
		filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
			if err == nil && strings.HasPrefix(e.Name(), "rollout-") {
				add(path, e)
			}
			return nil
		})
	}
	return out
}

// transcriptHead is what the first lines of a transcript say.
type transcriptHead struct {
	id, cwd, prompt string
	created         time.Time
}

// readHead reads the session id, folder and first prompt from the first
// 256 KiB of a transcript.
func readHead(prov model.Provider, path string) transcriptHead {
	f, err := os.Open(path)
	if err != nil {
		return transcriptHead{}
	}
	defer f.Close()
	data, _ := io.ReadAll(io.LimitReader(f, 256<<10))
	return headOf(prov, data)
}

// headOf is readHead over a transcript's first bytes.
func headOf(prov model.Provider, data []byte) transcriptHead {
	var h transcriptHead
	for line := range bytes.Lines(data) {
		var l struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			// Claude Code's
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
			IsMeta    bool   `json:"isMeta"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			// Codex's
			Payload struct {
				Type    string `json:"type"`
				ID      string `json:"id"`
				Cwd     string `json:"cwd"`
				Message string `json:"message"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil && h.created.IsZero() {
			h.created = t
		}
		if prov == model.ProviderCodex {
			switch {
			case l.Type == "session_meta":
				h.id, h.cwd = l.Payload.ID, l.Payload.Cwd
			case l.Type == "event_msg" && l.Payload.Type == "user_message" && h.prompt == "":
				h.prompt = l.Payload.Message
			}
		} else {
			h.id, h.cwd = cmp.Or(h.id, l.SessionID), cmp.Or(h.cwd, l.Cwd)
			var text string
			if l.Type == "user" && !l.IsMeta && h.prompt == "" && json.Unmarshal(l.Message.Content, &text) == nil && !strings.HasPrefix(text, "<") {
				h.prompt = text
			}
		}
		if h.id != "" && h.cwd != "" && h.prompt != "" {
			break
		}
	}
	return h
}

// webListTranscripts answers listTranscripts (gap 93): the Claude Code and
// Codex sessions on this machine, newest first, for a client to import.
func (d *Daemon) webListTranscripts(req web.WorktreeRequest) (map[string]any, error) {
	provs := []model.Provider{model.ProviderClaude, model.ProviderCodex}
	if req.Provider != "" {
		if !slices.Contains(provs, model.Provider(req.Provider)) {
			return nil, chatError{"unsupported", "pitwall imports claude and codex transcripts"}
		}
		provs = []model.Provider{model.Provider(req.Provider)}
	}
	if req.Dir != "" && !filepath.IsAbs(req.Dir) {
		return nil, invalid("dir must be an absolute path")
	}
	limit := req.Limit
	switch {
	case limit <= 0:
		limit = 50
	case limit > 500:
		limit = 500
	}
	var files []transcriptFile
	for _, p := range provs {
		files = append(files, d.transcripts(p)...)
	}
	slices.SortFunc(files, func(a, b transcriptFile) int { return b.mod.Compare(a.mod) })
	out := []map[string]any{}
	for i, f := range files {
		if len(out) == limit || i == maxHeads {
			break // shortcut: a dir filter sees the newest maxHeads files only; index them if that misses some
		}
		h := readHead(f.prov, f.path)
		if h.id == "" || h.cwd == "" {
			continue
		}
		if rel, err := filepath.Rel(req.Dir, h.cwd); req.Dir != "" && (err != nil || !filepath.IsLocal(rel) && rel != ".") {
			continue
		}
		out = append(out, map[string]any{"provider": f.prov, "path": f.path, "providerSessionId": h.id, "dir": h.cwd,
			"title": promptTitle(h.prompt), "updatedAt": session.Stamp(f.mod), "sizeBytes": f.size})
	}
	return map[string]any{"transcripts": out}, nil
}

// importTranscript answers importTranscript (gap 93): a transcript under
// transcriptRoots becomes an archived chat with the provider session's id,
// which resumes that session once it is unarchived. It reads the
// transcript once, through a handle rooted at its transcript folder, and
// nothing the transcript points to.
func (d *Daemon) importTranscript(req web.WorktreeRequest) (map[string]any, error) {
	prov := model.Provider(req.Provider)
	if prov != model.ProviderClaude && prov != model.ProviderCodex {
		return nil, chatError{"unsupported", "pitwall imports claude and codex transcripts"}
	}
	if !filepath.IsAbs(req.Path) || !strings.HasSuffix(req.Path, ".jsonl") {
		return nil, invalid("path must be a transcript file listTranscripts lists")
	}
	d.wt.mu.Lock()
	if d.wt.imports >= maxImports {
		d.wt.mu.Unlock()
		return nil, chatError{"busy", "other transcripts are importing; try again when they finish"}
	}
	d.wt.imports++
	d.wt.mu.Unlock()
	defer func() { d.wt.mu.Lock(); d.wt.imports--; d.wt.mu.Unlock() }()

	data, mod, err := d.readTranscript(prov, filepath.Clean(req.Path))
	if err != nil {
		return nil, err
	}
	head := headOf(prov, data[:min(len(data), 256<<10)])
	if head.cwd == "" || !filepath.IsAbs(head.cwd) || !validChatID(head.id) {
		return nil, invalid("the transcript names no session id and folder")
	}
	if prov == model.ProviderCodex {
		data = noLocalFiles(data)
	}
	pc := &paneChat{id: head.id, prov: prov, snap: session.Snapshot{SessionID: head.id, Provider: prov}}
	snap, _, err := pc.reduceRange(bytes.NewReader(data), 0, int64(len(data)))
	if err != nil {
		return nil, invalid("%v", err)
	}
	stamp := session.Stamp(mod)
	snap.SessionID, snap.PaneID, snap.Provider, snap.Running = head.id, head.id, prov, false
	snap.SessionState, snap.UpdatedAt = session.StateReady, stamp
	snap.PermissionMode = cmp.Or(snap.PermissionMode, "default")
	snap.InteractionMode = cmp.Or(snap.InteractionMode, interactionMode(""))
	if b, err := json.Marshal(snap); err != nil || len(b) > maxTranscript {
		return nil, chatError{"tooLarge", "the transcript makes a chat over 64 MiB"}
	}
	cfg := session.Config{Format: 1, ID: head.id, Provider: prov, Cwd: head.cwd, Resume: head.id, Model: value(snap.Model),
		Title: promptTitle(head.prompt), Created: cmp.Or(head.created, mod), Updated: mod}
	if err := d.importNew(cfg, snap); err != nil {
		return nil, err
	}
	return map[string]any{"sessionId": head.id, "imported": true}, nil
}

// maxImports is how many importTranscripts run at once.
const maxImports = 2

// readTranscript reads path whole, at most maxTranscript bytes, through
// an os.Root at the transcript folder it is in, so neither a symlink nor
// a file swapped in meanwhile leads out of that folder.
func (d *Daemon) readTranscript(prov model.Provider, path string) ([]byte, time.Time, error) {
	for _, dir := range d.transcriptRoots(prov) {
		rel, err := filepath.Rel(dir, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, time.Time{}, invalid("%v", err)
		}
		defer root.Close()
		f, err := root.Open(rel)
		if err != nil {
			return nil, time.Time{}, invalid("%v", err)
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || !fi.Mode().IsRegular() {
			return nil, time.Time{}, invalid("path must be a transcript file listTranscripts lists")
		}
		data, err := io.ReadAll(io.LimitReader(f, maxTranscript+1))
		switch {
		case err != nil:
			return nil, time.Time{}, invalid("%v", err)
		case len(data) > maxTranscript:
			return nil, time.Time{}, chatError{"tooLarge", "the transcript is over 64 MiB"}
		}
		return data, fi.ModTime(), nil
	}
	return nil, time.Time{}, invalid("path is not under %s's transcript folders", prov)
}

// noLocalFiles drops the items of Codex rollout lines that name a file on
// disk (local_image), which the parser would read and embed: an import
// reads the transcript and nothing else.
func noLocalFiles(data []byte) []byte {
	var out bytes.Buffer
	for line := range bytes.Lines(data) {
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			continue
		}
		b, err := json.Marshal(dropLocalFiles(v))
		if err != nil {
			continue
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func dropLocalFiles(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = dropLocalFiles(x)
		}
	case []any:
		out := t[:0]
		for _, x := range t {
			if m, ok := x.(map[string]any); ok && m["type"] == "local_image" {
				continue
			}
			out = append(out, dropLocalFiles(x))
		}
		return out
	}
	return v
}

// validChatID is a provider session id that is safe as a chat folder name.
func validChatID(id string) bool {
	return len(id) >= 8 && len(id) <= 128 && strings.Trim(id, "0123456789abcdefABCDEF-") == ""
}
