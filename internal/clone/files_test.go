package clone

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runFiles(s *Stage, w ws, rel, url string, files ...File) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return s.RunFiles(ctx, w.top, w.root, rel, url, files, func(string, int) {})
}

// TestCloneFiles: the files the person picked land in the new clone, mode
// 0600, by the rename and by the copy.
func TestCloneFiles(t *testing.T) {
	url := source(t)
	s, clones := openStage(t)
	for _, way := range []string{"rename", "copy"} {
		t.Run(way, func(t *testing.T) {
			if way == "copy" {
				exdev(t)
			}
			dir := t.TempDir()
			if _, err := runFiles(s, workspace(t, dir), "r", url, File{".env", "A=1\n"}, File{"sub/new/.env.local", "B=2\n"}); err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]string{".env": "A=1\n", "sub/new/.env.local": "B=2\n", "sub/deep/b.txt": "b\n"} {
				p := filepath.Join(dir, "r", name)
				if b, err := os.ReadFile(p); err != nil || string(b) != want {
					t.Errorf("%s: %q, %v", name, b, err)
				}
				if fi, err := os.Stat(p); err == nil && want != "b\n" && fi.Mode().Perm() != 0o600 {
					t.Errorf("%s has mode %v", name, fi.Mode())
				}
			}
			empty(t, clones)
		})
	}
}

// TestCloneFilesRefused: a file the repo has, a link in the repo on the
// way or at the end, a name the rules refuse and a pick over the limits
// each stop the whole clone. Nothing is published, and nothing outside the
// new project changes.
func TestCloneFilesRefused(t *testing.T) {
	url := source(t)
	bare := strings.TrimPrefix(url, "ssh://git@example.invalid")
	outside := t.TempDir()
	src := filepath.Join(t.TempDir(), "w")
	git(t, bare, "clone", bare, src)
	if err := os.Symlink(outside, filepath.Join(src, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "planted"), filepath.Join(src, ".env")); err != nil {
		t.Fatal(err)
	}
	git(t, src, "add", "--all")
	git(t, src, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-m", "links")
	git(t, src, "push", bare, "main")

	many := make([]File, MaxFiles+1)
	for i := range many {
		many[i] = File{Path: "f" + strings.Repeat("x", i)}
	}
	big := strings.Repeat("x", MaxFileBytes)
	s, clones := openStage(t)
	for _, c := range []struct {
		name, code string
		files      []File
	}{
		{"a file the repo has", "conflict", []File{{"a.txt", "mine"}}},
		{"a folder the repo has", "conflict", []File{{"sub", "mine"}}},
		{"through a link", "invalid", []File{{"out/x", "mine"}}},
		{"onto a link", "conflict", []File{{".env", "mine"}}},
		{"below a file", "invalid", []File{{"a.txt/x", "mine"}}},
		{"twice", "conflict", []File{{"new", "1"}, {"new", "2"}}},
		{"up", "invalid", []File{{"../x", "mine"}}},
		{"absolute", "invalid", []File{{outside + "/x", "mine"}}},
		{"no name", "invalid", []File{{"", "mine"}}},
		{"git's folder", "refused", []File{{".git/hooks/post-checkout", "mine"}}},
		{"git's folder by another name", "refused", []File{{"sub/.GIT/config", "mine"}}},
		{"agent config", "refused", []File{{".claude/settings.json", "mine"}}},
		{"a runnable .envrc", "refused", []File{{".envrc", "mine"}}},
		{"too many", "tooLarge", many},
		{"one too large", "tooLarge", []File{{"new", big + "x"}}},
		{"too much", "tooLarge", []File{{"1", big}, {"2", big}, {"3", big}, {"4", big}, {"5", big}, {"6", big}, {"7", big}, {"8", big}, {"9", "x"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := runFiles(s, workspace(t, dir), "r", url, append([]File{{"first", "ok"}}, c.files...)...)
			if codeOf(err) != c.code || strings.Contains(err.Error(), "mine") {
				t.Errorf("%v (%s), want %s", err, codeOf(err), c.code)
			}
			empty(t, dir)
			empty(t, clones)
			empty(t, outside)
		})
	}
}
