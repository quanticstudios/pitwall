//go:build unix

package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestWebPairForm runs the page's pairing form in headless Chromium
// (testdata/pairform_drive.js): Pair is disabled while a try is in flight,
// a wrong code keeps the form, its text and the focus and says why, and a
// rate limit keeps Pair disabled with a countdown.
func TestWebPairForm(t *testing.T) {
	p := newWebPage(t, "testdata/pairform_drive.js")
	var got struct {
		Busy, SameForm, Focused, Enabled, Limited bool
		BusyLabel, Kept, Note, LimitNote, Error   string
	}
	json.Unmarshal([]byte(p.drive(t, "")), &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if !got.Busy || got.BusyLabel != "Pairing…" {
		t.Errorf("in flight: %+v", got)
	}
	if !got.SameForm || got.Kept != "abcd 2345" || !got.Focused || !got.Enabled || !strings.Contains(got.Note, "wrong") {
		t.Errorf("after a wrong code: %+v", got)
	}
	if !got.Limited || !strings.Contains(got.LimitNote, "Try again in") {
		t.Errorf("rate limited: %+v", got)
	}
}
