package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

func packText(t *testing.T, text string) *model.PaneHistory {
	t.Helper()
	h, err := PackHistory(80, text+"\r\n", time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func historyFiles(t *testing.T, path string) []string {
	t.Helper()
	entries, _ := os.ReadDir(historyDir(path))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// orphanHistory saves "one", drops every snapshot, then saves "two" with
// prepare run in between, so the next cleanup finds "one" unused.
func orphanHistory(t *testing.T, prepare func(path string)) (string, model.State) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	s := model.State{Workspaces: []model.Workspace{{ID: "w"}}, Panes: []model.Pane{{ID: "p", History: packText(t, "one")}}}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(SnapshotDir(path)); err != nil {
		t.Fatal(err)
	}
	prepare(path)
	s.Panes[0].History = packText(t, "two")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	return path, s
}

func failSync(t *testing.T, fail func(dir string) bool) *[]string {
	t.Helper()
	var calls []string
	old := syncDir
	t.Cleanup(func() { syncDir = old })
	syncDir = func(dir string) error {
		calls = append(calls, filepath.Clean(dir))
		if fail(filepath.Clean(dir)) {
			return errors.New("sync failed")
		}
		return old(dir)
	}
	return &calls
}

// The control: with nothing in the way, cleanup removes the unused file.
func TestHistoryCleanupRemovesUnused(t *testing.T) {
	path, _ := orphanHistory(t, func(string) {})
	if got := historyFiles(t, path); len(got) != 1 {
		t.Fatalf("history files %v", got)
	}
}

// A snapshot folder that exists but cannot be read stops cleanup.
func TestHistoryCleanupUnreadableSnapshotDir(t *testing.T) {
	path, _ := orphanHistory(t, func(path string) {
		if err := os.WriteFile(SnapshotDir(path), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if got := historyFiles(t, path); len(got) != 2 {
		t.Fatalf("cleanup ran past an unreadable snapshot folder: %v", got)
	}
}

// Cleanup syncs the snapshot folder, where a snapshot removal may not be on
// disk yet, before it removes a file, and removes none if that fails.
func TestHistoryCleanupSyncsSnapshotsFirst(t *testing.T) {
	path, _ := orphanHistory(t, func(path string) {
		failSync(t, func(dir string) bool { return dir == SnapshotDir(path) })
	})
	if got := historyFiles(t, path); len(got) != 2 {
		t.Fatalf("cleanup removed history after a failed snapshot folder sync: %v", got)
	}
}

// Every save that names a history file syncs history/ before it writes the
// state, even when an earlier save wrote the file, and syncs the folder
// above when it creates history/.
func TestHistorySyncedBeforePublish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	hist, top := historyDir(path), filepath.Dir(path)
	s := model.State{Workspaces: []model.Workspace{{ID: "w"}}, Panes: []model.Pane{{ID: "p", History: packText(t, "one")}}}
	failing := true
	calls := failSync(t, func(dir string) bool { return failing && dir == hist })
	if err := Save(path, s); err == nil {
		t.Fatal("save ignored a failed history folder sync")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state written after a failed history folder sync: %v", err)
	}
	failing = false
	*calls = nil
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	h, st := slices.Index(*calls, hist), slices.Index(*calls, top)
	if h < 0 || st < 0 || h > st {
		t.Fatalf("history folder not synced before the state: %v", *calls)
	}

	path = filepath.Join(t.TempDir(), "state.json")
	hist, top = historyDir(path), filepath.Dir(path)
	if err := WriteAtomic(path, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	*calls = nil
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got := *calls; len(got) < 2 || got[0] != hist || got[1] != top {
		t.Fatalf("new history folder: syncs %v", got)
	}
}

// An unreadable path* file stops cleanup; one that reads but is not a
// state file does not.
func TestHistoryCleanupUnreadableSibling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unreadable mode")
	}
	var bad string
	path, _ := orphanHistory(t, func(path string) {
		bad = path + ".bad-1"
		if err := os.WriteFile(bad, []byte("{"), 0o000); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(bad); err == nil {
			t.Skip("running as a user who reads any file")
		}
	})
	if got := historyFiles(t, path); len(got) != 2 {
		t.Fatalf("cleanup ran past an unreadable %s: %v", bad, got)
	}
}

func TestHistoryRefsFieldOrder(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		data, want string
		ok         bool
	}{
		{`{"format_version":11,"histories":{"p":"x.gz"},"state":{}}`, "x.gz", true},
		{`{"format_version":11,"histories":null,"state":{}}`, "", true},
		{`{"format_version":10,"state":{}}`, "", true},
		{`{"format_version":11,"state":{},"histories":{"p":"x.gz"}}`, "", false},
		{`{"state":{},"format_version":10}`, "", false},
		{`{"format_version":12,"state":{}}`, "", false},
	} {
		f := filepath.Join(dir, "state.json")
		if err := os.WriteFile(f, []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		refs, err := historyRefs(f)
		if (err == nil) != tc.ok || refs["p"] != tc.want || errors.Is(err, errNotState) {
			t.Errorf("%s: %v, %v", tc.data, refs, err)
		}
	}
	// A valid file with its names after its state stops cleanup.
	path, _ := orphanHistory(t, func(path string) {
		data := `{"format_version":11,"state":{},"histories":{"p":"` + historyFiles(t, path)[0] + `"}}`
		if err := os.WriteFile(path+".bad-1", []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if got := historyFiles(t, path); len(got) != 2 {
		t.Fatalf("cleanup dropped history named after the state: %v", got)
	}
}

// What an older pitwall does with a format 11 file: it sets it aside as
// state.json.bad-*, then saves its own. Cleanup keeps the set-aside file's
// history, and the next start merges it back with that history.
func TestHistorySetAsideByOlderPitwall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := model.State{
		Sessions:   []model.Session{{ID: "s", Name: "main"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Tabs: []model.Tab{{ID: "t"}}}},
		Panes:      []model.Pane{{ID: "p", WorkspaceID: "w", History: packText(t, "kept")}},
	}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	kept := historyFiles(t, path)
	if err := os.Rename(path, path+".bad-20261218-120000"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"format_version":10,"state":{"Sessions":[{"ID":"s","Name":"main"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The newer pitwall saves again before the next start reads the file.
	if err := os.RemoveAll(SnapshotDir(path)); err != nil {
		t.Fatal(err)
	}
	other := model.State{Workspaces: []model.Workspace{{ID: "w2"}}, Panes: []model.Pane{{ID: "q", WorkspaceID: "w2", History: packText(t, "other")}}}
	if err := Save(path, other); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, []byte(`{"format_version":10,"state":{"Sessions":[{"ID":"s","Name":"main"}]}}`)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(SnapshotDir(path)); err != nil {
		t.Fatal(err)
	}
	other.Panes[0].History = packText(t, "other2")
	if err := Save(path, other); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(path, []byte(`{"format_version":10,"state":{"Sessions":[{"ID":"s","Name":"main"}]}}`)); err != nil {
		t.Fatal(err)
	}
	if got := historyFiles(t, path); !slices.Contains(got, kept[0]) {
		t.Fatalf("cleanup dropped the set-aside file's history: %v", got)
	}
	got, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Notice == "" || len(got.Panes) != 1 || got.Panes[0].ID != "p" {
		t.Fatalf("set-aside tabs not merged: %+v", got)
	}
	text, err := UnpackHistory(got.Panes[0].History)
	if err != nil || strings.TrimSpace(text) != "kept" {
		t.Fatalf("merged pane history %q, %v", text, err)
	}
	again, err := Load(path)
	if err != nil || len(again.Panes) != 1 || again.Panes[0].History == nil {
		t.Fatalf("merged state lost its history on disk: %+v, %v", again, err)
	}
}
