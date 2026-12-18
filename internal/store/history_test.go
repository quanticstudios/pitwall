package store

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

func TestHistoryInStateAndSnapshots(t *testing.T) {
	text := "\x1b[31mred\x1b[0m\r\nlast\r\n"
	h, err := PackHistory(80, text, time.Date(2026, 11, 3, 14, 32, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	s := model.State{Workspaces: []model.Workspace{{ID: "w"}}, Panes: []model.Pane{{ID: "p", History: h}}}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	check := func(path string) {
		t.Helper()
		got, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		text2, err := UnpackHistory(got.Panes[0].History)
		if err != nil || text2 != text || got.Panes[0].History.Cols != 80 || !got.Panes[0].History.SavedAt.Equal(h.SavedAt) {
			t.Fatalf("round trip %q, %v", text2, err)
		}
	}
	check(path)
	names := ListSnapshots(path)
	if len(names) != 1 {
		t.Fatalf("snapshots %v", names)
	}
	check(filepath.Join(SnapshotDir(path), names[0]))
	// Format 10 kept History inline, and it still loads.
	data, _ := json.Marshal(snapshot{FormatVersion: 10, State: &s})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	check(path)
	// The same format with no optional history remains readable.
	s.Panes[0].History = nil
	data, _ = json.Marshal(snapshot{FormatVersion: formatVersion, State: &s})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	old, err := Load(path)
	if err != nil || old.Panes[0].History != nil {
		t.Fatalf("old state: %v", err)
	}
}

// TestHistorySidecars checks that saves write only changed history, that a
// history file stays while a snapshot names it, and that cleanup removes it
// once nothing does.
func TestHistorySidecars(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	pack := func(text string) *model.PaneHistory {
		h, err := PackHistory(80, text+"\r\n", time.Unix(1, 0))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	files := func() []string {
		entries, _ := os.ReadDir(historyDir(path))
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	textOf := func(file string) string {
		t.Helper()
		s, err := Load(file)
		if err != nil {
			t.Fatal(err)
		}
		text, err := UnpackHistory(s.Panes[0].History)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(text)
	}
	s := model.State{Workspaces: []model.Workspace{{ID: "w"}}, Panes: []model.Pane{{ID: "p", History: pack("one")}}}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	first := files()
	if len(first) != 1 {
		t.Fatalf("history files %v", first)
	}
	sidecar := filepath.Join(historyDir(path), first[0])
	data, _ := os.ReadFile(path)
	if bytes.Contains(data, []byte(`"Data":"`)) || s.Panes[0].History.Data == nil {
		t.Fatalf("state holds the history, or Save changed its argument: %s", data)
	}
	// Unchanged history is not written again.
	old := time.Unix(1000, 0)
	if err := os.Chtimes(sidecar, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(sidecar); err != nil || !fi.ModTime().Equal(old) {
		t.Fatalf("history file rewritten: %v", err)
	}
	// New history gets a new file; the snapshot keeps the old one alive.
	s.Panes[0].History = pack("two")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got := files(); len(got) != 2 {
		t.Fatalf("history files %v", got)
	}
	snaps := ListSnapshots(path)
	if len(snaps) != 1 || textOf(path) != "two" || textOf(filepath.Join(SnapshotDir(path), snaps[0])) != "one" {
		t.Fatalf("snapshots %v", snaps)
	}
	if err := RestoreSnapshot(path, snaps[0]); err != nil {
		t.Fatal(err)
	}
	if textOf(path) != "one" {
		t.Fatal("restored snapshot lost its history")
	}
	// Once no snapshot names "one" and the state moves on, its file goes.
	if err := os.RemoveAll(SnapshotDir(path)); err != nil {
		t.Fatal(err)
	}
	s.Panes[0].History = pack("three")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	snaps = ListSnapshots(path)
	if got := files(); len(got) != 1 || len(snaps) != 1 || textOf(path) != "three" || textOf(filepath.Join(SnapshotDir(path), snaps[0])) != "three" {
		t.Fatalf("history files %v, snapshots %v", got, snaps)
	}
	// A snapshot cleanup cannot read keeps every file; a damaged set-aside file does not.
	if err := os.RemoveAll(SnapshotDir(path)); err != nil {
		t.Fatal(err)
	}
	if err := WriteAtomic(filepath.Join(SnapshotDir(path), "state-0.json"), []byte("{")); err != nil {
		t.Fatal(err)
	}
	s.Panes[0].History = pack("four")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got := files(); len(got) != 2 {
		t.Fatalf("cleanup ran past an unreadable snapshot: %v", got)
	}
	os.RemoveAll(SnapshotDir(path))
	if err := os.WriteFile(path+".bad-1", []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	s.Panes[0].History = pack("five")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got := files(); len(got) != 1 || textOf(path) != "five" {
		t.Fatalf("history files %v", got)
	}
	// A missing history file costs the pane its history, not the state.
	os.RemoveAll(historyDir(path))
	got, err := Load(path)
	if err != nil || len(got.Panes) != 1 || got.Panes[0].History != nil {
		t.Fatalf("missing history file: %v", err)
	}
}

func TestHistoryRejectsDamageAndSize(t *testing.T) {
	h, err := PackHistory(80, "text\r\n", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{[]byte("bad"), h.Data[:len(h.Data)-4]} {
		bad := *h
		bad.Data = data
		if _, err := UnpackHistory(&bad); err == nil {
			t.Fatal("accepted damaged history")
		}
	}
	bad := *h
	bad.Cols = 1001
	if _, err := UnpackHistory(&bad); err == nil {
		t.Fatal("accepted huge width")
	}
	if _, err := PackHistory(80, strings.Repeat("x", HistoryBytes+1), time.Now()); err == nil {
		t.Fatal("accepted huge text")
	}
	var bomb bytes.Buffer
	w := gzip.NewWriter(&bomb)
	w.Write([]byte(strings.Repeat("x", HistoryBytes+1)))
	w.Close()
	bad = *h
	bad.Data = bomb.Bytes()
	if _, err := UnpackHistory(&bad); err == nil {
		t.Fatal("accepted oversized decompression")
	}
}

func BenchmarkSaveHistory(b *testing.B) {
	var text strings.Builder
	for n := range 2000 {
		fmt.Fprintf(&text, "\x1b[32m%04d\x1b[0m compiled internal/example in %d ms: %s\r\n", n, n%500, strings.Repeat("x", 55))
	}
	path := filepath.Join(b.TempDir(), "state.json")
	s := model.State{Workspaces: []model.Workspace{{ID: "w"}}, Panes: []model.Pane{{ID: "p"}}}
	for _, history := range []bool{false, true} {
		b.Run(fmt.Sprint(history), func(b *testing.B) {
			for b.Loop() {
				if history {
					var err error
					s.Panes[0].History, err = PackHistory(120, text.String(), time.Unix(1, 0))
					if err != nil {
						b.Fatal(err)
					}
				}
				if err := Save(path, s); err != nil {
					b.Fatal(err)
				}
			}
			fi, err := os.Stat(path)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(fi.Size()), "state-bytes")
		})
	}
}

func TestHistoryAllowsOnlyTextAndSGR(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"界é\r\n\x1b[38;2;1;2;3mred\x1b[0m", true},
		{"\x1b]52;c;c2VjcmV0\a", false}, {"\x1b[6n", false}, {"\x1b[2J", false},
		{"\a", false}, {"\xc2\x9b31m", false}, {"\xff", false},
	} {
		h, err := PackHistory(80, tc.text, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, err = UnpackHistory(h)
		if (err == nil) != tc.want {
			t.Errorf("%q: error %v", tc.text, err)
		}
	}
}

// A history file damaged outside pitwall is written again, and a stray
// unreadable state.json* file does not stop cleanup.
func TestHistoryRepairAndStrayFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	pack := func(text string) *model.PaneHistory {
		h, err := PackHistory(80, text+"\r\n", time.Unix(1, 0))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	s := model.State{Workspaces: []model.Workspace{{ID: "w"}}, Panes: []model.Pane{{ID: "p", History: pack("one")}}}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(historyDir(path))
	if len(entries) != 1 {
		t.Fatalf("history files %v", entries)
	}
	one := filepath.Join(historyDir(path), entries[0].Name())
	if err := os.WriteFile(one, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got.Panes[0].History == nil {
		t.Fatalf("damaged history not repaired: %v", err)
	}
	if text, err := UnpackHistory(got.Panes[0].History); err != nil || strings.TrimSpace(text) != "one" {
		t.Fatalf("damaged history not repaired: %q, %v", text, err)
	}

	if err := os.WriteFile(path+".lock", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(SnapshotDir(path)); err != nil {
		t.Fatal(err)
	}
	s.Panes[0].History = pack("two")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(SnapshotDir(path)); err != nil {
		t.Fatal(err)
	}
	s.Panes[0].History = pack("three")
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(one); !os.IsNotExist(err) {
		t.Errorf("a stray state.json.lock kept an unused history file: %v", err)
	}
}
