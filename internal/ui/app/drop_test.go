package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestDropSplit: dropped images go to the shelf; other files and folders
// become mentions, relative to the chat's folder when under it, a folder
// ending in a slash.
func TestDropSplit(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "docs")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "notes.txt")
	paths := []string{filepath.Join(dir, "shot.PNG"), filepath.Join(dir, "main.go"), sub, outside, filepath.Join(dir, "a.webp")}
	images, mentions := dropSplit(paths, dir)
	if want := []string{paths[0], paths[4]}; !slices.Equal(images, want) {
		t.Fatalf("images %q, want %q", images, want)
	}
	if want := []string{"main.go", "docs/", outside}; !slices.Equal(mentions, want) {
		t.Fatalf("mentions %q, want %q", mentions, want)
	}
}
