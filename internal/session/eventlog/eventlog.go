// Package eventlog keeps managed sessions (chats) on disk: per chat a
// config.json, a snapshot.json and an append-only events.jsonl of deltas
// since that snapshot. docs/managed-sessions.md (Storage) is the design.
package eventlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/store"
)

const (
	format = 1 // of config.json and snapshot.json

	// Compact when the log passes either, so it never grows without bound.
	dueLines = 1000
	dueBytes = 8 << 20
)

// Root is the folder that holds every chat: chats/ in config.StateDir.
func Root() string { return filepath.Join(config.StateDir(), "chats") }

// Log is one chat's open log. It is not safe for concurrent use: the chat's
// loop goroutine is the only writer of its files.
type Log struct {
	dir   string
	f     *os.File // events.jsonl
	seq   int64    // of the last delta written or compacted
	lines int      // in events.jsonl
	size  int64    // of events.jsonl
}

type snapshotFile struct {
	Format   int             `json:"format"`
	Seq      int64           `json:"seq"`
	Snapshot json.RawMessage `json:"snapshot"`
}

// Open loads the chat in dir: snapshot.json, then each events.jsonl line
// with a seq above the snapshot's, applied in order. A torn last line is
// dropped and the file truncated after the last full line, so the next
// append starts clean. A seq gap or an Apply error stops the replay there,
// keeps what applied, and logs it; the lines from there on move to
// events.jsonl.bad-<time> and the log continues from what applied.
//
// A dir with no files is a new chat: zero Config and Snapshot, seq 0. A
// config.json or snapshot.json a newer pitwall wrote is store.ErrNewer.
func Open(dir string) (*Log, session.Config, session.Snapshot, int64, error) {
	fail := func(err error) (*Log, session.Config, session.Snapshot, int64, error) {
		return nil, session.Config{}, session.Snapshot{}, 0, err
	}
	var cfg session.Config
	if _, err := readJSON(filepath.Join(dir, "config.json"), &cfg); err != nil {
		return fail(err)
	}
	if cfg.Format > format {
		return fail(fmt.Errorf("%s: %w", filepath.Join(dir, "config.json"), store.ErrNewer))
	}

	var base *session.Snapshot
	var sf snapshotFile
	found, err := readJSON(filepath.Join(dir, "snapshot.json"), &sf)
	if err != nil {
		return fail(err)
	}
	if sf.Format > format {
		return fail(fmt.Errorf("%s: %w", filepath.Join(dir, "snapshot.json"), store.ErrNewer))
	}
	if found {
		base = new(session.Snapshot)
		if err := json.Unmarshal(sf.Snapshot, base); err != nil {
			return fail(fmt.Errorf("%s: %w", filepath.Join(dir, "snapshot.json"), err))
		}
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return fail(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	// Not O_APPEND: Windows refuses to truncate a file opened for append only.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return fail(err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		f.Close()
		return fail(err)
	}

	l := &Log{dir: dir, f: f, seq: sf.Seq}
	for int(l.size) < len(data) {
		rest := data[l.size:]
		end := bytes.IndexByte(rest, '\n')
		if end < 0 {
			log.Printf("eventlog: %s: dropped a torn last line of %d bytes", path, len(rest))
			break
		}
		var d session.Delta
		if err := json.Unmarshal(rest[:end], &d); err != nil {
			log.Printf("eventlog: %s: stopped at line %d: %v", path, l.lines+1, err)
			break
		}
		if d.Seq > l.seq { // at or below: already in snapshot.json (a crash inside Compact)
			s, err := session.Apply(base, l.seq, d)
			if err != nil {
				log.Printf("eventlog: %s: stopped at line %d: %v", path, l.lines+1, err)
				break
			}
			base, l.seq = &s, d.Seq
		}
		l.size += int64(end) + 1
		l.lines++
	}
	if rest := data[l.size:]; len(rest) > 0 {
		if bytes.IndexByte(rest, '\n') >= 0 { // full lines that did not apply: keep them for a look
			bad := path + ".bad-" + strconv.FormatInt(time.Now().UnixNano(), 10)
			if err := store.WriteAtomic(bad, rest); err != nil {
				f.Close()
				return fail(fmt.Errorf("keep the lines that did not apply: %w", err))
			}
			log.Printf("eventlog: %s: moved %d bytes that did not apply to %s", path, len(rest), bad)
		}
		if err := f.Truncate(l.size); err != nil {
			f.Close()
			return fail(err)
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return fail(err)
		}
	}
	var s session.Snapshot
	if base != nil {
		s = *base
	}
	return l, cfg, s, l.seq, nil
}

// ReadConfig reads dir's config.json alone, which is all the daemon reads
// of a chat at start. A missing file is fs.ErrNotExist, one a newer pitwall
// wrote store.ErrNewer.
func ReadConfig(dir string) (session.Config, error) {
	var cfg session.Config
	path := filepath.Join(dir, "config.json")
	found, err := readJSON(path, &cfg)
	switch {
	case err != nil:
		return cfg, err
	case !found:
		return cfg, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	case cfg.Format > format:
		return cfg, fmt.Errorf("%s: %w", path, store.ErrNewer)
	}
	return cfg, nil
}

// readJSON decodes path into v and reports whether the file exists.
func readJSON(path string, v any) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return true, fmt.Errorf("%s: %w", path, err)
	}
	return true, nil
}

