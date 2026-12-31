package clone

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// The copy path (clone.md, Publishing step 3): the rename answered EXDEV,
// so the clone is copied into .pitwall-clone-<random>, a folder the copy
// makes in the destination's parent, then renamed onto the final name.
// A record in the clones folder names that folder by its parent's ID and
// its own, so the next start removes it after a crash, and nothing else.

// record is a copy in progress, kept in the clones folder as r-<random>.
type record struct {
	Top      string    `json:"top"`    // the trusted root's path
	Parent   string    `json:"parent"` // slash path of the parent below Top, "" for Top
	ParentID pinned.ID `json:"parentId"`
	Name     string    `json:"name"` // .pitwall-clone-<random>, in the parent
	ID       pinned.ID `json:"id"`   // the copy folder's, once Mkdir returned; zero before
}

type copyRun struct {
	s      *Stage
	file   string // the record's name in the clones folder
	rec    record
	parent *os.Root
	dir    *os.Root // the copy folder, held from its Mkdir on
}

// copyTo copies held's repo to base in parent and publishes it there with
// one no-replace rename of the copy folder, which MoveAside checks is the
// folder the copy made (C4, C10).
func (s *Stage) copyTo(ctx context.Context, top, parentRel string, parent, held *os.Root, base, rel string) (warning string, err error) {
	c, err := s.beginCopy(top, parentRel, parent)
	if err != nil {
		return "", fileError(err, rel)
	}
	published := false
	defer func() {
		if !published {
			c.undo() // a failure leaves the record, and the next start removes the folder
		}
		c.dir.Close()
	}()
	settings, err := probeFor(c.dir)
	if err != nil {
		return "", fileError(err, rel)
	}
	repo, err := held.Open("repo")
	if err != nil {
		return "", err
	}
	err = gitstat.SetConfig(ctx, repo, settings)
	repo.Close()
	if err != nil {
		return "", failure(ctx, err)
	}
	src, err := held.OpenRoot("repo")
	if err != nil {
		return "", err
	}
	err = copyTree(ctx, src, c.dir, c.rec.Name)
	src.Close()
	if err != nil {
		return "", copyError(ctx, err, rel)
	}
	call(beforeCommit, c.rec.Name)
	if ctx.Err() != nil {
		return "", failure(ctx, ctx.Err())
	}
	to, err := parent.Open(".")
	if err != nil {
		return "", fileError(err, rel)
	}
	err = pinned.MoveAside(to, c.rec.Name, to, base, c.rec.ID)
	to.Close()
	if err != nil {
		return "", publishError(err, rel)
	}
	published = true
	call(afterPublish, c.rec.Name)
	if err := s.root.Remove(c.file); err != nil {
		return "the clone's copy record " + c.file + " in " + s.path + " was not removed (" + err.Error() + "); pitwall drops it at its next start", nil
	}
	return "", nil
}

// beginCopy writes the record, then makes the copy folder in parent and
// records its ID, and opens it, checking it is the folder made.
func (s *Stage) beginCopy(top, parentRel string, parent *os.Root) (*copyRun, error) {
	pid, err := pinned.RootID(parent)
	if err != nil {
		return nil, err
	}
	n := nonce()
	c := &copyRun{s: s, file: "r-" + n, parent: parent, rec: record{Top: top, Parent: parentRel, ParentID: pid, Name: ".pitwall-clone-" + n}}
	if err := c.save(); err != nil {
		return nil, err
	}
	if err := parent.Mkdir(c.rec.Name, 0o755); err != nil {
		return nil, errors.Join(err, s.root.Remove(c.file))
	}
	c.rec.ID, err = idIn(parent, c.rec.Name)
	if err == nil {
		err = c.save()
	}
	if err == nil {
		c.dir, err = parent.OpenRoot(c.rec.Name)
	}
	if err == nil {
		if got, gerr := pinned.RootID(c.dir); gerr != nil || got != c.rec.ID {
			c.dir.Close()
			c.dir = nil
			err = errorf("conflict", "the clone's copy folder changed while pitwall made it")
		}
	}
	if err != nil {
		if !c.rec.ID.IsZero() && removeDir(parent, c.rec.Name, c.rec.ID) == nil {
			s.root.Remove(c.file)
		}
		return nil, err
	}
	return c, nil
}

