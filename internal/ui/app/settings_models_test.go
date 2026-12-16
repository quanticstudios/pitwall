package app

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/ui/settings"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestOpenSettingsWiresModelsViewAndOnEdit(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	cfgPath := filepath.Join(cfgDir, "pitwall", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("# user comment\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := config.LoadFile(cfgPath)
	s.Path = cfgPath

	u := &ui{
		cfg: s,
		th:  theme.Dark(),
	}
	t.Cleanup(u.cfgWrite.flush)
	u.openSettings()

	mv := u.settings.Models
	if mv == nil {
		t.Fatal("openSettings did not populate settings.Models")
	}
	if mv.Recast == nil || mv.OnEdit == nil {
		t.Fatalf("settings.Models hooks missing: Recast=%v OnEdit=%v", mv.Recast != nil, mv.OnEdit != nil)
	}
	// why: engineer and frontend prefer astra, so qa is the role a score edit can still recast.
	if got := mv.Cast["qa"].Model; got != "sol" {
		t.Fatalf("initial qa cast = %q, want sol", got)
	}

	edits := mv.SetScore("sol", settings.AxisCost, 5)
	if len(edits) == 0 {
		t.Fatal("SetScore emitted no edits")
	}
	mv.OnEdit(edits)
	u.cfgWrite.flush()

	var r input.Router
	var ops op.Ops
	u.settings.Layout(gl.Context{
		Ops:         &ops,
		Source:      r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(image.Pt(1000, 800)),
		Now:         time.Now(),
	}, u.th, u.cfg, u.probs)

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# user comment") || !strings.Contains(string(raw), "[models.sol]\ncost = 5\n") {
		t.Fatalf("config.toml after OnEdit:\n%s", raw)
	}
	if u.cfg.Models.Overrides["sol"][roster.AxisCost] != 5 {
		t.Fatalf("u.cfg not reloaded after OnEdit: overrides=%v", u.cfg.Models.Overrides)
	}
	if got := mv.Cast["qa"].Model; got == "sol" {
		t.Fatalf("qa cast after sol cost=5 = %q, want another model", got)
	}
}
