package gitstat

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitFileContentsBoundaries(t *testing.T) {
	parallel(t)
	dir := repo(t)
	ctx := context.Background()
	writeFile(t, dir, "large.txt", strings.Repeat("x", maxCount-1)+"é at the byte limit")
	runGit(t, dir, "add", "large.txt")
	commit(t, dir)
	for _, ref := range []string{"", "HEAD"} {
		got, err := ReadGitFile(ctx, dir, "large.txt", ref, 0, 0)
		if err != nil || !got.Truncated || got.Text == nil || len(*got.Text) != maxCount-1 {
			t.Errorf("ref %q: expected a truncated text prefix, got %v", ref, err)
		}
	}

	external := t.TempDir()
	writeFile(t, external, "outside.txt", "private\n")
	if err := os.Symlink(external, filepath.Join(dir, "link")); err == nil {
		runGit(t, dir, "add", "link")
		commit(t, dir)
		for _, path := range []string{"link", "link/outside.txt"} {
			for _, ref := range []string{"", "HEAD"} {
				if _, err := ReadGitFile(ctx, dir, path, ref, 0, 0); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("symlink %q at %q: %v", path, ref, err)
				}
			}
		}
	}
}
