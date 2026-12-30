// Package store saves daemon state to disk and plans how to bring panes back
// after a restart.
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
)

// Pane.LimitResume is optional in format 10; missing records arm no resume.
// Pane.History is optional in format 10; files without it restore without history.
// Tab search adds an optional State.Closed to version 10: files without it
// load with no closed tabs, and an older pitwall ignores it.
// The sidebar inbox adds optional Workspace.Settled, SnoozedUntil and
// SnoozedAt to version 10; files without them load as neither settled nor
// snoozed, and an older pitwall ignores them.
// The agent switcher adds an optional Workspace.FocusedAt to version 10;
// files without it list tabs as never focused.
// Queue schedules add optional Task.NextStart and Task.Repeat fields.
// Missing fields decode to zero for immediate, one-shot tasks.
// Fresh task worktrees add optional Task.FreshWorktree and Workspace.TaskRun fields.
// Missing fields keep ordinary tasks and worktree tabs.
// Account profiles add optional Workspace.Profile and Task.Profile fields
// to version 8. Missing fields decode to "", preserving older state files.
// formatVersion 11 moved each pane's History.Data to a file in historyDir,
// named by its SHA-256 and listed in histories, so a save writes only
// history that changed; version 10 files with inline History still load;
// formatVersion 10 added Pane.ResumeCmd for self-reported agents;
// formatVersion 9 added Workspace.Chat;
// formatVersion 8 added Pane.Held;
// formatVersion 7 added sessions, which own the tabs, groups and order;
// formatVersion 6 added State.Order and dropped generated tab names;
// formatVersion 5 made each tab a workspace of its own; version 4 added Workspace.NameSet and Label and Pane.Prompt; version
// 3 moved Workspace.Layout into Tabs and renamed Archived to Detached;
// version 2 added Workspace.WorktreeRoot. Older files are migrated once on
// load.
const formatVersion = 11

type snapshot struct {
	FormatVersion int `json:"format_version"`
	// Histories names each pane's history file in historyDir. Save always
	// writes it, null when empty, between FormatVersion and State, so
	// historyRefs can stop reading at State.
	Histories map[string]string `json:"histories"`
	State     *model.State      `json:"state"`
}

// Path is state.json in config.StateDir.
func Path() string { return filepath.Join(config.StateDir(), "state.json") }

// Save writes atomically (temp file + rename). It also copies a save with
// tabs to SnapshotDir at most every SnapshotEvery, and before a save without
// tabs replaces one with tabs, it copies the one on disk there, so a failed
// restore or a bad start cannot leave no good copy. Pane history goes to
// files in historyDir, written before the state that names them and only
// when no file holds that history yet.
func Save(path string, s model.State) error {
	s.Panes = slices.Clone(s.Panes)
	for i := range s.Panes {
		p := &s.Panes[i]
		if p.Provider != model.ProviderClaude || p.SessionID == "" || p.Transcript == "" || p.Exited {
			continue
		}
		info, err := os.Stat(p.Transcript)
		if !errors.Is(err, os.ErrNotExist) && !(err == nil && info.Mode().IsRegular() && info.Size() == 0) {
			continue
		}
		// A SessionStart hook names an id before Claude writes a conversation.
		cmd := RestoreCmd(*p)
		if len(cmd) >= 3 && cmd[len(cmd)-2] == "--resume" {
			p.Cmd = slices.Clone(cmd[:len(cmd)-2])
			p.SessionID, p.Held = "", false
		}
	}
	refs, clean, err := saveHistory(path, s.Panes)
	if err != nil {
		return err
	}
	data, err := json.Marshal(snapshot{formatVersion, refs, &s}) // compact: about a sixth fewer bytes to write than indented
	if err != nil {
		return err
	}
	data = append(data, '\n')
	// why: a snapshot is a spare copy; failing one must not stop the save.
	if len(s.Workspaces) > 0 {
		if newest(path).Before(time.Now().Add(-SnapshotEvery)) {
			clean = true // keep may drop the last snapshot naming a history file
			if err := keep(path, data); err != nil {
				log.Printf("state snapshot: %q", err)
			}
		}
	} else {
		clean = true
		if err := KeepFile(path); err != nil {
			log.Printf("state snapshot: %q", err)
		}
	}
	if err := WriteAtomic(path, data); err != nil {
		return err
	}
	// shortcut: history of a closed pane stays until the next save that writes history or a snapshot.
	if clean {
		cleanHistory(path)
	}
	return nil
}

// historyDir holds the pane history files of the state file or snapshot at
// file: snapshots share the state file's.
func historyDir(file string) string {
	dir := filepath.Dir(file)
	if filepath.Base(dir) == "snapshots" {
		dir = filepath.Dir(dir)
	}
	return filepath.Join(dir, "history")
}

// saveHistory moves each pane's History.Data to a file in historyDir named
// by its SHA-256, writing the files that do not exist yet, and returns the
// names by pane id and whether it wrote one. A file is complete once it has
// its name (WriteAtomic), and is never rewritten, so the state that names it
// can never point at a partial file.
func saveHistory(path string, panes []model.Pane) (map[string]string, bool, error) {
	dir := historyDir(path)
	_, err := os.Stat(dir)
	created := errors.Is(err, os.ErrNotExist)
	var refs map[string]string
	wrote := false
	for i := range panes {
		p := &panes[i]
		if p.History == nil || len(p.History.Data) == 0 {
			continue
		}
		sum := sha256.Sum256(p.History.Data)
		name := hex.EncodeToString(sum[:]) + ".gz"
		file := filepath.Join(dir, name)
		// A file of the wrong size was damaged outside pitwall: write it again.
		if fi, err := os.Stat(file); errors.Is(err, os.ErrNotExist) || err == nil && fi.Size() != int64(len(p.History.Data)) {
			if err := writeAtomic(file, p.History.Data, false); err != nil {
				return nil, false, fmt.Errorf("save pane history: %w", err)
			}
			wrote = true
		} else if err != nil {
			return nil, false, fmt.Errorf("save pane history: %w", err)
		}
		h := *p.History
		h.Data = nil
		p.History = &h
		if refs == nil {
			refs = map[string]string{}
		}
		refs[p.ID] = name
	}
	// why: a rename whose folder sync failed in an earlier save is not on
	// disk yet either, so every save that names a file syncs the folder.
	if refs != nil {
		if err := syncDir(dir); err != nil {
			return nil, false, fmt.Errorf("save pane history: %w", err)
		}
		if created {
			if err := syncDir(filepath.Dir(dir)); err != nil {
				return nil, false, fmt.Errorf("save pane history: %w", err)
			}
		}
	}
	return refs, wrote, nil
}

