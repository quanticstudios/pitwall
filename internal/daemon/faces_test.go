package daemon

import (
	"bytes"
	"context"
	"image"
	"image/color"
	imgpng "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/roster"
)

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 130, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := imgpng.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDaemonFacesAndConfinedAvatar(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()

	portrait := testPNGBytes(t)
	if err := os.WriteFile(filepath.Join(dir, "designer.png"), portrait, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "designer.md"), []byte("---\nname: designer\n---\nDesign.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Secret file outside the agent folder must never be served even via symlink.
	secretPath := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(secretPath, portrait, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "qa.md"), []byte("---\nname: qa\n---\nCheck.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPath, filepath.Join(dir, "qa.png")); err != nil {
		t.Fatal(err)
	}

	agents, _ := roster.Load(dir)
	var d Daemon
	d.ingestRoster("", agents)

	st := model.State{
		Workspaces: []model.Workspace{
			{ID: "w1", Lane: model.Lane{Agent: "designer"}},
			{ID: "w2", Lane: model.Lane{Agent: "qa"}},
			{ID: "w3"}, // unnamed worker
		},
	}
	d.fillFaces(&st)

	// Designer gets built-in color/glyph filled back in plus portrait content hash (never a path).
	df := st.Workspaces[0].Lane.Face
	if df == nil || df.Name != "designer" || df.Color != "#CF8A28" || df.Glyph != "pen" {
		t.Fatalf("designer face = %+v", df)
	}
	if len(df.Avatar) != 24 || strings.Contains(df.Avatar, "/") || strings.Contains(df.Avatar, "\\") {
		t.Fatalf("designer avatar = %q, want 24-hex content hash with no path", df.Avatar)
	}

	// proto.AgentAvatar serves the portrait bytes by content hash.
	res := d.agentAvatar(proto.AgentAvatar{Hash: df.Avatar})
	if res.Hash != df.Avatar || res.Name != "designer.png" || !bytes.Equal(res.Data, portrait) {
		t.Fatalf("agentAvatar = (%q, %q, %d bytes), want portrait", res.Hash, res.Name, len(res.Data))
	}

	// Unknown hash returns empty data.
	if miss := d.agentAvatar(proto.AgentAvatar{Hash: "000000000000000000000000"}); len(miss.Data) != 0 {
		t.Fatalf("unknown hash returned %d bytes", len(miss.Data))
	}

	// QA's symlink outside the agent folder was refused -> empty Avatar, keeps glyph fallback.
	qf := st.Workspaces[1].Lane.Face
	if qf == nil || qf.Avatar != "" || qf.Glyph != "check" {
		t.Fatalf("qa face = %+v, want empty avatar and glyph check", qf)
	}

	// Unnamed worker has nil Face.
	if st.Workspaces[2].Lane.Face != nil {
		t.Fatalf("unnamed worker got face %+v", st.Workspaces[2].Lane.Face)
	}

	// fillFaces and refreshDueFaces must never touch o.Fleet settings hooks.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	d.o.Fleet = func() config.Settings {
		t.Fatal("face refresh must not call o.Fleet")
		return config.Settings{}
	}
	d.st = st
	d.fillFaces(&st)
	d.refreshDueFaces(context.Background())
}
