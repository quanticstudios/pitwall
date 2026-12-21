// Package workfs serves the files of a trusted repo top to a web client
// and to the phone (docs/designs/eng-3894/fs.md): list, read, search and
// write, below a folder handle the daemon opened and checked against the
// tab's Trust. Every element of a path is opened through the handle of the
// one before and must be the element it checked; git's own names, Windows
// device names, the worktree trash, hard links and the protected folders
// (home, account folders) are refused on every OS. Nothing here resolves
// a path.
package workfs

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// Limits (fs.md, "Limits, truncation, cancellation and errors"). Vars for
// tests.
var (
	MaxFileBytes = 1 << 20 // fsReadFile and fsWriteFile
	maxListScan  = 100000
)

const (
	maxPath = 4096 // bytes in a path
	maxElem = 255  // bytes in one element
)

// ErrLinked is the refusal of a file with another hard link, which can be
// a file outside the repo (README A6).
var ErrLinked = errors.New("that file has another hard link, which can be a file outside the tab's folder")

// Error is a refusal with the web protocol's code.
type Error struct{ code, msg string }

func (e *Error) Error() string { return e.msg }

// Code is the web protocol's code for e.
func (e *Error) Code() string { return e.code }

// Code is err's web protocol code, "" when it has none.
func Code(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return ""
}

func errorf(code, format string, a ...any) error {
	return &Error{code, fmt.Sprintf(format, a...)}
}

// Guard is the folders no root and no element may be, by ID.
type Guard struct {
	Home     pinned.ID   // the home folder: refused as the root and as any element
	Above    []pinned.ID // the home folder's ancestors: refused as the root
	Accounts []pinned.ID // account folders: refused as the root, an ancestor of it, or any element
}

// protects reports whether id is the home folder or an account folder.
func (g Guard) protects(id pinned.ID) bool {
	return !id.IsZero() && (id == g.Home || slices.Contains(g.Accounts, id))
}

// Root is a trusted repo top opened for one command. Close it.
type Root struct {
	root      *os.Root
	repo      pinned.Repo
	guard     Guard
	unflushed bool // a folder Write made was not flushed into its parent
}

// New checks root, the handle of repo's top that pinned.OpenChain gave
// with chain, against g, and answers the Root that serves it. It takes
// root, and closes it on error too.
func New(root *os.Root, repo pinned.Repo, chain []pinned.ID, g Guard) (*Root, error) {
	id, err := pinned.RootID(root)
	if err != nil {
		err = osErr(err, repo.Path)
	} else if len(chain) == 0 || chain[len(chain)-1] != id || id != repo.ID {
		err = errorf("refused", "%s is not the folder this tab was trusted with", repo.Path)
	}
	switch {
	case err != nil:
	case id == g.Home || slices.Contains(g.Above, id):
		err = errorf("refused", "pitwall does not serve the files of the home folder or a folder that holds it")
	case slices.ContainsFunc(chain, func(c pinned.ID) bool { return slices.Contains(g.Accounts, c) }):
		err = errorf("refused", "pitwall does not serve an account folder or a folder in one")
	}
	if err != nil {
		root.Close()
		return nil, err
	}
	return &Root{root: root, repo: repo, guard: g}, nil
}

// Close closes the root's handle.
func (r *Root) Close() error { return r.root.Close() }

// Repo is the trust record the root was opened for.
func (r *Root) Repo() pinned.Repo { return r.repo }

// Handle is the root's folder handle, for git through pinned.Git.
func (r *Root) Handle() *os.Root { return r.root }

// split checks p, a slash-separated path below the root, and answers its
// elements; "" and "." are the root itself, which only folder may be.
func split(p string, folder, write bool) ([]string, error) {
	if p == "" || p == "." {
		if folder {
			return nil, nil
		}
		return nil, errorf("invalid", "path names the repo folder itself, not a file")
	}
	if len(p) > maxPath {
		return nil, errorf("invalid", "path is over %d bytes", maxPath)
	}
	if !fs.ValidPath(p) {
		return nil, errorf("invalid", "path %q must be relative to the repo, with no .., . or empty element", p)
	}
	parts := strings.Split(p, "/")
	for i := range parts {
		if err := checkElem(parts, i, write); err != nil {
			return nil, err
		}
	}
	return parts, nil
}