// historyName reports whether name is a history file name saveHistory makes.
func historyName(name string) bool {
	hash, ok := strings.CutSuffix(name, ".gz")
	if !ok || len(hash) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil && strings.ToLower(hash) == hash
}

// loadHistory puts back the History.Data that the file at file keeps in
// historyDir. A missing or unreadable history file costs its pane the
// history, not the tab.
func loadHistory(file string, s *model.State, refs map[string]string) {
	dir := historyDir(file)
	for i := range s.Panes {
		p := &s.Panes[i]
		name, ok := refs[p.ID]
		if !ok || p.History == nil {
			continue
		}
		var data []byte
		err := fmt.Errorf("bad history file name %q", name)
		if historyName(name) {
			data, err = os.ReadFile(filepath.Join(dir, name))
		}
		if err != nil {
			log.Printf("pane %s: load history: %q", p.ID, err)
			p.History = nil
			continue
		}
		h := *p.History
		h.Data = data
		p.History = &h
	}
}

// cleanHistory removes the history files that neither a snapshot nor a
// file named path* (the state, path.prev, set-aside path.bad-*) names. It
// removes none when the state, a snapshot or the snapshot folder cannot be
// read, or when a path* file cannot be read; a path* file that reads but is
// not a state file (a damaged .bad-*, a stray state.json.lock) never loads,
// so its names do not count.
func cleanHistory(path string) {
	dir := historyDir(path)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return
	}
	stateDir, base := filepath.Split(path)
	var files []string
	siblings, err := os.ReadDir(stateDir)
	if err != nil {
		log.Printf("clean history: %q", err)
		return
	}
	for _, e := range siblings {
		if strings.HasPrefix(e.Name(), base) && e.Type().IsRegular() {
			files = append(files, filepath.Join(stateDir, e.Name()))
		}
	}
	snaps, err := listSnapshots(path)
	if err != nil {
		log.Printf("clean history: %q", err)
		return
	}
	for _, n := range snaps {
		files = append(files, filepath.Join(SnapshotDir(path), n))
	}
	used := map[string]bool{}
	for _, f := range files {
		refs, err := historyRefs(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if errors.Is(err, errNotState) && f != path && filepath.Dir(f) == filepath.Clean(stateDir) {
			log.Printf("clean history: skipping %s: %q", f, err)
			continue
		}
		if err != nil {
			log.Printf("clean history: %s: %q", f, err)
			return
		}
		for _, name := range refs {
			used[name] = true
		}
	}
	var unused []string
	for _, e := range entries {
		if n := e.Name(); historyName(n) && !used[n] {
			unused = append(unused, n)
		}
	}
	if len(unused) == 0 {
		return
	}
	// why: a snapshot whose removal is not on disk yet could come back
	// after a crash and name a file removed here.
	if err := syncDir(SnapshotDir(path)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("clean history: %q", err)
		return
	}
	for _, n := range unused {
		if err := os.Remove(filepath.Join(dir, n)); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("clean history: %q", err)
		}
	}
}

// errNotState is historyRefs' error for a file it read that is not a
// state file.
var errNotState = errors.New("not a state file")

// readErr keeps the error of the last read that failed, so historyRefs can
// tell an I/O error from a file that does not decode.
type readErr struct {
	r   io.Reader
	err error
}

func (r *readErr) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// historyRefs reads the history file names of the state file or snapshot at
// file. It stops at the state, which Save writes after them: a file with no
// names before its state must say it is format 10 or older, which had none.
func historyRefs(file string) (map[string]string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := &readErr{r: f}
	bad := func(err error) error {
		if r.err != nil {
			return r.err
		}
		return fmt.Errorf("%w: %v", errNotState, err)
	}
	dec := json.NewDecoder(r)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, bad(err)
	}
	version := 0
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, bad(err)
		}
		switch key {
		case "histories":
			var refs map[string]string
			if err := dec.Decode(&refs); err != nil {
				return nil, bad(err)
			}
			return refs, nil
		case "state":
			if version < 1 || version > 10 {
				return nil, fmt.Errorf("state before histories in format version %d", version)
			}
			return nil, nil
		case "format_version":
			if err := dec.Decode(&version); err != nil {
				return nil, bad(err)
			}
			continue
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, bad(err)
		}
	}
	return nil, nil
}

// Snapshots is how many copies of saved state SnapshotDir keeps, and
// SnapshotEvery how far apart Save takes them: 12 hours' worth.
const (
	Snapshots     = 48
	SnapshotEvery = 15 * time.Minute
)

// SnapshotDir holds the snapshots of the state file at path, named
// state-<time>.json, oldest first by name.
func SnapshotDir(path string) string { return filepath.Join(filepath.Dir(path), "snapshots") }

// ListSnapshots returns the snapshot file names in SnapshotDir(path),
// oldest first.
func ListSnapshots(path string) []string {
	names, _ := listSnapshots(path)
	return names
}

// listSnapshots is ListSnapshots with the error of a snapshot folder that
// exists but cannot be read.
func listSnapshots(path string) ([]string, error) {
	entries, err := os.ReadDir(SnapshotDir(path))
	if errors.Is(err, os.ErrNotExist) {
		// why: Windows reports a file in the folder's place as "path not found"; absent means Lstat agrees.
		if _, lerr := os.Lstat(SnapshotDir(path)); !errors.Is(lerr, os.ErrNotExist) {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, "state-") && strings.HasSuffix(n, ".json") {
			names = append(names, n)
		}
	}
	return names, nil // ReadDir sorts by name, and names sort by time
}

