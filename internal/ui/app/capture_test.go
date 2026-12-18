package app

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/devshot"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
)

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestCaptureToChat: a capture started for chat c runs off the UI
// goroutine, and once done puts the screenshot in c's draft as an image
// and the page's errors as one terminal excerpt.
func TestCaptureToChat(t *testing.T) {
	shot := pngBytes(t)
	defer func(f func(context.Context, string) (devshot.Shot, error)) { capturePage = f }(capturePage)
	asked := make(chan string, 1)
	capturePage = func(ctx context.Context, url string) (devshot.Shot, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("capture without a deadline")
		}
		asked <- url
		return devshot.Shot{PNG: shot, Errors: []string{"console.error: boom", "HTTP 404 Not Found: http://localhost:5173/x.js"}}, nil
	}
	var u ui
	u.startCapture("c1", panel.ServerAction{Capture: "http://localhost:5173", PID: 7, Port: 5173}, "http://localhost:5173")
	if got := <-asked; got != "http://localhost:5173" {
		t.Fatalf("captured %q", got)
	}
	var cmp chatin.Composer
	var tr panel.Transcript
	deadline := time.Now().Add(5 * time.Second)
	for len(cmp.Images()) == 0 && time.Now().Before(deadline) {
		u.takeCaptures("other", &cmp, &tr) // another chat's draft gets nothing
		if len(cmp.Images()) != 0 {
			t.Fatal("chat c1's capture went into another chat")
		}
		u.takeCaptures("c1", &cmp, &tr)
		time.Sleep(time.Millisecond)
	}
	if ims := cmp.Images(); len(ims) != 1 || len(ims[0].Data) == 0 {
		t.Fatalf("draft images: %d", len(ims))
	}
	parts := cmp.Parts()
	if len(parts) != 1 || parts[0].Kind != chatin.PartTerminal {
		t.Fatalf("draft parts: %+v", parts)
	}
	want := "Errors while http://localhost:5173 loaded:\nconsole.error: boom\nHTTP 404 Not Found: http://localhost:5173/x.js"
	if parts[0].Text != want {
		t.Fatalf("errors part %q, want %q", parts[0].Text, want)
	}
}

// TestCaptureFailure: a capture that fails leaves the draft alone; a
// clean page adds only its screenshot.
func TestCaptureFailure(t *testing.T) {
	var cmp chatin.Composer
	var tr panel.Transcript
	var u ui
	u.captures.done = []captureDone{{chat: "c1", act: panel.ServerAction{PID: 7, Port: 80}, err: devshot.ErrNoBrowser}}
	u.takeCaptures("c1", &cmp, &tr)
	if len(cmp.Images()) != 0 || len(cmp.Parts()) != 0 {
		t.Fatal("a failed capture changed the draft")
	}
	if len(u.captures.done) != 0 {
		t.Fatal("the failure stayed queued")
	}
	u.captures.done = []captureDone{{chat: "c1", act: panel.ServerAction{PID: 7, Port: 80}, shot: devshot.Shot{PNG: pngBytes(t)}}}
	u.takeCaptures("c1", &cmp, &tr)
	if len(cmp.Images()) != 1 || len(cmp.Parts()) != 0 {
		t.Fatalf("a clean page: %d images, %d parts", len(cmp.Images()), len(cmp.Parts()))
	}
}
