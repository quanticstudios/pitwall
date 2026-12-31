// Package clone runs a web client's gitClone (docs/designs/eng-3894/clone.md):
// git clones into a private staging folder under the daemon's state
// folder, which no tab's folder contains, and the result moves into the
// workspace with one no-replace rename through handles. Nothing in the
// workspace is removed by name.
package clone

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// Error is a refusal with the web protocol's code.
type Error struct{ code, msg string }

func (e *Error) Error() string { return e.msg }

// Code is the web protocol's code for e.
func (e *Error) Code() string { return e.code }

func errorf(code, format string, a ...any) error { return &Error{code, fmt.Sprintf(format, a...)} }

// For tests: afterStage runs once git's folder is open and before git
// starts, and beforePublish before the first rename, each with the staging
// folder's path. On the copy path, afterMkdir runs after each folder the
// copy makes, with its path below the destination's parent, and
// beforeCommit before the final rename. afterPublish runs right after the
// rename that publishes, on either path. rename and probeFor stand in for
// the OS.
var (
	afterStage, beforePublish, afterPublish, afterMkdir, beforeCommit func(string)

	rename   = pinned.RenameNoReplace
	probeFor = probe
)

func call(f func(string), stage string) {
	if f != nil {
		f(stage)
	}
}

// Stage is the daemon's clones folder, $XDG_STATE_HOME/pitwall/clones,
// held open. Only the daemon writes there.
type Stage struct {
	path string
	root *os.Root
}

// Open makes and opens the clones folder at path, mode 0700, through a
// handle of its parent, the state folder, so a link planted at path is
// refused, never followed. It then finishes what a killed daemon's clones
// left: each copy record's folder in a workspace, removed only when its
// parent and the folder are still the ones recorded, and every other
// entry of the clones folder, removed through its handle.
func Open(path string) (*Stage, error) {
	state, name := filepath.Dir(path), filepath.Base(path)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(state) // why: B1 walks a path resolved once; only the clones child must be what pitwall made
	if err != nil {
		return nil, err
	}
	sr, _, err := pinned.Open(real)
	if err != nil {
		return nil, err
	}
	defer sr.Close()
	if err := sr.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	root, err := walk(sr, []string{name})
	if err != nil {
		return nil, err
	}
	s := &Stage{path: filepath.Join(real, name), root: root}
	names, err := entries(root)
	keep := map[string]bool{}
	for _, n := range names {
		if strings.HasPrefix(n, "r-") && s.recover(n) != nil {
			keep[n] = true // the next start tries again
		}
	}
	for _, n := range names {
		if !keep[n] {
			err = errors.Join(err, root.RemoveAll(n))
		}
	}
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("clean %s: %w", s.path, err)
	}
	return s, nil
}

// entries is the names in the folder root holds.
func entries(root *os.Root) ([]string, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.Readdirnames(-1)
}

// Close closes the clones folder's handle.
func (s *Stage) Close() { s.root.Close() }

// Run clones url into rel, a new folder below the workspace ws holds; top
// is ws's path, which a copy record keeps for the next start. progress
// gets git's phases. The final rename is the commit point: before it, a
// failure or ctx ending removes what Run made and answers the error; after
// it Run answers nil, and warning says what cleanup was left for the next
// start.
func (s *Stage) Run(ctx context.Context, top string, ws *os.Root, rel, url string, progress func(string, int)) (warning string, err error) {
	return s.RunFiles(ctx, top, ws, rel, url, nil, progress)
}

// RunFiles is Run with files added to the clone before it is published:
// all of them, or no clone.
func (s *Stage) RunFiles(ctx context.Context, top string, ws *os.Root, rel, url string, files []File, progress func(string, int)) (warning string, err error) {
	parts, err := relParts(rel)
	if err != nil {
		return "", err
	}
	paths, err := checkFiles(files)
	if err != nil {
		return "", err
	}
	if err := gitstat.CloneURL(url); err != nil {
		return "", &Error{"invalid", err.Error()}
	}
	parent, err := walk(ws, parts[:len(parts)-1])
	if err != nil {
		return "", err
	}
	defer parent.Close()
	base := parts[len(parts)-1]
	if err := free(parent, rel, base); err != nil {
		return "", err
	}
	name := "c-" + nonce()
	if err := s.root.Mkdir(name, 0o700); err != nil {
		return "", err
	}
	published := false
	defer func() {
		if rerr := s.root.RemoveAll(name); rerr != nil && published {
			w := fmt.Sprintf("the clone's staging folder %s was not removed (%v); pitwall removes it at its next start", filepath.Join(s.path, name), rerr)
			warning = strings.TrimPrefix(warning+"; "+w, "; ")
		}
	}()
	stagePath := filepath.Join(s.path, name)
	stage, held, err := s.openVerifiedStage(name, stagePath)
	if err != nil {
		return "", err
	}
	defer stage.Close()
	defer held.Close()
	call(afterStage, stagePath)
	if err := gitstat.Clone(ctx, stage, url, "repo", progress); err != nil {
		return "", failure(ctx, err)
	}
	if err := addFiles(held, files, paths); err != nil {
		return "", failure(ctx, err)
	}
	to, err := parent.Open(".")
	if err != nil {
		return "", fileError(err, rel)
	}
	defer to.Close()
	call(beforePublish, stagePath)
	if ctx.Err() != nil {
		return "", failure(ctx, ctx.Err())
	}
	// why: on the rename path git's own probe of the staging folder holds,
	// since a rename that works stays on one file system; the copy path
	// probes the destination.
	err = rename(stage, "repo", to, base)
	if errors.Is(err, syscall.EXDEV) { // whatever the devices say (C10)
		w, err := s.copyTo(ctx, top, strings.Join(parts[:len(parts)-1], "/"), parent, held, base, rel)
		published = err == nil
		return w, err
	}
	if err != nil {
		return "", publishError(err, rel)
	}
	published = true
	call(afterPublish, stagePath)
	return "", nil
}