// newest is when the newest snapshot was taken, zero when there is none.
// ponytail: a clock set back holds off snapshots until it passes the newest again.
func newest(path string) time.Time {
	names := ListSnapshots(path)
	if len(names) == 0 {
		return time.Time{}
	}
	fi, err := os.Stat(filepath.Join(SnapshotDir(path), names[len(names)-1]))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// KeepFile copies the state file at path to SnapshotDir when it loads and
// has tabs; a missing, empty or unreadable file is not copied.
func KeepFile(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if s, _, err := parse(data, ""); err != nil || len(s.Workspaces) == 0 {
		return nil
	}
	return keep(path, data)
}

// SnapshotTabs is how many tabs the snapshot name holds, or why it does not load.
func SnapshotTabs(path, name string) (int, error) {
	data, err := readSnapshot(path, name)
	if err != nil {
		return 0, err
	}
	s, _, err := parse(data, "")
	return len(s.Workspaces), err
}

// RestoreSnapshot replaces the state file at path with the snapshot name,
// after KeepFile copies the file it replaces. It refuses a snapshot that does
// not load or has no tabs. The daemon must not be running: its next save
// would replace the restored file.
func RestoreSnapshot(path, name string) error {
	data, err := readSnapshot(path, name)
	if err != nil {
		return err
	}
	s, _, err := parse(data, "")
	if err != nil {
		return err
	}
	if len(s.Workspaces) == 0 {
		return fmt.Errorf("%s has no tabs", name)
	}
	if err := KeepFile(path); err != nil {
		return fmt.Errorf("keep the current state: %w", err)
	}
	return WriteAtomic(path, data)
}

// readSnapshot reads the snapshot name, which must be one ListSnapshots
// returns, so it cannot name a file outside SnapshotDir.
func readSnapshot(path, name string) ([]byte, error) {
	if !slices.Contains(ListSnapshots(path), name) {
		return nil, fmt.Errorf("no snapshot %q in %s", name, SnapshotDir(path))
	}
	return os.ReadFile(filepath.Join(SnapshotDir(path), name))
}

// keep writes data to SnapshotDir(path) atomically and removes the oldest
// snapshots past Snapshots.
func keep(path string, data []byte) error {
	dir := SnapshotDir(path)
	at := time.Now()
	name := ""
	for {
		name = "state-" + at.Format("20060102-150405.000") + ".json"
		_, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return err
		}
		at = at.Add(time.Millisecond)
	}
	if err := WriteAtomic(filepath.Join(dir, name), data); err != nil {
		return err
	}
	names := ListSnapshots(path)
	for _, n := range names[:max(0, len(names)-Snapshots)] {
		if err := os.Remove(filepath.Join(dir, n)); err != nil {
			return err
		}
	}
	return nil
}

// WriteAtomic writes data to path through a temp file and a rename, so a
// crash leaves the old file or the new one. The file is 0600. An error that
// is ErrUnsynced came after the rename.
func WriteAtomic(path string, data []byte) error { return writeAtomic(path, data, true) }

// writeAtomic is WriteAtomic; without sync, the caller syncs the folder.
func writeAtomic(path string, data []byte, sync bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	if !sync {
		return nil
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("%w: %w", ErrUnsynced, err)
	}
	return nil
}

// ErrUnsynced is WriteAtomic's error when path holds the new data but the
// folder did not sync, so a power cut may bring the old data back.
var ErrUnsynced = errors.New("written, but the folder did not sync")

// syncDir makes the renames in dir durable. A variable so tests can fail it.
var syncDir = func(dir string) error {
	// Windows can't fsync a directory (Access is denied); NTFS journals the rename.
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// ErrNewer is Load's error for a file a newer pitwall saved.
var ErrNewer = errors.New("saved by a newer pitwall")

// Load returns an empty state and nil when the file does not exist. Before
// it migrates an older file, which the next Save rewrites in a format an
// older pitwall cannot read, it copies the file to path.prev.
func Load(path string) (model.State, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return model.State{}, nil
	}
	if err != nil {
		return model.State{}, err
	}
	s, version, err := parse(data, path)
	if err != nil {
		return model.State{}, err
	}
	if version < formatVersion {
		if err := WriteAtomic(path+".prev", data); err != nil {
			return model.State{}, fmt.Errorf("keep the old state: %w", err)
		}
	}
	return s, nil
}

// Open is Load for the daemon, which starts whatever the file holds. It
// moves a file Load refuses to path.bad-<time> and returns an empty state
// whose Notice says why and where the file went. Set-aside files that load
// now, such as one a newer pitwall saved before this one was updated, join
// the state (see restore). Open fails only when it cannot move a bad file
// aside, so that no save overwrites it.
func Open(path string) (model.State, error) {
	s, err := Load(path)
	if err == nil {
		// why: the panes this start restores may fail and close their tabs,
		// and the next save would replace the file they came from.
		if len(s.Workspaces) > 0 {
			if err := KeepFile(path); err != nil {
				log.Printf("state snapshot: %q", err)
			}
		}
		s.Notice = restore(path, &s)
		return s, nil
	}
	bad, merr := setAside(path)
	if merr != nil {
		return model.State{}, fmt.Errorf("%w; moving it aside: %w", err, merr)
	}
	log.Printf("state: %q; moved the file to %s and started without saved tabs", err, bad)
	bad = model.ShortPath(bad)
	if errors.Is(err, ErrNewer) {
		return model.State{Notice: "Your saved tabs were saved by a newer pitwall, so this one started without them. " +
			"Update pitwall and restart it to get them back. Until then they are kept in " + bad + "."}, nil
	}
	return model.State{Notice: fmt.Sprintf("Your saved tabs could not be read because the file is damaged (%v), so pitwall started without them. "+
		"The file is kept in %s.", err, bad)}, nil
}

// setAside renames path to path.bad-<time>, with -2, -3... after the time
// when an earlier file has that name, and returns the new name.
func setAside(path string) (string, error) {
	stamp := path + ".bad-" + time.Now().Format("20060102-150405")
	name := stamp
	for n := 2; ; n++ {
		if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
			break
		}
		name = stamp + "-" + strconv.Itoa(n)
	}
	return name, os.Rename(path, name)
}

