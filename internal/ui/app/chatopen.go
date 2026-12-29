package app

import (
	"cmp"
	"errors"
	"image"
	"log"
	"os"
	"path"
	"path/filepath"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
)

// openChatTarget opens a link a chat's transcript clicked: a file, from a
// reply or a tool row, in the open_path popup when it is set, else over
// the chat; a URL as openLink does.
func (u *ui) openChatTarget(st *model.State, chat, dir, target string) {
	if path.IsAbs(target) || filepath.IsAbs(target) {
		target = mdview.FileURL(target) // a tool row's: a % or # is the name's own
	}
	p, ok := mdview.FileLink(target)
	if !ok {
		u.openChatLink(st, chat, target)
		return
	}
	ws := chatOwner(st, chat)
	if !u.filePopup(ws, dir, p.Path) {
		u.openFile(ws, dir, p, image.Rectangle{}, false)
	}
}

// chatOwner is the tab chat is in: a managed chat's, or a pane's shown as
// one.
func chatOwner(st *model.State, chat string) string {
	if c := findChat(st, chat); c != nil {
		return c.WorkspaceID
	}
	if pn := findPane(st, chat); pn != nil {
		return pn.WorkspaceID
	}
	return ""
}

// openOutside opens the file at path p of a chat in the open_path popup
// when it is set, else in the desktop's app.
func (u *ui) openOutside(st *model.State, chat, dir, p string) {
	ws := chatOwner(st, chat)
	if u.filePopup(ws, dir, p) {
		return
	}
	err := errors.New("it is not on this machine")
	if cmp.Or(u.hostOf(ws), Host) == "" && filepath.IsAbs(p) {
		if _, err = os.Stat(p); err == nil {
			err = hintOpen(fileURL(p))
		}
	}
	if err != nil {
		log.Printf("chat: open %s: %v", p, err)
	}
}
