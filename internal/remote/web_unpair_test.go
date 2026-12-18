//go:build unix

package remote

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestWebUnpair runs the page's Unpair this phone button in headless
// Chromium (testdata/unpair_drive.js): a paired page shows it, the first
// tap only asks to confirm, the second POSTs /api/unpair once, then the
// page forgets its token and says how to come back.
func TestWebUnpair(t *testing.T) {
	p := newWebPage(t, "testdata/unpair_drive.js")
	var got struct {
		Shown, Hidden         bool
		Label, Armed, Message string
		AfterOne              int
		Sent                  []string
		Token                 *string
		Error                 string
	}
	json.Unmarshal([]byte(p.drive(t, "")), &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if !got.Shown || got.Label != "Unpair this phone" || got.Armed != "Tap again to unpair" || got.AfterOne != 0 {
		t.Errorf("button %+v", got)
	}
	if !reflect.DeepEqual(got.Sent, []string{"POST"}) || got.Token != nil || !got.Hidden || !strings.Contains(got.Message, "Unpaired") {
		t.Errorf("after unpair %+v", got)
	}
}
