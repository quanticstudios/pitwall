package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/store"
)

// The daemon's record of the worktrees it made, which web removal and the
// trash sweeper read and change.

// Tree record states (worktrees.md, "The removal record and recovery").
const (
	treeOwned    = "owned"    // at its name; a web removal may preview it
	treeRemoving = "removing" // the rename may or may not have happened
	treeTrashed  = "trashed"  // in the trash; the sweeper owns it
	treePurging  = "purging"  // the sweeper started deleting its bytes
	treeLost     = "lost"     // at neither name: listed, nothing deleted
)

// treeRecord is the daemon's record of a worktree it made. Paths are the
// ones Trust resolved once; IDs decide.
type treeRecord struct {
	Repo     string    // the main checkout
	RepoID   pinned.ID //
	Name     string    // the tree is <Repo>/.worktrees/<Name>
	Tree     pinned.ID
	Admin    string // <Common>/worktrees/<id>
	AdminID  pinned.ID
	Common   string // <Repo>/.git
	CommonID pinned.ID
	State    string
	treeRemoval
}

// treeRemoval is what a removal adds to its record; an owned record has
// none, so going back to owned clears it as one.
type treeRemoval struct {
	Trash        string    `json:",omitempty"` // the entry's name in .worktrees/.trash
	RecoveryRef  string    `json:",omitempty"`
	KeepCommits  bool      `json:",omitempty"` // make RecoveryRef: the preview found unreached commits, or the branch goes
	Head         string    `json:",omitempty"` // HEAD the token bound
	BranchRef    string    `json:",omitempty"`
	BranchCommit string    `json:",omitempty"`
	RemoveBranch bool      `json:",omitempty"`
	Tab          string    `json:",omitempty"`
	ClientTab    bool      `json:",omitempty"`
	RemovedAt    time.Time `json:",omitzero"`
	BranchKept   string    `json:",omitempty"`
	HeadNow      string    `json:",omitempty"` // HEAD's commit when the tree moved, read before step 4 detached it
	HeadRefNow   string    `json:",omitempty"` // the branch HEAD named then, "" detached
	PurgeAdmin   string    `json:",omitempty"` // the name the purge moves the admin folder to, recorded before it moves
	PurgeTrash   string    `json:",omitempty"` // the same for the trash entry
	Problem      string    `json:",omitempty"` // the last purge's error
	Size         int64     `json:",omitempty"` // bytes in the trash entry, measured by the sweeper
	Files        int       `json:",omitempty"` // entries counted, at most maxMeasured
	MeasuredAt   time.Time `json:",omitzero"`
}

// trashDir is the folder trashed trees of r's repo are in.
func (r treeRecord) trashDir() string { return filepath.Join(r.Repo, ".worktrees", ".trash") }

// treePath is where the tree was made, the path its lease is taken on.
func (r treeRecord) treePath() string { return filepath.Join(r.Repo, ".worktrees", r.Name) }

// trees is the daemon's record of the worktrees it made, in Options.Trees.
// Memory changes only once the file holds the change.
type trees struct {
	mu      sync.Mutex
	loaded  bool
	loadErr error // the file could not be read: it is never overwritten
	list    []treeRecord
	locks   map[pinned.ID]*sync.Mutex // one confirm of a tree at a time
}

func (d *Daemon) treesLoad() {
	if d.trees.loaded {
		return
	}
	d.trees.loaded = true
	if d.o.Trees == "" {
		return
	}
	b, err := os.ReadFile(d.o.Trees)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(b, &d.trees.list)
	}
	if err != nil {
		d.trees.list, d.trees.loadErr = nil, err
		log.Printf("worktree records: %v; web removal is off until the file is fixed", err)
	}
}

// treesSave writes list, through a temporary file, flushed, and a rename
// whose folder is flushed too; callers hold d.trees.mu.
func (d *Daemon) treesSave(list []treeRecord) error {
	switch {
	case d.o.Trees == "":
		return errors.New("this pitwall keeps no worktree records")
	case d.trees.loadErr != nil:
		return fmt.Errorf("the worktree records could not be read, so pitwall does not overwrite them: %w", d.trees.loadErr)
	}
	b, err := json.MarshalIndent(list, "", "\t")
	if err != nil {
		return err
	}
	return store.WriteAtomic(d.o.Trees, b)
}

// treeEdit saves edit's result and keeps it only when the save worked.
func (d *Daemon) treeEdit(edit func([]treeRecord) []treeRecord) error {
	d.trees.mu.Lock()
	defer d.trees.mu.Unlock()
	d.treesLoad()
	list := edit(slices.Clone(d.trees.list))
	if err := d.treesSave(list); err != nil {
		return err
	}
	d.trees.list = list
	return nil
}

// treeGet is the record of tree id.
func (d *Daemon) treeGet(id pinned.ID) (treeRecord, bool) {
	d.trees.mu.Lock()
	defer d.trees.mu.Unlock()
	d.treesLoad()
	i := slices.IndexFunc(d.trees.list, func(r treeRecord) bool { return r.Tree == id })
	if i < 0 {
		return treeRecord{}, false
	}
	return d.trees.list[i], true
}

// treePut stores r, replacing the record of its tree.
func (d *Daemon) treePut(r treeRecord) error {
	return d.treeEdit(func(list []treeRecord) []treeRecord {
		return append(slices.DeleteFunc(list, func(o treeRecord) bool { return o.Tree == r.Tree }), r)
	})
}

// treeDrop forgets tree id's record.
func (d *Daemon) treeDrop(id pinned.ID) error {
	return d.treeEdit(func(list []treeRecord) []treeRecord {
		return slices.DeleteFunc(list, func(r treeRecord) bool { return r.Tree == id })
	})
}

// treeRecords is a copy of every record.
func (d *Daemon) treeRecords() []treeRecord {
	d.trees.mu.Lock()
	defer d.trees.mu.Unlock()
	d.treesLoad()
	return slices.Clone(d.trees.list)
}

// treeLock serializes the confirms of tree id.
func (d *Daemon) treeLock(id pinned.ID) func() {
	d.trees.mu.Lock()
	if d.trees.locks == nil {
		d.trees.locks = map[pinned.ID]*sync.Mutex{}
	}
	m := d.trees.locks[id]
	if m == nil {
		m = &sync.Mutex{}
		d.trees.locks[id] = m
	}
	d.trees.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// recordTree records the worktree the daemon just made at path, before any
// tab or client can see it: only a linked worktree at
// <repo>/.worktrees/<name> whose common dir is the git folder of the main
// checkout <repo>.
func (d *Daemon) recordTree(path string) error {
	if d.o.Trees == "" {
		return nil
	}
	t, err := pinned.Trust(path)
	if err != nil {
		return err
	}
	wts := filepath.Dir(t.Path)
	repo := filepath.Dir(wts)
	if filepath.Base(wts) != ".worktrees" || t.GitDir == t.CommonDir {
		return fmt.Errorf("%s is not a linked worktree under .worktrees", t.Path)
	}
	m, err := pinned.Trust(repo)
	if err != nil {
		return err
	}
	if m.GitDir != m.CommonDir || m.GitDirID != t.CommonDirID || m.GitDir != t.CommonDir {
		return fmt.Errorf("%s is not a worktree of the main checkout %s", t.Path, repo)
	}
	return d.treePut(treeRecord{Repo: repo, RepoID: m.ID, Name: filepath.Base(t.Path), Tree: t.ID, Admin: t.GitDir, AdminID: t.GitDirID, Common: t.CommonDir, CommonID: t.CommonDirID, State: treeOwned})
}
