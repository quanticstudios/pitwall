package gitstat

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestListFilesStaysInsideRootAfterSymlinks(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "app", "main.go"), []byte("package main\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# hi\n"), 0o600)
	// Symlink escaping outside dir must never be returned.
	if err := os.Symlink(secret, filepath.Join(dir, "escape.txt")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// Symlink staying inside dir is fine.
	if err := os.Symlink(filepath.Join(dir, "README.md"), filepath.Join(dir, "link.md")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	files, err := ListFiles(context.Background(), dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(files, "escape.txt") {
		t.Fatalf("symlink outside root leaked: %v", files)
	}
	if !slices.Contains(files, "app/main.go") || !slices.Contains(files, "README.md") {
		t.Fatalf("missing expected files: %v", files)
	}

	paths := WithFolders(files)
	ranked := RankMentions(paths, "app", 10)
	if len(ranked) == 0 || ranked[0] != "app/" {
		t.Fatalf("RankMentions(app) = %v, want app/ first", ranked)
	}
}
