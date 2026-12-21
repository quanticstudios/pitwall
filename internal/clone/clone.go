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
// starts, beforePublish before the final rename and afterPublish right
// after it, each with the staging folder's path. rename and probeFor
// stand in for the OS.
var (
	afterStage, beforePublish, afterPublish func(stage string)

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

// Open makes and opens the clones folder at path, mode 0700, and removes
// every entry in it through its handle: what a clone a killed daemon ran
// left behind. Nothing else writes there.
func Open(path string) (*Stage, error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	root, _, err := pinned.Open(real)
	if err != nil {
		return nil, err
	}
	s := &Stage{path: real, root: root}
	d, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	for _, name := range names {
		err = errors.Join(err, root.RemoveAll(name))
	}
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("clean %s: %w", real, err)
	}
	return s, nil
}

// Close closes the clones folder's handle.
func (s *Stage) Close() { s.root.Close() }

// Run clones url into rel, a new folder below the workspace ws holds.
// progress gets git's phases. The final rename is the commit point: before
// it, a failure or ctx ending removes what Run made and answers the error;
// after it Run answers nil, and warning says what cleanup was left for the
// next start.
func (s *Stage) Run(ctx context.Context, ws *os.Root, rel, url string, progress func(string, int)) (warning string, err error) {
	parts, err := relParts(rel)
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
			warning = fmt.Sprintf("the clone's staging folder %s was not removed (%v); pitwall removes it at its next start", filepath.Join(s.path, name), rerr)
		}
	}()
	stagePath := filepath.Join(s.path, name)
	stage, held, err := s.opened(name, stagePath)
	if err != nil {
		return "", err
	}
	defer stage.Close()
	defer held.Close()
	call(afterStage, stagePath)
	if err := gitstat.Clone(ctx, stage, url, "repo", progress); err != nil {
		return "", failure(ctx, err)
	}
	settings, err := probeFor(parent)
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
	to, err := parent.Open(".")
	if err != nil {
		return "", fileError(err, rel)
	}
	defer to.Close()
	call(beforePublish, stagePath)
	if ctx.Err() != nil {
		return "", failure(ctx, ctx.Err())
	}
	if err := rename(stage, "repo", to, base); err != nil {
		return "", publishError(err, rel)
	}
	published = true
	call(afterPublish, stagePath)
	return "", nil
}

// opened opens the staging folder name just made twice, through the
// handle and by its path, so git's config read has a path, and checks both
// are the folder made through the handle, and that it is empty (C4).
func (s *Stage) opened(name, path string) (*os.File, *os.Root, error) {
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
// parent (Sol cl-s1): whether a mode change to 0755 sticks, whether a
// symlink can be made, whether a name opens in another case. It makes its
// files in parent under fresh names, and removes them.
func probe(parent *os.Root) ([][2]string, error) {
	name := ".pitwall-probe-" + nonce()
	f, err := parent.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	defer parent.Remove(name)
	err = f.Chmod(0o755)
	var fi os.FileInfo
	if err == nil {
		fi, err = f.Stat()
	}
	f.Close()
	if err != nil {
		return nil, err
	}
	filemode := fi.Mode().Perm() == 0o755
	link := name + "-l"
	symlinks := parent.Symlink(name, link) == nil
	if symlinks {
		parent.Remove(link)
	}
	_, err = parent.Lstat(strings.ToUpper(name))
	ignorecase := err == nil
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
	case errors.Is(err, syscall.EXDEV):
		// shortcut: the copy path of clone.md (copy records, leftover recovery) is not built; build it when a workspace on another file system than the state folder needs clones.
		return errorf("unsupported", "%s is on another file system than pitwall's state folder, and pitwall does not copy a clone across file systems yet", rel)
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
