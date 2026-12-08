//go:build unix

package remote

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestWebApprovalAlwaysAllow runs the phone page in headless Chromium against a
// fake server: an approval with no always button shows only Allow and Deny; one
// with Allow always shows Always allow third and POSTs /api/press; one with
// allowBlocked keeps Always allow disabled. Skipped without Chromium.
func TestWebApprovalAlwaysAllow(t *testing.T) {
	p := newWebPage(t, "testdata/approval_drive.js")
	var got struct {
		NoAlways        []string
		WithAlways      []string
		BlockedLabels   []string
		BlockedDisabled bool
		Error           string
	}
	json.Unmarshal([]byte(p.drive(t, "#pane=p1")), &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if want := []string{"Allow", "Deny"}; !reflect.DeepEqual(got.NoAlways, want) {
		t.Errorf("no-always buttons = %v, want %v", got.NoAlways, want)
	}
	if want := []string{"Allow", "Deny", "Always allow"}; !reflect.DeepEqual(got.WithAlways, want) {
		t.Errorf("always buttons = %v, want %v", got.WithAlways, want)
	}
	if want := []string{"Open on desktop", "Deny", "Always allow"}; !reflect.DeepEqual(got.BlockedLabels, want) {
		t.Errorf("blocked buttons = %v, want %v", got.BlockedLabels, want)
	}
	if !got.BlockedDisabled {
		t.Error("blocked Always allow button was not disabled")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	wantCalls := []string{
		`/api/press {"pane":"p1","at":"41","label":"Allow always"}`,
	}
	if !reflect.DeepEqual(p.calls, wantCalls) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(p.calls, "\n"), strings.Join(wantCalls, "\n"))
	}
}
