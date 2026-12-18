package panel

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// idleOps is how many bytes of ops one frame of s writes held still:
// what the window has to walk each frame.
func idleOps(s *session.Snapshot) int {
	th := theme.Dark()
	var tr Transcript
	var ops op.Ops
	now := time.Now()
	for i := range 3 {
		tr.list.Position.First, tr.list.Position.BeforeEnd = 0, true
		transcriptFrame(&tr, th, s, &ops, now.Add(time.Duration(i)*time.Millisecond))
	}
	// shortcut: op.Ops keeps its bytes unexported; reflect reads their length.
	return reflect.ValueOf(&ops.Internal).Elem().FieldByName("data").Len()
}

// blockChat is a chat of one reply with a code block of n lines.
func blockChat(n int) *session.Snapshot {
	var b strings.Builder
	b.WriteString("Here:\n\n```go\n")
	for i := range n {
		fmt.Fprintf(&b, "x%d := f(%d)\n", i, i)
	}
	b.WriteString("```\n")
	return &session.Snapshot{SessionID: "0123456789abcdef", SessionState: session.StateReady, Content: []session.Item{
		{ID: "p", Kind: session.KindUserPrompt, Text: "show me"},
		{ID: "a", Kind: session.KindAssistantText, Text: b.String()},
	}}
}

// TestCodeGutterIdle: on a still chat a code block's line numbers cost
// nothing per line: the gutter replays with the code instead of shaping
// a label per line each frame.
func TestCodeGutterIdle(t *testing.T) {
	few, many := idleOps(blockChat(numsFrom)), idleOps(blockChat(foldAt-2))
	t.Logf("still frame ops: %d lines %d bytes, %d lines %d bytes", numsFrom, few, foldAt-2, many)
	if many != few {
		t.Errorf("a still frame of a %d-line block writes %d bytes of ops more than a %d-line one: the gutter is laid out every frame", foldAt-2, many-few, numsFrom)
	}
}
