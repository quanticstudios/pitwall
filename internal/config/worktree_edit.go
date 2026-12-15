package config

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
)

// RepoWorktreeKeys are the keys of a repo's WorktreeFile a web client may
// set, by their web protocol names (threads PG-09). setup and teardown are
// left out on purpose: a remote client must not choose what runs.
var RepoWorktreeKeys = map[string]string{
	"portBase":       "port_base",
	"portStep":       "port_step",
	"copy":           "copy",
	"link":           "link",
	"sparseCheckout": "sparse_checkout",
	"submodules":     "submodules",
}

// maxWorktreeFile bounds the repo file read for an edit.
const maxWorktreeFile = 128 << 10

var repoWorktreesMu sync.Mutex

// ReadRepoWorktrees is repo's WorktreeFile as written: nil when it is
// absent. A symlinked .pitwall or file is an error, so a client never reads
// a file outside the repo through it.
func ReadRepoWorktrees(repo string) (*Worktrees, error) {
	data, err := readRepoWorktrees(repo)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Worktrees
	if probs := parse(WorktreeFile, data, &c, nil); len(probs) > 0 {
		return nil, errors.New(probs[0].String())
	}
	return &c, nil
}

// SetRepoWorktrees sets the keys of repo's WorktreeFile that patch names,
// by RepoWorktreeKeys' names, to its JSON values; null removes a key, so it
// falls back to config.toml's. The file keeps every other byte, and it is
// written only when the result resolves without a problem.
func SetRepoWorktrees(repo string, patch map[string]json.RawMessage) error {
	edits := make([]KeyEdit, 0, len(patch))
	for name, raw := range patch {
		key, ok := RepoWorktreeKeys[name]
		if !ok {
			return fmt.Errorf("%s cannot be set over the web protocol", name)
		}
		lit, err := tomlLiteral(name, raw)
		if err != nil {
			return err
		}
		edits = append(edits, KeyEdit{Key: key, Value: lit})
	}
	slices.SortFunc(edits, func(a, b KeyEdit) int { return cmp.Compare(a.Key, b.Key) })
	repoWorktreesMu.Lock()
	defer repoWorktreesMu.Unlock()
	old, err := readRepoWorktrees(repo)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out := applyKeys(string(old), edits)
	var c Worktrees
	if probs := parse(WorktreeFile, []byte(out), &c, nil); len(probs) > 0 {
		return errors.New(probs[0].String())
	}
	if _, issues := resolveWorktrees(c, WorktreeSettings{}, ""); len(issues) > 0 {
		return fmt.Errorf("%s: %s", issues[0].path, issues[0].msg)
	}
	if out == string(old) {
		return nil
	}
	// Every step through an os.Root at repo: a .pitwall swapped for a
	// symlink after the check cannot take the write out of the repo.
	root, err := os.OpenRoot(repo)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(filepath.Dir(WorktreeFile), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := checkRepoWorktreePath(repo); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// A new name each time, made with O_EXCL: no file already there is
	// ever opened or removed.
	tmp := filepath.Join(filepath.Dir(WorktreeFile), ".worktree-"+rand.Text()+".toml")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write([]byte(out))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, WorktreeFile)
}

// tomlLiteral is raw as the TOML literal of key name: JSON's numbers,
// strings and string arrays are TOML's too. nil means remove.
func tomlLiteral(name string, raw json.RawMessage) (*string, error) {
	if string(raw) == "null" {
		return nil, nil
	}
	var v any
	switch name {
	case "portBase", "portStep":
		var n float64
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, fmt.Errorf("%s is a number", name)
		}
		v = n
	case "submodules":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("%s is a string", name)
		}
		v = s
	default:
		var ss []string
		if err := json.Unmarshal(raw, &ss); err != nil {
			return nil, fmt.Errorf("%s is a list of strings", name)
		}
		v = nonNilStrings(ss)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	s := string(b)
	return &s, nil
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// checkRepoWorktreePath refuses a .pitwall or WorktreeFile that is a
// symlink or not what it should be, which would take a read or write out
// of the repo.
func checkRepoWorktreePath(repo string) error {
	fi, err := os.Lstat(filepath.Join(repo, filepath.Dir(WorktreeFile)))
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", filepath.Dir(WorktreeFile))
	}
	fi, err = os.Lstat(filepath.Join(repo, WorktreeFile))
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a plain file", WorktreeFile)
	}
	return nil
}

func readRepoWorktrees(repo string) ([]byte, error) {
	if err := checkRepoWorktreePath(repo); err != nil {
		return nil, err
	}
	// Through an os.Root at repo, as SetRepoWorktrees writes; O_NONBLOCK:
	// a FIFO swapped in must not hold the read.
	root, err := os.OpenRoot(repo)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(WorktreeFile, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a plain file", WorktreeFile)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxWorktreeFile+1))
	if len(data) > maxWorktreeFile {
		return nil, fmt.Errorf("%s is over %d bytes", WorktreeFile, maxWorktreeFile)
	}
	return data, err
}
