package sidebar

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ico wraps entries, each a PNG or a bitmap of width w, in an ICO file.
func ico(entries [][]byte, widths []int) []byte {
	le := binary.LittleEndian
	b := make([]byte, 6+16*len(entries))
	le.PutUint16(b[2:], 1)
	le.PutUint16(b[4:], uint16(len(entries)))
	for i, e := range entries {
		h := b[6+16*i:]
		h[0] = byte(widths[i])
		le.PutUint32(h[8:], uint32(len(e)))
		le.PutUint32(h[12:], uint32(len(b)))
		b = append(b, e...)
	}
	return b
}

func pngOf(t *testing.T, w int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, w))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// bmp32 is a w-by-w 32-bit ICO bitmap of one BGRA color, its AND mask left out.
func bmp32(w int, c color.NRGBA) []byte {
	le := binary.LittleEndian
	b := make([]byte, 40, 40+w*w*4)
	le.PutUint32(b, 40)
	le.PutUint32(b[4:], uint32(w))
	le.PutUint32(b[8:], uint32(2*w))
	le.PutUint16(b[12:], 1)
	le.PutUint16(b[14:], 32)
	for range w * w {
		b = append(b, c.B, c.G, c.R, c.A)
	}
	return b
}

func TestFavicon(t *testing.T) {
	red, blue := color.NRGBA{R: 255, A: 255}, color.NRGBA{B: 255, A: 255}
	at := func(img image.Image) color.NRGBA { return color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA) }

	// The largest entry wins, a PNG or a bitmap.
	if img := decodeICO(ico([][]byte{pngOf(t, 16, red), pngOf(t, 32, blue)}, []int{16, 32})); img == nil || img.Bounds().Dx() != 32 || at(img) != blue {
		t.Fatalf("PNG entries: %v", img)
	}
	if img := decodeICO(ico([][]byte{bmp32(16, red)}, []int{16})); img == nil || img.Bounds().Dx() != 16 || at(img) != red {
		t.Fatalf("bitmap entry: %v", img)
	}
	if img := decodeICO(ico([][]byte{bmp32(16, color.NRGBA{G: 255})}, []int{16})); img == nil || at(img).A != 255 {
		t.Fatalf("a bitmap with no alpha draws whole: %v", img)
	}
	if decodeICO([]byte("not an icon")) != nil {
		t.Fatal("garbage decoded")
	}

	write := func(root, rel string, b []byte) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repo := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(repo)) // a .git above TMPDIR is no repo of the fixture's
	write(repo, "apps/web/public/favicon.ico", ico([][]byte{pngOf(t, 16, blue)}, []int{16}))
	if img := findFavicon(repo); img == nil || at(img) != blue {
		t.Fatalf("a monorepo app's favicon: %v", img)
	}
	write(repo, "public/favicon.png", pngOf(t, 16, red))
	if img := findFavicon(repo); img == nil || at(img) != red {
		t.Fatalf("the repo's own favicon comes first: %v", img)
	}

	// An SVG draws, the repo's own logo with its gradients and strokes
	// too, and comes before a bitmap in the same folder.
	svg := decodeSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#0000ff"/></svg>`))
	if svg == nil || at(svg) != blue {
		t.Fatalf("SVG: %v", svg)
	}
	logo, err := os.ReadFile("../../../packaging/pitwall.svg")
	if err != nil {
		t.Fatal(err)
	}
	if img := decodeSVG(logo); img == nil || color.NRGBAModel.Convert(img.At(svgPx/2, svgPx/2)).(color.NRGBA).A == 0 {
		t.Fatal("pitwall's logo did not draw")
	}
	// oksvg reads scale(s) as scale(s, 0); a one-factor scale must still draw.
	scaled := decodeSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><g transform="translate(0 0) scale(0.5)"><rect width="20" height="20" fill="#0000ff"/></g></svg>`))
	if scaled == nil || at(scaled) != blue {
		t.Fatalf("scale(0.5) drew nothing: %v", scaled)
	}
	// And a viewBox that does not start at 0,0 fills the square, unshifted.
	offset := decodeSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="40 40 10 10"><rect width="100" height="100" fill="#ff0000"/><rect x="40" y="40" width="10" height="10" fill="#0000ff"/></svg>`))
	if offset == nil {
		t.Fatal("an offset viewBox drew nothing")
	}
	if a, z := at(offset), color.NRGBAModel.Convert(offset.At(svgPx-1, svgPx-1)); a != blue || z != blue {
		t.Fatalf("an offset viewBox drew shifted: corners %v and %v, want blue", a, z)
	}
	if decodeSVG([]byte("<<<")) != nil {
		t.Fatal("a broken SVG decoded")
	}
	write(repo, "public/favicon.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><rect width="4" height="4" fill="#00ff00"/></svg>`))
	if img := findFavicon(repo); img == nil || at(img) != (color.NRGBA{G: 255, A: 255}) {
		t.Fatalf("public/favicon.svg should beat public/favicon.png: %v", img)
	}

	// .pitwall/icon.* is the user's pick and beats the rest.
	write(repo, ".pitwall/icon.png", pngOf(t, 16, color.NRGBA{R: 9, G: 9, B: 9, A: 255}))
	if img := findFavicon(repo); img == nil || at(img).R != 9 {
		t.Fatalf(".pitwall/icon.png should win: %v", img)
	}

	th := theme.Dark()
	v := &view{th: th, st: &model.State{Projects: []model.Project{{ID: "g", Name: "billing", Color: "violet"}}}}
	var s Sidebar
	if s.tabFavicon(v, model.Workspace{Path: repo}) != nil {
		t.Fatal("a folder with no .git got an icon")
	}
	write(repo, ".git/HEAD", []byte("ref: refs/heads/main\n"))
	if f := s.tabFavicon(v, model.Workspace{Path: filepath.Join(repo, "public")}); f == nil || f.src == nil {
		t.Fatal("a tab in a subfolder of the repo got no image")
	}

	// A repo with no icon gets its letter: its group's name and color, else
	// its main checkout's name and a color picked from it.
	bare := filepath.Join(t.TempDir(), "acme-api")
	write(bare, ".git/HEAD", []byte("ref: refs/heads/main\n"))
	if f := s.tabFavicon(v, model.Workspace{Path: bare, RepoRoot: bare, ProjectID: "g"}); f == nil || f.letter != "B" || f.col != th.ProjectColor("violet") {
		t.Fatalf("grouped tile: %+v", f)
	}
	wt := filepath.Join(bare, ".worktrees", "fix-it")
	write(wt, ".git", []byte("gitdir: ../../.git/worktrees/fix-it\n"))
	f := s.tabFavicon(v, model.Workspace{Path: wt, RepoRoot: wt, WorktreeRoot: bare})
	if f == nil || f.letter != "A" || f.col != letterFavicon(th, "acme-api", "").col {
		t.Fatalf("a worktree's tile is the repo's: %+v", f)
	}

	// A shell that moved into another repo shows that repo's icon.
	pane := model.Pane{ID: "p", WorkspaceID: "w", Cwd: repo}
	moved := model.Workspace{ID: "w", Path: bare, RepoRoot: bare, ProjectID: "g", ActiveTab: "t", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{Pane: "p"}}}}
	v.st.Panes = []model.Pane{pane}
	var fresh Sidebar // s saw repo before it had .git, and keeps that
	if f := fresh.tabFavicon(v, moved); f == nil || f.src == nil {
		t.Fatalf("a shell that cd'd into a repo with an icon: %+v", f)
	}
	if letterFavicon(th, "--", "") != nil {
		t.Fatal("a name with no letter got a tile")
	}
	if s.groupFavicon(v, model.Project{Root: repo, Kind: model.ProjectGit, Icon: "rocket"}) != nil {
		t.Fatal("a group's own icon lost to the favicon")
	}
}