// save writes c's record and flushes it to disk.
func (c *copyRun) save() error {
	b, _ := json.Marshal(c.rec)
	f, err := c.s.root.OpenFile(c.file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

// undo removes the copy folder, if it is still the one made, and then the
// record. A removal that fails keeps the record for the next start.
func (c *copyRun) undo() {
	if removeDir(c.parent, c.rec.Name, c.rec.ID) == nil {
		c.s.root.Remove(c.file)
	}
}

// recover finishes the copy record name a killed daemon left: the folder
// it names is removed only if its parent, walked from the record's top,
// and the folder are the ones recorded. nil drops the record: done, or
// nothing there is provably the copy's.
func (s *Stage) recover(name string) error {
	b, err := s.root.ReadFile(name)
	var r record
	if err != nil || json.Unmarshal(b, &r) != nil || r.ID.IsZero() || !strings.HasPrefix(r.Name, ".pitwall-clone-") || strings.ContainsAny(r.Name, `/\`) {
		return nil
	}
	top, _, err := pinned.Open(r.Top)
	if err != nil {
		return nil
	}
	defer top.Close()
	var parts []string
	if r.Parent != "" {
		parts = strings.Split(r.Parent, "/")
	}
	parent, err := walk(top, parts)
	if err != nil {
		return nil
	}
	defer parent.Close()
	if id, err := pinned.RootID(parent); err != nil || id != r.ParentID {
		return nil
	}
	return removeDir(parent, r.Name, r.ID)
}

// removeDir removes the folder name in parent only while it is want:
// emptied through its own handle, then removed as an empty folder, so a
// file, a link or a filled folder swapped in at name is never removed
// (C4). nil when name is gone or is not want.
func removeDir(parent *os.Root, name string, want pinned.ID) error {
	if id, err := idIn(parent, name); err != nil || id != want {
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return err
	}
	if id, err := pinned.RootID(dir); err != nil || id != want {
		dir.Close()
		return err
	}
	names, err := entries(dir)
	for _, n := range names {
		err = errors.Join(err, dir.RemoveAll(n))
	}
	dir.Close()
	if err != nil {
		return err
	}
	if id, err := idIn(parent, name); err != nil || id != want {
		return nil
	}
	err = rmdirAt(parent, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// copyTree copies the tree src holds into dst, one name at a time through
// handles it opened itself: folders with Mkdir, then opened and checked,
// files with O_CREATE|O_EXCL, symlinks with Symlink, never through a link,
// so a swap inside dst fails the copy instead of redirecting it (C9). at
// is dst's path below the destination's parent, for afterMkdir.
func copyTree(ctx context.Context, src, dst *os.Root, at string) error {
	d, err := src.Open(".")
	if err != nil {
		return err
	}
	list, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return err
	}
	slices.SortFunc(list, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, e := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		switch e.Type() {
		case fs.ModeDir:
			err = copyDir(ctx, src, dst, name, path.Join(at, name))
		case 0:
			err = copyFile(src, dst, name)
		case fs.ModeSymlink:
			var target string
			if target, err = src.Readlink(name); err == nil {
				if err = dst.Symlink(target, name); err != nil && !errors.Is(err, fs.ErrExist) {
					err = errorf("unsupported", "this folder's file system cannot hold the repo's symlinks: %v", err)
				}
			}
		default:
			err = errorf("invalid", "the clone holds %s, which is neither a file, a folder nor a symlink", path.Join(at, name))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyDir(ctx context.Context, src, dst *os.Root, name, at string) error {
	if err := dst.Mkdir(name, 0o755); err != nil {
		return err
	}
	call(afterMkdir, at)
	want, err := idIn(dst, name)
	if err != nil {
		return err
	}
	sub, err := dst.OpenRoot(name)
	if err != nil {
		return errorf("conflict", "%s changed while pitwall copied the clone", at)
	}
	defer sub.Close()
	if got, err := pinned.RootID(sub); err != nil || got != want {
		return errorf("conflict", "%s changed while pitwall copied the clone", at)
	}
	from, err := src.OpenRoot(name)
	if err != nil {
		return err
	}
	defer from.Close()
	return copyTree(ctx, from, sub, at)
}

// copyFile copies name's bytes, with mode 0755 for an executable source
// and 0644 otherwise, less what a private source gives others; times and extended attributes are not kept.
func copyFile(src, dst *os.Root, name string) error {
	in, err := src.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := dst.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	mode := os.FileMode(0o644)
	if fi.Mode()&0o100 != 0 {
		mode = 0o755
	}
	if fi.Mode()&0o077 == 0 { // a file addFiles wrote
		mode &^= 0o077
	}
	return errors.Join(err, out.Chmod(mode), out.Close())
}

// copyError is the answer for the copy's err.
func copyError(ctx context.Context, err error, rel string) error {
	switch {
	case ctx.Err() != nil:
		return failure(ctx, err)
	case errors.Is(err, fs.ErrExist):
		return errorf("conflict", "the repo has names that collide on %s's file system", rel)
	case errors.Is(err, syscall.ENOSPC):
		return errorf("invalid", "no room left on %s's file system: %v", rel, err)
	}
	return fileError(err, rel)
}
