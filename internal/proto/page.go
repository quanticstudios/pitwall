package proto

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OpenPageLevel added PageWindow, OpenPage and PageOpened: a page a
// command opens in a pane opens in the browser of the machine whose window
// shows the pane. An older daemon or window leaves it to the command.
const OpenPageLevel = 162

// PageWindow says the GUI that sends it runs on another machine than the
// daemon and takes OpenPage. The daemon cannot tell: ssh forwards a remote
// window's connection to its local socket.
type PageWindow struct{}

// OpenPage asks for the page URL, for the command running in Pane as
// BROWSER. A command sends it without ID and gets one PageOpened back. The
// daemon passes it on, with an ID, to the window that shows Pane.
//
// invariant: URL can hold a login code. It goes in no log, error, state or
// file.
type OpenPage struct {
	Pane string
	ID   string
	URL  string
}

// PageOpened answers OpenPage ID: the window opened the page, or did not
// and Why. The daemon sets Here when no window on another machine shows the
// pane, so the command opens the page on its own. To a window the daemon
// sends it for a page whose command is gone.
type PageOpened struct {
	Pane   string // first, so a window of several hosts routes by it
	ID     string
	Opened bool
	Here   bool
	Why    string
}

// MaxPageURL is the longest URL an OpenPage carries, in bytes.
const MaxPageURL = 4096

// CheckPageURL is why raw is not a page to open on another machine: it
// takes whole http and https URLs. The error never repeats raw.
func CheckPageURL(raw string) error {
	switch {
	case len(raw) > MaxPageURL:
		return fmt.Errorf("the URL is longer than %d bytes", MaxPageURL)
	case !utf8.ValidString(raw) || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }):
		return errors.New("the URL has a control character or a space")
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return errors.New("the URL is not valid") // why: err quotes it
	case u.Scheme != "http" && u.Scheme != "https": // Parse lowers the scheme
		return errors.New("only http and https pages open on another machine")
	case u.Hostname() == "":
		return errors.New("the URL names no host")
	}
	return nil
}
