package vt

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestClearKeepsPromptAndDropsScrollback(t *testing.T) {
	e := New(20, 4, nil).(*emulator)
	defer e.Close()
	feed(e, "l1\r\nl2\r\nl3\r\nl4\r\nl5\r\n$ ls -la")
	if e.ScrollbackLen() != 2 {
		t.Fatalf("ScrollbackLen before clear = %d, want 2", e.ScrollbackLen())
	}
	seq := e.WriteSeq()
	if !e.Clear() {
		t.Fatal("Clear returned false on main screen")
	}
	if e.ScrollbackLen() != 0 {
		t.Fatalf("ScrollbackLen after clear = %d, want 0", e.ScrollbackLen())
	}
	if e.WriteSeq() <= seq {
		t.Fatalf("WriteSeq did not advance: %d -> %d", seq, e.WriteSeq())
	}
	g := e.Snapshot()
	if got := screenText(g); got != "$ ls -la\n\n\n\n" {
		t.Fatalf("screen after clear = %q", got)
	}
	if g.Cursor.X != 8 || g.Cursor.Y != 0 {
		t.Fatalf("cursor = %+v, want (8, 0)", g.Cursor)
	}
	// Further typing lands right at the kept prompt cursor.
	g = feed(e, " /tmp\r\nfoo")
	if got := screenText(g); got != "$ ls -la /tmp\nfoo\n\n\n" {
		t.Fatalf("screen after typing = %q", got)
	}
	if g.Cursor.X != 3 || g.Cursor.Y != 1 {
		t.Fatalf("cursor after typing = %+v, want (3, 1)", g.Cursor)
	}
}

func TestClearWrappedPrompt(t *testing.T) {
	e := New(8, 4, nil).(*emulator)
	defer e.Close()
	feed(e, "old1\r\nold2\r\n$ 1234567890")
	if !e.Clear() {
		t.Fatal("Clear returned false")
	}
	g := e.Snapshot()
	if e.ScrollbackLen() != 0 {
		t.Fatalf("ScrollbackLen = %d, want 0", e.ScrollbackLen())
	}
	if got := screenText(g); got != "$ 123456\n7890\n\n\n" {
		t.Fatalf("screen = %q", got)
	}
	if !g.Wrapped[0] || g.Wrapped[1] {
		t.Fatalf("wrapped = %v", g.Wrapped)
	}
	if g.Cursor.X != 4 || g.Cursor.Y != 1 {
		t.Fatalf("cursor = %+v, want (4, 1)", g.Cursor)
	}
}

func TestClearMultilineOSC133Prompt(t *testing.T) {
	e := New(20, 5, nil).(*emulator)
	defer e.Close()
	feed(e, "\x1b]133;A\x07$ \x1b]133;B\x07old\r\n\x1b]133;C\x07out1\r\nout2\r\n\x1b]133;D;0\x07")
	feed(e, "\x1b]133;A\x07~/repo\r\n$ \x1b]133;B\x07")
	if !e.Clear() {
		t.Fatal("Clear returned false")
	}
	g := e.Snapshot()
	if e.ScrollbackLen() != 0 {
		t.Fatalf("ScrollbackLen = %d, want 0", e.ScrollbackLen())
	}
	if got := screenText(g); got != "~/repo\n$\n\n\n\n" {
		t.Fatalf("screen = %q", got)
	}
	if g.Cursor.X != 2 || g.Cursor.Y != 1 {
		t.Fatalf("cursor = %+v, want (2, 1)", g.Cursor)
	}
	if blocks, ok := e.Commands(); !ok || len(blocks) != 0 {
		t.Fatalf("commands after clear = %v, %+v", ok, blocks)
	}
	// A new command after Clear records cleanly from the kept prompt marks.
	feed(e, "echo hi\r\n\x1b]133;C\x07hi\r\n\x1b]133;D;0\x07")
	blocks, ok := e.Commands()
	if !ok || len(blocks) != 1 || blocks[0].Command != "echo hi" || blocks[0].Output != "hi\n" {
		t.Fatalf("commands after next run = %v, %+v", ok, blocks)
	}
}

func TestClearNoopOnAltScreen(t *testing.T) {
	e := New(20, 4, nil).(*emulator)
	defer e.Close()
	feed(e, "h1\r\nh2\r\nh3\r\nh4\r\n$ vim")
	wantHist := e.ScrollbackLen()
	if wantHist == 0 {
		t.Fatal("expected scrollback before entering alt screen")
	}
	feed(e, "\x1b[?1049hrow0\r\nrow1")
	if e.Clear() {
		t.Fatal("Clear returned true on alternate screen")
	}
	if g := e.Snapshot(); !g.AltScreen || screenText(g) != "row0\nrow1\n\n\n" {
		t.Fatalf("alt screen changed: %+v %q", g.AltScreen, screenText(g))
	}
	// Leaving alt screen restores main screen and scrollback untouched.
	g := feed(e, "\x1b[?1049l")
	if e.ScrollbackLen() != wantHist {
		t.Fatalf("main scrollback = %d, want %d", e.ScrollbackLen(), wantHist)
	}
	if !strings.Contains(screenText(g), "$ vim") {
		t.Fatalf("main screen lost: %q", screenText(g))
	}
}

func TestClearDropsImagesAndSendsNoInBandResize(t *testing.T) {
	var replies replyBuf
	e := New(20, 4, &replies).(*emulator)
	defer e.Close()
	// Enable in-band resize (mode 2048) and place a 1x1 RGB kitty image.
	pix := base64.StdEncoding.EncodeToString([]byte{255, 0, 0})
	feed(e, "\x1b[?2048h\x1b_Ga=T,f=24,s=1,v=1,q=2;"+pix+"\x1b\\\r\n$ ")
	replies.waitFor(t, "\x1b[48;") // drain the initial mode-2048 report
	if len(e.Snapshot().Images) == 0 {
		t.Fatal("expected image placement before clear")
	}
	if !e.Clear() {
		t.Fatal("Clear returned false")
	}
	if got := e.Snapshot().Images; len(got) != 0 {
		t.Fatalf("images after clear = %+v, want none", got)
	}
	// Send a DSR 5 query after Clear so waiting for its reply synchronizes
	// with the reply pump before checking that Clear emitted no resize report.
	feed(e, "\x1b[5n")
	var got string
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		replies.mu.Lock()
		got = replies.b.String()
		replies.mu.Unlock()
		if strings.Contains(got, "\x1b[0n") {
			break
		}
	}
	if !strings.Contains(got, "\x1b[0n") {
		t.Fatalf("DSR reply not seen; got %q", got)
	}
	if strings.Contains(got, "\x1b[48;") {
		t.Fatalf("Clear sent unexpected resize reply: %q", got)
	}
}
