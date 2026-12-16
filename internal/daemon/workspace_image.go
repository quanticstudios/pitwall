package daemon

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	imgpng "image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/repoicon"
)

const (
	// Matches mdview.MaxImageBytes, mdview.MaxPixels, mdview.MaxSide without
	// importing internal/ui from pitwall-core.
	maxWorkspaceImageBytes  = 20 << 20
	maxWorkspaceImageWidth  = 1280
	maxWorkspaceImageSide   = 2048
	maxWorkspaceImagePixels = 40e6
)

var (
	workspaceImageExts = []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg"}
	wsSVGStart         = regexp.MustCompile(`(?s)^\s*(<\?xml[^>]*>\s*)?(<!--.*?-->\s*)*(<!DOCTYPE[^>]*>\s*)?<svg\b`)
	wsSVGOneScale      = regexp.MustCompile(`scale\(\s*([-+0-9.eE]+)\s*\)`)
	wsSVGDims          = regexp.MustCompile(`(?s)<svg\b[^>]*`)
	wsSVGWidthAttr     = regexp.MustCompile(`(?i)(?:^|\s)width\s*=\s*["']([^"']*)["']`)
	wsSVGHeightAttr    = regexp.MustCompile(`(?i)(?:^|\s)height\s*=\s*["']([^"']*)["']`)
)

// workspaceImage answers proto.WorkspaceImage by reading a confined image file
// from m.Workspace's folder, decoding and downscaling it, and re-encoding PNG.
func (d *Daemon) workspaceImage(m proto.WorkspaceImage) proto.WorkspaceImageResult {
	res := proto.WorkspaceImageResult{Workspace: m.Workspace, Path: m.Path, MaxWidth: m.MaxWidth}
	d.mu.Lock()
	var workDir string
	if w := d.workspace(m.Workspace); w != nil {
		workDir = cmp.Or(w.Path, d.st.LivePath(*w))
	}
	d.mu.Unlock()
	if workDir == "" {
		res.Err = "workspace not found"
		return res
	}
	data, err := readWorkspaceImage(workDir, m.Path, m.MaxWidth)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	res.Data = data
	return res
}

