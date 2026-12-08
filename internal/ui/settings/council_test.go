package settings

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The seats list adds, reorders and removes presets as [council] seats,
// and the chair falls back to the first seat when it is cleared.
func TestCouncilSettingsSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(fleetPresets), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Page{}
	p.s.Path = path
	loadFleetPage(t, p, path)
	for _, want := range [][]string{{"Quick", "Deep"}, {"Quick", "Deep", "Standard"}, moved([]string{"Quick", "Deep", "Standard"}, 2, -1), nil} {
		p.saveSeats(want)
		if p.err != "" {
			t.Fatal(p.err)
		}
		loadFleetPage(t, p, path)
		if len(p.probs) != 0 {
			t.Fatalf("seats %v: problems %v", want, p.probs)
		}
		if got := p.s.Council.Seats; !slices.Equal(got, want) {
			t.Fatalf("seats %v, want %v", got, want)
		}
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "seats") {
		t.Errorf("no seats keeps the key:\n%s", b)
	}
	p.saveSeats([]string{"Quick", "Deep", "Standard", "Quick", "Deep", "Standard"})
	if p.err == "" {
		t.Error("a sixth seat saved")
	}
	p.err = ""
	p.saveSeats([]string{"Quick", "Deep"})
	p.saveValue("council", "chair", `"Deep"`)
	loadFleetPage(t, p, path)
	if p.s.Council.Chair != "Deep" {
		t.Fatalf("chair %q", p.s.Council.Chair)
	}
	p.save("council", "chair", nil)
	loadFleetPage(t, p, path)
	if p.s.Council.Chair != "Quick" {
		t.Fatalf("a cleared chair is %q, want the first seat", p.s.Council.Chair)
	}
}

// TestCouncilSettingsShots renders Settings, Council in dark and light to
// $PITWALL_RENDER_DIR.
func TestCouncilSettingsShots(t *testing.T) {
	dir := os.Getenv("PITWALL_RENDER_DIR")
	if dir == "" {
		t.Skip("PITWALL_RENDER_DIR is not set")
	}
	for _, name := range []string{"dark", "light"} {
		path := filepath.Join(t.TempDir(), "config.toml")
		cfg := "[theme]\nname = \"aide-" + name + "\"\n\n" + fleetPresets + "\n[council]\nseats = [\"Deep\", \"Quick\", \"Standard\"]\nrounds = 2\n"
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		var p Page
		p.Show(path)
		loadFleetPage(t, &p, path)
		p.cat = catCouncil
		th, err := theme.New(p.s.Theme, p.s.Font)
		if err != nil {
			t.Fatal(err)
		}
		p.th = th
		sz := image.Pt(2200, 1500)
		w, err := headless.NewWindow(sz.X, sz.Y)
		if err != nil {
			t.Skip("no headless GPU:", err)
		}
		var ops op.Ops
		for range 2 {
			ops.Reset()
			gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2}, Constraints: gl.Exact(sz), Now: time.Now()}
			p.Layout(gtx, th, p.s, p.probs)
			if err := w.Frame(&ops); err != nil {
				t.Fatal(err)
			}
		}
		img := image.NewRGBA(image.Rectangle{Max: sz})
		if err := w.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		w.Release()
		f, err := os.Create(filepath.Join(dir, "settings-council-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
}
