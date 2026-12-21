package chatin

import (
	"reflect"
	"strings"
	"testing"

	"gioui.org/io/input"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// TestMeterFreshThread: with a daemon that takes handoffs, a click on the
// context meter opens its popover, anchored on the meter, and Continue in
// fresh thread there sends a ChatHandoff of the chat and closes it. With
// an older daemon the meter opens nothing.
func TestMeterFreshThread(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	for _, handoff := range []bool{true, false} {
		h := newHarness(t)
		h.snap.Usage = &session.Usage{ContextTokens: n(180_000), MaxTokens: n(200_000)}
		h.opts = func(e *Env) { e.Handoff = handoff }
		h.frame()
		h.c.meterBtn.Click()
		h.frame()
		if open := h.c.menu && h.c.which == &h.c.meterBtn; open != handoff {
			t.Fatalf("handoff %v: meter popover open = %v", handoff, open)
		}
		if !handoff {
			continue
		}
		if r, w := h.c.anchors[&h.c.meterBtn], h.c.cardSize.X; r.Empty() || r.Min.X < w/2 || r.Max.X >= w {
			t.Errorf("meter anchor %v, want it in the right half of the %d wide card", r, w)
		}
		h.c.click("fresh-thread").Click()
		m := h.frame()
		if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatHandoff{Chat: "c1"}) || h.c.menu {
			t.Fatalf("Continue in fresh thread sent %+v, menu open %v", m, h.c.menu)
		}
	}
}

func TestMeterHandoffRecap(t *testing.T) {
	for _, tc := range []struct {
		used         int64
		status, want string
	}{
		{74, "ready", ""}, {75, "preparing", "Preparing handoff recap..."}, {90, "ready", "Handoff recap ready"}, {90, "", ""},
	} {
		h := newHarness(t)
		h.snap.Usage = &session.Usage{ContextTokens: &tc.used, MaxTokens: new(int64(100))}
		h.opts = func(e *Env) { e.Handoff = true; e.HandoffRecap = tc.status }
		h.frame()
		h.c.meterBtn.Click()
		h.frame()
		h.frame()
		var got string
		var walk func([]input.SemanticNode)
		walk = func(nodes []input.SemanticNode) {
			for _, n := range nodes {
				if strings.Contains(n.Desc.Label, "recap") {
					got = n.Desc.Label
				}
				walk(n.Children)
			}
		}
		walk(h.r.AppendSemantics(nil))
		if got != tc.want {
			t.Errorf("%d%% %s: got %q, want %q", tc.used, tc.status, got, tc.want)
		}
	}
}
