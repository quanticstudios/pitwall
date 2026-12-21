package pinned

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Repo is a repo top pitwall trusted (B2): the folder resolved once, and
// the folders its git metadata lives in, each with its ID. GitDir is
// <Path>/.git for a main checkout, and CommonDir is then the same folder;
// for a linked worktree GitDir is its admin folder,
// <common>/worktrees/<id>.
type Repo struct {
	Path        string
	ID          ID
	GitDir      string
	GitDirID    ID
	CommonDir   string
	CommonDirID ID
}

// errGitDir is the refusal of a repo whose git folder moved.
var errGitDir = errorf("refused", "the repo's git folder is not the one this tab was trusted with")

// Trust resolves dir's links once, with filepath.EvalSymlinks, and records
// the repo top it is: its ID and its git folders'. dir must hold .git, as a
// folder or as a gitfile with one link. The caller checks that git calls
// dir the repo's top.
func Trust(dir string) (Repo, error) {
	abs, err := filepath.Abs(dir)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		return Repo{}, walkError(dir, dir, err)
	}
	root, id, err := Open(abs)
	if err != nil {
		return Repo{}, err
	}
	defer root.Close()
	r := Repo{Path: abs, ID: id}
	if err := gitDirs(root, &r, true); err != nil {
		return Repo{}, err
	}
	return r, nil
}