// openVerifiedStage opens the staging folder name just made twice, through the
// handle and by its path, so git's config read has a path, and checks both
// are the folder made through the handle, and that it is empty (C4).
func (s *Stage) openVerifiedStage(name, path string) (*os.File, *os.Root, error) {
	want, err := idIn(s.root, name)
	if err != nil {
		return nil, nil, err
	}
	held, err := s.root.OpenRoot(name)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		held.Close()
		return nil, nil, err
	}
	got, err := pinned.IDOf(f)
	gotHeld, err2 := pinned.RootID(held)
	if err == nil && err2 == nil && got == want && gotHeld == want {
		if _, err = f.Readdirnames(1); err == io.EOF {
			return f, held, nil
		}
	}
	f.Close()
	held.Close()
	return nil, nil, errorf("conflict", "the clone's staging folder changed while pitwall made it")
}

// relParts splits rel, a slash-separated path below the workspace, into
// its elements: no "", ".", ".." or .git element, which is git's to run.
func relParts(rel string) ([]string, error) {
	bad := errorf("invalid", "path %q must be a new folder below the workspace: relative, slash-separated, with no \"..\", \".\" or .git element", rel)
	if rel == "" || len(rel) > 4096 || strings.ContainsAny(rel, "\\\x00") || strings.HasPrefix(rel, "/") || filepath.VolumeName(rel) != "" {
		return nil, bad
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.EqualFold(p, ".git") {
			return nil, bad
		}
	}
	return parts, nil
}

// walk opens parts below root one at a time: each must be exactly a
// folder, and the handle opened must be the one checked, so a link or a
// swap on the way is refused, never followed.
func walk(root *os.Root, parts []string) (*os.Root, error) {
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	at := ""
	for _, part := range parts {
		at = filepath.ToSlash(filepath.Join(at, part))
		fi, err := dir.Lstat(part)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			err = errorf("not-found", "the folder %s does not exist", at)
		case err != nil:
			err = fileError(err, at)
		case fi.Mode().Type() == fs.ModeSymlink:
			err = errorf("invalid", "%s is a symlink", at)
		case fi.Mode().Type() != fs.ModeDir:
			err = errorf("invalid", "%s is not a folder", at)
		}
		var want pinned.ID
		if err == nil {
			want, err = idIn(dir, part)
		}
		var next *os.Root
		if err == nil {
			next, err = dir.OpenRoot(part)
		}
		dir.Close()
		if err != nil {
			return nil, fileError(err, at)
		}
		if got, err := pinned.RootID(next); err != nil || got != want {
			next.Close()
			return nil, errorf("conflict", "%s changed while pitwall opened it", at)
		}
		dir = next
	}
	return dir, nil
}

func idIn(root *os.Root, name string) (pinned.ID, error) {
	d, err := root.Open(".")
	if err != nil {
		return pinned.ID{}, err
	}
	defer d.Close()
	return pinned.IDAt(d, name)
}

// free answers conflict when base exists in parent.
func free(parent *os.Root, rel, base string) error {
	_, err := parent.Lstat(base)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err == nil:
		return errorf("conflict", "%s already exists", rel)
	}
	return fileError(err, rel)
}

// probe is what git's own probe would write into a repo checked out in
// dir (Sol cl-s1): whether a mode change to 0755 sticks, whether a symlink
// can be made, whether a name opens in another case. dir is the copy's own
// folder, which pitwall made and holds: nothing outside it is touched, and
// what it makes there it removes through that handle.
func probe(dir *os.Root) ([][2]string, error) {
	const name = ".pitwall-probe"
	f, err := dir.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	err = f.Chmod(0o755)
	var fi os.FileInfo
	if err == nil {
		fi, err = f.Stat()
	}
	f.Close()
	if err != nil {
		return nil, errors.Join(err, dir.Remove(name))
	}
	filemode := fi.Mode().Perm() == 0o755
	_, err = dir.Lstat(strings.ToUpper(name))
	ignorecase := err == nil
	err = nil
	symlinks := dir.Symlink(name, name+"-l") == nil
	if symlinks {
		err = dir.Remove(name + "-l")
	}
	if err := errors.Join(err, dir.Remove(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return [][2]string{{"core.filemode", fmt.Sprint(filemode)}, {"core.symlinks", fmt.Sprint(symlinks)}, {"core.ignorecase", fmt.Sprint(ignorecase)}}, nil
}

// failure is the answer for a git or a step that failed with err.
func failure(ctx context.Context, err error) error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errorf("timeout", "the clone took too long and was stopped")
	case ctx.Err() != nil:
		return errorf("conflict", "the clone was cancelled")
	}
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return err
	}
	return &Error{"provider", err.Error()}
}

// publishError is the answer for the final rename's err.
func publishError(err error, rel string) error {
	switch {
	case errors.Is(err, fs.ErrExist):
		return errorf("conflict", "%s already exists", rel)
	}
	return fileError(err, rel)
}

// fileError is err with a code: refused for a permission, else as it is.
func fileError(err error, rel string) error {
	var c interface{ Code() string }
	switch {
	case errors.As(err, &c):
		return err
	case errors.Is(err, fs.ErrPermission):
		return errorf("refused", "pitwall may not write %s: permission denied", rel)
	case errors.Is(err, fs.ErrNotExist):
		return errorf("not-found", "%s: %v", rel, err)
	}
	return errorf("invalid", "%s: %v", rel, err)
}

func nonce() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
