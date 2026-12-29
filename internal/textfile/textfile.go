// Package textfile reads a file a link names, for the desktop's reader and
// for the daemon that answers a window on another machine. A click is not
// consent to read special files, so it opens regular files alone.
package textfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
	"unicode/utf8"
)

// MaxBytes is the largest file the reader shows.
const MaxBytes = 10 << 20

var (
	ErrDir      = errors.New("a folder, not a file")
	ErrSpecial  = errors.New("not a regular file")
	ErrTooLarge = errors.New("too large")
	ErrBinary   = errors.New("not a text file")
)

type tooLarge int64

func (l tooLarge) Error() string        { return fmt.Sprintf("larger than %d MiB", int64(l)>>20) }
func (l tooLarge) Is(target error) bool { return target == ErrTooLarge }

// Read reads the regular file at path, at most limit bytes long, and says
// what it was when it was opened. A FIFO or a device is refused before it
// is opened, as os.Open would wait for a FIFO's writer; the open does not
// wait either, and the type is checked again on what it opened, in case
// the path changed in between.
func Read(path string, limit int64) ([]byte, fs.FileInfo, error) {
	fi, err := os.Stat(path)
	if err == nil {
		err = regular(fi)
	}
	if err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if fi, err = f.Stat(); err == nil {
		err = regular(fi)
	}
	if err != nil {
		return nil, nil, err
	}
	if fi.Size() > limit {
		return nil, nil, tooLarge(limit)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(b)) > limit { // it grew, or its size said nothing, as in /proc
		return nil, nil, tooLarge(limit)
	}
	return b, fi, nil
}

func regular(fi fs.FileInfo) error {
	switch {
	case fi.IsDir():
		return ErrDir
	case !fi.Mode().IsRegular():
		return ErrSpecial
	}
	return nil
}

// Binary is whether b is not text: a NUL in its first 8 KB, or bytes that
// are not UTF-8. cut allows a rune split at its end.
func Binary(b []byte, cut bool) bool {
	if bytes.IndexByte(b[:min(len(b), 8<<10)], 0) >= 0 {
		return true
	}
	if cut {
		for i := 0; i < utf8.UTFMax && len(b) > 0 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	return !utf8.Valid(b)
}