// Append writes ds, one line each, in one write. It syncs when a delta ends
// a turn or resolves an approval or input, so those survive a power cut.
func (l *Log) Append(ds []session.Delta) error {
	raw := make([][]byte, len(ds))
	for i, d := range ds {
		b, err := json.Marshal(d)
		if err != nil {
			return err
		}
		raw[i] = b
	}
	return l.AppendRaw(ds, raw)
}

// AppendRaw writes pre-marshaled JSON lines for ds in one write, avoiding
// redundant JSON encoding when the caller already marshaled the deltas.
func (l *Log) AppendRaw(ds []session.Delta, raw [][]byte) error {
	if len(ds) != len(raw) {
		return fmt.Errorf("eventlog: AppendRaw length mismatch (%d deltas, %d raw)", len(ds), len(raw))
	}
	total := 0
	for _, b := range raw {
		total += len(b) + 1
	}
	var buf bytes.Buffer
	buf.Grow(total)
	sync := false
	for i, d := range ds {
		buf.Write(raw[i])
		buf.WriteByte('\n')
		sync = sync || durable(d)
	}
	if _, err := l.f.WriteAt(buf.Bytes(), l.size); err != nil {
		l.f.Truncate(l.size) // a partial write must not join the next line
		return err
	}
	l.size += int64(buf.Len())
	l.lines += len(ds)
	if len(ds) > 0 {
		l.seq = ds[len(ds)-1].Seq
	}
	if sync {
		return l.Sync()
	}
	return nil
}

// durable reports whether d ends a turn or resolves an approval or input.
func durable(d session.Delta) bool {
	return d.Type == session.DeltaApprovalResolve || d.Type == session.DeltaInputResolve ||
		d.Type == session.DeltaTurn && d.Turn != nil && d.Turn.State != session.TurnRunning
}

func (l *Log) Sync() error { return l.f.Sync() }

// Due reports whether the log passed 1,000 deltas or 8 MB since the last
// Compact; the chat loop compacts then.
func (l *Log) Due() bool { return l.lines >= dueLines || l.size >= dueBytes }

// Compact writes snapshot.json at seq, then truncates events.jsonl. A crash
// between the two is safe: Open skips lines at or below the snapshot's seq.
// s must hold every delta appended so far.
func (l *Log) Compact(s session.Snapshot, seq int64) error {
	if seq < l.seq {
		return fmt.Errorf("eventlog: compact at seq %d would drop deltas up to %d", seq, l.seq)
	}
	snap, err := json.Marshal(s)
	if err != nil {
		return err
	}
	b, err := json.Marshal(snapshotFile{format, seq, snap})
	if err != nil {
		return err
	}
	if err := store.WriteAtomic(filepath.Join(l.dir, "snapshot.json"), append(b, '\n')); err != nil {
		return err
	}
	if err := l.f.Truncate(0); err != nil {
		return err
	}
	l.seq, l.lines, l.size = seq, 0, 0
	return l.Sync()
}

// WriteConfig writes config.json atomically, as format 1.
func (l *Log) WriteConfig(c session.Config) error { return WriteConfig(l.dir, c) }

// WriteConfig writes the config.json of the chat in dir, as Log's does,
// for a chat whose log is not open.
func WriteConfig(dir string, c session.Config) error {
	c.Format = format
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteAtomic(filepath.Join(dir, "config.json"), append(b, '\n'))
}

func (l *Log) Close() error { return l.f.Close() }

// Archive moves chats/<id> to chats/archive/<id> under importMu, and
// answers the chat's generation it set. Close the chat's Log first:
// Windows cannot move a folder with an open file in it.
func Archive(root, id string) (uint64, error) {
	if err := checkID(id); err != nil {
		return 0, err
	}
	importMu.Lock()
	defer importMu.Unlock()
	gen := bump(root, id)
	return gen, move(id, filepath.Join(root, id), filepath.Join(root, "archive", id))
}

// Unarchive moves chats/archive/<id> back to chats/<id>.
func Unarchive(root, id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	importMu.Lock() // ImportNew's checks of both folders must not straddle the move
	defer importMu.Unlock()
	bump(root, id)
	return move(id, filepath.Join(root, "archive", id), filepath.Join(root, id))
}

