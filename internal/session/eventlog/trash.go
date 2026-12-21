package eventlog

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

var (
	// ErrChanged is Trash's answer when a writer touched the chat since
	// the generation its caller saw, or archive/<id> is not a folder.
	ErrChanged = errors.New("the chat changed since the preview")
	// ErrLeft is Trash's answer when the chat is gone from every listing
	// but some of its files could not be removed; SweepTrash removes them.
	ErrLeft = errors.New("some of the chat's files are left; the next start removes them")
)

// gens is each chat's generation (README B6), under importMu. It lives in
// memory only: the tokens that bind it die with the daemon.
var gens = map[genKey]uint64{}

type genKey struct{ root, id string }

// keyOf is chat id's key in gens. Every case alias of an id shares it: a
// case-insensitive file system gives them one folder.
func keyOf(root, id string) genKey { return genKey{root, strings.ToLower(id)} }

// beforeTrash and trashLocked, when set, run in Trash before it takes
// importMu and once it holds it, so tests can race a writer there.
var beforeTrash, trashLocked func()

// bump moves chat id's generation on. Callers hold importMu.
func bump(root, id string) uint64 {
	k := keyOf(root, id)
	gens[k]++
	return gens[k]
}

// Generation is chat id's generation: it moves each time Import,
// ImportNew, Archive, Unarchive or Trash takes the chat's folders, whether
// that write succeeds or not.
func Generation(root, id string) uint64 {
	importMu.Lock()
	defer importMu.Unlock()
	return gens[keyOf(root, id)]
}

// Trash deletes archived chat id for good when its generation is still
// want, and answers ErrChanged when it is not. Under importMu it renames
// archive/<id> to a fresh archive/.trash-<id>-<random>, without replacing,
// through the archive folder's handle, and checks through that handle that
// what moved is a folder; anything else goes back and answers ErrChanged.
// That rename is the commit point: from it on the chat is in no listing.
// The bytes then go through the handle, which follows no link; a failure
// there answers ErrLeft and SweepTrash finishes it.
func Trash(root, id string, want uint64) error {
	if err := checkID(id); err != nil {
		return err
	}
	if beforeTrash != nil {
		beforeTrash()
	}
	ar, name, err := trash(root, id, want)
	if err != nil {
		return err
	}
	defer ar.Close()
	if err := ar.RemoveAll(name); err != nil {
		return fmt.Errorf("%w: %v", ErrLeft, err)
	}
	return nil
}

func trash(root, id string, want uint64) (*os.Root, string, error) {
	importMu.Lock()
	defer importMu.Unlock()
	if trashLocked != nil {
		trashLocked()
	}
	seen := gens[keyOf(root, id)]
	bump(root, id) // a token for the chat issued before this call is dead, whatever happens next
	if seen != want {
		return nil, "", ErrChanged
	}
	ar, err := os.OpenRoot(filepath.Join(root, "archive"))
	if err != nil {
		return nil, "", err
	}
	dir, err := ar.Open(".")
	if err != nil {
		ar.Close()
		return nil, "", err
	}
	defer dir.Close()
	name := ".trash-" + id + "-" + randomHex()
	if err := pinned.RenameNoReplace(dir, id, dir, name); err != nil {
		ar.Close()
		return nil, "", err
	}
	if fi, err := ar.Lstat(name); err == nil && fi.Mode().Type() == fs.ModeDir {
		return ar, name, nil
	}
	defer ar.Close()
	back := id
	err = pinned.RenameNoReplace(dir, name, dir, back)
	if errors.Is(err, fs.ErrExist) {
		back = id + ".pitwall-recovered-" + randomHex()
		err = pinned.RenameNoReplace(dir, name, dir, back)
	}
	if err != nil { // left at .trash-: the next start's sweep takes the entry, never what it points at
		return nil, "", fmt.Errorf("%w: archive/%s is not a folder, and moving it back failed: %v", ErrChanged, id, err)
	}
	return nil, "", fmt.Errorf("%w: archive/%s is not a folder; it is back at archive/%s", ErrChanged, id, back)
}

// SweepTrash removes every archive/.trash-* entry a Trash that did not
// finish left, through the archive folder's handle. Only Trash makes that
// prefix; import's own crash names are left to it.
func SweepTrash(root string) error {
	importMu.Lock()
	defer importMu.Unlock()
	ar, err := os.OpenRoot(filepath.Join(root, "archive"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer ar.Close()
	dir, err := ar.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".trash-") {
			err = errors.Join(err, ar.RemoveAll(e.Name()))
		}
	}
	return err
}

func randomHex() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}
