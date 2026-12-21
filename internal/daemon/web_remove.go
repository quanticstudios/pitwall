package daemon

import (
	"bytes"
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
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/web"
)

// Web worktree removal (docs/designs/eng-3894/worktrees.md#removeworktree).
// A web client's removal deletes nothing: under the checkout lease it moves
// the tree into <repo>/.worktrees/.trash with one rename, keeps every commit
// reachable, and leaves the bytes to the trash sweeper, trashDays later.
// Which trees it may move is the daemon's own record of the trees it made,
// keyed by pinned.ID, never git's registration or the ownership mark.

// trashDays is how long a trashed tree is kept before the sweeper purges it
// ([worktrees] trash_days in the design).
const trashDays = 7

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

	// Set when a removal starts (removing).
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
	HeadNow      string    `json:",omitempty"` // HEAD when the tree moved
	Problem      string    `json:",omitempty"` // the last purge's error
}

// trashDir is the folder trashed trees of r's repo are in.
func (r treeRecord) trashDir() string { return filepath.Join(r.Repo, ".worktrees", ".trash") }

// trees is the daemon's record of the worktrees it made, in Options.Trees.
// Each change rewrites the file through a temporary file, flushed, and a
// rename.
type trees struct {
	mu     sync.Mutex
	loaded bool
	list   []treeRecord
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
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("worktree records: %v", err)
		}
		return
	}
	if err := json.Unmarshal(b, &d.trees.list); err != nil {
		log.Printf("worktree records: %v", err)
	}
}

// treesSave writes the records; callers hold d.trees.mu.
func (d *Daemon) treesSave() error {
	if d.o.Trees == "" {
		return errors.New("this pitwall keeps no worktree records")
	}
	b, err := json.MarshalIndent(d.trees.list, "", "\t")
	if err != nil {
		return err
	}
	tmp := d.o.Trees + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, d.o.Trees)
	}
	return err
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

// treePut stores r, replacing the record of its tree, and saves.
func (d *Daemon) treePut(r treeRecord) error {
	d.trees.mu.Lock()
	defer d.trees.mu.Unlock()
	d.treesLoad()
	if i := slices.IndexFunc(d.trees.list, func(o treeRecord) bool { return o.Tree == r.Tree }); i >= 0 {
		d.trees.list[i] = r
	} else {
		d.trees.list = append(d.trees.list, r)
	}
	return d.treesSave()
}

// treeDrop forgets tree id's record.
func (d *Daemon) treeDrop(id pinned.ID) error {
	d.trees.mu.Lock()
	defer d.trees.mu.Unlock()
	d.treesLoad()
	d.trees.list = slices.DeleteFunc(d.trees.list, func(r treeRecord) bool { return r.Tree == id })
	return d.treesSave()
}

// treeRecords is a copy of every record.
func (d *Daemon) treeRecords() []treeRecord {
	d.trees.mu.Lock()
	defer d.trees.mu.Unlock()
	d.treesLoad()
	return slices.Clone(d.trees.list)
}

