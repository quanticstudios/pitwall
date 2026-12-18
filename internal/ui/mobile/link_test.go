//go:build !android

package mobile

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// TestWebLink: only web and mail links go to another app; anything else,
// such as an intent: or javascript: link, is copied instead.
func TestWebLink(t *testing.T) {
	for link, want := range map[string]bool{
		"https://example.com/a?b=c": true,
		"http://example.com":        true,
		"mailto:dev@example.com":    true,
		"https://":                  false,
		"intent://scan/#Intent;end": false,
		"javascript:alert(1)":       false,
		"file:///etc/passwd":        false,
		"docs/phone.md":             false,
	} {
		if got := webLink(link); got != want {
			t.Errorf("webLink(%q) = %v, want %v", link, got, want)
		}
	}
}

// TestOpenLinkFallsBackToCopy: with no app to open a link, as off
// Android, the app copies it and says so where the user sees it.
func TestOpenLinkFallsBackToCopy(t *testing.T) {
	a := &App{th: Theme()}
	var r input.Router
	var ops op.Ops
	now := time.Unix(1e9, 0)
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 760))}
	a.openLink(gtx, "https://example.com/pr/1")
	if !strings.Contains(a.toast, "Copied") {
		t.Fatalf("toast %q, want it to say the link was copied", a.toast)
	}
	a.drawToast(gtx)
	r.Frame(&ops)
	found := false
	for _, n := range r.AppendSemantics(nil) {
		found = found || n.Desc.Label == a.toast
	}
	if !found {
		t.Error("toast not drawn")
	}
	gtx.Now = now.Add(time.Minute)
	if a.drawToast(gtx); a.toast != "" {
		t.Error("toast outlived its time")
	}
}