// restore adds to s the sessions, tabs and panes of every path.bad-* file
// that loads now; one that still does not stays for a later pitwall or the
// user. It saves s, renames each file it took to path.restored-*, and
// returns the notice for them, "" when there were none.
func restore(path string, s *model.State) string {
	dir, base := filepath.Split(path)
	entries, _ := os.ReadDir(dir)
	var took []string
	tabs := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), base+".bad-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if old, _, err := parse(data, filepath.Join(dir, e.Name())); err == nil {
			tabs += merge(s, old)
			took = append(took, e.Name())
		}
	}
	if len(took) == 0 {
		return ""
	}
	log.Printf("state: restored %d tabs from %s", tabs, strings.Join(took, ", "))
	// why: until the merged state is on disk, the files must stay to restore again.
	if err := Save(path, *s); err != nil {
		log.Printf("save restored state: %q", err)
	} else {
		for _, name := range took {
			if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, strings.Replace(name, ".bad-", ".restored-", 1))); err != nil {
				log.Printf("restore state: %q", err)
			}
		}
	}
	return fmt.Sprintf("Restored %d saved tabs from %s.", tabs, strings.Join(took, ", "))
}

// merge adds old's sessions, groups, tabs and panes to s, numbering a
// session whose name s already has, and returns how many tabs it added. A
// file whose tabs s has, restored once before a crash, adds nothing.
func merge(s *model.State, old model.State) int {
	if slices.ContainsFunc(old.Workspaces, func(w model.Workspace) bool {
		return slices.ContainsFunc(s.Workspaces, func(o model.Workspace) bool { return o.ID == w.ID })
	}) {
		return 0
	}
	if s.Daemon == "" {
		s.Daemon = old.Daemon
	}
	for _, se := range old.Sessions {
		name := se.Name
		for n := 2; s.SessionNamed(se.Name) != nil; n++ {
			se.Name = name + "-" + strconv.Itoa(n)
		}
		s.Sessions = append(s.Sessions, se)
	}
	s.Projects = append(s.Projects, old.Projects...)
	s.Workspaces = append(s.Workspaces, old.Workspaces...)
	s.Panes = append(s.Panes, old.Panes...)
	return len(old.Workspaces)
}

// parse decodes and migrates a saved file and returns its format version.
// With the file's path it also loads the pane history kept in historyDir.
func parse(data []byte, file string) (model.State, int, error) {
	var saved snapshot
	if err := json.Unmarshal(data, &saved); err != nil {
		return model.State{}, 0, fmt.Errorf("load state: %w", err)
	}
	if saved.FormatVersion > formatVersion {
		return model.State{}, 0, fmt.Errorf("load state: format version %d: %w", saved.FormatVersion, ErrNewer)
	}
	if saved.FormatVersion < 1 {
		return model.State{}, 0, fmt.Errorf("unsupported state format version %d", saved.FormatVersion)
	}
	if saved.State == nil {
		return model.State{}, 0, errors.New("load state: missing state")
	}
	if saved.FormatVersion == 1 {
		migrateWorktrees(saved.State)
	}
	if saved.FormatVersion < 3 {
		if err := migrateTabs(data, saved.State); err != nil {
			return model.State{}, 0, err
		}
	}
	if saved.FormatVersion < 4 {
		migrateNameSet(saved.State)
	}
	if saved.FormatVersion < 5 {
		splitTabs(saved.State)
	}
	if saved.FormatVersion < 6 {
		// No order yet: the session's TopOrder implies the old one,
		// ungrouped tabs, then groups.
		for i := range saved.State.Workspaces {
			if w := &saved.State.Workspaces[i]; !w.NameSet {
				w.Name = ""
			}
		}
	}
	if saved.FormatVersion < 7 {
		if err := migrateSessions(data, saved.FormatVersion, saved.State); err != nil {
			return model.State{}, 0, err
		}
	}
	if saved.FormatVersion < 8 {
		migrateHeld(saved.State)
	}
	if file != "" && len(saved.Histories) > 0 {
		loadHistory(file, saved.State, saved.Histories)
	}
	return *saved.State, saved.FormatVersion, nil
}

// migrateHeld marks the panes `pitwall new -- cmd` opened before Held was
// saved, so a restart does not run their commands again. Only NewSession.Cmd
// gave a pane a command: pitwall's own clients open every other pane with a
// shell. A pane whose agent session is known keeps resuming unheld, as it did.
func migrateHeld(s *model.State) {
	for i := range s.Panes {
		if p := &s.Panes[i]; len(p.Cmd) > 0 && !Resumes(*p) {
			p.Held = true
		}
	}
}

// Resumes reports whether RestoreCmd brings p back as a resumed agent
// session rather than its original command.
func Resumes(p model.Pane) bool {
	if p.SessionID != "" && p.SessionID == ForkSource(p) {
		return false
	}
	if model.ReportedName(p.Provider) != "" {
		return len(p.ResumeCmd) > 0
	}
	switch p.Provider {
	case model.ProviderClaude, model.ProviderCodex, model.ProviderPi, model.ProviderOmp, model.ProviderGemini, model.ProviderOpenCode, model.ProviderCursor, model.ProviderAntigravity:
		return p.SessionID != ""
	}
	return false
}

// migrateSessions puts every tab and group of an older file into one
// session named "main", which takes over the file's top-level order.
// State.Order left model.State, so it is read from the raw file.
func migrateSessions(data []byte, version int, s *model.State) error {
	if len(s.Workspaces) == 0 && len(s.Projects) == 0 {
		return nil
	}
	var old struct {
		State struct{ Order []string }
	}
	if version >= 6 {
		if err := json.Unmarshal(data, &old); err != nil {
			return fmt.Errorf("load state: %w", err)
		}
	}
	main := model.Session{ID: newID(), Name: "main", Order: old.State.Order}
	for _, w := range s.Workspaces {
		if w.UpdatedAt.After(main.UsedAt) {
			main.UsedAt = w.UpdatedAt
		}
	}
	for i := range s.Workspaces {
		s.Workspaces[i].SessionID = main.ID
	}
	for i := range s.Projects {
		s.Projects[i].SessionID = main.ID
	}
	s.Sessions = []model.Session{main}
	return nil
}

// RestoreCmd is the argv that brings a pane back: a resumed agent session
// when one is known, otherwise the original command. A resumed agent keeps
// the permission mode its hooks last reported (Pane.AgentMode) unless its
// command already sets its permissions.
// Adapted from tuios (MIT): internal/session/agent_resume.go
func RestoreCmd(p model.Pane) []string { return restoreCmd(p, false, nil) }