// recordTree records a worktree the daemon just made, from the Trust its
// tab got (trustNew): only a linked worktree at <repo>/.worktrees/<name>
// whose common dir is <repo>/.git, the git folder of the trusted main
// checkout that lent it trust. Callers hold d.mu, so it reads no folder:
// the main checkout's ID is that tab's, and the file is written after.
func (d *Daemon) recordTree(t pinned.Repo) {
	wts := filepath.Dir(t.Path)
	repo := filepath.Dir(wts)
	if filepath.Base(wts) != ".worktrees" || t.GitDir == t.CommonDir || t.CommonDir != filepath.Join(repo, ".git") || d.o.Trees == "" {
		return
	}
	i := slices.IndexFunc(d.st.Workspaces, func(w model.Workspace) bool {
		return w.Trust != nil && w.Trust.Path == repo && w.Trust.GitDirID == t.CommonDirID && w.Trust.CommonDirID == t.CommonDirID
	})
	if i < 0 {
		return
	}
	r := treeRecord{Repo: repo, RepoID: d.st.Workspaces[i].Trust.ID, Name: filepath.Base(t.Path), Tree: t.ID, Admin: t.GitDir, AdminID: t.GitDirID, Common: t.CommonDir, CommonID: t.CommonDirID, State: treeOwned}
	d.trees.mu.Lock()
	d.treesLoad()
	d.trees.list = append(slices.DeleteFunc(d.trees.list, func(o treeRecord) bool { return o.Tree == r.Tree }), r)
	d.trees.mu.Unlock()
	go func() {
		d.trees.mu.Lock()
		defer d.trees.mu.Unlock()
		if err := d.treesSave(); err != nil { // the record is in memory; a removal saves it again
			log.Printf("worktree %s: record not saved: %v", t.Path, err)
		}
	}()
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

// readTree reads the tree tab t holds and its branch's commit, after
// checking that t is still the folder it was trusted with.
func readTree(ctx context.Context, t pinned.Repo, r treeRecord, removeBranch bool) (treeState, error) {
	if err := t.Verify(); err != nil {
		return treeState{}, err
	}
	st, err := gitstat.ReadTreeState(ctx, t.Path)
	if err != nil {
		return treeState{}, invalid("%v", err)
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
	if s.Unreached, err = gitstat.Unreached(ctx, r.Repo, st.Head, gone); err != nil {
		return s, invalid("%v", err)
	}
	return s, nil
}

// refCommit is the commit ref is at in r's main checkout, "" when there is
// no such ref.
func refCommit(ctx context.Context, r treeRecord, ref string) (string, error) {
	root, m, err := mainRepo(r)
	if err != nil {
		return "", err
	}
	defer root.Close()
	out, err := gitstat.PinnedGit(ctx, root, m, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}").Output()
	if err != nil {
		var c interface{ Code() string }
		if errors.As(err, &c) {
			return "", err
		}
		return "", nil
	}
	return strings.TrimSpace(string(out)), nil
}

// reftable reports whether r's repo keeps refs in reftable, where a
// worktree's HEAD is not the admin folder's HEAD file.
func reftable(ctx context.Context, r treeRecord) (bool, error) {
	root, m, err := mainRepo(r)
	if err != nil {
		return false, err
	}
	defer root.Close()
	out, err := gitstat.PinnedGit(ctx, root, m, "config", "--get", "extensions.refStorage").Output()
	if err != nil {
		var c interface{ Code() string }
		if errors.As(err, &c) {
			return false, err
		}
		return false, nil // unset: files
	}
	return strings.TrimSpace(string(out)) == "reftable", nil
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

// webRemoveWorktree answers removeWorktree: a preview and a token without
// confirm, the move to the trash with it.
func (d *Daemon) webRemoveWorktree(ctx context.Context, req web.WorktreeRequest) (map[string]any, error) {
	t, err := d.removeTarget(ctx, req)
	if err != nil {
		return nil, err
	}
	if rt, err := reftable(ctx, t.rec); err != nil {
		return nil, err
	} else if rt {
		return nil, chatError{"unsupported", "pitwall does not remove worktrees for a web client in a reftable repo: a worktree's HEAD is not a file there"}
	}
	s, err := readTree(ctx, t.trust, t.rec, req.RemoveBranch)
	if err != nil {
		return nil, err
	}
	ids := []pinned.ID{t.rec.Tree, t.rec.AdminID}
	key := removeKey(req, t.p.ws.ID, s)
	running := false
	t.p.c.run(func() { running = t.p.c.snap.Busy() })
	if req.Confirm == "" {
		token, expires := d.wt.confirms.issue(key, ids)
		return map[string]any{"confirm": map[string]any{
			"command": "removeWorktree", "sessionId": req.SessionID, "path": t.trust.Path, "branch": s.Branch,
			"head": s.Head, "changed": nonNil(s.Changed), "unreached": nonNil(s.Unreached), "running": running,
			"users": nonNil(d.treeUsers(t.trust.Path, t.p.ws.ID)), "teardown": "", "teardownSkipped": d.skippedTeardown(t.rec.Repo),
			"trash": t.rec.trashDir(), "purgeAfter": session.Stamp(time.Now().Add(trashDays * 24 * time.Hour)),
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
		return nil, err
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
	rec.State, rec.Trash = treeRemoving, rec.Name+"-"+randomSuffix()
	rec.RecoveryRef = "refs/pitwall/removed/" + gitstat.Slug(rec.Name) + "-" + randomSuffix()
	rec.KeepCommits = len(s.Unreached) > 0 || req.RemoveBranch
	rec.Head, rec.BranchRef, rec.BranchCommit, rec.RemoveBranch = s.Head, s.BranchRef, s.BranchCommit, req.RemoveBranch
	rec.Tab, rec.ClientTab, rec.RemovedAt = t.p.ws.ID, t.p.ws.ClientID, time.Now()
	if err := d.treePut(rec); err != nil {
		return nil, fmt.Errorf("record the removal: %w", err)
	}
	if stopAt(3) {
		return nil, errStopped
	}
	// 3. The rename, the commit point (README B9).
	if err := moveToTrash(rec); err != nil {
		rec.State = treeOwned
		rec.Trash, rec.RecoveryRef, rec.KeepCommits, rec.Head, rec.BranchRef, rec.BranchCommit, rec.RemoveBranch, rec.Tab, rec.ClientTab, rec.RemovedAt = "", "", false, "", "", "", false, "", false, time.Time{}
		if perr := d.treePut(rec); perr != nil {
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
		"purgeAfter": session.Stamp(rec.RemovedAt.Add(trashDays * 24 * time.Hour)),
		"movedFrom":  nonNil(moved),
		"notice":     "processes pitwall cannot see, such as an agent's tool, an editor or a dev server, keep running in the moved tree; their writes land in the trash and are purged with it",
	}
	if rec.KeepCommits || rec.HeadNow != rec.Head {
		out["recoveryRef"] = rec.RecoveryRef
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

// leaseTree takes the tree's checkout lease. A running turn answers busy;
// with force the chat's turn is interrupted first.
func (d *Daemon) leaseTree(ctx context.Context, t removeTarget, force bool) (func(), error) {
	checkout := t.trust.Path
	for wait := time.Now().Add(10 * time.Second); ; {
		release, ok := leases.write(checkout)
		if ok {
			busy := false
			t.p.c.run(func() { busy = t.p.c.snap.Busy() })
			if !busy {
				if names := d.busyIn(ctx, checkoutOf(ctx, checkout)); len(names) == 0 {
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
// trash, each safe to run twice, and stores the record trashed. A step
// that fails leaves the record removing, for the next start, and names
// itself in the warning.
func (d *Daemon) finishRemoval(ctx context.Context, rec treeRecord) (treeRecord, string) {
	var warn []string
	steps := []struct {
		n   int
		run func() error
	}{
		{4, func() error { return d.writeAdmin(ctx, &rec) }},
		{5, func() error { return keepRecovery(ctx, &rec) }},
		{6, func() error { return deleteBranch(ctx, &rec) }},
		{7, func() error { d.closeRemovedTab(ctx, rec); return nil }},
	}
	for _, s := range steps {
		if stopAt(s.n) {
			return rec, errStopped.Error()
		}
		if err := s.run(); err != nil {
			warn = append(warn, fmt.Sprintf("step %d: %v", s.n, err))
			if s.n == 4 {
				break // without the admin files nothing else may run: the tree stays in the trash
			}
		}
	}
	if len(warn) == 0 {
		rec.State = treeTrashed
	}
	if err := d.treePut(rec); err != nil {
		warn = append(warn, "record: "+err.Error())
	}
	if len(warn) == 0 {
		return rec, ""
	}
	return rec, "the worktree is in the trash, but pitwall did not finish: " + strings.Join(warn, "; ") + "; it finishes at its next start"
}

var commitRe = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// writeAdmin is step 4: git's admin files for the moved tree, written by
// pitwall through the admin folder's handle after checking that the moved
// tree's .git still leads to it. No git runs in the trash.
func (d *Daemon) writeAdmin(ctx context.Context, rec *treeRecord) error {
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
	head, err := readHead(admin)
	if err != nil {
		return err
	}
	line := strings.TrimSpace(head)
	commit := line
	if ref, ok := strings.CutPrefix(line, "ref: "); ok {
		if !strings.HasPrefix(ref, "refs/") {
			return chatError{"conflict", "the tree's HEAD names " + ref}
		}
		if commit, err = refCommit(ctx, *rec, ref); err != nil {
			return err
		}
	}
	if !commitRe.MatchString(commit) {
		return chatError{"conflict", "the tree's HEAD is not at a commit"}
	}
	if rec.HeadNow == "" {
		rec.HeadNow = commit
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

// keepRecovery is step 5: the recovery ref at the moved HEAD when the
// preview found commits only the tree reaches, the branch goes, or HEAD
// moved since the preview.
func keepRecovery(ctx context.Context, rec *treeRecord) error {
	if !rec.KeepCommits && (rec.HeadNow == "" || rec.HeadNow == rec.Head) {
		return nil
	}
	commit := cmpOr(rec.HeadNow, rec.Head)
	if now, err := refCommit(ctx, *rec, rec.RecoveryRef); err != nil {
		return err
	} else if now == commit {
		return nil // done before a restart
	}
	root, m, err := mainRepo(*rec)
	if err != nil {
		return err
	}
	defer root.Close()
	var stderr bytes.Buffer
	cmd := gitstat.PinnedGit(ctx, root, m, "update-ref", rec.RecoveryRef, commit, strings.Repeat("0", len(commit)))
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("recovery ref: %s: %w", strings.TrimSpace(stderr.String()), err)
	}
	rec.KeepCommits = true
	return nil
}

func cmpOr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// adminHead is the commit the trashed tree's admin HEAD is at now, ""
// when its admin folder is gone. Something in the moved tree may have
// committed since the removal.
func adminHead(ctx context.Context, rec treeRecord) (string, error) {
	admin, id, err := pinned.Open(rec.Admin)
	if err != nil {
		var pe *pinned.Error
		if errors.As(err, &pe) && pe.Code() == "not-found" {
			return "", nil
		}
		return "", err
	}
	defer admin.Close()
	if id != rec.AdminID {
		return "", nil // another tree's: this one's admin folder is gone
	}
	head, err := readHead(admin)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(head)
	if ref, ok := strings.CutPrefix(line, "ref: "); ok {
		if !strings.HasPrefix(ref, "refs/") {
			return "", errors.New("the tree's HEAD names " + ref)
		}
		return refCommit(ctx, rec, ref)
	}
	if !commitRe.MatchString(line) {
		return "", errors.New("the tree's HEAD is not at a commit")
	}
	return line, nil
}

// removeBound deletes name in dir only once it is want: it first moves it,
// with MoveAside, to a fresh name only pitwall knows, so a folder put at
// name after the check is not the one deleted.
// moved records the fresh name before the delete, so a purge that fails
// part way is retried there.
func removeBound(dir *os.Root, name string, want pinned.ID, moved func(string) error) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	gone := ".pitwall-purge-" + randomSuffix()
	if strings.HasPrefix(name, ".pitwall-purge-") {
		gone = name // moved by an earlier purge
	} else if err := pinned.MoveAside(f, name, f, gone, want); err != nil {
		return err
	}
	if err := moved(gone); err != nil {
		return err
	}
	return dir.RemoveAll(gone)
}

// deleteBranch is step 6: the branch goes only at the commit the token
// bound (B5); one moved or switched to is kept.
func deleteBranch(ctx context.Context, rec *treeRecord) error {
	if !rec.RemoveBranch || rec.BranchRef == "" || rec.BranchKept != "" {
		return nil
	}
	if rec.HeadNow != "" && rec.HeadNow != rec.Head {
		// why: the recovery ref holds the new HEAD, not the branch's commit.
		rec.BranchKept = "HEAD moved since the preview"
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
// queues a cleanup with teardown (W6). A client tab's base ref goes too.
func (d *Daemon) closeRemovedTab(ctx context.Context, rec treeRecord) {
	d.mu.Lock()
	var closing []Pane
	if d.workspace(rec.Tab) != nil {
		closing = d.removeWorkspace(rec.Tab)
		d.changed()
	}
	d.mu.Unlock()
	closeAll(closing)
	if rec.ClientTab {
		root, m, err := mainRepo(rec)
		if err == nil {
			gitstat.PinnedGit(ctx, root, m, "update-ref", "-d", gitstat.BaseRef(rec.Tab)).Run()
			root.Close()
		}
	}
}

// recoverRemovals brings each removing record in line with the folders at
// start: a tree in the trash finishes its steps; one still at its name was
// never moved and is owned again; one at neither is lost, and nothing is
// deleted.
func (d *Daemon) recoverRemovals(ctx context.Context) {
	for _, rec := range d.treeRecords() {
		if rec.State != treeRemoving {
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
		switch {
		case at(rec.trashDir(), rec.Trash):
			if _, warning := d.finishRemoval(ctx, rec); warning != "" {
				log.Printf("worktree %s: %s", rec.Name, warning)
			}
		case at(filepath.Join(rec.Repo, ".worktrees"), rec.Name):
			rec.State, rec.Trash = treeOwned, ""
			d.treePut(rec)
		default:
			rec.State = treeLost
			d.treePut(rec)
		}
	}
}

// sweepTrash purges each trashed tree trashDays after its removal: the
// recovery ref made sure of, then its admin folder and its bytes deleted
// through handles. Only recorded entries are touched; a removedAt in the
// future (the clock went back) restarts at now.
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
		if rec.State == treeTrashed && now.Sub(rec.RemovedAt) < trashDays*24*time.Hour {
			continue
		}
		if err := d.purge(ctx, rec); err != nil {
			if cur, ok := d.treeGet(rec.Tree); ok { // trashed until preservation succeeded, purging after
				cur.Problem = err.Error()
				d.treePut(cur)
			}
			log.Printf("worktree %s: purge incomplete: %v", rec.Name, err)
		}
	}
}

func (d *Daemon) purge(ctx context.Context, rec treeRecord) error {
	if rec.State == treeTrashed {
		// The commits only the tree reached outlive it.
		head, err := adminHead(ctx, rec)
		if err != nil {
			return err
		}
		if head = cmpOr(head, rec.HeadNow, rec.Head); head != "" {
			unreached, err := gitstat.Unreached(ctx, rec.Repo, head, "")
			if err != nil {
				return err
			}
			if len(unreached) > 0 {
				rec.KeepCommits, rec.HeadNow = true, head
				if err := keepRecovery(ctx, &rec); err != nil {
					return err
				}
			}
		}
		rec.State, rec.Problem = treePurging, ""
		if err := d.treePut(rec); err != nil {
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
		name := filepath.Base(rec.Admin)
		dir, derr := wts.Open(".")
		if derr == nil {
			aid, ierr := pinned.IDAt(dir, name)
			dir.Close()
			switch {
			case errors.Is(ierr, fs.ErrNotExist):
			case ierr != nil:
				wts.Close()
				return ierr
			case aid != rec.AdminID:
				// another worktree took the name: not this tree's
			default:
				if err := removeBound(wts, name, rec.AdminID, func(n string) error {
					rec.Admin = filepath.Join(filepath.Dir(rec.Admin), n)
					return d.treePut(rec)
				}); err != nil {
					wts.Close()
					return err
				}
			}
		}
		wts.Close()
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
	dir, err := trash.Open(".")
	if err != nil {
		return err
	}
	tid, err := pinned.IDAt(dir, rec.Trash)
	dir.Close()
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case tid != rec.Tree:
		return errors.New(rec.Trash + " in the trash is not the tree pitwall moved there")
	default:
		if err := removeBound(trash, rec.Trash, rec.Tree, func(n string) error {
			rec.Trash = n
			return d.treePut(rec)
		}); err != nil {
			return err
		}
	}
	return d.treeDrop(rec.Tree)
}

// trashLoop runs the sweeper at start, after finishing interrupted
// removals, and once a day.
func (d *Daemon) trashLoop(ctx context.Context) {
	d.recoverRemovals(ctx)
	for {
		d.sweepTrash(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}
