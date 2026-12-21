package daemon

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/web"
)

// Web worktree removal (docs/designs/eng-3894/worktrees.md#removeworktree).
// A web client's removal deletes nothing: under the checkout lease it moves
// the tree into <repo>/.worktrees/.trash with one rename, keeps every commit
// reachable, and leaves the bytes to the trash sweeper, trashFor later.
// Which trees it may move is the daemon's own record of the trees it made,
// keyed by pinned.ID, never git's registration or the ownership mark.

// trashFor is how long a trashed tree is kept before the sweeper purges
// it. shortcut: fixed, not [worktrees] trash_days yet; read it from
// config.toml only when it comes, never from a repo's worktree.toml, which
// an agent writes.
const trashFor = 7 * 24 * time.Hour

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

// isUnsupported reports whether err is pinned's "not on this OS".
func isUnsupported(err error) bool {
	var c interface{ Code() string }
	return errors.As(err, &c) && c.Code() == "unsupported"
}

// mainRepo opens r's main checkout and checks it is the one recorded, with
// the recorded git folder: the repo update-ref runs in (README A2).
func mainRepo(r treeRecord) (*os.Root, pinned.Repo, error) {
	m := pinned.Repo{Path: r.Repo, ID: r.RepoID, GitDir: r.Common, GitDirID: r.CommonID, CommonDir: r.Common, CommonDirID: r.CommonID}
	root, err := m.Open()
	if err != nil {
		return nil, m, err
	}
	return root, m, nil
}