// Open walks r.Path with Open and checks that it is still the folder and
// git folders r recorded: refused, with the reason, if not.
func (r Repo) Open() (*os.Root, error) {
	root, id, err := Open(r.Path)
	if isCode(err, "unsupported") || isCode(err, "busy") {
		return nil, err // a capability missing here, or the OS out of handles, not a folder that changed
	}
	if err != nil {
		return nil, errors.Join(errorf("refused", "%s is not the folder this tab was trusted with", r.Path), err)
	}
	if id != r.ID {
		root.Close()
		return nil, errorf("refused", "%s was replaced since this tab was trusted", r.Path)
	}
	if err := CheckGitDir(root, r); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

// Verify is Open without the handle: nil while r still holds.
func (r Repo) Verify() error {
	root, err := r.Open()
	if err == nil {
		root.Close()
	}
	return err
}

// CheckGitDir checks, through root, that r's .git leads where it did: for a
// main checkout exactly a folder with ID GitDirID; for a linked worktree a
// regular file with one link whose gitdir: line, walked with Open, reaches
// GitDirID, and whose admin folder's commondir reaches CommonDirID.
func CheckGitDir(root *os.Root, r Repo) error {
	got := Repo{Path: r.Path}
	if err := gitDirs(root, &got, false); isCode(err, "unsupported") || isCode(err, "busy") {
		return err
	} else if err != nil {
		return errors.Join(errGitDir, err)
	}
	// why: git runs on the stored paths; the walk above has no links, so equal paths make those the folders whose IDs matched.
	if got.GitDirID != r.GitDirID || got.CommonDirID != r.CommonDirID || got.GitDir != r.GitDir || got.CommonDir != r.CommonDir {
		return errGitDir
	}
	return nil
}

// maxGitFile bounds a gitfile's and a commondir file's size.
const maxGitFile = 4 << 10

// gitDirs fills r's git folders from .git in root. With resolve it
// resolves the paths those files name once, as Trust does; without, it
// walks them as written, and a link in one is refused.
func gitDirs(root *os.Root, r *Repo, resolve bool) error {
	fi, err := root.Lstat(".git")
	if err != nil {
		return walkError(filepath.Join(r.Path, ".git"), ".git", err)
	}
	switch fi.Mode().Type() {
	case fs.ModeDir:
		want, err := idIn(root, ".git")
		if err != nil {
			return walkError(filepath.Join(r.Path, ".git"), ".git", err)
		}
		gd, err := root.OpenRoot(".git")
		if err != nil {
			return walkError(filepath.Join(r.Path, ".git"), ".git", err)
		}
		defer gd.Close()
		r.GitDir = filepath.Join(r.Path, ".git")
		if r.GitDirID, err = RootID(gd); err != nil {
			return err
		}
		// why: OpenRoot follows a link that stays in root; a swap after the Lstat shows here.
		if r.GitDirID != want || !plain(gd) {
			return changed(r.GitDir)
		}
		r.CommonDir, r.CommonDirID = r.GitDir, r.GitDirID
		return nil
	case 0:
	default:
		return notFolder(filepath.Join(r.Path, ".git"), ".git", fi.Mode())
	}
	line, err := readGitFile(root, ".git", fi)
	if err != nil {
		return err
	}
	gitdir, ok := strings.CutPrefix(line, "gitdir: ")
	if !ok || gitdir == "" {
		return errorf("invalid", "%s/.git is not a gitfile", r.Path)
	}
	if r.GitDir, err = absPath(r.Path, gitdir, resolve); err != nil {
		return err
	}
	admin, id, err := Open(r.GitDir)
	if err != nil {
		return err
	}
	defer admin.Close()
	r.GitDirID = id
	cfi, err := admin.Lstat("commondir")
	if errors.Is(err, fs.ErrNotExist) {
		// A submodule's gitfile, whose git folder is its own common dir: not one of B2's two layouts.
		return errorf("refused", "%s is not a linked worktree's admin folder: it has no commondir", r.GitDir)
	}
	if err != nil {
		return walkError(filepath.Join(r.GitDir, "commondir"), "commondir", err)
	}
	common, err := readGitFile(admin, "commondir", cfi)
	if err != nil {
		return err
	}
	if r.CommonDir, err = absPath(r.GitDir, common, resolve); err != nil {
		return err
	}
	if filepath.Dir(r.GitDir) != filepath.Join(r.CommonDir, "worktrees") {
		return errorf("refused", "%s is not a linked worktree's admin folder: it is not in %s", r.GitDir, filepath.Join(r.CommonDir, "worktrees"))
	}
	cr, cid, err := Open(r.CommonDir)
	if err != nil {
		return err
	}
	cr.Close()
	r.CommonDirID = cid
	return nil
}

// readGitFile reads the first line of name in root, a regular file with
// one link, the one fi describes.
func readGitFile(root *os.Root, name string, fi fs.FileInfo) (string, error) {
	if fi.Mode().Type() != 0 {
		return "", notFolder(name, name, fi.Mode())
	}
	want, err := idIn(root, name)
	if err != nil {
		return "", walkError(name, name, err)
	}
	// why: a FIFO swapped in after the Lstat would block a plain open, under the daemon's lock.
	f, err := root.OpenFile(name, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return "", walkError(name, name, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", changed(name)
	}
	if got, err := IDOf(f); err != nil || got != want {
		return "", changed(name)
	}
	// why: a second name could be rewritten where pitwall does not look.
	if n, err := links(f); err != nil || n != 1 {
		return "", errorf("refused", "%s has more than one link", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxGitFile+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxGitFile {
		return "", errorf("invalid", "%s is too long for a git pointer", name)
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSuffix(line, "\r"), nil
}

// absPath is p from a git pointer file, made absolute from base; with
// resolve, its links resolved once.
func absPath(base, p string, resolve bool) (string, error) {
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	if resolve {
		var err error
		if p, err = filepath.EvalSymlinks(p); err != nil {
			return "", walkError(p, p, err)
		}
	}
	return p, nil
}

// Check is Git's check before and after git: the folder root holds is r's
// top, and r's stored paths, which git is given, still walk to r's
// folders. Checking .git through root alone would pass a top moved away
// and replaced at its path. Run it before any other git for r, such as a
// config read.
func (r Repo) Check(root *os.Root) error {
	if id, err := RootID(root); outOf(err) != nil {
		return outOf(err)
	} else if err != nil || id != r.ID {
		return errorf("refused", "%s is not the folder this tab was trusted with", r.Path)
	}
	return r.Verify()
}

// GitEnv is env with git pointed at r's stored folders: GIT_DIR,
// GIT_COMMON_DIR and GIT_WORK_TREE, which beat a planted core.worktree,
// and GIT_CEILING_DIRECTORIES at the top's parent. Variables that would
// point git elsewhere are dropped.
func (r Repo) GitEnv(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_CEILING_DIRECTORIES", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM"}, name)
	})
	return append(env, "GIT_DIR="+r.GitDir, "GIT_COMMON_DIR="+r.CommonDir, "GIT_WORK_TREE="+r.Path, "GIT_CEILING_DIRECTORIES="+filepath.Dir(r.Path))
}

// Git returns git with args, to run in the repo top root holds, which must
// be r's (Repo.Open). Before it starts, Check; GitEnv points it at r's
// resolved paths, so no discovery climbs out. After git exits it checks again, and a
// different answer turns a success into conflict: that is a diagnostic,
// it sees a swap still in place, not one undone in time.
//
// env is the environment of gitstat.Env for r.Path, which keeps the
// runner's settings (hooks off, no fsmonitor, no prompt); nil is refused.
// Run git through gitstat.PinnedGit, which also applies the deny check.
func Git(ctx context.Context, root *os.Root, r Repo, env []string, args ...string) *Cmd {
	if env == nil {
		return failed(errorf("invalid", "pinned.Git needs the guard's environment: run it through gitstat.PinnedGit"))
	}
	if err := r.Check(root); err != nil {
		return failed(err)
	}
	dir, err := root.Open(".")
	if err != nil {
		return failed(err)
	}
	cmd := Command(ctx, dir, "git", args...)
	cmd.release = append(cmd.release, func() { dir.Close() })
	if cmd.Err != nil {
		cmd.done()
		return cmd
	}
	cmd.Env = r.GitEnv(env)
	cmd.after = func(err error) error {
		if err == nil && r.Check(root) != nil {
			return errorf("conflict", "the repo's git folder changed while git ran")
		}
		return err
	}
	return cmd
}
