package mobile

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// TestRepoIcon gives the sidebar a repo's icon once its machine sends it,
// and the letter tile, a root with no files, for a repo without one or a
// machine that serves none.
func TestRepoIcon(t *testing.T) {
	pngBytes := append([]byte("\x89PNG\r\n\x1a\n"), "pixels"...)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "not paired", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/icon/abc" {
			http.NotFound(w, r) // a daemon too old to serve icons says this to every hash
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngBytes)
	}))
	defer ts.Close()
	a := &App{w: new(app.Window), ui: make(chan func(), 16)}
	a.fleet = phone.NewFleet([]phone.Machine{{ID: "m1", Name: "box", Creds: phone.Creds{Server: ts.URL + "/", Token: "tok"}}})
	settle := func(dir string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			a.drain()
			if _, ok := a.repoIcon("box", dir); ok {
				return
			}
		}
		t.Fatalf("%s: no answer", dir)
	}

	icon := phone.IconDir("m1", "abc", "api")
	if _, ok := a.repoIcon("box", icon); ok {
		t.Fatal("an icon not fetched yet reads as done")
	}
	settle(icon)
	if r, _ := a.repoIcon("box", icon); r.Root != icon || len(r.Files) != 1 || string(r.Files[0].Data) != string(pngBytes) {
		t.Fatalf("fetched icon: %+v", r)
	}
	for _, dir := range []string{phone.IconDir("m1", remote.NoIcon, "api"), phone.IconDir("m1", "gone", "api")} {
		settle(dir)
		if r, _ := a.repoIcon("box", dir); r.Root != dir || len(r.Files) != 0 {
			t.Errorf("%s: %+v, want the root alone, for the letter tile", dir, r)
		}
	}
	if r, ok := a.repoIcon("box", ""); !ok || r.Root != "" {
		t.Errorf("no folder: %+v %v, want no repo", r, ok)
	}
}

