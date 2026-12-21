package gitstat

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestReadTreeStatePinnedNoFilter: a clean filter from the person's own
// config, which git status would run on a touched file, never runs; the
// changes are still listed: modified, staged, untracked, deleted, and a
// touched file with the same bytes is not one (README B7).
func TestReadTreeStatePinnedNoFilter(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "[filter \"probe\"]\n\tclean = "+p.script("clean")+"\n")
	for name, text := range map[string]string{".gitattributes": "*.filt filter=probe\n", "a.txt": "a\n", "d.txt": "d\n", "e.txt": "e\n", "x.filt": "x\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	feat := filepath.Join(root, ".worktrees", "feat")
	mustPlain(t, root, "worktree", "add", "-q", "-b", "feat", feat)
	p.ran()

	later := time.Now().Add(time.Hour)
	os.WriteFile(filepath.Join(feat, "a.txt"), []byte("A\n"), 0o644)
	os.WriteFile(filepath.Join(feat, "b.txt"), []byte("b\n"), 0o644)
	mustPlain(t, feat, "-c", "filter.probe.clean=", "add", "b.txt")
	os.WriteFile(filepath.Join(feat, "c.txt"), []byte("c\n"), 0o644)
	os.Remove(filepath.Join(feat, "d.txt"))
	os.Chtimes(filepath.Join(feat, "e.txt"), later, later)
	os.Chtimes(filepath.Join(feat, "x.filt"), later, later)

	top, r := pinnedRepo(t, feat)
	st, err := ReadTreeStatePinned(context.Background(), top, r)
	if err != nil {
		t.Fatal(err)
	}
	if ran := p.ran(); len(ran) > 0 {
		t.Fatalf("ran %v", ran)
	}
	// x.filt, touched, is hashed with no filter: its blob is the probe's
	// empty output, and so is its checkout.
	if want := []string{"a.txt", "b.txt", "c.txt", "d.txt"}; !slices.Equal(st.Changed, want) {
		t.Fatalf("changed %q, want %q", st.Changed, want)
	}
	if st.BranchRef != "refs/heads/feat" || st.Head == "" {
		t.Fatalf("head %q branch %q", st.Head, st.BranchRef)
	}
}