// A window on another machine's daemon takes icons from the daemon, and
// shows letter tiles while it has no answer, or none ever comes.
func TestRemoteFavicon(t *testing.T) {
	th := theme.Dark()
	v := &view{th: th, st: &model.State{Projects: []model.Project{{ID: "g", Name: "billing", Color: "violet", Kind: model.ProjectGit, Root: "/host/billing"}}}}
	ws := model.Workspace{Path: "/host/billing/api", RepoRoot: "/host/billing", ProjectID: "g"}
	var asked []string
	s := Sidebar{RepoIcons: func(_, dir string) (proto.FaviconResult, bool) {
		asked = append(asked, dir)
		return proto.FaviconResult{}, false
	}}
	if f := s.tabFavicon(v, ws); f == nil || f.src != nil || f.letter != "B" {
		t.Fatalf("a tab with no answer from the daemon: %+v", f)
	}
	if f := s.groupFavicon(v, v.st.Projects[0]); f == nil || f.src != nil || f.letter != "B" {
		t.Fatalf("a group with no answer from the daemon: %+v", f)
	}
	if len(asked) == 0 || asked[0] != ws.Path {
		t.Fatalf("asked the daemon about %v, want the tab's folder first", asked)
	}

	red := color.NRGBA{R: 255, A: 255}
	s.RepoIcons = func(_, dir string) (proto.FaviconResult, bool) {
		return proto.FaviconResult{Dir: dir, Root: "/host/billing", Files: []proto.FaviconFile{
			{Name: "/host/billing/favicon.svg", Data: []byte("not an svg")},
			{Name: "/host/billing/favicon.png", Data: pngOf(t, 16, red)},
		}}, true
	}
	if f := s.tabFavicon(v, ws); f == nil || f.src == nil {
		t.Fatalf("the daemon's icon, after a file that does not decode: %+v", f)
	}
}