// twoTonePNG encodes a size-by-size PNG whose top half is top and bottom half is bottom.
func twoTonePNG(t *testing.T, size int, top, bottom color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		c := top
		if y >= size/2 {
			c = bottom
		}
		for x := range size {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// solidICO encodes a 32-bit BMP ICO of one solid color.
func solidICO(w int, c color.NRGBA) []byte {
	le := binary.LittleEndian
	bmp := make([]byte, 40, 40+w*w*4)
	le.PutUint32(bmp[0:], 40)
	le.PutUint32(bmp[4:], uint32(w))
	le.PutUint32(bmp[8:], uint32(2*w))
	le.PutUint16(bmp[12:], 1)
	le.PutUint16(bmp[14:], 32)
	for range w * w {
		bmp = append(bmp, c.B, c.G, c.R, c.A)
	}
	out := make([]byte, 6+16)
	le.PutUint16(out[2:], 1)
	le.PutUint16(out[4:], 1)
	out[6] = byte(w)
	le.PutUint32(out[6+8:], uint32(len(bmp)))
	le.PutUint32(out[6+12:], uint32(len(out)))
	return append(out, bmp...)
}

func makeFixtureRepo(t *testing.T, root, name, iconRel string, iconBytes []byte) string {
	t.Helper()
	repo := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if iconRel != "" {
		p := filepath.Join(repo, iconRel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, iconBytes, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

// TestRepoTileFormatsScalingAndRemoteHosts proves that 256px PNGs, SVGs, and
// ICOs from fixture repos across multiple hosts reach the phone over
// App.repoIcon, scale cleanly into both Tabs rows (tabRepoTile) and Agents
// cards (triageCard, inboxCard), and never cache a transient failure forever.
func TestRepoTileFormatsScalingAndRemoteHosts(t *testing.T) {
	red := color.NRGBA{R: 235, G: 30, B: 30, A: 255}
	blue := color.NRGBA{R: 30, G: 90, B: 235, A: 255}
	green := color.NRGBA{R: 25, G: 210, B: 65, A: 255}
	amber := color.NRGBA{R: 240, G: 190, B: 20, A: 255}

	root := t.TempDir()
	pngRepo := makeFixtureRepo(t, root, "png256", "public/favicon.png", twoTonePNG(t, 256, red, blue))
	svgRepo := makeFixtureRepo(t, root, "svgapp", "public/favicon.svg",
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="16" height="16" fill="#19d241"/></svg>`))
	icoRepo := makeFixtureRepo(t, root, "icoapp", "favicon.ico", solidICO(32, amber))

	host1Icons := &remote.Icons{}
	host2Icons := &remote.Icons{}
	pngHash := host1Icons.Of(pngRepo)
	svgHash := host1Icons.Of(svgRepo)
	icoHash := host2Icons.Of(icoRepo)
	for name, h := range map[string]string{"png": pngHash, "svg": svgHash, "ico": icoHash} {
		if h == "" || h == remote.NoIcon {
			t.Fatalf("%s fixture produced hash %q", name, h)
		}
	}

	var failBoxOnce atomic.Bool
	failBoxOnce.Store(true)

	newIconServer := func(files map[string]struct {
		ctype string
		data  []byte
	}, failOnce *atomic.Bool) *httptest.Server {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if failOnce != nil && failOnce.Swap(false) {
				http.Error(w, "transient", http.StatusServiceUnavailable)
				return
			}
			hash := r.PathValue("hash")
			if hash == "" {
				hash = filepath.Base(r.URL.Path)
			}
			entry, ok := files[hash]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", entry.ctype)
			w.Write(entry.data)
		}))
		t.Cleanup(ts.Close)
		return ts
	}

	pngBytes, _ := os.ReadFile(filepath.Join(pngRepo, "public/favicon.png"))
	svgBytes, _ := os.ReadFile(filepath.Join(svgRepo, "public/favicon.svg"))
	icoBytes, _ := os.ReadFile(filepath.Join(icoRepo, "favicon.ico"))

	ts1 := newIconServer(map[string]struct {
		ctype string
		data  []byte
	}{
		pngHash: {"image/png", pngBytes},
		svgHash: {"image/svg+xml", svgBytes},
	}, nil)
	ts2 := newIconServer(map[string]struct {
		ctype string
		data  []byte
	}{
		icoHash: {"image/x-icon", icoBytes},
	}, &failBoxOnce)

	ms := []phone.Machine{
		{ID: "m1", Name: "desktop", Creds: phone.Creds{Server: ts1.URL + "/", Token: "tok"}},
		{ID: "m2", Name: "box", Creds: phone.Creds{Server: ts2.URL + "/", Token: "tok"}},
	}
	a := &App{
		w:     new(app.Window),
		th:    Theme(),
		ui:    make(chan func(), 32),
		fleet: phone.NewFleet(ms),
		links: map[string]*link{"m1": {m: ms[0], online: true}, "m2": {m: ms[1], online: true}},
	}
	a.sb.RepoIcons = a.repoIcon

	tPNG := remote.Tab{ID: "w1", Repo: "png256", Icon: pngHash, Item: remote.Item{Pane: "p1", Tab: "big-png", Session: "main", Agent: "claude", State: "working"}}
	tSVG := remote.Tab{ID: "w2", Repo: "svgapp", Icon: svgHash, Item: remote.Item{Pane: "p2", Tab: "svg-app", Session: "main", Agent: "claude", State: "working"}}
	tICO := remote.Tab{ID: "w3", Repo: "icoapp", Icon: icoHash, Item: remote.Item{Pane: "p3", Tab: "ico-app", Session: "main", Agent: "codex", State: "pending-approval", Answer: true, At: 5},
		Inbox: []model.InboxItem{{Kind: model.InboxApproval, WorkspaceID: "w3", PaneID: "p3", At: 5, Tab: "ico-app", Text: "wants to run go test ./..."}}}
	a.fleet.Set("m1", []remote.Tab{tPNG, tSVG})
	a.fleet.Set("m2", []remote.Tab{tICO})
	a.refresh()

	render := func(w, h int, draw func(gtx C)) *image.RGBA {
		t.Helper()
		win, err := headless.NewWindow(w, h)
		if err != nil {
			t.Skip(err)
		}
		defer win.Release()
		var ops op.Ops
		gtx := layout.Context{
			Ops:         &ops,
			Metric:      unit.Metric{PxPerDp: 2, PxPerSp: 2},
			Constraints: layout.Exact(image.Pt(w, h)),
		}
		draw(gtx)
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		if err := win.Screenshot(img); err != nil {
			t.Fatal(err)
		}
		return img
	}

	settle := func(dir string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			a.drain()
			if _, ok := a.repoIcon("", dir); ok {
				return
			}
		}
		t.Fatalf("timed out waiting for icon %s", dir)
	}

	// First fetch on box fails transiently with 503; draw must fall back without
	// caching the failure permanently.
	icoDir := phone.IconDir("m2", icoHash, "icoapp")
	render(64, 64, func(gtx C) { a.drawAgentRepoIcon(gtx, "m2", tICO, 64) })
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		a.drain()
		if f := a.icons["m2\x00"+icoHash]; f != nil && !f.busy && !f.retry.IsZero() {
			break
		}
	}
	// Expire retry window and retry: now box serves the ICO.
	a.icons["m2\x00"+icoHash].retry = time.Time{}
	settle(icoDir)
	settle(phone.IconDir("m1", pngHash, "png256"))
	settle(phone.IconDir("m1", svgHash, "svgapp"))

	closeColor := func(got color.RGBA, want color.NRGBA) bool {
		diff := func(a, b uint8) int {
			if a > b {
				return int(a - b)
			}
			return int(b - a)
		}
		return diff(got.R, want.R) <= 25 && diff(got.G, want.G) <= 25 && diff(got.B, want.B) <= 25
	}

	// 1. 256px two-tone PNG draws scaled into the 32dp (64px) Tabs tile:
	// top-left is red AND bottom-left is blue (unscaled crop would be all red).
	wsByID := map[string]model.Workspace{}
	for _, w := range a.st.Workspaces {
		wsByID[w.ID] = w
	}
	pngImg := render(64, 64, func(gtx C) {
		a.tabRepoTile(gtx, ms[0], wsByID[phone.NS("m1", "w1")], tPNG)
	})
	if topPx := pngImg.RGBAAt(16, 16); !closeColor(topPx, red) {
		t.Fatalf("256px PNG top half pixel = %v, want ~%v", topPx, red)
	}
	if botPx := pngImg.RGBAAt(16, 48); !closeColor(botPx, blue) {
		t.Fatalf("256px PNG bottom half pixel = %v, want ~%v (not scaled into tile)", botPx, blue)
	}

	// 2. SVG icon draws into the Tabs tile.
	svgImg := render(64, 64, func(gtx C) {
		a.tabRepoTile(gtx, ms[0], wsByID[phone.NS("m1", "w2")], tSVG)
	})
	if px := svgImg.RGBAAt(24, 24); !closeColor(px, green) {
		t.Fatalf("SVG tile pixel = %v, want ~%v", px, green)
	}

	// 3. ICO icon from another host (m2/box) draws into the Tabs tile.
	icoImg := render(64, 64, func(gtx C) {
		a.tabRepoTile(gtx, ms[1], wsByID[phone.NS("m2", "w3")], tICO)
	})
	if px := icoImg.RGBAAt(24, 24); !closeColor(px, amber) {
		t.Fatalf("remote ICO tile pixel = %v, want ~%v", px, amber)
	}

	// 4. Agents cards (triageCard and dock.go inboxCard) render the project icon next to the agent name.
	hasColor := func(img *image.RGBA, want color.NRGBA) bool {
		b := img.Bounds()
		hits := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if closeColor(img.RGBAAt(x, y), want) {
					hits++
				}
			}
		}
		return hits >= 100
	}
	dockImg := render(640, 260, func(gtx C) {
		a.inboxCard(gtx, dockRow{m: ms[1], t: tICO, it: tICO.Inbox[0]})
	})
	if !hasColor(dockImg, amber) {
		t.Fatal("dock.go inboxCard did not render the remote host ICO project icon")
	}
	triageImg := render(640, 260, func(gtx C) {
		a.triageCard(gtx, triageItem{Machine: ms[1], Tab: tICO, Group: needsYou})
	})
	if !hasColor(triageImg, amber) {
		t.Fatal("triageCard did not render the remote host ICO project icon")
	}
}
