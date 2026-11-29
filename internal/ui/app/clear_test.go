package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func TestClearPaneActionAndPalette(t *testing.T) {
	b := NewFakeBackend()
	st := b.State()
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[keys]\nclear_pane = \"Ctrl+Alt+K\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, probs := config.LoadFile(cfgPath)
	if len(probs) != 0 {
		t.Fatalf("config problems: %+v", probs)
	}
	n := nav{keys: cfg.Keys}
	n.sync(&st)

	if got := n.key(&st, press("K", key.ModCtrl|key.ModAlt)); got != (proto.ClearPane{Pane: "a"}) {
		t.Fatalf("bound key = %#v, want ClearPane{a}", got)
	}

	u := &ui{b: b, nav: nav{keys: conventional}}
	u.nav.sync(&st)
	rows := paletteRows(conventional, "clear pane", nil)
	if len(rows) == 0 || rows[0].action.Name != "clear_pane" || rows[0].action.Title() != "Clear pane" {
		t.Fatalf("palette rows = %+v, want clear_pane first", rows)
	}
	u.runEntry(&st, rows[0])
	if !slices.Contains(b.Sent(), any(proto.ClearPane{Pane: "a"})) {
		t.Fatalf("palette run did not send ClearPane{a}: %+v", b.Sent())
	}
}
