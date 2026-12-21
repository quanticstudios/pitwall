package remote

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/quanticstudios/pitwall/internal/repoicon"
	"github.com/quanticstudios/pitwall/internal/workfs"
)

// MaxFileBytes is the largest file the phone reads, markdown or image.
const MaxFileBytes = 10 << 20

// Why a file is not served.
var (
	errOutside = errors.New("that file is outside the tab's folder")
	errKind    = errors.New("only markdown files and their images open on the phone")
	errLarge   = fmt.Errorf("larger than %d MiB", MaxFileBytes>>20)
	errImage   = errors.New("not a PNG, JPEG, GIF, WebP or SVG image")
	errLinked  = workfs.ErrLinked
)

var svgStart = regexp.MustCompile(`(?s)^\s*(<\?xml[^>]*>\s*)?(<!--.*?-->\s*)*(<!DOCTYPE[^>]*>\s*)?<svg\b`)

// kind is "md" for a markdown file's name, "image" for an image's, else "".
func kind(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return "md"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return "image"
	}
	return ""
}

// ReadFile reads name for the phone: a markdown file, or an image one
// shows, in r, the tab's trusted repo top at root. A relative name is
// cwd's, and ~/ is the home folder. A symlink is followed one link at a
// time, lexically and only to a relative target that stays below root,
// and the file it ends at must be the same kind by its name, so alias.md
// -> secret.txt is refused. That file opens through r, under workfs's
// rules: no link on its path, a regular file with one link, at most
// MaxFileBytes; an image must be one by its content. It returns the bytes
// and their Content-Type.
func ReadFile(r *workfs.Root, root, cwd, name string) ([]byte, string, error) {
	if root == "" || name == "" {
		return nil, "", errOutside
	}
	if rest, ok := strings.CutPrefix(name, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", errOutside
		}
		name = filepath.Join(home, rest)
	}
	name = filepath.FromSlash(name)
	if !filepath.IsAbs(name) {
		name = filepath.Join(cmp.Or(cwd, root), name)
	}
	rel, err := filepath.Rel(root, name)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, "", errOutside
	}
	rel = filepath.ToSlash(rel)
	want := kind(rel)
	if want == "" {
		return nil, "", errKind
	}
	for hops := 0; ; hops++ {
		t, link, err := r.Readlink(rel)
		if err != nil {
			return nil, "", fileErr(err)
		}
		if !link {
			break
		}
		if filepath.IsAbs(t) || hops == 40 {
			return nil, "", errOutside
		}
		// why: lexical is the kernel's answer here, since workfs refuses a link on the way to the file.
		rel = path.Clean(path.Dir(rel) + "/" + filepath.ToSlash(t))
		if rel == ".." || strings.HasPrefix(rel, "../") {
			return nil, "", errOutside
		}
	}
	if kind(rel) != want {
		return nil, "", errKind
	}
	b, err := r.ReadBytes(rel, MaxFileBytes)
	if err != nil {
		return nil, "", fileErr(err)
	}
	if want == "md" {
		return b, "text/markdown; charset=utf-8", nil
	}
	ctype := http.DetectContentType(b)
	switch {
	case ctype == "image/png" || ctype == "image/jpeg" || ctype == "image/gif" || ctype == "image/webp":
	case strings.EqualFold(path.Ext(rel), ".svg") && svgStart.Match(b):
		if err := repoicon.SVGSafe(b); err != nil {
			return nil, "", err
		}
		ctype = "image/svg+xml"
	default:
		return nil, "", errImage
	}
	return b, ctype, nil
}

// fileErr is workfs's err as the phone's: a missing file, one too large.
func fileErr(err error) error {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		switch {
		case c.Code() == "not-found":
			return fs.ErrNotExist
		case c.Code() == "tooLarge":
			return errLarge
		}
	}
	return err
}

// file serves ?path= of the tab ?tab= names, read by ReadFile against
// the tab's working directory and folder.
func (s *Server) file(w http.ResponseWriter, r *http.Request, d Device) {
	q := r.URL.Query()
	tab, name := q.Get("tab"), q.Get("path")
	cwd, root, ok := s.Folder(tab)
	if !ok {
		http.Error(w, "that tab is not open, or has no folder", http.StatusNotFound)
		return
	}
	if s.Files == nil {
		http.Error(w, "this pitwall serves no files", http.StatusNotFound)
		return
	}
	wr, err := s.Files(tab)
	var b []byte
	var ctype string
	if err == nil {
		b, ctype, err = ReadFile(wr, root, cwd, name)
		wr.Close()
	}
	if err != nil {
		code, status, msg := cmp.Or(workfs.Code(err), "refused"), http.StatusForbidden, err.Error()
		switch {
		case errors.Is(err, fs.ErrNotExist):
			code, status, msg = "not-found", http.StatusNotFound, "no such file"
		case errors.Is(err, errLarge):
			code, status = "tooLarge", http.StatusRequestEntityTooLarge
		case code == "busy":
			status = http.StatusServiceUnavailable
		case code == "conflict":
			status = http.StatusConflict
		case code == "invalid":
			status = http.StatusBadRequest
		case code == "unsupported":
			status = http.StatusNotImplemented
		}
		// why: the web protocol's code for the same verdict, so the phone and /ws agree (fs.md).
		w.Header().Set("X-Pitwall-Code", code)
		http.Error(w, msg, status)
		return
	}
	log.Printf("remote: %q read %d bytes from tab %s", d.Name, len(b), tab) // never the path
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", "attachment")
	w.Write(b)
}