// In a window of several machines a row of another host takes its icon
// from that host's daemon, while this machine's rows read this disk.
func TestSharedRowFavicon(t *testing.T) {
	local := t.TempDir()
	if err := os.Mkdir(filepath.Join(local, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	red := color.NRGBA{R: 255, A: 255}
	if err := os.WriteFile(filepath.Join(local, "favicon.png"), pngOf(t, 16, red), 0o644); err != nil {
		t.Fatal(err)
	}
	of := func(id string) string {
		if id == "rw" {
			return "box"
		}
		return ""
	}
	// A session preview's sidebar has IconHostOf in place of HostOf.
	for _, preview := range []bool{false, true} {
		asked := map[string]string{}
		s := Sidebar{
			RepoIcons: func(host, dir string) (proto.FaviconResult, bool) {
				asked[dir] = host
				return proto.FaviconResult{Dir: dir, Root: "/srv/api", Files: []proto.FaviconFile{{Name: "/srv/api/favicon.png", Data: pngOf(t, 16, red)}}}, true
			},
		}
		if preview {
			s.IconHostOf = of
		} else {
			s.HostOf = of
		}
		v := &view{th: theme.Dark(), st: &model.State{}}
		if f := s.tabFavicon(v, model.Workspace{ID: "rw", Path: "/srv/api"}); f == nil || f.src == nil {
			t.Fatalf("preview %v, box's row: %+v", preview, f)
		}
		if f := s.tabFavicon(v, model.Workspace{ID: "lw", Path: local}); f == nil || f.src == nil {
			t.Fatalf("preview %v, this machine's row: %+v", preview, f)
		}
		if len(asked) != 1 || asked["/srv/api"] != "box" {
			t.Fatalf("preview %v: asked %v, want box about its repo alone", preview, asked)
		}
	}
}

// A plain group shows the icon of the one repo its tabs are in, a
// worktree counting as its main checkout; several repos, no tabs, or an
// icon the user picked keep the glyph. The picker offers the repo's icon
// as long as the group has a repo, and picking it, Icon "", brings it back.
func TestGroupRoot(t *testing.T) {
	s := Sidebar{RepoIcons: func(_, dir string) (proto.FaviconResult, bool) {
		return proto.FaviconResult{Dir: dir, Root: dir}, true
	}}
	g := model.Project{ID: "g", Name: "acme", Kind: model.ProjectGroup}
	group := func(paths ...string) *view {
		v := &view{th: theme.Dark(), st: &model.State{}, byProject: map[string][]model.Workspace{}}
		for i, p := range paths {
			v.byProject["g"] = append(v.byProject["g"], model.Workspace{ID: fmt.Sprint(i), Path: filepath.FromSlash(p)})
		}
		return v
	}
	cases := []struct {
		name string
		v    *view
		want string
	}{
		{"a repo and its worktree", group("/h/acme", "/h/acme/.worktrees/fix"), "/h/acme"},
		{"worktrees only", group("/h/acme/.worktrees/a", "/h/acme/.worktrees/b"), "/h/acme"},
		{"two repos", group("/h/acme", "/h/other"), ""},
		{"no tabs", group(), ""},
	}
	for _, c := range cases {
		if got := s.groupRoot(c.v, g); got != filepath.FromSlash(c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if f := s.groupFavicon(c.v, g); (f != nil) != (c.want != "") {
			t.Errorf("%s: header icon %+v", c.name, f)
		}
		if f := s.repoTile(c.v, g); (f != nil) != (c.want != "") {
			t.Errorf("%s: picker tile %+v", c.name, f)
		}
	}
	// A worktree pitwall made elsewhere counts as the repo it came from.
	v := group("/h/acme")
	v.byProject["g"] = append(v.byProject["g"], model.Workspace{ID: "w", Path: filepath.FromSlash("/h/wt"), RepoRoot: filepath.FromSlash("/h/wt"), WorktreeRoot: filepath.FromSlash("/h/acme")})
	if got := s.groupRoot(v, g); got != filepath.FromSlash("/h/acme") {
		t.Errorf("pitwall's worktree: %q", got)
	}
	// A picked glyph wins on the header, the picker still offers the
	// repo's tile, and Icon "" shows it again.
	g.Icon = "rocket"
	if f := s.groupFavicon(v, g); f != nil {
		t.Errorf("a picked icon lost to the repo's: %+v", f)
	}
	if f := s.repoTile(v, g); f == nil || f.letter != "A" {
		t.Errorf("the picker's repo tile with a glyph picked: %+v", f)
	}
	g.Icon = ""
	if f := s.groupFavicon(v, g); f == nil || f.letter != "A" {
		t.Errorf("back to the repo's icon: %+v", f)
	}
}

// TestFaviconSizeCache verifies drawing the same favicon at alternating sizes
// (e.g. Inbox 14dp row icon vs 11dp group tag) caches each size without thrashing.
func TestFaviconSizeCache(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(pngOf(t, 32, color.NRGBA{R: 40, G: 120, B: 220, A: 255})))
	if err != nil {
		t.Fatal(err)
	}
	f := &favicon{src: img}
	var ops op.Ops
	gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	f.draw(gtx, 14)
	f.draw(gtx, 11)
	op14, op11 := f.ops[14], f.ops[11]
	if len(f.ops) != 2 || op14.Size() != image.Pt(14, 14) || op11.Size() != image.Pt(11, 11) {
		t.Fatalf("ops after first pass: len=%d, sizes=%v %v", len(f.ops), op14.Size(), op11.Size())
	}
	ops.Reset()
	f.draw(gtx, 14)
	f.draw(gtx, 11)
	if f.ops[14] != op14 || f.ops[11] != op11 {
		t.Fatal("favicon rescaled/recreated ImageOp instead of reusing cached size entry")
	}
}

func TestDrawRepoIcon(t *testing.T) {
	th := theme.Dark()
	red := color.NRGBA{R: 255, A: 255}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#00ff00"/></svg>`)
	icoBytes := ico([][]byte{bmp32(32, color.NRGBA{B: 255, A: 255})}, []int{32})
	png256 := pngOf(t, 256, red)

	ready := false
	files := map[string][]proto.FaviconFile{
		"png": {{Name: "icon", Data: png256}},
		"svg": {{Name: "icon.svg", Data: svg}},
		"ico": {{Name: "icon", Data: icoBytes}},
	}
	s := Sidebar{
		RepoIcons: func(_, dir string) (proto.FaviconResult, bool) {
			if !ready {
				return proto.FaviconResult{Dir: dir, Root: dir}, false
			}
			return proto.FaviconResult{Dir: dir, Root: dir, Files: files[dir]}, true
		},
	}

	var ops op.Ops
	gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}

	// Before RepoIcons is ready, DrawRepoIcon falls back to the letter tile and does not cache a miss.
	if d := s.DrawRepoIcon(gtx, th, "w1", "svg", "pitwall", "", 32); d.Size != image.Pt(32, 32) {
		t.Fatalf("loading fallback size = %v, want 32x32", d.Size)
	}
	if _, cached := s.favicons["\x00svg"]; cached {
		t.Fatal("unready icon lookup was cached")
	}

	ready = true
	for _, dir := range []string{"png", "svg", "ico"} {
		ops.Reset()
		if d := s.DrawRepoIcon(gtx, th, "w1", dir, "pitwall", "", 32); d.Size != image.Pt(32, 32) {
			t.Fatalf("%s size = %v, want 32x32", dir, d.Size)
		}
		f := s.favicons["\x00"+dir]
		if f == nil || f.src == nil {
			t.Fatalf("%s did not decode via shared path", dir)
		}
		if got := f.ops[32].Size(); got != image.Pt(32, 32) {
			t.Fatalf("%s scaled ImageOp size = %v, want 32x32", dir, got)
		}
	}

	// Zero size or unrenderable empty name with no repo returns zero dimensions.
	if d := s.DrawRepoIcon(gtx, th, "w1", "", "--", "", 32); d.Size != (image.Point{}) {
		t.Fatalf("no-letter fallback size = %v, want zero", d.Size)
	}
	if d := s.DrawRepoIcon(gtx, th, "w1", "png", "pitwall", "", 0); d.Size != (image.Point{}) {
		t.Fatalf("zero size = %v, want zero", d.Size)
	}
}
