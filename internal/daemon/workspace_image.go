package daemon

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	imgpng "image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/quanticstudios/pitwall/internal/imgdecode"
	"github.com/quanticstudios/pitwall/internal/proto"
)

const (
	maxWorkspaceImageWidth = 1280
	// maxImageDecodes caps concurrent workspace image decodes; each decode may
	// hold imgdecode.MaxPixels before downscaling.
	maxImageDecodes = 2
	// maxImageQueue caps pending workspace image requests waiting for a worker.
	maxImageQueue = 32
)

type imageJob struct {
	ctx  context.Context
	req  proto.WorkspaceImage
	send func(proto.WorkspaceImageResult)
}

type imageQueue struct {
	mu      sync.Mutex
	maxConc int // 0 uses maxImageDecodes
	maxWait int // 0 uses maxImageQueue
	running int
	wait    []imageJob
	run     func(proto.WorkspaceImage) proto.WorkspaceImageResult // nil uses d.workspaceImage
}

// queueWorkspaceImage schedules req on the daemon's bounded image decode pool,
// replying with a text error immediately when the queue is full.
func (d *Daemon) queueWorkspaceImage(ctx context.Context, req proto.WorkspaceImage, send func(proto.WorkspaceImageResult)) {
	q := &d.imgQueue
	q.mu.Lock()
	maxConc := cmp.Or(q.maxConc, maxImageDecodes)
	maxWait := cmp.Or(q.maxWait, maxImageQueue)
	run := q.run
	if run == nil {
		run = d.workspaceImage
	}
	job := imageJob{ctx: ctx, req: req, send: send}
	if q.running < maxConc {
		q.running++
		q.mu.Unlock()
		go q.worker(job, run)
		return
	}
	if len(q.wait) < maxWait {
		q.wait = append(q.wait, job)
		q.mu.Unlock()
		return
	}
	q.mu.Unlock()
	send(proto.WorkspaceImageResult{Workspace: req.Workspace, Path: req.Path, MaxWidth: req.MaxWidth, Err: "image decode queue full"})
}

func (q *imageQueue) worker(job imageJob, run func(proto.WorkspaceImage) proto.WorkspaceImageResult) {
	for {
		if job.ctx == nil || job.ctx.Err() == nil {
			job.send(run(job.req))
		}
		q.mu.Lock()
		if len(q.wait) == 0 {
			q.running--
			q.mu.Unlock()
			return
		}
		job = q.wait[0]
		q.wait[0] = imageJob{}
		q.wait = q.wait[1:]
		q.mu.Unlock()
	}
}

var workspaceImageExts = []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg"}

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
	data, mod, unchanged, err := readWorkspaceImage(workDir, m.Path, m.MaxWidth, m.ModTime)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	res.Data, res.ModTime, res.Unchanged = data, mod, unchanged
	return res
}

func readWorkspaceImage(workDir, rawPath string, maxWidth int, wantMod int64) ([]byte, int64, bool, error) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" || strings.Contains(rawPath, "://") {
		return nil, 0, false, errors.New("invalid image path")
	}
	if !hasWorkspaceImageExt(rawPath) {
		return nil, 0, false, errors.New("unsupported image type")
	}
	realRoot, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return nil, 0, false, errors.New("workspace folder not found")
	}
	p := filepath.Clean(filepath.FromSlash(rawPath))
	if p == "." || p == ".." || strings.HasPrefix(p, ".."+string(filepath.Separator)) {
		return nil, 0, false, errors.New("image path is outside workspace")
	}
	var abs string
	if filepath.IsAbs(p) {
		if !isWithinWorkspaceRoot(p, filepath.Clean(workDir)) && !isWithinWorkspaceRoot(p, realRoot) {
			return nil, 0, false, errors.New("image path is outside workspace")
		}
		abs = p
	} else {
		abs = filepath.Join(workDir, p)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, false, errors.New("image not found")
		}
		return nil, 0, false, err
	}
	if !isWithinWorkspaceRoot(realPath, realRoot) {
		return nil, 0, false, errors.New("image path is outside workspace")
	}
	if !hasWorkspaceImageExt(realPath) {
		return nil, 0, false, errors.New("unsupported image type")
	}
	// Check file type before opening so a FIFO never blocks open.
	if fi, err := os.Stat(realPath); err != nil {
		return nil, 0, false, err
	} else if !fi.Mode().IsRegular() {
		return nil, 0, false, errors.New("not a regular file")
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || !isWithinWorkspaceRel(rel) {
		return nil, 0, false, errors.New("image path is outside workspace")
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, 0, false, err
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, false, errors.New("not a regular file")
	}
	if fi.Size() > imgdecode.MaxImageBytes {
		return nil, 0, false, fmt.Errorf("larger than %d MiB", imgdecode.MaxImageBytes>>20)
	}
	mod := fi.ModTime().UnixNano()
	if wantMod != 0 && mod == wantMod {
		return nil, mod, true, nil
	}
	b, err := io.ReadAll(io.LimitReader(f, imgdecode.MaxImageBytes+1))
	if err != nil {
		return nil, 0, false, err
	}
	if len(b) > imgdecode.MaxImageBytes {
		return nil, 0, false, fmt.Errorf("larger than %d MiB", imgdecode.MaxImageBytes>>20)
	}
	if maxWidth <= 0 || maxWidth > maxWorkspaceImageWidth {
		maxWidth = maxWorkspaceImageWidth
	}
	img, err := imgdecode.DecodeFit(b, maxWidth)
	if err != nil {
		return nil, 0, false, err
	}
	var out bytes.Buffer
	if err := imgpng.Encode(&out, img); err != nil {
		return nil, 0, false, err
	}
	if out.Len() > imgdecode.MaxImageBytes {
		return nil, 0, false, fmt.Errorf("larger than %d MiB", imgdecode.MaxImageBytes>>20)
	}
	return out.Bytes(), mod, false, nil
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