// mainGit runs git with args in r's main checkout (README B3) and returns
// its output.
func mainGit(ctx context.Context, r treeRecord, args ...string) (string, error) {
	root, m, err := mainRepo(r)
	if err != nil {
		return "", err
	}
	defer root.Close()
	var stderr bytes.Buffer
	cmd := gitstat.PinnedGit(ctx, root, m, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && stderr.Len() > 0 {
		err = fmt.Errorf("%s: %w", strings.TrimSpace(stderr.String()), err)
	}
	return string(out), err
}

// openExact opens name in the folder root holds: exactly a folder, the
// one Lstat saw, so a link swapped in is refused, never followed.
func openExact(root *os.Root, name string) (*os.Root, error) {
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if fi.Mode().Type() != fs.ModeDir {
		return nil, chatError{"conflict", name + " is not a folder"}
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	want, err := pinned.IDAt(dir, name)
	dir.Close()
	if err != nil {
		return nil, err
	}
	sub, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if got, err := pinned.RootID(sub); err != nil || got != want {
		sub.Close()
		return nil, chatError{"conflict", name + " changed while pitwall opened it"}
	}
	return sub, nil
}

// openTrash opens the trash of r's repo through m, the main checkout's
// handle, making it when make is set.
func openTrash(m *os.Root, make bool) (*os.Root, error) {
	wts, err := openExact(m, ".worktrees")
	if err != nil {
		return nil, err
	}
	defer wts.Close()
	if make {
		if err := wts.Mkdir(".trash", 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	return openExact(wts, ".trash")
}

func randomSuffix() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// removeAt is a test hook: it runs at each removal step's start (3 to 7)
// and, answering true, stops the removal there, as a daemon killed then
// would.
var removeAt func(step int) bool

var errStopped = errors.New("stopped by a test")

func stopAt(step int) bool { return removeAt != nil && removeAt(step) }

// treeState is what the preview shows and the token binds.
type treeState struct {
	gitstat.TreeState
	BranchCommit string
	Unreached    []string
}

// readTree reads the tree t is, through its handle, and its branch's
// commit, with pinned git that runs no filter (README B3, B7).
func readTree(ctx context.Context, t pinned.Repo, r treeRecord, removeBranch bool) (treeState, error) {
	root, err := t.Open()
	if err != nil {
		return treeState{}, err
	}
	defer root.Close()
	st, err := gitstat.ReadTreeStatePinned(ctx, root, t)
	if err != nil {
		return treeState{}, readError(err)
	}
	s := treeState{TreeState: st}
	if st.BranchRef != "" {
		if s.BranchCommit, err = refCommit(ctx, r, st.BranchRef); err != nil {
			return s, err
		}
	}
	gone := ""
	if removeBranch {
		gone = st.BranchRef
	}
	m, mr, err := mainRepo(r)
	if err != nil {
		return s, err
	}
	defer m.Close()
	if s.Unreached, err = gitstat.UnreachedPinned(ctx, m, mr, st.Head, gone); err != nil {
		return s, readError(err)
	}
	return s, nil
}

// readError keeps the code of pinned's refusals; git's own failures answer
// invalid.
func readError(err error) error {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return err
	}
	return invalid("%v", err)
}

// refCommit is the commit ref is at in r's main checkout, "" when there is
// no such ref. Any other failure is an error: a purge reads "" as nothing
// to keep.
func refCommit(ctx context.Context, r treeRecord, ref string) (string, error) {
	out, err := mainGit(ctx, r, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if exitedOne(ctx, err) {
		return "", nil
	}
	return strings.TrimSpace(out), err
}

// exitedOne reports whether err is git's own exit status 1, which
// rev-parse --verify --quiet and config --get give for a name that is not
// there, and not a refusal, a cancel or a crash.
func exitedOne(ctx context.Context, err error) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == 1 && ctx.Err() == nil
}

// reftable reports whether r's repo keeps refs in reftable, where a
// worktree's HEAD is not the admin folder's HEAD file.
func reftable(ctx context.Context, r treeRecord) (bool, error) {
	out, err := mainGit(ctx, r, "config", "--get", "extensions.refStorage")
	if exitedOne(ctx, err) {
		return false, nil // unset: files
	}
	return strings.TrimSpace(out) == "reftable", err
}

// removeTarget is the chat's tab, its trusted tree and that tree's record.
type removeTarget struct {
	p     chatPlace
	trust pinned.Repo
	rec   treeRecord
}

func (d *Daemon) removeTarget(ctx context.Context, req web.WorktreeRequest) (removeTarget, error) {
	if req.SessionID == "" {
		return removeTarget{}, invalid("removeWorktree needs the sessionId of the chat in the worktree")
	}
	p, err := d.chatPlace(ctx, req.SessionID)
	if err != nil {
		return removeTarget{}, err
	}
	if p.ws == nil {
		return removeTarget{}, chatError{"refused", "the chat's tab is closed: pitwall removes a worktree only through a tab trusted for web access"}
	}
	root, trust, err := d.webTrust(p.ws.ID)
	if err != nil {
		return removeTarget{}, err
	}
	root.Close()
	rec, ok := d.treeGet(trust.ID)
	switch {
	case !ok || trust.GitDir == trust.CommonDir:
		return removeTarget{}, chatError{"refused", trust.Path + " is not a worktree made by this pitwall"}
	case rec.State != treeOwned:
		return removeTarget{}, chatError{"conflict", trust.Path + " is already being removed"}
	case rec.AdminID != trust.GitDirID || rec.CommonID != trust.CommonDirID:
		return removeTarget{}, chatError{"refused", trust.Path + " is not a worktree made by this pitwall: its git folders changed"}
	}
	if p.ws.Pinned {
		return removeTarget{}, chatError{"conflict", "the chat's tab is pinned; unpin it first"}
	}
	return removeTarget{p, trust, rec}, nil
}

// removeKey is what a removal token binds besides the IDs.
func removeKey(req web.WorktreeRequest, tab string, s treeState) string {
	return fmt.Sprintf("removeWorktree\x00%s\x00%s\x00%s\x00%s\x00%s\x00%t %t", req.SessionID, tab, s.Head, s.BranchRef, s.BranchCommit, req.RemoveBranch, req.Force)
}

// sinceThePreview turns a confirm's refusal into conflict: the preview
// passed those checks, so the tab, the tree or its folders changed since.
func sinceThePreview(req web.WorktreeRequest, err error) error {
	var c interface{ Code() string }
	if req.Confirm == "" || !errors.As(err, &c) || c.Code() != "refused" && c.Code() != "not-found" {
		return err
	}
	return chatError{"conflict", "changed since the preview: " + err.Error()}
}

// webRemoveWorktree answers removeWorktree: a preview and a token without
// confirm, the move to the trash with it.
func (d *Daemon) webRemoveWorktree(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	if req.Confirm != "" {
		defer d.wt.confirms.drop(req.Confirm) // B6: the first confirm uses the token, one that fails before take too
	}
	t, err := d.removeTarget(ctx, req)
	if err != nil {
		return nil, sinceThePreview(req, err)
	}
	if req.Confirm != "" {
		// A second confirm of the tree waits here, then finds it removed.
		defer d.treeLock(t.rec.Tree)()
		if rec, ok := d.treeGet(t.rec.Tree); !ok || rec.State != treeOwned {
			return nil, chatError{"conflict", t.trust.Path + " was removed since the preview"}
		}
	}
	if rt, err := reftable(ctx, t.rec); err != nil {
		return nil, sinceThePreview(req, err)
	} else if rt {
		return nil, chatError{"unsupported", "pitwall does not remove worktrees for a web client in a reftable repo: a worktree's HEAD is not a file there"}
	}
	s, err := readTree(ctx, t.trust, t.rec, req.RemoveBranch)
	if err != nil {
		return nil, sinceThePreview(req, err)
	}
	ids := []pinned.ID{t.rec.Tree, t.rec.AdminID}
	key := removeKey(req, t.p.ws.ID, s)
	if req.Confirm == "" {
		running := false
		t.p.c.run(func() { running = t.p.c.snap.Busy() })
		token, expires := d.wt.confirms.issue(key, ids)
		return map[string]any{"confirm": map[string]any{
			"command": "removeWorktree", "sessionId": req.SessionID, "path": t.trust.Path, "branch": s.Branch,
			"head": s.Head, "changed": nonNil(s.Changed), "unreached": nonNil(s.Unreached), "running": running,
			"users": nonNil(d.liveUsers(t.trust.Path)), "teardown": "", "teardownSkipped": d.skippedTeardown(t.rec.Repo),
			"trash": t.rec.trashDir(), "purgeAfter": session.Stamp(time.Now().Add(trashFor)),
			"token": token, "expiresAt": session.Stamp(expires),
		}}, nil
	}
	if err := d.wt.confirms.take(req.Confirm, key, ids); err != nil {
		return nil, err
	}
	return d.confirmRemove(ctx, req, t, s)
}

// confirmRemove runs the confirm's steps 1 to 7.
func (d *Daemon) confirmRemove(ctx context.Context, req web.WorktreeRequest, t removeTarget, s treeState) (map[string]any, error) {
	// 1. The checkout lease: no turn is admitted and no git write runs in
	// the tree from here on.
	release, err := d.leaseTree(ctx, t, req.Force)
	if err != nil {
		return nil, err
	}
	defer release()
	again, err := readTree(ctx, t.trust, t.rec, req.RemoveBranch)
	if err != nil {
		return nil, sinceThePreview(req, err)
	}
	if again.Head != s.Head || again.BranchRef != s.BranchRef || again.BranchCommit != s.BranchCommit {
		return nil, chatError{"conflict", t.trust.Path + " changed since the preview: send the command without confirm for a new preview"}
	}
	if len(again.Changed) > 0 && !req.Force {
		return nil, chatError{"conflict", fmt.Sprintf("%s has changes (%s): send force to move them to the trash with it", t.trust.Path, strings.Join(again.Changed, ", "))}
	}
	// 2. Live pane folders, Unix only (on Windows the rename refuses).
	if runtime.GOOS != "windows" {
		if users := d.liveUsers(t.trust.Path); len(users) > 0 {
			return nil, chatError{"conflict", fmt.Sprintf("panes %v are in %s", users, t.trust.Path)}
		}
	}
	rec := t.rec
	rec.State = treeRemoving
	rec.treeRemoval = treeRemoval{
		Trash:       rec.Name + "-" + randomSuffix(),
		RecoveryRef: recoveryRef(rec.Name),
		KeepCommits: len(s.Unreached) > 0 || req.RemoveBranch,
		Head:        s.Head, BranchRef: s.BranchRef, BranchCommit: s.BranchCommit, RemoveBranch: req.RemoveBranch,
		Tab: t.p.ws.ID, ClientTab: t.p.ws.ClientID, RemovedAt: time.Now(),
	}
	if err := d.treePut(rec); err != nil {
		return nil, fmt.Errorf("record the removal: %w", err)
	}
	if stopAt(3) {
		return nil, errStopped
	}
	// 3. The rename, the commit point (README B9).
	if err := moveToTrash(rec); err != nil {
		rec.State, rec.treeRemoval = treeOwned, treeRemoval{}
		if perr := d.treePut(rec); perr != nil { // the next start finds the tree at its name and makes it owned
			log.Printf("worktree %s: record: %v", rec.Name, perr)
		}
		return nil, err
	}
	// After the commit point a cancel is ignored: what is left is finished
	// here or at the next start.
	ctx = context.WithoutCancel(ctx)
	moved := d.liveUsersIn(filepath.Join(rec.trashDir(), rec.Trash))
	rec, warning := d.finishRemoval(ctx, rec)
	out := map[string]any{"removed": true, "trash": filepath.Join(rec.trashDir(), rec.Trash),
		"purgeAfter": session.Stamp(rec.RemovedAt.Add(trashFor)),
		"movedFrom":  nonNil(moved),
		"notice":     "processes pitwall cannot see, such as an agent's tool, an editor or a dev server, keep running in the moved tree; their writes land in the trash and are purged with it",
	}
	if rec.KeepCommits {
		// Named only once it is read back at its commit: step 5 may not have run.
		if c, err := refCommit(ctx, rec, rec.RecoveryRef); err == nil && c == cmp.Or(rec.HeadNow, rec.Head) {
			out["recoveryRef"] = rec.RecoveryRef
		}
	}
	if rec.HeadNow != "" && rec.HeadNow != rec.Head {
		out["headMoved"] = true
	}
	if rec.BranchKept != "" {
		out["branchKept"] = rec.BranchKept
	}
	res := map[string]any{"removal": out}
	if warning != "" {
		res["warning"] = warning
	}
	return res, nil
}

func recoveryRef(name string) string {
	return "refs/pitwall/removed/" + gitstat.Slug(name) + "-" + randomSuffix()
}

// leaseTree takes the tree's checkout lease. A running turn answers busy;
// with force the chat's turn is interrupted first.
func (d *Daemon) leaseTree(ctx context.Context, t removeTarget, force bool) (func(), error) {
	checkout := t.trust.Path // resolved when the tab was trusted: no git runs to find it
	for wait := time.Now().Add(10 * time.Second); ; {
		release, ok := leases.write(checkout)
		if ok {
			busy := false
			t.p.c.run(func() { busy = t.p.c.snap.Busy() })
			if !busy {
				if names := d.busyIn(ctx, checkout); len(names) == 0 {
					return release, nil
				}
			}
			release()
			if !force {
				return nil, chatError{"busy", "a turn runs in the worktree; interrupt it first, or send force"}
			}
		} else if !force {
			return nil, chatError{"busy", "another git command runs, or a turn is starting, in this worktree"}
		}
		if time.Now().After(wait) {
			return nil, chatError{"busy", "the turn in the worktree did not stop"}
		}
		d.chatRequest(ctx, proto.ChatInterrupt{Chat: t.p.c.id})
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// liveUsers names the live panes whose real folder, read now, is in tree
// or cannot be read.
func (d *Daemon) liveUsers(tree string) []string {
	return d.paneFolders(func(cwd string) bool { return cwd == "" || within(tree, cwd) })
}

// liveUsersIn names the live panes whose folder is in dir.
func (d *Daemon) liveUsersIn(dir string) []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	return d.paneFolders(func(cwd string) bool { return cwd != "" && within(dir, cwd) })
}

func (d *Daemon) paneFolders(match func(cwd string) bool) []string {
	d.mu.Lock()
	live := map[string]Pane{}
	for _, p := range d.st.Panes {
		if h := d.panes[p.ID]; h != nil && !p.Exited {
			live[p.ID] = h
		}
	}
	d.mu.Unlock()
	var out []string
	for id, h := range live {
		cwd := h.Cwd() // off d.mu: a syscall
		if real, err := filepath.EvalSymlinks(cwd); cwd != "" && err == nil {
			cwd = real
		}
		if match(cwd) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// moveToTrash is step 3: the tree's rename into the trash through handles,
// with the moved folder's ID the authority (B4).
func moveToTrash(rec treeRecord) error {
	m, _, err := mainRepo(rec)
	if err != nil {
		return err
	}
	defer m.Close()
	wts, err := openExact(m, ".worktrees")
	if err != nil {
		return err
	}
	defer wts.Close()
	trash, err := openTrash(m, true)
	if err != nil {
		return err
	}
	defer trash.Close()
	from, err := wts.Open(".")
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := trash.Open(".")
	if err != nil {
		return err
	}
	defer to.Close()
	if err := pinned.MoveAside(from, rec.Name, to, rec.Trash, rec.Tree); err != nil {
		var pe *pinned.Error
		if errors.As(err, &pe) {
			return chatError{pe.Code(), err.Error()}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return chatError{"conflict", rec.Name + " is gone from .worktrees"}
		}
		return chatError{"conflict", err.Error()}
	}
	return nil
}

// finishRemoval runs steps 4 to 7 for a record whose tree is in the
// trash, each safe to run twice, in order: a step that fails stops the
// ones after it, so no branch goes without its recovery ref. It leaves the
// record removing, for the next start, and names itself in the warning.
func (d *Daemon) finishRemoval(ctx context.Context, rec treeRecord) (treeRecord, string) {
	save := func() error { return d.treePut(rec) }
	steps := []struct {
		n   int
		run func() error
	}{
		{4, func() error { return d.writeAdmin(ctx, &rec, save) }},
		{5, func() error { return keepRecovery(ctx, &rec, save) }},
		{6, func() error { return deleteBranch(ctx, &rec) }},
		{7, func() error { return d.closeRemovedTab(ctx, rec) }},
	}
	var warn string
	for _, s := range steps {
		if stopAt(s.n) {
			return rec, errStopped.Error()
		}
		if err := s.run(); err != nil {
			warn = fmt.Sprintf("step %d: %v", s.n, err)
			break
		}
	}
	if warn == "" {
		rec.State = treeTrashed
	}
	if err := save(); err != nil {
		warn = strings.TrimPrefix(warn+"; record: "+err.Error(), "; ")
	}
	if warn == "" {
		return rec, ""
	}
	return rec, "the worktree is in the trash, but pitwall did not finish: " + warn + "; it finishes at its next start"
}

var commitRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// writeAdmin is step 4: git's admin files for the moved tree, written by
// pitwall through the admin folder's handle after checking that the moved
// tree's .git still leads to it. No git runs in the trash. HEAD's commit
// and branch are saved in the record before HEAD is detached, so a restart
// still knows which branch the tree was on.
func (d *Daemon) writeAdmin(ctx context.Context, rec *treeRecord, save func() error) error {
	m, _, err := mainRepo(*rec)
	if err != nil {
		return err
	}
	defer m.Close()
	trash, err := openTrash(m, false)
	if err != nil {
		return err
	}
	defer trash.Close()
	moved := filepath.Join(rec.trashDir(), rec.Trash)
	tree, err := openExact(trash, rec.Trash)
	if err != nil {
		return err
	}
	defer tree.Close()
	if id, err := pinned.RootID(tree); err != nil || id != rec.Tree {
		return chatError{"conflict", moved + " is not the tree pitwall moved"}
	}
	if err := pinned.CheckGitDir(tree, pinned.Repo{Path: moved, GitDir: rec.Admin, GitDirID: rec.AdminID, CommonDir: rec.Common, CommonDirID: rec.CommonID}); err != nil {
		return chatError{"conflict", "the moved tree's .git does not lead to its admin folder: " + err.Error()}
	}
	admin, id, err := pinned.Open(rec.Admin)
	if err != nil {
		return err
	}
	defer admin.Close()
	if id != rec.AdminID {
		return chatError{"conflict", rec.Admin + " is not the tree's admin folder"}
	}
	commit, ref, err := resolveHead(ctx, *rec, admin)
	if err != nil {
		return err
	}
	switch {
	case rec.HeadNow == "":
		rec.HeadNow, rec.HeadRefNow = commit, ref
		if err := save(); err != nil {
			return err
		}
	case rec.RemoveBranch && rec.BranchKept == "" && (commit != rec.HeadNow || ref != "" && ref != rec.HeadRefNow):
		// A replay: this step's own detachment, or HEAD still on the branch
		// it read, is expected; anything else means the moved tree changed
		// since, so the branch stays. Saved before HEAD is rewritten, which
		// would hide the change from the next replay.
		rec.BranchKept = "the worktree changed after it moved"
		if err := save(); err != nil {
			return err
		}
	}
	for _, f := range []struct{ name, text string }{
		{"gitdir", filepath.Join(moved, ".git") + "\n"},
		{"locked", "pitwall: removed by a web client " + session.Stamp(rec.RemovedAt) + "\n"},
		{"HEAD", commit + "\n"},
	} {
		if err := writeFileIn(admin, f.name, f.text); err != nil {
			return fmt.Errorf("write %s: %w", f.name, err)
		}
	}
	return nil
}

// resolveHead is the commit the admin folder's HEAD is at, and the ref it
// names ("" when detached).
func resolveHead(ctx context.Context, rec treeRecord, admin *os.Root) (commit, ref string, err error) {
	head, err := readHead(admin)
	if err != nil {
		return "", "", err
	}
	line := strings.TrimSpace(head)
	commit = line
	if r, ok := strings.CutPrefix(line, "ref: "); ok {
		if !strings.HasPrefix(r, "refs/") {
			return "", "", chatError{"conflict", "the tree's HEAD names " + r}
		}
		if commit, err = refCommit(ctx, rec, r); err != nil {
			return "", "", err
		}
		ref = r
	}
	if !commitRe.MatchString(commit) {
		return "", "", chatError{"conflict", "the tree's HEAD is not at a commit"}
	}
	return commit, ref, nil
}

// readHead reads the admin folder's HEAD: a regular file, opened without
// waiting on a FIFO, at most 4 KiB. An agent in the repo can write it.
func readHead(admin *os.Root) (string, error) {
	f, err := admin.OpenFile("HEAD", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", chatError{"conflict", "the tree's HEAD is not a file"}
	}
	b, err := io.ReadAll(io.LimitReader(f, 4<<10))
	return string(b), err
}

// writeFileIn writes name in root as a new file made O_EXCL, then renamed
// over name.
func writeFileIn(root *os.Root, name, text string) error {
	tmp := ".pitwall-" + name + "-" + randomSuffix()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

// keepRecovery is step 5: the recovery ref at HeadNow when the preview
// found commits only the tree reaches, the branch goes, or HEAD moved
// since the preview. A ref already at that commit counts as done; one at
// an earlier commit keeps it, and a new ref, saved in the record before it
// is made, holds this one.
func keepRecovery(ctx context.Context, rec *treeRecord, save func() error) error {
	commit := cmp.Or(rec.HeadNow, rec.Head)
	if !rec.KeepCommits && commit == rec.Head {
		return nil
	}
	now, err := refCommit(ctx, *rec, rec.RecoveryRef)
	switch {
	case err != nil:
		return err
	case now == commit:
		rec.KeepCommits = true
		return nil // done before a restart
	case now != "":
		rec.RecoveryRef = recoveryRef(rec.Name)
	}
	rec.KeepCommits = true
	if err := save(); err != nil {
		return err
	}
	if _, err := mainGit(ctx, *rec, "update-ref", rec.RecoveryRef, commit, strings.Repeat("0", len(commit))); err != nil {
		return fmt.Errorf("recovery ref: %w", err)
	}
	return nil
}

// deleteBranch is step 6: the branch goes only at the commit the token
// bound (B5), and only while the tree was still on it when it moved; one
// moved or switched from is kept.
func deleteBranch(ctx context.Context, rec *treeRecord) error {
	switch {
	case !rec.RemoveBranch || rec.BranchRef == "" || rec.BranchKept != "":
		return nil
	case rec.HeadNow != rec.Head:
		// why: the recovery ref holds the new HEAD, not the branch's commit.
		rec.BranchKept = "HEAD moved since the preview"
		return nil
	case rec.HeadRefNow != rec.BranchRef:
		rec.BranchKept = "the worktree switched to another branch since the preview"
		return nil
	}
	now, err := refCommit(ctx, *rec, rec.BranchRef)
	switch {
	case err != nil:
		return err
	case now == "":
		return nil // gone: deleted before a restart, or by someone else
	case now != rec.BranchCommit:
		rec.BranchKept = "the branch moved since the preview"
		return nil
	}
	root, m, err := mainRepo(*rec)
	if err != nil {
		return err
	}
	defer root.Close()
	err = gitstat.DeleteRefIf(ctx, root, m, rec.BranchRef, rec.BranchCommit)
	if errors.Is(err, gitstat.ErrRefMoved) {
		rec.BranchKept = "the branch moved since the preview"
		return nil
	}
	return err
}

// closeRemovedTab is step 7: the tab closes through removeWorkspace,
// which archives its chat, never through killSession, whose task branch
// queues a cleanup with teardown (W6). Only while the tab is still in the
// tree's folder: one moved to another folder since stays, with its base
// ref. A client tab's base ref goes once the tab is closed, by this step
// or before a replay of it.
func (d *Daemon) closeRemovedTab(ctx context.Context, rec treeRecord) error {
	d.mu.Lock()
	var closing []Pane
	w := d.workspace(rec.Tab)
	gone := w == nil
	if w != nil && filepath.Clean(w.Path) == rec.treePath() && (w.Trust == nil || w.Trust.ID == rec.Tree) {
		closing = d.removeWorkspace(rec.Tab)
		d.changed()
		gone = true
	}
	d.mu.Unlock()
	closeAll(closing)
	if rec.ClientTab && gone {
		if _, err := mainGit(ctx, rec, "update-ref", "-d", gitstat.BaseRef(rec.Tab)); err != nil {
			return fmt.Errorf("delete the tab's base ref: %w", err)
		}
	}
	return nil
}

// recoverRemovals brings each removing record in line with the folders,
// under the tree's checkout lease: a tree in the trash finishes its steps;
// one still at its name was never moved and is owned again; one at neither
// is lost, and nothing is deleted. A tree whose lease is taken waits for
// the next run.
func (d *Daemon) recoverRemovals(ctx context.Context) {
	for _, rec := range d.treeRecords() {
		if rec.State != treeRemoving {
			continue
		}
		release, ok := leases.write(rec.treePath())
		if !ok {
			log.Printf("worktree %s: removal not finished: a git command or a turn runs there", rec.Name)
			continue
		}
		at := func(dir, name string) bool {
			root, _, err := pinned.Open(filepath.Join(dir, name))
			if err != nil {
				return false
			}
			id, err := pinned.RootID(root)
			root.Close()
			return err == nil && id == rec.Tree
		}
		var err error
		switch {
		case at(rec.trashDir(), rec.Trash):
			if _, warning := d.finishRemoval(ctx, rec); warning != "" {
				log.Printf("worktree %s: %s", rec.Name, warning)
			}
		case at(filepath.Join(rec.Repo, ".worktrees"), rec.Name):
			rec.State, rec.treeRemoval = treeOwned, treeRemoval{}
			err = d.treePut(rec)
		default:
			rec.State = treeLost
			err = d.treePut(rec)
		}
		release()
		if err != nil {
			log.Printf("worktree %s: record: %v", rec.Name, err)
		}
	}
}

// sweepTrash purges each trashed tree trashFor after its removal: the
// commits only it reaches made sure of, then its admin folder and its
// bytes deleted through handles. Only recorded entries are touched; a
// removedAt in the future (the clock went back) restarts at now. The ones
// it keeps are measured, once a day.
func (d *Daemon) sweepTrash(ctx context.Context, now time.Time) {
	for _, rec := range d.treeRecords() {
		if rec.State != treeTrashed && rec.State != treePurging {
			continue
		}
		if rec.RemovedAt.After(now) {
			rec.RemovedAt = now
			d.treePut(rec)
			continue
		}
		if rec.State == treeTrashed && now.Sub(rec.RemovedAt) < trashFor {
			if now.Sub(rec.MeasuredAt) >= 24*time.Hour {
				d.measure(rec, now)
			}
			continue
		}
		if err := d.purge(ctx, rec); err != nil {
			if cur, ok := d.treeGet(rec.Tree); ok {
				cur.Problem = err.Error()
				d.treePut(cur)
			}
			log.Printf("worktree %s: purge incomplete: %v", rec.Name, err)
		}
	}
}

// maxMeasured bounds the entries the sweeper counts in one trash entry.
const maxMeasured = 1_000_000

// measure records the size of rec's trash entry, read through handles,
// stopping at maxMeasured entries.
func (d *Daemon) measure(rec treeRecord, now time.Time) {
	m, _, err := mainRepo(rec)
	if err != nil {
		return
	}
	defer m.Close()
	trash, err := openTrash(m, false)
	if err != nil {
		return
	}
	defer trash.Close()
	tree, err := openExact(trash, rec.Trash)
	if err != nil {
		return
	}
	defer tree.Close()
	var size int64
	files := 0
	fs.WalkDir(tree.FS(), ".", func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if files++; files >= maxMeasured {
			return fs.SkipAll
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
			size += fi.Size()
		}
		return nil
	})
	if cur, ok := d.treeGet(rec.Tree); ok && cur.State == treeTrashed {
		cur.Size, cur.Files, cur.MeasuredAt = size, files, now
		d.treePut(cur)
	}
}

func (d *Daemon) purge(ctx context.Context, rec treeRecord) error {
	save := func() error { return d.treePut(rec) }
	// On every run, a purge retried included: something in the moved tree
	// may have committed since the last.
	if err := preserve(ctx, &rec, save); err != nil {
		return err
	}
	if rec.State == treeTrashed {
		rec.State, rec.Problem = treePurging, ""
		if err := save(); err != nil {
			return err
		}
	}
	common, id, err := pinned.Open(rec.Common)
	if err != nil {
		return err
	}
	defer common.Close()
	if id != rec.CommonID {
		return errors.New(rec.Common + " is not the repo's git folder")
	}
	if wts, err := openExact(common, "worktrees"); err == nil {
		// Once moved, no git in the tree finds its admin folder: what HEAD
		// holds then is final, and is kept before the folder goes.
		moved := func() error { return preserve(ctx, &rec, save) }
		err = removeBound(wts, filepath.Base(rec.Admin), &rec.PurgeAdmin, rec.AdminID, save, moved)
		wts.Close()
		if err != nil && !errors.Is(err, errNotOurs) { // another worktree took the admin name: not this tree's
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	m, _, err := mainRepo(rec)
	if err != nil {
		return err
	}
	defer m.Close()
	trash, err := openTrash(m, false)
	if errors.Is(err, fs.ErrNotExist) {
		return d.treeDrop(rec.Tree)
	}
	if err != nil {
		return err
	}
	defer trash.Close()
	if err := removeBound(trash, rec.Trash, &rec.PurgeTrash, rec.Tree, save, nil); err != nil {
		return err
	}
	return d.treeDrop(rec.Tree)
}

// preserve makes sure a recovery ref holds the commit the trashed tree's
// HEAD is at, when no other ref reaches it.
func preserve(ctx context.Context, rec *treeRecord, save func() error) error {
	head, err := adminHead(ctx, *rec)
	if err != nil {
		return err
	}
	head = cmp.Or(head, rec.HeadNow, rec.Head)
	if head == "" {
		return nil
	}
	if c, err := refCommit(ctx, *rec, head); err != nil || c == "" {
		return err // "": no such commit any more, so nothing to keep
	}
	m, mr, err := mainRepo(*rec)
	if err != nil {
		return err
	}
	unreached, err := gitstat.UnreachedPinned(ctx, m, mr, head, "")
	m.Close()
	if err != nil || len(unreached) == 0 {
		return err
	}
	rec.KeepCommits, rec.HeadNow = true, head
	return keepRecovery(ctx, rec, save)
}

// adminHead is the commit the trashed tree's admin HEAD is at now, ""
// when its admin folder or HEAD is gone. Something in the moved tree may
// have committed since the removal. A purge cut short may have moved the
// folder to PurgeAdmin already, so that name is read first.
func adminHead(ctx context.Context, rec treeRecord) (string, error) {
	paths := []string{rec.Admin}
	if rec.PurgeAdmin != "" {
		paths = []string{filepath.Join(filepath.Dir(rec.Admin), rec.PurgeAdmin), rec.Admin}
	}
	for _, p := range paths {
		admin, id, err := pinned.Open(p)
		if err != nil {
			var pe *pinned.Error
			if errors.As(err, &pe) && pe.Code() == "not-found" {
				continue
			}
			return "", err
		}
		var commit string
		if id == rec.AdminID { // else another tree's: this one's is not here
			commit, _, err = resolveHead(ctx, rec, admin)
		}
		admin.Close()
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// a purge that stopped part way took HEAD
		case err != nil || commit != "":
			return commit, err
		}
	}
	return "", nil
}

var errNotOurs = errors.New("not the folder pitwall moved")

// removeBound deletes name in dir only once it is want: it first moves it,
// with MoveAside, to a fresh name only pitwall knows, recorded in *gone
// and saved before the move, so a purge cut short at any point finds it
// again. Then it runs moved, when not nil, and empties that folder
// through its own handle and removes it, which fails if anything was put
// in its place with something in it.
func removeBound(dir *os.Root, name string, gone *string, want pinned.ID, save, moved func() error) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	if *gone == "" {
		*gone = ".pitwall-purge-" + randomSuffix()
		if err := save(); err != nil {
			return err
		}
	}
	id, err := pinned.IDAt(f, *gone)
	switch {
	case err == nil && id != want:
		return fmt.Errorf("%s: %w", *gone, errNotOurs)
	case err == nil: // moved by an earlier run
	case !errors.Is(err, fs.ErrNotExist):
		return err
	default:
		id, err := pinned.IDAt(f, name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil // removed by an earlier run
		case err != nil:
			return err
		case id != want:
			return fmt.Errorf("%s: %w", name, errNotOurs)
		}
		if err := pinned.MoveAside(f, name, f, *gone, want); err != nil {
			return err
		}
	}
	if moved != nil {
		if err := moved(); err != nil {
			return err
		}
	}
	return removeIn(dir, f, *gone, want)
}

// removeIn deletes the folder name in dir, which must be want, by its
// entries through its own handle, then the empty folder.
func removeIn(dir *os.Root, f *os.File, name string, want pinned.ID) error {
	sub, err := openExact(dir, name)
	if err != nil {
		return err
	}
	defer sub.Close()
	if id, err := pinned.RootID(sub); err != nil || id != want {
		return fmt.Errorf("%s: %w", name, errNotOurs)
	}
	top, err := sub.Open(".")
	if err != nil {
		return err
	}
	ents, err := top.ReadDir(-1)
	top.Close()
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := sub.RemoveAll(e.Name()); err != nil {
			return err
		}
	}
	// shortcut: Root.Remove would also take a file or an empty folder put
	// at this private name after the check; no data can be in either.
	if id, err := pinned.IDAt(f, name); err != nil || id != want {
		return fmt.Errorf("%s: %w", name, errNotOurs)
	}
	return dir.Remove(name)
}

// trashLoop finishes interrupted removals and runs the sweeper, at start
// and once a day.
func (d *Daemon) trashLoop(ctx context.Context) {
	for {
		d.recoverRemovals(ctx)
		d.sweepTrash(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}
