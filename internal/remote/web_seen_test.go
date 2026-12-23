//go:build unix

package remote

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestWebSeen: the phone page's list drops Done and PR open from a tab the
// user has looked at (testdata/seen_drive.js, in headless Chromium).
func TestWebSeen(t *testing.T) {
	p := newWebPage(t, "testdata/seen_drive.js")
	var got struct {
		Rows  []string
		Error string
	}
	json.Unmarshal([]byte(p.drive(t, "")), &got)
	if want := []string{"new:Done", "read:", "pr:", "busy:Working"}; got.Error != "" || !slices.Equal(got.Rows, want) {
		t.Errorf("rows %q, want %q; %s", got.Rows, want, got.Error)
	}
}