// ForkCmd resumes a Claude Code or Codex conversation with a new session id.
// Codex keeps its directory selector and drops its managed-worktree flag.
func ForkCmd(p model.Pane) ([]string, error) {
	if p.Provider == "" || p.Provider == model.ProviderTerminal {
		return nil, fmt.Errorf("pane %s: no agent is running in this pane", p.ID)
	}
	if p.Provider != model.ProviderClaude && p.Provider != model.ProviderCodex {
		return nil, fmt.Errorf("pane %s: cannot fork agent %q; only Claude Code and Codex support terminal forks", p.ID, p.Provider)
	}
	if p.SessionID == "" || p.SessionID == ForkSource(p) {
		return nil, fmt.Errorf("pane %s: %s has no stored session id yet for its own conversation", p.ID, p.Provider)
	}
	return restoreCmd(p, true, nil), nil
}

// CodexCwd is the directory selector that a resumed Codex command keeps.
func CodexCwd(p model.Pane) string {
	var dir string
	if p.Provider == model.ProviderCodex {
		restoreCmd(p, true, &dir)
	}
	return dir
}

// ForkCmdIn replaces Codex's directory selector with dir.
func ForkCmdIn(p model.Pane, dir string) ([]string, error) {
	cmd, err := ForkCmd(p)
	if err != nil || p.Provider != model.ProviderCodex {
		return cmd, err
	}
	var source string
	cmd = restoreCmd(p, true, &source)
	return slices.Insert(cmd, len(cmd)-1, "--cd", dir), nil
}

// ForkSource is the source id in an argv built by ForkCmd, or empty.
func ForkSource(p model.Pane) string {
	n := len(p.Cmd)
	if n == 0 || filepath.Base(p.Cmd[0]) != string(p.Provider) {
		return ""
	}
	if n >= 4 && p.Provider == model.ProviderClaude && p.Cmd[n-3] == "--fork-session" && p.Cmd[n-2] == "--resume" {
		return p.Cmd[n-1]
	}
	if n >= 3 && p.Provider == model.ProviderCodex && p.Cmd[1] == "fork" {
		return p.Cmd[n-1]
	}
	return ""
}

func restoreCmd(p model.Pane, fork bool, cwd *string) []string {
	if model.ReportedName(p.Provider) != "" && Resumes(p) {
		return slices.Clone(p.ResumeCmd)
	}
	if !Resumes(p) {
		return p.Cmd
	}
	binary := string(p.Provider)
	switch p.Provider {
	case model.ProviderCursor:
		binary = "cursor-agent"
	case model.ProviderAntigravity:
		binary = "agy"
	}
	var args []string
	// Hooks identify the agent inside a pane, not the command that launched it.
	// Reusing a shell or wrapper can execute the original script again.
	if len(p.Cmd) > 0 && (filepath.Base(p.Cmd[0]) == binary || p.Provider == model.ProviderCursor && filepath.Base(p.Cmd[0]) == "agent" ||
		p.Provider == model.ProviderAntigravity && filepath.Base(p.Cmd[0]) == "antigravity") {
		binary, args = p.Cmd[0], p.Cmd[1:]
	}
	cmd := []string{binary}
	if p.Provider == model.ProviderClaude {
		cmd = claudeFlags(cmd, args)
		// "default" is passed too: settings may make bypass the default
		// mode, which the user had left.
		if !hasFlag(cmd[1:], "--dangerously-skip-permissions", "--permission-mode") {
			switch p.AgentMode {
			case "bypassPermissions":
				cmd = append(cmd, "--dangerously-skip-permissions")
			case "default", "manual", "auto", "acceptEdits", "plan", "dontAsk":
				cmd = append(cmd, "--permission-mode", p.AgentMode)
			}
		}
		if fork {
			cmd = append(cmd, "--fork-session")
		}
		return append(cmd, "--resume", p.SessionID)
	}
	switch p.Provider {
	case model.ProviderPi:
		return append(piFlags(cmd, args), "--session", p.SessionID)
	case model.ProviderOmp:
		// why: omp's --plan takes whatever follows it, so the session id goes first, never after a kept flag.
		return keepFlags(append(cmd, "--resume", p.SessionID), args, ompOptions)
	case model.ProviderGemini:
		return append(keepFlags(cmd, args, geminiOptions), "--resume", p.SessionID)
	case model.ProviderOpenCode:
		return append(keepFlags(cmd, args, openCodeOptions), "--session", p.SessionID)
	case model.ProviderCursor:
		// why: the Cursor CLI's options are not documented in full, so none are carried over.
		return append(cmd, "--resume", p.SessionID)
	case model.ProviderAntigravity:
		return append(keepFlags(cmd, args, agyOptions), "--conversation", p.SessionID)
	}
	if fork {
		cmd = append(cmd, "fork")
	} else {
		cmd = append(cmd, "resume")
	}
	// codex resume accepts these options from codex --help. Positional
	// prompts and old resume selectors must not select a different session.
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		flag, value, attached := strings.Cut(args[i], "=")
		switch flag {
		case "-c", "--config", "-m", "--model", "-p", "--profile",
			"-s", "--sandbox", "-a", "--ask-for-approval", "-C", "--cd",
			"--add-dir", "--enable", "--disable", "--local-provider",
			"--remote", "--remote-auth-token-env":
			if !attached && (i+1 >= len(args) || args[i+1] == "--") {
				break // the value flag would take the session id
			}
			if cwd != nil && (flag == "-C" || flag == "--cd") {
				if !attached {
					i++
					value = args[i]
				}
				*cwd = value
				continue
			}
			cmd = append(cmd, args[i])
			if !attached {
				i++
				cmd = append(cmd, args[i])
			}
		case "--oss", "--approve-for-me", "--dangerously-bypass-approvals-and-sandbox",
			"--dangerously-bypass-hook-trust", "--search", "--no-alt-screen",
			"--no-daemon", "--strict-config", "--worktree":
			if !fork || flag != "--worktree" {
				cmd = append(cmd, args[i])
			}
		case "-i", "--image":
			// Images belong to the initial prompt, not the restored session.
			if !attached {
				for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i++
				}
			}
		default:
			// Clap also accepts attached short-option values, such as -mMODEL.
			if cwd != nil && strings.HasPrefix(args[i], "-C") {
				*cwd = strings.TrimPrefix(args[i][2:], "=")
				continue
			}
			if len(args[i]) > 2 && args[i][0] == '-' && strings.IndexByte("cmpsaC", args[i][1]) >= 0 {
				cmd = append(cmd, args[i])
			}
		}
	}
	// Codex reports Claude's mode names. Only the full bypass has one codex
	// flag; the others depend on its config, which the command already
	// carries.
	if kept := cmd[2:]; p.AgentMode == "bypassPermissions" && !hasFlag(kept, "--dangerously-bypass-approvals-and-sandbox", "-s", "--sandbox", "-a", "--ask-for-approval") &&
		!slices.ContainsFunc(kept, func(a string) bool { return len(a) > 2 && (a[:2] == "-s" || a[:2] == "-a") }) {
		cmd = append(cmd, "--dangerously-bypass-approvals-and-sandbox")
	}
	return append(cmd, p.SessionID)
}

