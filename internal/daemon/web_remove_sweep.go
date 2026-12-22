package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// The trash sweeper: it purges a trashed tree trashFor after its removal.

// trashFor is how long a trashed tree is kept before the sweeper purges
// it. shortcut: fixed, not [worktrees] trash_days yet; read it from
// config.toml only when it comes, never from a repo's worktree.toml, which
// an agent writes.
const trashFor = 7 * 24 * time.Hour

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
			if err := d.treePut(rec); err != nil {
				log.Printf("worktree %s: record: %v", rec.Name, err)
			}
			continue
		}
		if rec.State == treeTrashed && now.Sub(rec.RemovedAt) < trashFor {
			if rec.MeasuredAt.After(now) || now.Sub(rec.MeasuredAt) >= 24*time.Hour {
				d.measure(rec, now)
			}
			continue
		}
		if err := d.purge(ctx, rec); err != nil {
			if cur, ok := d.treeGet(rec.Tree); ok {
				cur.Problem = err.Error()
				if err := d.treePut(cur); err != nil {
					log.Printf("worktree %s: record: %v", rec.Name, err)
				}
			}
			log.Printf("worktree %s: purge incomplete: %v", rec.Name, err)
		}
	}
}

// maxMeasured bounds the entries the sweeper counts in one trash entry.
var maxMeasured = 1_000_000

// measure records the size of rec's trash entry, read through handles:
// the entries below it, at most maxMeasured, and their bytes. A measure
// that cannot read all of them keeps the last good one.
func (d *Daemon) measure(rec treeRecord, now time.Time) {
	size, files, err := measureTree(rec)
	if err != nil {
		log.Printf("worktree %s: measure: %v", rec.Name, err)
		return
	}
	if cur, ok := d.treeGet(rec.Tree); ok && cur.State == treeTrashed {
		cur.Size, cur.Files, cur.MeasuredAt = size, files, now
		if err := d.treePut(cur); err != nil {
			log.Printf("worktree %s: record: %v", rec.Name, err)
		}
	}
}

func measureTree(rec treeRecord) (size int64, files int, err error) {
	tree, err := openTrash(rec)
	if err != nil {
		return 0, 0, err
	}
	defer tree.Close()
	err = fs.WalkDir(tree.FS(), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		if fi.Mode().IsRegular() {
			size += fi.Size()
		}
		if files++; files >= maxMeasured {
			return fs.SkipAll
		}
		return nil
	})
	return size, files, err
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
	stopAt(stepPurgeAdmin)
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
	trash, err := openTrashDir(m, false)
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
