package daemon

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/web"
)

// Web worktree removal (docs/designs/eng-3894/worktrees.md#removeworktree).
// A web client's removal deletes nothing: under the checkout lease it moves
// the tree into <repo>/.worktrees/.trash with one rename, keeps every commit
// reachable, and leaves the bytes to the trash sweeper, trashFor later.
// Which trees it may move is the daemon's own record of the trees it made,
// keyed by pinned.ID, never git's registration or the ownership mark.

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

// openTrashDir opens the trash of r's repo through m, the main checkout's
// handle, making it when make is set.
func openTrashDir(m *os.Root, make bool) (*os.Root, error) {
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

// openTrash opens rec's entry in the trash, through handles, and checks it
// is the tree pitwall moved there.
func openTrash(rec treeRecord) (*os.Root, error) {
	m, _, err := mainRepo(rec)
	if err != nil {
		return nil, err
	}
	defer m.Close()
	trash, err := openTrashDir(m, false)
	if err != nil {
		return nil, err
	}
	defer trash.Close()
	tree, err := openExact(trash, rec.Trash)
	if err != nil {
		return nil, err
	}
	if id, err := pinned.RootID(tree); err != nil || id != rec.Tree {
		tree.Close()
		return nil, chatError{"conflict", filepath.Join(rec.trashDir(), rec.Trash) + " is not the tree pitwall moved"}
	}
	return tree, nil
}

func randomSuffix() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// The confirm's steps (worktrees.md#removeworktree), and the points the
// test hook removeAt runs at.
const (
	stepLease      = 1 + iota // the checkout lease
	stepLiveUsers             // live pane folders
	stepMove                  // the rename into the trash, the commit point
	stepAdmin                 // git's admin files for the moved tree
	stepRecovery              // the recovery ref
	stepBranch                // the branch, with removeBranch
	stepTab                   // the tab closes
	stepTrashed               // after step 7: the trashed record's save
	stepPurgeAdmin            // a purge's move of the admin folder, after its first preserve
)

// removeAt is a test hook: it runs at the start of each step from
// stepLiveUsers on and, answering true, stops the removal there, as a
// daemon killed then would. At stepPurgeAdmin its answer is ignored.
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
	if stopAt(stepLiveUsers) {
		return nil, errStopped
	}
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
	if stopAt(stepMove) {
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
	trash, err := openTrashDir(m, true)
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
		{stepAdmin, func() error { return d.writeAdmin(ctx, &rec, save) }},
		{stepRecovery, func() error { return keepRecovery(ctx, &rec, save) }},
		{stepBranch, func() error { return deleteBranch(ctx, &rec) }},
		{stepTab, func() error { return d.closeRemovedTab(ctx, rec) }},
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
	if warn == "" && stopAt(stepTrashed) {
		return rec, errStopped.Error()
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
	tree, err := openTrash(*rec)
	if err != nil {
		return err
	}
	defer tree.Close()
	moved := filepath.Join(rec.trashDir(), rec.Trash)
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
		// at reports whether the tree is at dir/name; an error is no answer,
		// so the record stays removing for the next start.
		at := func(dir, name string) (bool, error) {
			root, id, err := pinned.Open(filepath.Join(dir, name))
			var pe *pinned.Error
			if errors.As(err, &pe) && pe.Code() == "not-found" {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			root.Close()
			return id == rec.Tree, nil
		}
		inTrash, err := at(rec.trashDir(), rec.Trash)
		atName := false
		if err == nil && !inTrash {
			atName, err = at(filepath.Join(rec.Repo, ".worktrees"), rec.Name)
		}
		switch {
		case err != nil:
			log.Printf("worktree %s: removal not finished: %v", rec.Name, err)
			err = nil
		case inTrash:
			if _, warning := d.finishRemoval(ctx, rec); warning != "" {
				log.Printf("worktree %s: %s", rec.Name, warning)
			}
		case atName:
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
