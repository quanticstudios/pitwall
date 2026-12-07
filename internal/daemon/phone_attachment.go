package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// takesPictures reports whether prov's agent reads pictures sent to its
// pane. Antigravity does: pitwall types "(image)" after a picture alone.
func takesPictures(prov model.Provider) bool {
	return prov == model.ProviderClaude || prov == model.ProviderCodex || prov == model.ProviderAntigravity
}

func (d *Daemon) phoneUpload(pane string, data []byte) (string, error) {
	d.mu.Lock()
	prov := d.paneProvider(pane)
	d.mu.Unlock()
	if !takesPictures(prov) {
		return "", errors.New("this agent does not take pictures")
	}
	if d.paneExited(pane) {
		return "", errors.New("the agent exited")
	}
	r := d.pasteImage(proto.PasteImage{Pane: pane, Data: data})
	if r.Err != "" {
		return "", errors.New(r.Err)
	}
	return filepath.Base(r.Path), nil
}

func (d *Daemon) phoneSendImage(pane, text, image string) (uint64, error) {
	if image == "" || filepath.Base(image) != image || !strings.HasPrefix(image, "image-") {
		return 0, errors.New("invalid image")
	}
	d.mu.Lock()
	prov := d.paneProvider(pane)
	if !takesPictures(prov) {
		d.mu.Unlock()
		return 0, errors.New("this agent does not take pictures")
	}
	var path string
	for _, p := range d.st.Panes {
		if p.ID == pane {
			path = filepath.Join(pasteDir(p.WorkspaceID), image)
			break
		}
	}
	d.mu.Unlock()
	if path == "" {
		return 0, errors.New("the pane has closed")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, errors.New("the image is unavailable")
	}
	return d.phoneSendPaths(pane, text, []string{path}, nil)
}
