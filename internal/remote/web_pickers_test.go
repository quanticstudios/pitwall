//go:build unix

package remote

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestWebPickers runs the page's model, effort and permission mode sheet in
// headless Chromium (testdata/pickers_drive.js). It lists what the open
// tab's agent takes, never the hello's Claude lists, marks the current
// effort and mode, sends a mode pick as /api/command, and hides the
// button for a tab that offers nothing.
func TestWebPickers(t *testing.T) {
	p := newWebPage(t, "testdata/pickers_drive.js")
	type sheet struct {
		Pick                   *string
		Models, Efforts, Modes []string
		Note                   string
	}
	var got struct {
		Claude, Codex sheet
		Sent          []map[string]string
		None          bool
		Error         string
	}
	json.Unmarshal([]byte(p.drive(t, "#pane=c")), &got)
	if got.Error != "" {
		t.Fatal(got.Error)
	}
	if c := got.Claude; c.Pick == nil || !reflect.DeepEqual(c.Efforts, []string{"low", "high*"}) ||
		!reflect.DeepEqual(c.Modes, []string{"Default", "Accept edits", "Plan*"}) || len(c.Models) != 2 || c.Note != "Claude Code takes these at its input box, between turns." {
		t.Errorf("claude sheet %+v", c)
	}
	if want := []map[string]string{{"pane": "c", "what": "mode", "value": "acceptEdits"}}; !reflect.DeepEqual(got.Sent, want) {
		t.Errorf("sent %v, want %v", got.Sent, want)
	}
	if c := got.Codex; c.Pick == nil || *c.Pick != "xhigh" || c.Models != nil || !reflect.DeepEqual(c.Efforts, []string{"medium", "xhigh*"}) ||
		!reflect.DeepEqual(c.Modes, []string{"Read only", "Full access"}) {
		t.Errorf("codex sheet %+v", c)
	}
	if !got.None {
		t.Error("a tab that offers nothing still shows the picker")
	}
}
