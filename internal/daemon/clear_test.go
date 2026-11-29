package daemon

import (
	"io"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/vt"
)

func TestClearPane(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	var ep *emuPane
	sock, stop := runWith(t, f, func(o *Options) {
		o.StartPane = func(c pane.Config) (Pane, error) {
			ep = &emuPane{e: vt.New(20, 4, io.Discard), dirty: make(chan struct{}, 1), done: make(chan struct{})}
			return ep, nil
		}
	})
	defer stop()

	gui := dial(t, sock, "gui")
	id := gui.waitState("pane", func(s model.State) bool { return len(s.Panes) == 1 }).Panes[0].ID

	ep.Write2("l1\r\nl2\r\nl3\r\nl4\r\nl5\r\n$ prompt")
	gui.waitFor("scrollback", func(m any) bool {
		fr, ok := m.(proto.Frame)
		return ok && fr.Pane == id && fr.ScrollMax == 2
	})
	gui.send(proto.Scroll{Pane: id, Lines: 2})
	gui.waitFor("scrolled", func(m any) bool {
		fr, ok := m.(proto.Frame)
		return ok && fr.Pane == id && fr.ScrollOffset == 2
	})

	gui.send(proto.ClearPane{Pane: id})
	fr := gui.waitFor("cleared frame", func(m any) bool {
		fr, ok := m.(proto.Frame)
		return ok && fr.Pane == id && fr.ScrollMax == 0 && fr.ScrollOffset == 0
	}).(proto.Frame)
	var row0 strings.Builder
	for x := range fr.Grid.Cols {
		row0.WriteString(fr.Grid.At(x, 0).Content)
	}
	if got := strings.TrimRight(row0.String(), " "); got != "$ prompt" {
		t.Fatalf("row 0 = %q, want %q", got, "$ prompt")
	}
	if fr.Grid.Cursor.X != 8 || fr.Grid.Cursor.Y != 0 {
		t.Fatalf("cursor = %+v, want (8, 0)", fr.Grid.Cursor)
	}

	// Alternate screen ignores ClearPane.
	ep.Write2("\r\nh1\r\nh2\r\nh3\r\nh4\r\n$ vim\x1b[?1049hvim screen")
	gui.waitFor("alt screen", func(m any) bool {
		fr, ok := m.(proto.Frame)
		return ok && fr.Pane == id && fr.Grid.AltScreen
	})
	if e := gui.request(proto.ClearPane{Pane: id}); e != "" {
		t.Fatalf("ClearPane on alt screen returned error %q", e)
	}
	if g := ep.Snapshot(); !g.AltScreen || g.At(0, 0).Content != "v" {
		t.Fatalf("alt screen changed: %+v", g.AltScreen)
	}
	if e := gui.request(proto.ClearPane{Pane: "missing"}); e == "" {
		t.Fatal("expected error for missing pane")
	}
}