// cliOpt is one option of an agent's CLI: the values it takes, '1' one,
// '!' the next argument whatever it is, "--" included, '+' one or more,
// '?' an optional one, 0 none, and whether a resumed session keeps it.
type cliOpt struct {
	values byte
	keep   bool
}

// claudeOptions are the options of `claude --help` (2.1.289). A resume drops
// session selectors, print mode and its options, and one-off actions such as
// --worktree and --bg.
var claudeOptions = map[string]cliOpt{
	"--add-dir": {'+', true}, "--agent": {'1', true}, "--agents": {'1', true},
	"--allow-dangerously-skip-permissions": {0, true}, "--allowedTools": {'+', true}, "--allowed-tools": {'+', true},
	"--append-system-prompt": {'1', true}, "--autocompact": {'1', true}, "--ax-screen-reader": {0, true},
	"--bare": {0, true}, "--betas": {'+', true}, "--brief": {0, true}, "--chrome": {0, true},
	"--dangerously-skip-permissions": {0, true}, "-d": {'?', true}, "--debug": {'?', true}, "--debug-file": {'1', true},
	"--disable-slash-commands": {0, true}, "--disallowedTools": {'+', true}, "--disallowed-tools": {'+', true},
	"--effort": {'1', true}, "--exclude-dynamic-system-prompt-sections": {0, true}, "--fallback-model": {'1', true},
	"--ide": {0, true}, "--mcp-config": {'+', true}, "--model": {'1', true}, "--no-chrome": {0, true},
	"--permission-mode": {'1', true}, "--plugin-dir": {'1', true}, "--plugin-url": {'1', true},
	"--remote-control": {'?', true}, "--remote-control-session-name-prefix": {'1', true}, "--restricted": {0, true},
	"--safe-mode": {0, true}, "--setting-sources": {'1', true}, "--settings": {'1', true},
	"--strict-mcp-config": {0, true}, "--system-prompt": {'1', true}, "--system-prompt-snapshot": {'1', true},
	"--tools": {'+', true}, "--verbose": {0, true},

	"--bg": {}, "--background": {}, "--cloud": {'?', false}, "-c": {}, "--continue": {}, "--desktop": {},
	"--environment": {'1', false}, "--file": {'+', false}, "--fork-session": {}, "--forward-subagent-text": {},
	"--from-pr": {'?', false}, "-h": {}, "--help": {}, "--include-hook-events": {}, "--include-partial-messages": {},
	"--input-format": {'1', false}, "--json-schema": {'1', false}, "--max-budget-usd": {'1', false},
	"-n": {'1', false}, "--name": {'1', false}, "--no-session-persistence": {}, "--output-format": {'1', false},
	"--permission-prompts": {'1', false}, "-p": {}, "--print": {}, "--prompt-suggestions": {'?', false},
	"--replay-user-messages": {}, "-r": {'?', false}, "--resume": {'?', false}, "--session-id": {'1', false},
	"--teleport": {'?', false}, "--tmux": {}, "-v": {}, "--version": {}, "-w": {'?', false}, "--worktree": {'?', false},
}

// claudeFlags appends to cmd the options of claude's args that a resumed
// session keeps, with their values, parsed as claude's commander parser
// does. Prompts, dropped options and options claude does not document go;
// so does a value option missing its value, which would take --resume.
func claudeFlags(cmd, args []string) []string { return keepFlags(cmd, args, claudeOptions) }

// geminiOptions are the options of Gemini CLI's yargs parser (packages/cli
// src/config/config.ts). A resume keeps the model, approval, sandbox,
// policy, tool and extension settings, which the session file does not
// store, and drops prompts, session selectors, output modes and one-off
// actions.
var geminiOptions = map[string]cliOpt{
	"-d": {0, true}, "--debug": {0, true}, "-m": {'1', true}, "--model": {'1', true},
	"--skip-trust": {0, true}, "-s": {0, true}, "--sandbox": {0, true}, "-y": {0, true}, "--yolo": {0, true},
	"--approval-mode": {'1', true}, "--policy": {'+', true}, "--admin-policy": {'+', true},
	"--allowed-mcp-server-names": {'+', true}, "--allowed-tools": {'+', true}, "-e": {'+', true}, "--extensions": {'+', true},
	"--include-directories": {'+', true}, "--screen-reader": {0, true}, "--raw-output": {0, true}, "--accept-raw-output-risk": {0, true},
	"-p": {'1', false}, "--prompt": {'1', false}, "-i": {'1', false}, "--prompt-interactive": {'1', false},
	"-w": {'?', false}, "--worktree": {'?', false}, "--acp": {}, "--experimental-acp": {},
	"-l": {}, "--list-extensions": {}, "-r": {'?', false}, "--resume": {'?', false}, "--session-file": {'1', false},
	"--session-id": {'1', false}, "--list-sessions": {}, "--delete-session": {'1', false}, "-o": {'1', false}, "--output-format": {'1', false},
}

