//go:build !android

package mobile

import (
	"fmt"
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/phone"
)

// smallTaps lists the tappable nodes of a frame of a smaller than 44dp
// (runShellFrame draws at 1px per dp) on either side.
func smallTaps(a *App, now time.Time) []string {
	var r input.Router
	runShellFrame(a, &r, now)
	return smallNodes(&r)
}

func smallNodes(r *input.Router) []string {
	var out []string
	nodes := r.AppendSemantics(nil)
	tappable := func(n input.SemanticNode) bool {
		return n.Desc.Gestures&input.ClickGesture != 0 && !n.Desc.Bounds.Empty()
	}
	for _, n := range nodes {
		b := n.Desc.Bounds
		if !tappable(n) {
			continue
		}
		// A field's editor, which has no label, takes the size of the
		// tappable box around it, one field high.
		covered := n.Desc.Label == "" && slices.ContainsFunc(nodes, func(p input.SemanticNode) bool {
			pb := p.Desc.Bounds
			return p.ID != n.ID && tappable(p) && b.In(pb) && pb.Dx() >= 44 && pb.Dy() >= 44 && pb.Dy() <= 64
		})
		if !covered && (b.Dx() < 44 || b.Dy() < 44) {
			out = append(out, fmt.Sprintf("%q %dx%d at %v", n.Desc.Label, b.Dx(), b.Dy(), b.Min))
		}
	}
	return out
}

// TestRealDpTouchTargets: every control on the screens drawn in real dp,
// Tabs, Agents and Machines, takes at least a 44dp square to tap.
func TestRealDpTouchTargets(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	tabs := proposalTabsApp(Theme(), now)
	tabs.w, tabs.ui = new(app.Window), make(chan func(), 16)
	if small := smallTaps(tabs, now); len(small) > 0 {
		t.Errorf("Tabs: %v", small)
	}
	agents := proposalAgentsApp(Theme(), now)
	agents.w, agents.ui = new(app.Window), make(chan func(), 16)
	for _, l := range agents.links {
		l.conn = new(phone.Conn)
	}
	if small := smallTaps(agents, now); len(small) > 0 {
		t.Errorf("Agents: %v", small)
	}
	ms := []phone.Machine{{ID: "d", Name: "desktop", Server: "https://desktop.invalid"}}
	mach := &App{th: Theme(), dir: t.TempDir(), w: new(app.Window), ui: make(chan func(), 16), machines: true,
		fleet: phone.NewFleet(ms), links: map[string]*link{"d": {m: ms[0], online: true, conn: new(phone.Conn), hello: phone.Hello{Version: "v0.6.0"}}}}
	mach.mach.expanded = "d"
	if small := smallTaps(mach, now); len(small) > 0 {
		t.Errorf("Machines: %v", small)
	}
}

// TestChatTouchTargets: the chat screen's controls, drawn in real dp, take
// at least a 44dp square to tap.
func TestChatTouchTargets(t *testing.T) {
	c, env := chatShotBase()
	var r input.Router
	var ops op.Ops
	frame := func() {
		for range 2 {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: env.Now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 780))}
			c.layout(gtx, Theme(), env)
			r.Frame(&ops)
		}
	}
	// A quote in the composer brings its remove button.
	c.addQuote(layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}, 3, "Give Cart a sync.Mutex.")
	frame()
	if small := smallNodes(&r); len(small) > 0 {
		t.Errorf("Chat: %v", small)
	}
	// The terminal screen's key bar.
	c.scr.show()
	frame()
	if small := smallNodes(&r); len(small) > 0 {
		t.Errorf("Screen: %v", small)
	}
}
