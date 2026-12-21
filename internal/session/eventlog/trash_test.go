package eventlog

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
)

// archivedChat makes chats/<id>, a chat with three deltas, and archives
// it; it answers the generation Archive set.
func archivedChat(t *testing.T, root, id string) uint64 {
	t.Helper()
	l, _, _, _ := open(t, filepath.Join(root, id))
	if err := l.WriteConfig(session.Config{ID: id, Title: "own"}); err != nil {
		t.Fatal(err)
	}
	if err := l.Append(stream(1, 3)); err != nil {
		t.Fatal(err)
	}
	l.Close()
	gen, err := Archive(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func trashEntries(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "archive"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".trash-") {
			out = append(out, e.Name())
		}
	}
	return out
}

// TestTrash: Trash deletes an archived chat only at the generation its
// caller saw; any other generation, a live chat and a missing one change
// nothing. Every writer bumps the generation, Trash too.
func TestTrash(t *testing.T) {
	root := t.TempDir()
	gen := archivedChat(t, root, "c1")
	if got := Generation(root, "c1"); got != gen {
		t.Fatalf("generation %d, Archive said %d", got, gen)
	}
	if err := Trash(root, "c1", gen+1); !errors.Is(err, ErrChanged) {
		t.Fatalf("trash at another generation: %v", err)
	}
	if cs := Archived(root); len(cs) != 1 {
		t.Fatalf("a refused trash removed the chat: %+v", cs)
	}
	gen = Generation(root, "c1")
	if err := Trash(root, "c1", gen); err != nil {
		t.Fatal(err)
	}
	if cs := Archived(root); len(cs) != 0 {
		t.Fatalf("archived after trash: %+v", cs)
	}
	if left := trashEntries(t, root); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	if Generation(root, "c1") == gen {
		t.Fatal("trash did not bump the generation")
	}
	if err := Trash(root, "c1", Generation(root, "c1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("trash of a deleted chat: %v", err)
	}

	l, _, _, _ := open(t, filepath.Join(root, "live"))
	l.Close()
	if err := Trash(root, "live", Generation(root, "live")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("trash of a live chat: %v", err)
	}
	for _, id := range []string{"", ".", "..", "archive", "../c1", "a/b", ".trash-x"} {
		if Trash(root, id, 0) == nil {
			t.Errorf("id %q accepted", id)
		}
	}

	g := Generation(root, "c2")
	archivedChat(t, root, "c2")
	if err := Unarchive(root, "c2"); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(root, session.Config{ID: "c3", Provider: model.ProviderClaude}, replay(t, 1)); err != nil {
		t.Fatal(err)
	}
	if Generation(root, "c2") < g+2 || Generation(root, "c3") == 0 {
		t.Fatalf("archive and unarchive moved c2 from %d to %d; import moved c3 to %d", g, Generation(root, "c2"), Generation(root, "c3"))
	}
}

// TestWebDeleteChatImportRace: an import of the chat starts while Trash
// is on its way to importMu, before or after Trash holds it. The import's
// copy is never deleted, whichever goes first (D4).
func TestWebDeleteChatImportRace(t *testing.T) {
	cfg := session.Config{ID: "c1", Provider: model.ProviderClaude, Title: "replacement"}
	t.Run("import first", func(t *testing.T) {
		root := t.TempDir()
		if _, err := Import(root, session.Config{ID: "c1", Provider: model.ProviderClaude, Title: "first"}, replay(t, 1)); err != nil {
			t.Fatal(err)
		}
		gen := Generation(root, "c1")
		beforeTrash = func() {
			if ok, err := Import(root, cfg, replay(t, 1)); !ok || err != nil {
				t.Errorf("import: %v %v", ok, err)
			}
		}
		t.Cleanup(func() { beforeTrash = nil })
		if err := Trash(root, "c1", gen); !errors.Is(err, ErrChanged) {
			t.Fatalf("trash after a replacing import: %v", err)
		}
		if got, _ := ReadArchivedConfig(root, "c1"); got.Title != "replacement" {
			t.Fatalf("the import's copy went: %+v", got)
		}
	})
	t.Run("trash first", func(t *testing.T) {
		root := t.TempDir()
		gen := archivedChat(t, root, "c1")
		var wg sync.WaitGroup
		trashLocked = func() {
			wg.Go(func() {
				if ok, err := ImportNew(root, cfg, replay(t, 1)); !ok || err != nil {
					t.Errorf("import: %v %v", ok, err)
				}
			})
			time.Sleep(20 * time.Millisecond) // the import is waiting for importMu
		}
		t.Cleanup(func() { trashLocked = nil })
		if err := Trash(root, "c1", gen); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if got, err := ReadArchivedConfig(root, "c1"); err != nil || got.Title != "replacement" {
			t.Fatalf("the import's copy: %+v %v", got, err)
		}
	})
}

// TestImportCleanupSkipsTrash: an import's crash cleanup removes only its
// own .import- and .replaced- names, never a .trash- entry, which no
// listing shows (D7).
func TestImportCleanupSkipsTrash(t *testing.T) {
	root := t.TempDir()
	trash := filepath.Join(root, "archive", ".trash-c1-0123abcd")
	if err := os.MkdirAll(trash, 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(trash, "config.json"), []byte(`{"format":1,"id":"c1"}`), 0600)
	if ok, err := Import(root, session.Config{ID: "c1", Provider: model.ProviderClaude}, replay(t, 1)); !ok || err != nil {
		t.Fatalf("import: %v %v", ok, err)
	}
	if _, err := os.Lstat(trash); err != nil {
		t.Fatalf("import's cleanup took the trash: %v", err)
	}
	if cs := Archived(root); len(cs) != 1 || cs[0].ID != "c1" {
		t.Fatalf("archived %+v", cs)
	}
}

// TestArchiveTakesImportLock: Archive waits for importMu and bumps the
// generation under it, and an archive racing ImportNew of the same id
// never leaves two copies (D8).
func TestArchiveTakesImportLock(t *testing.T) {
	root := t.TempDir()
	l, _, _, _ := open(t, filepath.Join(root, "c1"))
	l.WriteConfig(session.Config{ID: "c1", Title: "own"})
	l.Close()
	importMu.Lock()
	done := make(chan error)
	go func() { _, err := Archive(root, "c1"); done <- err }()
	select {
	case err := <-done:
		importMu.Unlock()
		t.Fatalf("archive ran under another's importMu: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	importMu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	for i := range 20 {
		root := t.TempDir()
		l, _, _, _ := open(t, filepath.Join(root, "c1"))
		l.WriteConfig(session.Config{ID: "c1", Title: "own"})
		l.Close()
		var wg sync.WaitGroup
		var imported bool
		wg.Go(func() {
			if _, err := Archive(root, "c1"); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() { imported, _ = ImportNew(root, session.Config{ID: "c1", Title: "import"}, replay(t, 1)) })
		wg.Wait()
		cfg, err := ReadArchivedConfig(root, "c1")
		if imported || err != nil || cfg.Title != "own" {
			t.Fatalf("run %d: imported %v, archive %+v %v", i, imported, cfg, err)
		}
		if _, err := os.Lstat(filepath.Join(root, "c1")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("run %d: a live copy stays: %v", i, err)
		}
	}
}

// TestTrashLeftoverSwept: a .trash- entry a crash left between the rename
// and the removal is gone after SweepTrash, which start runs; an .import-
// entry is left to import's own cleanup (D10).
func TestTrashLeftoverSwept(t *testing.T) {
	root := t.TempDir()
	archivedChat(t, root, "keep")
	for _, p := range []string{".trash-c1-0123abcd/sub", ".import-c2"} {
		if err := os.MkdirAll(filepath.Join(root, "archive", p), 0700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(root, "archive", p, "f"), []byte("x"), 0600)
	}
	if err := SweepTrash(root); err != nil {
		t.Fatal(err)
	}
	if left := trashEntries(t, root); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
	if _, err := os.Lstat(filepath.Join(root, "archive", ".import-c2")); err != nil {
		t.Fatalf("the sweep took an import's folder: %v", err)
	}
	if cs := Archived(root); len(cs) != 1 {
		t.Fatalf("archived %+v", cs)
	}
	if err := SweepTrash(t.TempDir()); err != nil {
		t.Fatalf("sweep with no archive: %v", err)
	}
}

// TestWebDeleteChatSymlinkInside: an archive that holds a symlink to a
// file outside it goes; the file it points at stays (D6).
func TestWebDeleteChatSymlinkInside(t *testing.T) {
	root := t.TempDir()
	gen := archivedChat(t, root, "c1")
	outside := filepath.Join(t.TempDir(), "precious")
	os.WriteFile(outside, []byte("keep"), 0600)
	if err := os.Symlink(outside, filepath.Join(root, "archive", "c1", "link")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "archive", "c1", "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := Trash(root, "c1", gen); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(outside); err != nil || string(b) != "keep" {
		t.Fatalf("the file outside: %q %v", b, err)
	}
}

// TestWebDeleteChatArchiveIsSymlink: archive/<id> is a symlink to a
// folder elsewhere. Trash moves it back and answers ErrChanged; the
// folder it points at is untouched (D6).
func TestWebDeleteChatArchiveIsSymlink(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	os.WriteFile(filepath.Join(elsewhere, "config.json"), []byte(`{"format":1,"id":"c1"}`), 0600)
	os.MkdirAll(filepath.Join(root, "archive"), 0700)
	link := filepath.Join(root, "archive", "c1")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := Trash(root, "c1", Generation(root, "c1")); !errors.Is(err, ErrChanged) {
		t.Fatalf("trash of a symlink: %v", err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("archive/c1 after: %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "config.json")); err != nil {
		t.Fatalf("the target: %v", err)
	}
	if left := trashEntries(t, root); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

// TestReadArchivedTakesImportLock: ReadArchived, whose Open makes the
// folder it reads, waits for importMu, so it cannot recreate a chat
// Trash removed between its look and its Open.
func TestReadArchivedTakesImportLock(t *testing.T) {
	root := t.TempDir()
	gen := archivedChat(t, root, "c1")
	importMu.Lock()
	done := make(chan error)
	go func() { _, _, _, err := ReadArchived(root, "c1"); done <- err }()
	select {
	case err := <-done:
		importMu.Unlock()
		t.Fatalf("read ran under another's importMu: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	importMu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := Trash(root, "c1", gen); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadArchived(root, "c1"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read after trash: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "archive", "c1")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the read made a folder: %v", err)
	}
}

// TestTrashCaseAlias: a chat ID and its other-case alias share one
// generation, so a write through either moves the token a preview took
// through the other. On a case-insensitive file system both name one
// folder, and a stale token must not delete the replacement (spec 5).
func TestTrashCaseAlias(t *testing.T) {
	root := t.TempDir()
	const id = "5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d"
	archivedChat(t, root, id)
	alias := strings.ToUpper(id)
	if Generation(root, alias) != Generation(root, id) {
		t.Fatalf("generation of %s %d, of %s %d", alias, Generation(root, alias), id, Generation(root, id))
	}
	want := Generation(root, alias)
	if err := Unarchive(root, id); err != nil {
		t.Fatal(err)
	}
	if _, err := Archive(root, id); err != nil {
		t.Fatal(err)
	}
	if err := Trash(root, alias, want); !errors.Is(err, ErrChanged) {
		t.Fatalf("trash through the alias at a stale generation: %v", err)
	}
	if cs := Archived(root); len(cs) != 1 {
		t.Fatalf("archived %+v", cs)
	}
}
