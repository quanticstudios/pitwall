// Package pinned binds pitwall's checks of a folder to the folder it acts
// on. Open walks an absolute path one element at a time and refuses every
// link on the way; ID names a file by an identity the OS does not reuse
// while pitwall holds it; Command and Git start a program in the folder a
// handle holds; RenameNoReplace and MoveAside move by handle and verify
// what moved. See docs/designs/eng-3894/README.md, B1 to B4.
package pinned

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ID names a file or folder. It is not reused while pitwall can hold it:
// on Linux and macOS (st_dev, st_ino, birth time), on Windows (volume
// serial, 128-bit file ID). Compare IDs with ==, never paths.
type ID struct {
	Dev   uint64    // st_dev, or the Windows volume serial
	Ino   [2]uint64 // st_ino in [0]; the Windows 128-bit file ID in both
	Birth int64     // birth time in nanoseconds since the epoch; 0 on Windows
}

// IsZero reports whether id names nothing.
func (id ID) IsZero() bool { return id == ID{} }

// Error is a refusal with the web protocol's code: invalid, not-found,
// refused, conflict or unsupported.
type Error struct{ code, msg string }

func (e *Error) Error() string { return e.msg }

// Code is the web protocol's code for e.
func (e *Error) Code() string { return e.code }

// isCode reports whether err is an *Error with code.
func isCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.code == code
}

func errorf(code, format string, a ...any) error {
	return &Error{code, fmt.Sprintf(format, a...)}
}

// afterCheck, when set, runs after each element's check and before its
// open, so tests can swap the element in between.
var afterCheck func(part string)

func checked(part string) {
	if afterCheck != nil {
		afterCheck(part)
	}
}

// afterOpen, when set, sees each element's ID read through its new
// handle before Open compares it with the one checked, so tests can fake
// an ID that differs in one field only.
var afterOpen func(part string, id *ID)

func opened(part string, id *ID) {
	if afterOpen != nil {
		afterOpen(part, id)
	}
}

// needBirth refuses id when the file system reports no birth time, where
// birthTimes says one is part of the ID. Open's walk compares elements
// without it, so a repo below a mount without birth times still opens; the
// folder it answers needs one.
func needBirth(id ID, err error) (ID, error) {
	if err == nil && birthTimes && id.Birth == 0 {
		return ID{}, errorf("unsupported", "this file system reports no birth time, so pitwall cannot tell this folder from one made later at its path")
	}
	return id, err
}

// idIn is the ID of name in the folder root holds, not following a link.
func idIn(root *os.Root, name string) (ID, error) {
	d, err := root.Open(".")
	if err != nil {
		return ID{}, err
	}
	defer d.Close()
	return IDAt(d, name)
}

// Open opens abs, a clean absolute path, one element at a time from the
// volume root. Each element must be exactly a folder, and the handle it
// opens must be the folder it checked, so a symlink, a junction, a mount
// point or another reparse point on the way is refused, and one swapped in
// on the way is refused too, never followed. It answers the folder's ID.
//
// Open never walks a path a person typed: walk the path Trust resolved.
func Open(abs string) (*os.Root, ID, error) {
	return open(abs, nil)
}

// OpenChain is Open that also answers the ID of each folder it walked
// below the volume root, abs's own last, each checked as Open checks it.
func OpenChain(abs string) (*os.Root, []ID, error) {
	var ids []ID
	root, _, err := open(abs, &ids)
	return root, ids, err
}

// Links is how many names the file f holds has.
func Links(f *os.File) (uint64, error) { return links(f) }

func open(abs string, ids *[]ID) (*os.Root, ID, error) {
	top := filepath.VolumeName(abs) + string(filepath.Separator)
	rest, ok := strings.CutPrefix(abs, top)
	if !filepath.IsAbs(abs) || !ok || filepath.Clean(abs) != abs {
		return nil, ID{}, errorf("invalid", "%s is not a clean absolute path", abs)
	}
	var parts []string
	if rest != "" {
		parts = strings.Split(rest, string(filepath.Separator))
	}
	root, err := walk(top, parts, abs, ids)
	if err != nil {
		return nil, ID{}, err
	}
	id, err := RootID(root)
	if err != nil {
		root.Close()
		return nil, ID{}, err
	}
	return root, id, nil
}

// RootID is the ID of the folder root holds.
func RootID(root *os.Root) (ID, error) {
	f, err := root.Open(".")
	if err != nil {
		return ID{}, err
	}
	defer f.Close()
	return IDOf(f)
}

// walkError is the refusal for err from part of abs.
func walkError(abs, part string, err error) error {
	var e *Error
	switch {
	case errors.As(err, &e):
		return err
	case errors.Is(err, fs.ErrNotExist):
		return errorf("not-found", "%s does not exist", abs)
	case errors.Is(err, fs.ErrPermission):
		return errorf("refused", "pitwall may not open %s: permission denied at %s", abs, part)
	}
	if e := outOf(err); e != nil {
		return e
	}
	return errorf("invalid", "pitwall cannot open %s: %v", abs, err)
}

// outOf is busy when err is the OS out of file handles or memory, which
// is no answer about a folder (fs.md): else nil.
func outOf(err error) error {
	switch {
	case isCode(err, "busy"):
		return err
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return errorf("busy", "the daemon is out of file handles; try again")
	case errors.Is(err, syscall.ENOMEM):
		return errorf("busy", "the daemon is out of memory; try again")
	}
	return nil
}

func notFolder(abs, part string, mode fs.FileMode) error {
	switch {
	case mode&fs.ModeSymlink != 0:
		return errorf("invalid", "%s goes through the symlink %s", abs, part)
	case mode&fs.ModeIrregular != 0:
		return errorf("invalid", "%s goes through %s, a link or mount point", abs, part)
	}
	return errorf("invalid", "%s: %s is not a folder", abs, part)
}

func changed(abs string) error {
	return errorf("conflict", "%s changed while pitwall opened it", abs)
}