func move(id, from, to string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if _, err := os.Lstat(from); err != nil {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("eventlog: %s: %w", to, fs.ErrExist)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0700); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// checkID refuses an id that is not one plain folder name under root.
func checkID(id string) error {
	if id == "archive" || strings.HasPrefix(id, ".") || !filepath.IsLocal(id) || filepath.Base(id) != id { // dot names are import's and Trash's
		return fmt.Errorf("eventlog: bad chat id %q", id)
	}
	return nil
}

// importMu is held by every writer of chats/<id> and chats/archive/<id>:
// Import, ImportNew, Archive, Unarchive and Trash.
var importMu sync.Mutex

// Import writes an archived chat from aide's own store (ENG-2707):
// config.json and snapshot.json at seq 1 in chats/archive/<id>, through a
// folder renamed into place, so a crash leaves the old copy or none. A live
// chat, or an archived one pitwall made itself, stays as it is and Import
// reports false; an archived import is replaced, so aide's newer copy wins.
func Import(root string, cfg session.Config, s session.Snapshot) (bool, error) {
	return importChat(root, cfg, s, true)
}

// ImportNew is Import that replaces nothing: with any chat folder at the
// id, live or archived, it reports false. Its chat is not Imported, so a
// later Import does not replace it either.
func ImportNew(root string, cfg session.Config, s session.Snapshot) (bool, error) {
	return importChat(root, cfg, s, false)
}

func importChat(root string, cfg session.Config, s session.Snapshot, replace bool) (bool, error) {
	if err := checkID(cfg.ID); err != nil {
		return false, err
	}
	importMu.Lock()
	defer importMu.Unlock()
	bump(root, cfg.ID) // before anything is written: a failed import may leave half a folder
	if _, err := os.Lstat(filepath.Join(root, cfg.ID)); !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	dir := filepath.Join(root, "archive", cfg.ID)
	if _, err := os.Lstat(dir); !replace && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	old, err := ReadConfig(dir)
	switch {
	case err == nil && !old.Imported:
		return false, nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false, err
	}
	tmp := filepath.Join(root, "archive", ".import-"+cfg.ID)
	gone := filepath.Join(root, "archive", ".replaced-"+cfg.ID)
	for _, p := range []string{tmp, gone} { // what a crash left
		if err := os.RemoveAll(p); err != nil {
			return false, err
		}
	}
	if err := os.MkdirAll(tmp, 0700); err != nil {
		return false, err
	}
	l := &Log{dir: tmp}
	cfg.Imported, cfg.ImportedCwd = replace, true
	if err := l.WriteConfig(cfg); err != nil {
		return false, err
	}
	snap, err := json.Marshal(s)
	if err != nil {
		return false, err
	}
	b, err := json.Marshal(snapshotFile{format, 1, snap})
	if err != nil {
		return false, err
	}
	if err := store.WriteAtomic(filepath.Join(tmp, "snapshot.json"), append(b, '\n')); err != nil {
		return false, err
	}
	if old.ID != "" {
		if err := os.Rename(dir, gone); err != nil {
			return false, err
		}
	}
	if err := os.Rename(tmp, dir); err != nil {
		return false, err
	}
	return true, os.RemoveAll(gone)
}

// ReadArchivedConfig is archived chat id's config.json alone.
func ReadArchivedConfig(root, id string) (session.Config, error) {
	if err := checkID(id); err != nil {
		return session.Config{}, err
	}
	return ReadConfig(filepath.Join(root, "archive", id))
}

// ReadArchived loads archived chat id to read it; fs.ErrNotExist when
// there is none.
func ReadArchived(root, id string) (session.Config, session.Snapshot, int64, error) {
	if err := checkID(id); err != nil {
		return session.Config{}, session.Snapshot{}, 0, err
	}
	dir := filepath.Join(root, "archive", id)
	// Open makes the folder it is given, so look first, under importMu: a
	// Trash between the look and Open would leave a folder without config.json.
	importMu.Lock()
	defer importMu.Unlock()
	if _, err := os.Lstat(filepath.Join(dir, "config.json")); err != nil {
		return session.Config{}, session.Snapshot{}, 0, err
	}
	l, cfg, s, seq, err := Open(dir)
	if err != nil {
		return cfg, s, seq, err
	}
	return cfg, s, seq, l.Close()
}

// Archived reads config.json of each archived chat. One that does not
// read is left out and logged.
func Archived(root string) []session.Config {
	entries, err := os.ReadDir(filepath.Join(root, "archive"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("eventlog: archived chats: %q", err)
	}
	var out []session.Config
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") { // an import under way
			continue
		}
		cfg, err := ReadConfig(filepath.Join(root, "archive", e.Name()))
		if err != nil || cfg.ID != e.Name() {
			log.Printf("eventlog: archived chat %s: %q", e.Name(), err)
			continue
		}
		out = append(out, cfg)
	}
	return out
}
