package pinned

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
)

// RenameNoReplace moves name in the folder from holds to newName in the
// folder to holds, through their handles, and fails with fs.ErrExist when
// newName is taken. Where the OS or file system has no rename that refuses
// to replace, it answers unsupported: a plain rename could replace what was
// made at newName meanwhile. On Windows a sharing violation is retried up
// to five times, 100 ms apart, then answers conflict; access denied to the
// source answers refused.
func RenameNoReplace(from *os.File, name string, to *os.File, newName string) error {
	return renameNoReplace(from, name, to, newName)
}

// beforeVerify, when set, runs between MoveAside's rename and its check.
var beforeVerify func()

// MoveAside moves name from from to newName in to, as RenameNoReplace
// does, then reads the moved object's ID through to: that ID, not any
// check before the rename, decides. An object that is not want is moved
// back, or to a fresh recovery name beside name when name is taken again,
// and MoveAside answers conflict. Delete what it moved only through an
// os.Root of to, which never follows a link.
func MoveAside(from *os.File, name string, to *os.File, newName string, want ID) error {
	if err := RenameNoReplace(from, name, to, newName); err != nil {
		return err
	}
	if beforeVerify != nil {
		beforeVerify()
	}
	got, err := IDAt(to, newName)
	if err == nil && got == want {
		return nil
	}
	back := name
	err = RenameNoReplace(to, newName, from, back)
	if errors.Is(err, fs.ErrExist) {
		back = recoveryName(name)
		err = RenameNoReplace(to, newName, from, back)
	}
	if err != nil {
		return errors.Join(errorf("conflict", "%s changed before pitwall moved it, and moving it back failed: it is at %s", name, newName), err)
	}
	return errorf("conflict", "%s changed before pitwall moved it; it is back at %s", name, back)
}

func recoveryName(name string) string {
	b := make([]byte, 4)
	rand.Read(b)
	return name + ".pitwall-recovered-" + hex.EncodeToString(b)
}
