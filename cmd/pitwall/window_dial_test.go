//go:build !nogui

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/app"
)

// TestRunGUIOpensWhenDialFails: when no daemon answers at start, the
// window still opens, showing why and trying again, instead of exiting
// with no window.
func TestRunGUIOpensWhenDialFails(t *testing.T) {
	setupGUITestEnv(t, "")
	origDial, origApp, origPreload := guiDial, runApp, preloadFonts
	stop := make(chan struct{})
	// why: runGUI's preload goroutine outlives it; a later test's
	// preloadTheme stub would count its call.
	preloaded := make(chan struct{})
	preloadFonts = func() {
		defer close(preloaded)
		origPreload()
	}
	t.Cleanup(func() {
		close(stop)
		<-preloaded
		guiDial, runApp, preloadFonts = origDial, origApp, origPreload
	})
	calls := 0
	guiDial = func(string, bool) (*proto.Conn, proto.StateMsg, error) {
		if calls++; calls > 1 {
			<-stop // the window's retries wait for the test to end
		}
		return nil, proto.StateMsg{}, errors.New("daemon did not start: no socket")
	}
	var link app.Link
	opened := false
	runApp = func(ab app.Backend) error {
		opened = true
		if l, ok := ab.(app.Linker); ok {
			link = l.Link()
		}
		return nil
	}
	if err := runGUI(""); err != nil {
		t.Fatalf("runGUI: %v", err)
	}
	if !opened {
		t.Fatal("no window opened")
	}
	if link.State != app.LinkDown || !strings.Contains(link.Note, "no socket") {
		t.Fatalf("link %v %q; want down, with the reason", link.State, link.Note)
	}
}
