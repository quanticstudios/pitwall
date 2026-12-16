package daemon

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	imgpng "image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/imgdecode"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.SetNRGBA(0, 0, color.NRGBA{R: 220, G: 80, B: 40, A: 255})
	var buf bytes.Buffer
	if err := imgpng.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 40, G: 180, B: 90, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWorkspaceImageConfinement(t *testing.T) {
	wsDir := t.TempDir()
	outsideDir := t.TempDir()
	pngBytes := encodeTestPNG(t, 16, 12)

	if err := os.MkdirAll(filepath.Join(wsDir, "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	outsidePNG := filepath.Join(outsideDir, "secret.png")
	if err := os.WriteFile(outsidePNG, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "notes.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "design", "spec.md"), []byte("# spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsidePNG, filepath.Join(wsDir, "design", "escape.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wsDir, "notes.txt"), filepath.Join(wsDir, "design", "alias.png")); err != nil {
		t.Fatal(err)
	}
	hugePath := filepath.Join(wsDir, "design", "huge.png")
	if err := os.WriteFile(hugePath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(hugePath, imgdecode.MaxImageBytes+1); err != nil {
		t.Fatal(err)
	}

	var d Daemon
	d.st.Workspaces = []model.Workspace{{ID: "w1", Path: wsDir}}

	cases := []struct {
		name string
		req  proto.WorkspaceImage
	}{
		{"parent traversal", proto.WorkspaceImage{Workspace: "w1", Path: "../secret.png"}},
		{"nested traversal", proto.WorkspaceImage{Workspace: "w1", Path: "design/../../secret.png"}},
		{"absolute outside", proto.WorkspaceImage{Workspace: "w1", Path: outsidePNG}},
		{"symlink outside", proto.WorkspaceImage{Workspace: "w1", Path: "design/escape.png"}},
		{"symlink to non-image", proto.WorkspaceImage{Workspace: "w1", Path: "design/alias.png"}},
		{"non-image txt", proto.WorkspaceImage{Workspace: "w1", Path: "notes.txt"}},
		{"non-image md", proto.WorkspaceImage{Workspace: "w1", Path: "design/spec.md"}},
		{"directory", proto.WorkspaceImage{Workspace: "w1", Path: "design"}},
		{"url scheme", proto.WorkspaceImage{Workspace: "w1", Path: "https://example.com/a.png"}},
		{"oversized file", proto.WorkspaceImage{Workspace: "w1", Path: "design/huge.png"}},
		{"missing file", proto.WorkspaceImage{Workspace: "w1", Path: "design/missing.png"}},
		{"unknown workspace", proto.WorkspaceImage{Workspace: "nope", Path: "design/card.png"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := d.workspaceImage(tc.req)
			if res.Err == "" {
				t.Fatalf("expected error, got %d bytes", len(res.Data))
			}
			if len(res.Data) != 0 {
				t.Fatalf("expected empty Data on error %q, got %d bytes", res.Err, len(res.Data))
			}
			if res.Workspace != tc.req.Workspace || res.Path != tc.req.Path || res.MaxWidth != tc.req.MaxWidth {
				t.Fatalf("reply key mismatch: got %+v, want %+v", res, tc.req)
			}
		})
	}
}

func TestWorkspaceImageHappyPathAndDownscale(t *testing.T) {
	wsDir := t.TempDir()
	designDir := filepath.Join(wsDir, "design")
	if err := os.MkdirAll(designDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(designDir, "small.png"), encodeTestPNG(t, 16, 12), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(designDir, "wide.png"), encodeTestPNG(t, 2400, 1200), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(designDir, "photo.jpg"), encodeTestJPEG(t, 800, 400), 0o644); err != nil {
		t.Fatal(err)
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 100"><rect width="200" height="100" fill="#2266cc"/></svg>`
	if err := os.WriteFile(filepath.Join(designDir, "icon.svg"), []byte(svg), 0o644); err != nil {
		t.Fatal(err)
	}

	f := &fakes{statsCalls: map[string]int{}}
	d, sock, stop := runDaemon(t, f, func(*Options) {})
	defer stop()

	d.mu.Lock()
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "w-img", Path: wsDir})
	d.mu.Unlock()

	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	waitResult := func(req proto.WorkspaceImage) proto.WorkspaceImageResult {
		t.Helper()
		c.send(req)
		deadline := time.After(5 * time.Second)
		for {
			select {
			case m, ok := <-c.in:
				if !ok {
					t.Fatal("connection closed waiting for WorkspaceImageResult")
				}
				if r, ok := m.(proto.WorkspaceImageResult); ok {
					return r
				}
			case <-deadline:
				t.Fatalf("timed out waiting for WorkspaceImageResult for %+v", req)
			}
		}
	}

	decode := func(r proto.WorkspaceImageResult) image.Point {
		t.Helper()
		if r.Err != "" {
			t.Fatalf("unexpected error for %q: %s", r.Path, r.Err)
		}
		img, fmtName, err := image.Decode(bytes.NewReader(r.Data))
		if err != nil {
			t.Fatalf("decode reply for %q: %v", r.Path, err)
		}
		if fmtName != "png" {
			t.Fatalf("reply format for %q = %q, want png", r.Path, fmtName)
		}
		return img.Bounds().Size()
	}

	if sz := decode(waitResult(proto.WorkspaceImage{Workspace: "w-img", Path: "design/small.png"})); sz != image.Pt(16, 12) {
		t.Fatalf("small.png size = %v, want 16x12", sz)
	}
	if sz := decode(waitResult(proto.WorkspaceImage{Workspace: "w-img", Path: "design/wide.png"})); sz != image.Pt(1280, 640) {
		t.Fatalf("wide.png default size = %v, want 1280x640", sz)
	}
	if sz := decode(waitResult(proto.WorkspaceImage{Workspace: "w-img", Path: "design/wide.png", MaxWidth: 480})); sz != image.Pt(480, 240) {
		t.Fatalf("wide.png thumb size = %v, want 480x240", sz)
	}
	if sz := decode(waitResult(proto.WorkspaceImage{Workspace: "w-img", Path: "design/photo.jpg", MaxWidth: 400})); sz != image.Pt(400, 200) {
		t.Fatalf("photo.jpg size = %v, want 400x200", sz)
	}
	if sz := decode(waitResult(proto.WorkspaceImage{Workspace: "w-img", Path: "design/icon.svg", MaxWidth: 100})); sz != image.Pt(100, 50) {
		t.Fatalf("icon.svg size = %v, want 100x50", sz)
	}
	// Absolute path inside the workspace is accepted too.
	if sz := decode(waitResult(proto.WorkspaceImage{Workspace: "w-img", Path: filepath.Join(designDir, "small.png")})); sz != image.Pt(16, 12) {
		t.Fatalf("abs inside workspace size = %v, want 16x12", sz)
	}
	// Unsafe SVG (<use>) is refused with a text error.
	badSVG := `<svg xmlns="http://www.w3.org/2000/svg"><use href="#a"/></svg>`
	if err := os.WriteFile(filepath.Join(designDir, "bad.svg"), []byte(badSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := waitResult(proto.WorkspaceImage{Workspace: "w-img", Path: "design/bad.svg"}); r.Err == "" || !strings.Contains(r.Err, "SVG") {
		t.Fatalf("unsafe SVG got %+v, want SVG error", r)
	}
}

func TestWorkspaceImageConcurrencyAndQueueFull(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	d, sock, stop := runDaemon(t, f, func(*Options) {})
	defer stop()

	const accepted = maxImageDecodes + maxImageQueue // 2 running + 32 waiting = 34
	const total = accepted + 1                       // 35th is rejected
	started := make(chan string, accepted)
	release := make(chan struct{})
	var active, peak atomic.Int32
	d.imgQueue.run = func(req proto.WorkspaceImage) proto.WorkspaceImageResult {
		cur := active.Add(1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		started <- req.Path
		<-release
		active.Add(-1)
		return proto.WorkspaceImageResult{Workspace: req.Workspace, Path: req.Path, MaxWidth: req.MaxWidth, Data: []byte("ok")}
	}

	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
	// Send 35 requests: 2 run concurrently, 32 wait in queue, 35th fails immediately with queue full.
	paths := make([]string, total)
	for i := range total {
		paths[i] = fmt.Sprintf("img-%02d.png", i+1)
		c.send(proto.WorkspaceImage{Workspace: "w1", Path: paths[i]})
	}

	// Wait for the 2 concurrent workers to start.
	for range maxImageDecodes {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for decode workers to start")
		}
	}

	// The 35th request should fail immediately while workers are still blocked.
	rejectedPath := paths[total-1]
	got := map[string]proto.WorkspaceImageResult{}
	deadline := time.After(2 * time.Second)
	for len(got) == 0 {
		select {
		case m, ok := <-c.in:
			if !ok {
				t.Fatal("connection closed")
			}
			if r, ok := m.(proto.WorkspaceImageResult); ok {
				got[r.Path] = r
			}
		case <-deadline:
			t.Fatal("expected immediate queue-full error while workers are blocked")
		}
	}
	if r, ok := got[rejectedPath]; !ok || !strings.Contains(r.Err, "queue full") {
		t.Fatalf("expected queue-full error for %s, got %+v", rejectedPath, got)
	}
	if p := peak.Load(); p > maxImageDecodes {
		t.Fatalf("concurrent decodes peaked at %d, want <= %d", p, maxImageDecodes)
	}

	// Unblock workers; all 34 accepted requests should finish.
	close(release)
	deadline = time.After(5 * time.Second)
	for len(got) < total {
		select {
		case m, ok := <-c.in:
			if !ok {
				t.Fatal("connection closed waiting for queued decodes")
			}
			if r, ok := m.(proto.WorkspaceImageResult); ok {
				got[r.Path] = r
			}
		case <-deadline:
			t.Fatalf("timed out waiting for remaining replies; got %d/%d", len(got), total)
		}
	}
	for _, p := range paths[:accepted] {
		if r := got[p]; r.Err != "" || string(r.Data) != "ok" {
			t.Fatalf("reply for %s = %+v, want ok", p, r)
		}
	}
	if p := peak.Load(); p > maxImageDecodes {
		t.Fatalf("concurrent decodes peaked at %d, want <= %d", p, maxImageDecodes)
	}
}

func TestWorkspaceImageModTimeRevalidation(t *testing.T) {
	wsDir := t.TempDir()
	shot := filepath.Join(wsDir, "card.png")
	t1 := time.Now().Add(-time.Minute).Truncate(time.Second)
	if err := os.WriteFile(shot, encodeTestPNG(t, 16, 12), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(shot, t1, t1); err != nil {
		t.Fatal(err)
	}

	var d Daemon
	d.st.Workspaces = []model.Workspace{{ID: "w1", Path: wsDir}}

	// Initial fetch returns image bytes and ModTime.
	r1 := d.workspaceImage(proto.WorkspaceImage{Workspace: "w1", Path: "card.png", MaxWidth: 480})
	if r1.Err != "" || r1.Unchanged || len(r1.Data) == 0 || r1.ModTime == 0 {
		t.Fatalf("initial fetch = %+v, want data + ModTime", r1)
	}

	// Revalidation with matching ModTime returns Unchanged with no image bytes.
	r2 := d.workspaceImage(proto.WorkspaceImage{Workspace: "w1", Path: "card.png", MaxWidth: 480, ModTime: r1.ModTime})
	if r2.Err != "" || !r2.Unchanged || len(r2.Data) != 0 || r2.ModTime != r1.ModTime {
		t.Fatalf("unchanged revalidation = %+v, want Unchanged with empty Data", r2)
	}

	// Overwriting the file with a new mtime returns the new image and new ModTime.
	t2 := t1.Add(10 * time.Second)
	if err := os.WriteFile(shot, encodeTestPNG(t, 24, 18), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(shot, t2, t2); err != nil {
		t.Fatal(err)
	}
	r3 := d.workspaceImage(proto.WorkspaceImage{Workspace: "w1", Path: "card.png", MaxWidth: 480, ModTime: r1.ModTime})
	if r3.Err != "" || r3.Unchanged || r3.ModTime == r1.ModTime {
		t.Fatalf("modified revalidation = %+v, want new data + ModTime", r3)
	}
	img, _, err := image.Decode(bytes.NewReader(r3.Data))
	if err != nil || img.Bounds().Size() != image.Pt(24, 18) {
		t.Fatalf("modified image = (%v, %v), want 24x18", img, err)
	}

	// Deleting the file still returns an error even when ModTime is set.
	if err := os.Remove(shot); err != nil {
		t.Fatal(err)
	}
	r4 := d.workspaceImage(proto.WorkspaceImage{Workspace: "w1", Path: "card.png", MaxWidth: 480, ModTime: r3.ModTime})
	if r4.Err == "" || r4.Unchanged {
		t.Fatalf("deleted revalidation = %+v, want error", r4)
	}
}
