package app

import (
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// TestOpenReader checks a Ctrl+clicked markdown path opens in the reader
// from the pane's folder, a web link does not, and a window on a Host
// reads the file there.
func TestOpenReader(t *testing.T) {
	defer func(h string) { Host = h }(Host)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	u := &ui{b: NewFakeBackend()}
	u.nav.workspace = "w"
	st := model.State{Panes: []model.Pane{{ID: "p", WorkspaceID: "w", Cwd: dir}}}
	var ops op.Ops
	gtx := gl.Context{Ops: &ops}
	r := image.Rect(0, 0, 100, 100)
	if openNow(t, u, gtx, &st, "p", "https://example.com/README.md", r) {
		t.Error("a web link opened in the reader")
	}
	Host = "box"
	st.Panes[0].Cwd = "/repo"
	if !openNow(t, u, gtx, &st, "p", "README.md", r) || u.reader.On() || !strings.Contains(u.notice, "on box") {
		t.Errorf("a backend that reads no files: reader %v, notice %q", u.reader.On(), u.notice)
	}
	Host = ""
	st.Panes[0].Cwd = dir
	u.boardOn = true
	if !openNow(t, u, gtx, &st, "p", "./README.md:4", r) || !u.reader.On() || u.reader.Path() != filepath.Join(dir, "README.md") || u.readerWS != "w" || u.boardOn {
		t.Errorf("local: reader %v at %q, tab %q, board %v", u.reader.On(), u.reader.Path(), u.readerWS, u.boardOn)
	}
	u.reader.Close()
	if !openNow(t, u, gtx, &st, "p", "missing.md", r) || u.reader.On() || !strings.Contains(u.notice, "Cannot open missing.md") {
		t.Errorf("missing: reader %v, notice %q", u.reader.On(), u.notice)
	}
}

// openNow is openReader and the frames after it, until the file it reads is
// shown or refused.
func openNow(t *testing.T, u *ui, gtx gl.Context, st *model.State, pane, link string, r image.Rectangle) bool {
	t.Helper()
	ok := u.openReader(st, pane, link, r)
	settleFile(t, u, gtx)
	return ok
}

func settleFile(t *testing.T, u *ui, gtx gl.Context) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); u.fileLink != nil; time.Sleep(time.Millisecond) {
		if u.takeFile(gtx); time.Now().After(end) {
			t.Fatal("the file did not come")
		}
	}
}

// hostFiles is paneHosts whose box answers for files.
type hostFiles struct {
	paneHosts
	files map[string]string
	mu    sync.Mutex
	got   []string // "id:path"
}

func (h *hostFiles) ReadFile(_ context.Context, id, path string) ([]byte, error) {
	h.mu.Lock()
	h.got = append(h.got, id+":"+path)
	h.mu.Unlock()
	if s, ok := h.files[path]; ok {
		return []byte(s), nil
	}
	return nil, errors.New("no such file or directory")
}

// asked is what box was asked for, once it was.
func (h *hostFiles) asked() []string {
	for range 1000 {
		h.mu.Lock()
		got := slices.Clone(h.got)
		h.mu.Unlock()
		if len(got) > 0 {
			return got
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}

// paneHosts is a window of two machines whose pane "far" is on box.
type paneHosts struct{ *FakeBackend }

func (paneHosts) SessionHost(string) string { return "" }
func (paneHosts) Hosts() []sidebar.HostInfo {
	return []sidebar.HostInfo{{Up: true}, {Name: "box", Up: true}}
}
func (paneHosts) HostOf(id string) string {
	if id == "far" {
		return "box"
	}
	return ""
}

// TestReaderUsesPaneHost: with a local tab shown, a markdown path in a
// peeked pane of another machine does not open the file of that path
// here, even when there is one.
func TestReaderUsesPaneHost(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	there := &hostFiles{paneHosts: paneHosts{NewFakeBackend()}, files: map[string]string{"/repo/README.md": "# There\n"}}
	u := &ui{b: there}
	u.nav.workspace, u.nav.peek = "w", "far"
	st := model.State{Panes: []model.Pane{{ID: "p", WorkspaceID: "w", Cwd: dir}, {ID: "far", WorkspaceID: "x", Cwd: "/repo"}}}
	var ops op.Ops
	gtx := gl.Context{Ops: &ops}
	r := image.Rect(0, 0, 100, 100)
	if !openNow(t, u, gtx, &st, "far", "README.md", r) || !u.reader.On() || u.reader.Host != "box" {
		t.Errorf("remote pane: reader %v on %q, notice %q", u.reader.On(), u.reader.Host, u.notice)
	}
	if got := there.asked(); len(got) != 1 || got[0] != "far:/repo/README.md" {
		t.Errorf("box was asked for %q", got)
	}
	defer u.reader.Close()
	if !openNow(t, u, gtx, &st, "p", "README.md", r) || !u.reader.On() || u.reader.Host != "" || u.reader.Fetch != nil {
		t.Errorf("local pane: reader %v, notice %q", u.reader.On(), u.notice)
	}
}

// TestReaderHidesPanes: the pane under the reader is not seen, so its
// activity stays unseen and its bell rings, and the board, the monitor
// and the review view each close the reader rather than open under it.
func TestReaderHidesPanes(t *testing.T) {
	u, keys := keyWindow(t, conventional)
	u.winFocused = true
	md := filepath.Join(t.TempDir(), "a.md")
	if err := os.WriteFile(md, []byte("# A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lastSee := func() string {
		out := "none"
		for _, m := range u.b.(*FakeBackend).Sent() {
			if s, ok := m.(proto.SeePane); ok {
				out = s.Pane
			}
		}
		return out
	}
	keys(press("Q", 0))
	if got := lastSee(); got != u.nav.focused() {
		t.Fatalf("panes shown: last SeePane %q, focused %q", got, u.nav.focused())
	}
	open := func() {
		t.Helper()
		if err := u.reader.Open(md, ""); err != nil {
			t.Fatal(err)
		}
		u.readerWS = u.nav.workspace
	}
	open()
	defer u.reader.Close()
	keys(press("Q", 0))
	if got := lastSee(); got != "" {
		t.Errorf("reader shown: last SeePane %q, want none", got)
	}
	keys(press("M", key.ModCtrl|key.ModShift))
	if u.reader.On() || !u.boardOn {
		t.Errorf("board: reader %v, board %v", u.reader.On(), u.boardOn)
	}
	u.boardOn = false
	open()
	u.mon.on = false
	u.toggleMonitor()
	if u.reader.On() || !u.mon.on {
		t.Errorf("monitor: reader %v, monitor %v", u.reader.On(), u.mon.on)
	}
}
