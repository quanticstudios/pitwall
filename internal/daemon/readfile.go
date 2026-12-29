package daemon

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/textfile"
)

// readSlots caps the files held in memory at once for ReadFile.
var readSlots = make(chan struct{}, 4)

// answerReadFile answers proto.ReadFile with a text file, or a picture for a
// markdown file that shows one. The socket is the user's own, who can read
// the same file in a pane, so any folder will do; workfs' limits are for
// a browser.
func answerReadFile(m proto.ReadFile) proto.ReadFileResult {
	readSlots <- struct{}{}
	defer func() { <-readSlots }()
	res := proto.ReadFileResult{ID: m.ID}
	b, err := readLinked(m.Path)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) { // the window names the file itself
			err = pe.Err
		}
		res.Err = err.Error()
		return res
	}
	res.Data = b
	return res
}

func readLinked(p string) ([]byte, error) {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		p = filepath.Join(home, rest)
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		return nil, errors.New("not a full path")
	}
	b, _, err := textfile.Read(p, textfile.MaxBytes)
	if err != nil {
		return nil, err
	}
	if textfile.Binary(b, false) && !hasWorkspaceImageExt(p) {
		return nil, textfile.ErrBinary
	}
	return b, nil
}