// agyOptions are the options of Antigravity CLI 1.5.13 (agy --help), a Go
// flag set: no option takes more than one value, and none takes an
// optional one. A resume keeps the model, effort, mode, permission,
// settings, workspace and agent choices, and drops prompts, print mode and
// its formats, and the session selectors.
var agyOptions = map[string]cliOpt{
	"--add-dir": {'1', true}, "--agent": {'1', true}, "--dangerously-skip-permissions": {0, true},
	"--disable-slash-commands": {0, true}, "--effort": {'1', true}, "--log-file": {'1', true}, "--mode": {'1', true},
	"--model": {'1', true}, "--project": {'1', true}, "--remote-agent": {0, true}, "--sandbox": {0, true}, "--settings": {'1', true},
	"-c": {}, "--continue": {}, "--conversation": {'1', false}, "-i": {'1', false}, "--prompt-interactive": {'1', false},
	"-p": {'1', false}, "--print": {'1', false}, "--prompt": {'1', false}, "--input-format": {'1', false},
	"--output-format": {'1', false}, "--json-schema": {'1', false}, "--print-timeout": {'1', false},
	"--new-project": {}, "--remote-control": {},
}

// AgyInteractive is cmd, an agy command, with a prompt given as its
// arguments moved behind -i, which keeps agy open on it: agy refuses a
// bare prompt argument. A command that already names a prompt, with -i or
// -p, or has none is returned as it is. The words of the prompt are
// joined with spaces, as a shell would pass them to an agent that takes
// them.
func AgyInteractive(cmd []string) []string {
	if len(cmd) < 2 {
		return cmd
	}
	if b := strings.TrimSuffix(filepath.Base(cmd[0]), ".exe"); b != "agy" && b != "antigravity" {
		return cmd
	}
	for i := 1; i < len(cmd); i++ {
		a := cmd[i]
		if a == "--" {
			if i+1 == len(cmd) {
				return cmd
			}
			return append(slices.Clone(cmd[:i]), "-i", strings.Join(cmd[i+1:], " "))
		}
		if !strings.HasPrefix(a, "-") {
			return append(slices.Clone(cmd[:i]), "-i", strings.Join(cmd[i:], " "))
		}
		flag, _, attached := strings.Cut(a, "=")
		if flag == "-i" || flag == "--prompt-interactive" || flag == "-p" || flag == "--print" || flag == "--prompt" {
			return cmd
		}
		if opt, ok := agyOptions[flag]; ok && opt.values == '1' && !attached {
			i++
		}
	}
	return cmd
}

// ompOptions are the options of omp's own parser (v18.12.6,
// packages/coding-agent/src/cli/flag-tables.ts): a value flag takes the
// next argument whatever it is, "--" included; --plan and the session
// selectors take it only when it does not start with "-", as omp's
// profile-bootstrap.ts reads them. A resume keeps the model, profile,
// config, tool, extension and approval settings, and drops what omp's own
// resume drops (session selectors, --fork, imports, --goal) along with
// prompts, output modes and one-off actions.
var ompOptions = map[string]cliOpt{
	"--cwd": {'!', true}, "--config": {'!', true}, "--add-dir": {'!', true}, "--provider": {'!', true}, "--model": {'!', true},
	"--smol": {'!', true}, "--slow": {'!', true}, "--prewalk-into": {'!', true}, "--service-tier": {'!', true},
	"--api-key": {'!', true}, "--system-prompt": {'!', true}, "--system-prompt-template": {'!', true},
	"--append-system-prompt": {'!', true}, "--session-dir": {'!', true}, "--models": {'!', true}, "--tools": {'!', true},
	"--thinking": {'!', true}, "--hook": {'!', true}, "--extension": {'!', true}, "-e": {'!', true},
	"--trusted-extension": {'!', true}, "--plugin-dir": {'!', true}, "--skills": {'!', true}, "--approval-mode": {'!', true},
	"--profile": {'1', true}, "--plan": {'?', true},
	"--allow-home": {0, true}, "--no-tools": {0, true}, "--no-lsp": {0, true}, "--no-pty": {0, true},
	"--hide-thinking": {0, true}, "--advisor": {0, true}, "--external-thinking": {0, true}, "--prewalk": {0, true},
	"--no-prewalk": {0, true}, "--no-extensions": {0, true}, "--no-skills": {0, true}, "--no-rules": {0, true},
	"--no-title": {0, true}, "--auto-approve": {0, true}, "--yolo": {0, true},
	"--mode": {'!', false}, "--fork": {'!', false}, "--goal": {'!', false}, "--plan-yolo-into": {'!', false},
	"--max-time": {'!', false}, "--provider-session-id": {'!', false}, "--prompt-cache-key": {'!', false},
	"--export": {'!', false}, "--alias": {'1', false},
	"--resume": {'?', false}, "-r": {'?', false}, "--restore": {'?', false}, "--session": {'?', false},
	"--continue": {}, "-c": {}, "--from-claude": {}, "--from-codex": {}, "--no-session": {}, "--plan-yolo": {},
	"--print": {}, "-p": {}, "--print-thoughts": {}, "--no-ui": {}, "--help": {}, "-h": {}, "--version": {}, "-v": {},
}

// openCodeOptions are the options of OpenCode's default TUI command
// (packages/opencode/src/cli/cmd/tui.ts, cli/network.ts and its global
// options). A resume keeps the agent, permission, logging and network
// settings, and drops the model, which the session's last message sets
// anyway, the prompt and the session selectors.
var openCodeOptions = map[string]cliOpt{
	"--agent": {'1', true}, "--auto": {0, true}, "--yolo": {0, true}, "--dangerously-skip-permissions": {0, true},
	"--pure": {0, true}, "--print-logs": {0, true}, "--log-level": {'1', true}, "--mini": {0, true},
	"--port": {'1', true}, "--hostname": {'1', true}, "--mdns": {0, true}, "--mdns-domain": {'1', true}, "--cors": {'+', true},
	"-m": {'1', false}, "--model": {'1', false}, "--prompt": {'1', false}, "-c": {}, "--continue": {},
	"-s": {'1', false}, "--session": {'1', false}, "--fork": {}, "--replay-limit": {'1', false}, "--no-replay": {},
}

