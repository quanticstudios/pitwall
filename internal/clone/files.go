package clone

import (
	"errors"
	"io/fs"
	"os"
	"path"

	"github.com/quanticstudios/pitwall/internal/workfs"
)

// File is a file to add to a clone: one the person picked on another
// machine because git ignores it there.
type File struct {
	Path string `json:"path"` // slash-separated, below the clone
	Text string `json:"text"`
}

// The most files one clone brings, and the most text in one and in all.
const (
	MaxFiles      = 100
	MaxFileBytes  = 1 << 20
	MaxFilesBytes = 8 << 20
)

// checkFiles is each file's path split, once every one passes the rules a
// web client's write does: none in git's folder, agent config, or up.
func checkFiles(files []File) ([][]string, error) {
	if len(files) > MaxFiles {
		return nil, errorf("tooLarge", "a clone brings at most %d files", MaxFiles)
	}
	out, size := make([][]string, len(files)), 0
	for i, f := range files {
		parts, err := workfs.NewPath(f.Path)
		if err != nil {
			return nil, err
		}
		if size += len(f.Text); len(f.Text) > MaxFileBytes || size > MaxFilesBytes {
			return nil, errorf("tooLarge", "%s: a clone brings at most 1 MiB in a file and 8 MiB in all", f.Path)
		}
		out[i] = parts
	}
	return out, nil
}

// addFiles writes files into the clone still in held's private staging
// folder, so a refusal publishes nothing. The repo's own links are the
// danger there: walk refuses one on the way, and O_EXCL one at the end.
func addFiles(held *os.Root, files []File, paths [][]string) error {
	if len(files) == 0 {
		return nil
	}
	repo, err := held.OpenRoot("repo")
	if err != nil {
		return err
	}
	defer repo.Close()
	for i, f := range files {
		if err := addFile(repo, paths[i], f); err != nil {
			return err
		}
	}
	return nil
}

func addFile(repo *os.Root, parts []string, f File) error {
	folders, base := parts[:len(parts)-1], parts[len(parts)-1]
	for i := range folders {
		parent, err := walk(repo, folders[:i])
		if err != nil {
			return err
		}
		err = parent.Mkdir(folders[i], 0o755)
		parent.Close()
		if err != nil && !errors.Is(err, fs.ErrExist) { // walk checks what is there
			return fileError(err, path.Join(folders[:i+1]...))
		}
	}
	dir, err := walk(repo, folders)
	if err != nil {
		return err
	}
	defer dir.Close()
	out, err := dir.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return errorf("conflict", "the repo has %s already, so nothing was cloned: leave that file out", f.Path)
	}
	if err != nil {
		return fileError(err, f.Path)
	}
	_, err = out.WriteString(f.Text)
	return errors.Join(err, out.Close())
}
