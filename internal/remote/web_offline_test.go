//go:build unix

package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestWebOfflineReason runs a dropped stream in headless Chromium
// (testdata/offline_drive.js): the offline bar says why and when it tries
// again, and its Retry button reconnects at once.
func TestWebOfflineReason(t *testing.T) {
	p := newWebPage(t, "testdata/offline_drive.js")
	var got struct {
		Shown               bool
		Text, Button, Error string
		Retried             int
	}
	json.Unmarshal([]byte(p.drive(t, "")), &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if !got.Shown || !strings.Contains(got.Text, "Failed to fetch") || !strings.Contains(got.Text, "reconnecting in") || got.Button != "Retry" || got.Retried != 1 {
		t.Errorf("offline bar %+v", got)
	}
}