// keepFlags appends to cmd the options of args that opts keeps, with
// their values. Prompts, dropped options and options opts lacks go; so
// does a value option missing its value, which would take the session id.
func keepFlags(cmd, args []string, opts map[string]cliOpt) []string {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break // a prompt follows, and after it flags would be prompt text
		}
		flag, _, attached := strings.Cut(args[i], "=")
		opt, known := opts[flag]
		if !known {
			continue // a prompt, or an option the agent does not document
		}
		start := i
		switch opt.values {
		case '1', '!', '+':
			if !attached {
				if i+1 >= len(args) || args[i+1] == "--" && opt.values != '!' {
					continue
				}
				i++
			}
			for opt.values == '+' && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		case '?':
			if !attached && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		}
		if opt.keep {
			cmd = append(cmd, args[start:i+1]...)
		}
	}
	return cmd
}

// hasFlag reports whether the options of args, before any "--", include
// one of flags, alone or with an attached value.
func hasFlag(args []string, flags ...string) bool {
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[:i]
	}
	return slices.ContainsFunc(args, func(a string) bool {
		f, _, _ := strings.Cut(a, "=")
		return slices.Contains(flags, f)
	})
}

// piFlags appends to cmd the options of pi's args that a resumed session
// keeps, from pi's CLI docs. Session selectors, prompts, print and output
// modes, and options pi does not document (an extension's flags, whose
// values cannot be told from prompts) are dropped.
func piFlags(cmd, args []string) []string {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		flag, _, attached := strings.Cut(args[i], "=")
		switch flag {
		case "--provider", "--model", "--api-key", "--thinking", "--models",
			"--session-dir", "-t", "--tools", "-xt", "--exclude-tools",
			"-e", "--extension", "--skill", "--prompt-template", "--theme",
			"--use-theme", "--system-prompt", "--append-system-prompt", "--tui-mode":
			// why: a value flag missing its value would take the --session that follows.
			if !attached && (i+1 >= len(args) || args[i+1] == "--") {
				break
			}
			cmd = append(cmd, args[i])
			if !attached {
				i++
				cmd = append(cmd, args[i])
			}
		case "-nbt", "--no-builtin-tools", "-nt", "--no-tools", "-ne", "--no-extensions",
			"-ns", "--no-skills", "-np", "--no-prompt-templates", "--no-themes",
			"-nc", "--no-context-files", "--verbose", "-a", "--approve",
			"-na", "--no-approve", "--offline":
			cmd = append(cmd, args[i])
		case "--session", "--session-id", "--fork", "-n", "--name", "--mode":
			if !attached && i+1 < len(args) {
				i++
			}
		}
	}
	return cmd
}

// migrateWorktrees marks the worktrees a version 1 daemon created. Every
// version 1 workspace belonged to the project it was made in, and the only
// ones under <root>/.worktrees/ came from AddWorktree. From version 2 on the
// daemon records ownership itself, so this never runs again: a hand-made
// worktree grouped in later stays unowned across restarts.
func migrateWorktrees(s *model.State) {
	roots := map[string]string{}
	for _, p := range s.Projects {
		if p.Kind == model.ProjectGit {
			roots[p.ID] = p.Root
		}
	}
	for i, w := range s.Workspaces {
		if root, ok := roots[w.ProjectID]; ok && filepath.Dir(w.Path) == filepath.Join(root, ".worktrees") {
			s.Workspaces[i].WorktreeRoot = root
		}
	}
}

// migrateTabs moves each version 2 workspace's Layout into a first tab and
// turns Archived into Detached. Those fields left model.Workspace, so they
// are read from the raw file.
func migrateTabs(data []byte, s *model.State) error {
	var old struct {
		State struct {
			Workspaces []struct {
				Layout   *layout.Node
				Archived bool
			}
		}
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return fmt.Errorf("load state: %w", err)
	}
	for i := range s.Workspaces {
		w := &s.Workspaces[i]
		o := old.State.Workspaces[i]
		w.Tabs = []model.Tab{{ID: newID(), Layout: o.Layout}}
		w.ActiveTab, w.Detached = w.Tabs[0].ID, o.Archived
	}
	return nil
}

// migrateNameSet marks every name pitwall did not generate as chosen. Older
// files did not record it; generated names are adjective-noun pairs,
// "workspace-N" from NewWorkspace, or a project's folder name.
func migrateNameSet(s *model.State) {
	for i := range s.Workspaces {
		w := &s.Workspaces[i]
		n, numbered := strings.CutPrefix(w.Name, "workspace-")
		if numbered {
			_, err := strconv.Atoi(n)
			numbered = err == nil
		}
		w.NameSet = !model.IsSessionName(w.Name) && !numbered && w.Name != filepath.Base(w.Path)
	}
}

// splitTabs makes each tab of an older workspace a workspace of its own, in
// the workspace's place and group, because the user now sees one workspace
// as one tab. The first keeps the workspace's ID and name, the others get new
// IDs and generated names; a tab's Name becomes its workspace's chosen name.
// Tabs without panes go, and so do workspaces left without tabs and panes in
// no tab.
func splitTabs(s *model.State) {
	taken := map[string]bool{}
	for _, w := range s.Workspaces {
		taken[w.Name] = true
	}
	owner := map[string]string{} // pane: workspace
	var out []model.Workspace
	for _, w := range s.Workspaces {
		first := true
		for _, t := range w.Tabs {
			if t.Layout == nil {
				continue
			}
			nw := w
			if !first {
				nw.ID, nw.NameSet, nw.WorktreeRoot = newID(), false, ""
				for try := 0; nw.Name == w.Name || taken[nw.Name]; try++ {
					nw.Name = model.SessionName(mrand.IntN, try)
				}
			}
			if t.Name != "" && t.Name != nw.Name {
				nw.Name, nw.NameSet = t.Name, true
				for n := 2; taken[nw.Name]; n++ {
					nw.Name = t.Name + "-" + strconv.Itoa(n)
				}
			}
			taken[nw.Name], first = true, false
			t.Name = ""
			nw.Tabs, nw.ActiveTab = []model.Tab{t}, t.ID
			for _, p := range layout.Panes(t.Layout) {
				owner[p] = nw.ID
			}
			out = append(out, nw)
		}
	}
	s.Workspaces = out
	var panes []model.Pane
	for _, p := range s.Panes {
		if id, ok := owner[p.ID]; ok {
			p.WorkspaceID = id
			panes = append(panes, p)
		}
	}
	s.Panes = panes
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