func readWorkspaceImage(workDir, rawPath string, maxWidth int) ([]byte, error) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" || strings.Contains(rawPath, "://") {
		return nil, errors.New("invalid image path")
	}
	if !hasWorkspaceImageExt(rawPath) {
		return nil, errors.New("unsupported image type")
	}
	realRoot, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return nil, errors.New("workspace folder not found")
	}
	p := filepath.Clean(filepath.FromSlash(rawPath))
	if p == "." || p == ".." || strings.HasPrefix(p, ".."+string(filepath.Separator)) {
		return nil, errors.New("image path is outside workspace")
	}
	var abs string
	if filepath.IsAbs(p) {
		if !isWithinWorkspaceRoot(p, filepath.Clean(workDir)) && !isWithinWorkspaceRoot(p, realRoot) {
			return nil, errors.New("image path is outside workspace")
		}
		abs = p
	} else {
		abs = filepath.Join(workDir, p)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("image not found")
		}
		return nil, err
	}
	if !isWithinWorkspaceRoot(realPath, realRoot) {
		return nil, errors.New("image path is outside workspace")
	}
	if !hasWorkspaceImageExt(realPath) {
		return nil, errors.New("unsupported image type")
	}
	// Check file type before opening so a FIFO never blocks open.
	if fi, err := os.Stat(realPath); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || !isWithinWorkspaceRel(rel) {
		return nil, errors.New("image path is outside workspace")
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if fi.Size() > maxWorkspaceImageBytes {
		return nil, fmt.Errorf("larger than %d MiB", maxWorkspaceImageBytes>>20)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxWorkspaceImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxWorkspaceImageBytes {
		return nil, fmt.Errorf("larger than %d MiB", maxWorkspaceImageBytes>>20)
	}
	if maxWidth <= 0 || maxWidth > maxWorkspaceImageWidth {
		maxWidth = maxWorkspaceImageWidth
	}
	img, err := decodeAndDownscaleImage(b, filepath.Ext(realPath), maxWidth)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := imgpng.Encode(&out, img); err != nil {
		return nil, err
	}
	if out.Len() > maxWorkspaceImageBytes {
		return nil, fmt.Errorf("larger than %d MiB", maxWorkspaceImageBytes>>20)
	}
	return out.Bytes(), nil
}

func decodeAndDownscaleImage(b []byte, ext string, maxWidth int) (image.Image, error) {
	if strings.EqualFold(ext, ".svg") || wsSVGStart.Match(b) {
		return rasterWorkspaceSVG(b, maxWidth)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if float64(cfg.Width)*float64(cfg.Height) > maxWorkspaceImagePixels {
		return nil, fmt.Errorf("%dx%d is too many pixels", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return downscaleImage(img, maxWidth, maxWorkspaceImageSide), nil
}

func downscaleImage(img image.Image, maxWidth, maxSide int) image.Image {
	sz := img.Bounds().Size()
	w, h := sz.X, sz.Y
	if w <= 0 || h <= 0 {
		return img
	}
	if maxWidth > 0 && w > maxWidth {
		h = max(1, h*maxWidth/w)
		w = maxWidth
	}
	if maxSide > 0 && max(w, h) > maxSide {
		if h >= w {
			w = max(1, w*maxSide/h)
			h = maxSide
		} else {
			h = max(1, h*maxSide/w)
			w = maxSide
		}
	}
	if w == sz.X && h == sz.Y {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

func rasterWorkspaceSVG(b []byte, maxWidth int) (img image.Image, err error) {
	defer func() {
		if recover() != nil {
			img, err = nil, errors.New("SVG not drawn")
		}
	}()
	if err := repoicon.SVGSafe(b); err != nil {
		return nil, err
	}
	// workaround(oksvg be6e8873101c): it reads scale(s) as scale(s, 0).
	b = wsSVGOneScale.ReplaceAll(b, []byte("scale(${1} ${1})"))
	icon, err := oksvg.ReadIconStream(bytes.NewReader(b), oksvg.IgnoreErrorMode)
	if err != nil || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return nil, errors.New("SVG not drawn")
	}
	vb := icon.ViewBox
	w, h := vb.W, vb.H
	if ww, hh := workspaceSVGSize(b); ww > 0 && hh > 0 {
		w, h = ww, hh
	}
	if maxWidth > 0 && w > float64(maxWidth) {
		w, h = float64(maxWidth), h*float64(maxWidth)/w
	}
	if s := float64(maxWorkspaceImageSide) / max(w, h); s < 1 {
		w, h = w*s, h*s
	}
	if w*h > maxWorkspaceImagePixels || w < 1 || h < 1 {
		return nil, errors.New("SVG not drawn")
	}
	iw, ih := int(w+0.5), int(h+0.5)
	icon.Transform = rasterx.Identity.Scale(w/vb.W, h/vb.H).Translate(-vb.X, -vb.Y)
	dst := image.NewRGBA(image.Rect(0, 0, iw, ih))
	icon.Draw(rasterx.NewDasher(iw, ih, rasterx.NewScannerGV(iw, ih, dst, dst.Bounds())), 1)
	return dst, nil
}

func workspaceSVGSize(b []byte) (float64, float64) {
	tag := string(wsSVGDims.Find(b))
	num := func(re *regexp.Regexp) float64 {
		m := re.FindStringSubmatch(tag)
		if m == nil {
			return 0
		}
		v := strings.TrimSuffix(m[1], "px")
		var f float64
		if _, err := fmt.Sscanf(v, "%g", &f); err != nil || strings.TrimLeft(v, "0123456789.") != "" {
			return 0
		}
		return f
	}
	return num(wsSVGWidthAttr), num(wsSVGHeightAttr)
}

func hasWorkspaceImageExt(p string) bool {
	return slices.Contains(workspaceImageExts, strings.ToLower(filepath.Ext(p)))
}

func isWithinWorkspaceRoot(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && isWithinWorkspaceRel(rel)
}

func isWithinWorkspaceRel(rel string) bool {
	return rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