// fold is a name as names are compared: NFC, case folded, without the
// code points HFS+ ignores.
func fold(s string) string {
	s = strings.Map(func(r rune) rune {
		if hfsIgnored(r) {
			return -1
		}
		return r
	}, s)
	return cases.Fold().String(norm.NFC.String(s))
}

// hfsIgnored is git's is_hfs_dotgit list of code points HFS+ drops.
func hfsIgnored(r rune) bool {
	return r >= 0x200c && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x206a && r <= 0x206f || r == 0xfeff
}

// gitName reports whether name is .git on some OS: git's is_ntfs_dotgit
// (any case, trailing dots and spaces, the 8.3 name GIT~1, an alternate
// data stream) and is_hfs_dotgit.
func gitName(name string) bool {
	f, _, _ := strings.Cut(fold(name), ":")
	f = strings.TrimRight(f, ". ")
	return f == ".git" || f == "git~1"
}

// agentConfig are the names a write refuses at any depth (F13): config an
// agent runs programs from.
var agentConfig = []string{".claude", ".codex", ".gemini", ".pitwall", ".mcp.json", ".envrc"}

var reserved = func() []string {
	out := []string{"CON", "PRN", "AUX", "NUL"}
	for i := 1; i <= 9; i++ {
		out = append(out, fmt.Sprint("COM", i), fmt.Sprint("LPT", i))
	}
	return out
}()

// checkElem is nil when parts[i] may be opened or made.
func checkElem(parts []string, i int, write bool) error {
	part := parts[i]
	f := fold(part)
	switch {
	case gitName(part):
		return errorf("refused", "pitwall does not open git's own folder, by any name")
	case i == 1 && fold(parts[0]) == ".worktrees" && f == ".trash":
		return errorf("refused", "pitwall does not open removed worktrees")
	case write && slices.Contains(agentConfig, strings.TrimRight(f, ". ")):
		return errorf("refused", "pitwall does not write agent config (%s) for a web client: change it on the machine", part)
	case len(part) > maxElem:
		return errorf("invalid", "a path element is over %d bytes", maxElem)
	case !utf8.ValidString(part):
		return errorf("invalid", "path is not UTF-8")
	case strings.ContainsAny(part, ":\\") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " "):
		return errorf("invalid", "%q is not a name every OS can hold", part)
	}
	base, _, _ := strings.Cut(part, ".")
	if slices.Contains(reserved, strings.ToUpper(strings.TrimRight(base, " "))) {
		return errorf("invalid", "%q is a Windows device name", part)
	}
	return nil
}

// osErr is err from the file system as a refusal.
func osErr(err error, p string) error {
	var c interface{ Code() string }
	switch {
	case errors.As(err, &c):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return errorf("not-found", "%s does not exist", p)
	case errors.Is(err, fs.ErrPermission):
		return errorf("refused", "pitwall cannot open a folder on the way to %s: permission denied", p)
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return errorf("busy", "the daemon is out of file handles; try again")
	case errors.Is(err, syscall.ENOMEM):
		return errorf("busy", "the daemon is out of memory; try again")
	}
	return errorf("invalid", "pitwall cannot open %s: %v", p, unwrap(err))
}

// unwrap drops the path an os error repeats.
func unwrap(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func changed(p string) error {
	return errorf("conflict", "%s changed while pitwall opened it", p)
}

// openDir opens the folder parts names below r, one element at a time:
// each exactly a folder, the one it checked, and none of the guard's.
// With mkdir a missing element is made first. The caller closes it.
func (r *Root) openDir(parts []string, mkdir bool) (*os.Root, error) {
	dir, err := r.root.OpenRoot(".")
	if err != nil {
		return nil, osErr(err, ".")
	}
	for i, part := range parts {
		p := strings.Join(parts[:i+1], "/")
		next, err := r.openElem(dir, part, p, mkdir)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

func (r *Root) openElem(dir *os.Root, part, p string, mkdir bool) (*os.Root, error) {
	fi, err := dir.Lstat(part)
	if mkdir && errors.Is(err, fs.ErrNotExist) {
		err = dir.Mkdir(part, 0o755)
		if err == nil && flushDir(dir) != nil {
			r.unflushed = true // the new folder's entry may not be on disk
		}
		if err == nil || errors.Is(err, fs.ErrExist) {
			fi, err = dir.Lstat(part)
		}
	}
	if err != nil {
		return nil, osErr(err, p)
	}
	if fi.Mode().Type() != fs.ModeDir {
		return nil, errorf("invalid", "%s is not a folder", p)
	}
	want, err := idAt(dir, part)
	if err != nil {
		return nil, osErr(err, p)
	}
	if afterCheck != nil {
		afterCheck(part)
	}
	next, err := dir.OpenRoot(part)
	if err != nil {
		return nil, osErr(err, p)
	}
	got, err := pinned.RootID(next)
	if err != nil || got != want {
		next.Close()
		if err != nil {
			return nil, osErr(err, p) // out of handles is busy, not a change
		}
		return nil, changed(p)
	}
	if r.guard.protects(got) {
		next.Close()
		return nil, errorf("refused", "pitwall does not serve an account folder or the home folder: %s", p)
	}
	// why: by ID, so .git renamed to an allowed name between the trust check and this walk is still refused.
	if got == r.repo.GitDirID || got == r.repo.CommonDirID {
		next.Close()
		return nil, errorf("refused", "pitwall does not open git's own folder, by any name")
	}
	return next, nil
}

// idAt is the ID of name in the folder dir holds, not following a link.
func idAt(dir *os.Root, name string) (pinned.ID, error) {
	d, err := dir.Open(".")
	if err != nil {
		return pinned.ID{}, err
	}
	defer d.Close()
	return pinned.IDAt(d, name)
}

// openFile opens the regular file parts names, with one link, to read.
func (r *Root) openFile(parts []string) (*os.File, error) {
	dir, err := r.openDir(parts[:len(parts)-1], false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return openIn(dir, parts[len(parts)-1], strings.Join(parts, "/"))
}

// openIn opens base in dir, exactly a regular file with one link, p its
// path for errors.
func openIn(dir *os.Root, base, p string) (*os.File, error) {
	fi, err := dir.Lstat(base)
	if err != nil {
		return nil, osErr(err, p)
	}
	if !fi.Mode().IsRegular() {
		return nil, errorf("invalid", "%s is not a file", p)
	}
	want, err := idAt(dir, base)
	if err != nil {
		return nil, osErr(err, p)
	}
	// why: a FIFO swapped in after the Lstat would block a plain open.
	f, err := dir.OpenFile(base, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err == nil && afterOpen != nil {
		afterOpen(base)
	}
	if err != nil {
		return nil, osErr(err, p)
	}
	st, err := f.Stat()
	if err == nil && st.Mode().IsRegular() {
		var got pinned.ID
		if got, err = pinned.IDOf(f); err == nil && got != want {
			err = changed(p)
		}
	} else if err == nil {
		err = changed(p)
	}
	if err == nil {
		var n uint64
		if n, err = pinned.Links(f); err == nil && n != 1 {
			err = &Error{"refused", ErrLinked.Error()}
		}
	}
	if err == nil {
		// why: the count is read after the open; an entry unlinked in between would leave an outside name the only one, so the entry must still be this file.
		again, err2 := idAt(dir, base)
		if err2 != nil {
			err = err2
		} else if again != want {
			err = changed(p)
		}
	}
	if err != nil {
		f.Close()
		return nil, osErr(err, p)
	}
	return f, nil
}

// Entry is one name in a listing.
type Entry struct {
	Name string `json:"name"`
	Kind string `json:"kind"`           // file, directory, symlink or other
	Size int64  `json:"size,omitempty"` // a file's
}

// Listing is a folder's entries, sorted by name.
type Listing struct {
	Entries     []Entry
	TruncatedBy string // "", "entries" or "scan"
	Skipped     int    // names left out: not UTF-8, or not a name pitwall opens
}

// duringList and duringRead, for tests, run part way through a listing and
// between a read's two looks at the file.
var duringList, duringRead func()

// afterCheck, for tests, runs between an element's check and its open.
var afterCheck func(part string)

// afterOpen runs in tests between a file's open and its link count.
var afterOpen func(base string)

// beforeCommit runs in tests just before Write's commit point.
var beforeCommit func(tmp string)

// List lists folder p, at most limit entries (1000 when 0, at most 5000),
// of at most maxListScan names scanned. ctx ending answers its error.
func (r *Root) List(ctx context.Context, p string, limit int) (Listing, error) {
	parts, err := split(p, true, false)
	if err != nil {
		return Listing{}, err
	}
	limit = limitOrDefault(limit, 1000, 5000)
	dir, err := r.openDir(parts, false)
	if err != nil {
		return Listing{}, err
	}
	defer dir.Close()
	d, err := dir.Open(".")
	if err != nil {
		return Listing{}, osErr(err, p)
	}
	defer d.Close()
	var des []fs.DirEntry
	out := Listing{Entries: []Entry{}}
	for {
		if err := ctx.Err(); err != nil {
			return Listing{}, err
		}
		// why: one past the cap, so a folder of exactly maxListScan names is not truncated.
		batch, err := d.ReadDir(min(1024, maxListScan+1-len(des)))
		des = append(des, batch...)
		if duringList != nil {
			duringList()
		}
		if len(des) > maxListScan {
			des, out.TruncatedBy = des[:maxListScan], "scan"
			break
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return Listing{}, listErr(err, p)
		}
	}
	// why: getdents on a folder removed part way reads as a short list, not
	// an error; a folder with no name left is that folder.
	if n, err := pinned.Links(d); err == nil && n == 0 {
		return Listing{}, errorf("conflict", "%s went away while pitwall listed it", cleanName(p))
	}
	slices.SortFunc(des, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	all := append(slices.Clone(parts), "")
	for _, de := range des {
		all[len(all)-1] = de.Name()
		if err := checkElem(all, len(all)-1, false); isRefusal(err) {
			continue // git's folder and the trash: never shown
		} else if err != nil {
			out.Skipped++
			continue
		}
		if len(out.Entries) == limit {
			out.TruncatedBy = cmp.Or(out.TruncatedBy, "entries") // a short scan says more
			break
		}
		e := Entry{Name: de.Name(), Kind: "other"}
		switch t := de.Type(); {
		case t&fs.ModeSymlink != 0:
			e.Kind = "symlink"
		case t.IsDir():
			e.Kind = "directory"
		case t.IsRegular():
			e.Kind = "file"
			if fi, err := de.Info(); err == nil {
				e.Size = fi.Size()
			}
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

func isRefusal(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.code == "refused"
}

func cleanName(p string) string {
	if p == "" {
		return "."
	}
	return p
}

// listErr is a ReadDir error part way: the folder went away is conflict.
func listErr(err error, p string) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESTALE) {
		return errorf("conflict", "%s went away while pitwall listed it", cleanName(p))
	}
	return osErr(err, p)
}

func limitOrDefault(n, def, most int) int {
	if n <= 0 {
		return def
	}
	return min(n, most)
}

// Read is the text of file p, all of it, at most MaxFileBytes of UTF-8.
func (r *Root) Read(p string) (string, error) {
	b, err := r.ReadBytes(p, int64(MaxFileBytes))
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", errorf("unsupported", "%s is not UTF-8 text", p)
	}
	return string(b), nil
}

// ReadBytes is all of file p, at most most bytes. The file's size and
// modification time must not change while it is read.
func (r *Root) ReadBytes(p string, most int64) ([]byte, error) {
	parts, err := split(p, false, false)
	if err != nil {
		return nil, err
	}
	f, err := r.openFile(parts)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, osErr(err, p)
	}
	if before.Size() > most {
		return nil, errorf("tooLarge", "%s is over %d bytes", p, most)
	}
	if duringRead != nil {
		duringRead()
	}
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err != nil {
		return nil, osErr(err, p)
	}
	after, err := f.Stat()
	if err != nil {
		return nil, osErr(err, p)
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) || int64(len(b)) != before.Size() {
		return nil, errorf("conflict", "%s changed while pitwall read it", p)
	}
	return b, nil
}

// Readlink is the target of p when p is a symlink, its folders opened as
// any path's; link is false for anything else.
func (r *Root) Readlink(p string) (target string, link bool, err error) {
	parts, err := split(p, false, false)
	if err != nil {
		return "", false, err
	}
	dir, err := r.openDir(parts[:len(parts)-1], false)
	if err != nil {
		return "", false, err
	}
	defer dir.Close()
	base := parts[len(parts)-1]
	fi, err := dir.Lstat(base)
	if err != nil {
		return "", false, osErr(err, p)
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return "", false, nil
	}
	target, err = dir.Readlink(base)
	if err != nil {
		return "", false, osErr(err, p)
	}
	return target, true, nil
}

// Durability steps, vars so a test sees their order and fails one.
var (
	syncFile = func(f *os.File) error { return f.Sync() }
	rename   = commit
	syncDir  = func(dir *os.Root) error {
		d, err := dir.Open(".")
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Sync()
	}
)

// FolderNotFlushed is Write's warning when the bytes are in place but the
// folder's entry may not be on disk yet (README B9).
const FolderNotFlushed = "written; the folder was not flushed to disk"

// Write replaces or makes file p with text, through a temporary file in
// its folder that is flushed and then put at p by commit, the commit point.
// Missing folders are made one at a time. An existing p must be a regular
// file with one link; it keeps its mode. warning is set after the commit
// point when the folder flush failed.
func (r *Root) Write(ctx context.Context, p, text string) (warning string, err error) {
	if len(text) > MaxFileBytes {
		return "", errorf("tooLarge", "text is over %d bytes", MaxFileBytes)
	}
	parts, err := split(p, false, true)
	if err != nil {
		return "", err
	}
	r.unflushed = false
	dir, err := r.openDir(parts[:len(parts)-1], true)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	base := parts[len(parts)-1]
	mode := fs.FileMode(0o644)
	var want pinned.ID // the file checked at base; zero for a new file
	if fi, err := dir.Lstat(base); err == nil {
		f, err := openIn(dir, base, p)
		if err != nil {
			return "", err
		}
		want, err = pinned.IDOf(f)
		f.Close()
		if err != nil {
			return "", osErr(err, p)
		}
		mode = fi.Mode().Perm()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", osErr(err, p)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	tmp := ".pitwall-" + nonce() + ".tmp"
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", osErr(err, p)
	}
	_, werr := f.WriteString(text)
	written, idErr := pinned.IDOf(f)
	if err := errors.Join(werr, idErr, f.Chmod(mode), syncFile(f), f.Close()); err != nil {
		dir.Remove(tmp)
		return "", osErr(err, p)
	}
	if err := ctx.Err(); err != nil {
		dir.Remove(tmp) // the client left before the commit point: nothing changes
		return "", err
	}
	if beforeCommit != nil {
		beforeCommit(tmp)
	}
	d, err := dir.Open(".")
	if err != nil {
		dir.Remove(tmp)
		return "", osErr(err, p)
	}
	err = rename(d, tmp, base, written, want)
	d.Close()
	if errors.As(err, new(stuck)) {
		return "", err // tmp holds what was swapped in: keep it
	}
	if err != nil {
		dir.Remove(tmp) // the new bytes
		return "", osErr(err, p)
	}
	if !want.IsZero() {
		dir.Remove(tmp) // the old file, swapped out
	}
	if err := flushDir(dir); err != nil || r.unflushed {
		return FolderNotFlushed, nil
	}
	return "", nil
}

// stuck is commit's error when swapping back failed and tmp holds the
// entry that was at base.
type stuck struct{ error }

func (s stuck) Unwrap() error { return s.error }

// commit, the commit point, puts tmp, the file written, at base in the
// folder dir holds. want is the file Write checked at base, zero when
// there was none. The entry replaced must be want and the entry put must
// be written, checked by ID around one atomic step, so a symlink or
// another file swapped in meanwhile is never replaced: it answers
// conflict and stays. After a replace, tmp holds the old file.
func commit(dir *os.File, tmp, base string, written, want pinned.ID) error {
	if got, err := pinned.IDAt(dir, tmp); err != nil || got != written {
		return errorf("conflict", "the temporary file for %s changed before pitwall committed it", base)
	}
	if want.IsZero() {
		err := pinned.RenameNoReplace(dir, tmp, dir, base)
		if errors.Is(err, fs.ErrExist) {
			return errorf("conflict", "%s was made while pitwall wrote it", base)
		}
		return err
	}
	return exchange(dir, tmp, base, written, want)
}

// flushDir flushes dir's entries. Windows has no folder flush; NTFS and
// ReFS journal the rename.
func flushDir(dir *os.Root) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return syncDir(dir)
}

func nonce() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
