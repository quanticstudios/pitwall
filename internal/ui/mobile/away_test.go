package mobile

import (
	"context"
	"image"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// viewAPI records the chat's View beats.
type viewAPI struct {
	chatAPI
	views []bool
}

func (v *viewAPI) View(_ context.Context, pane string, on bool) error {
	v.views = append(v.views, on)
	return nil
}

// TestViewBeat: the open chat beats that it is on screen once, then every
// phoneBeat, only while the app has the foreground, the tab is open and
// the stream works; back in the foreground it beats again at once.
func TestViewBeat(t *testing.T) {
	api := &viewAPI{}
	c := newChat("p1")
	now := time.Unix(1_800_000_000, 0)
	env := chatEnv{Tab: remote.Tab{Item: remote.Item{Pane: "p1"}}, Open: true, Online: true, Foreground: true, Now: now,
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), api))
		}}
	beat := func() {
		gtx := layout.Context{Ops: new(op.Ops), Now: env.Now}
		c.viewBeat(gtx, env)
	}
	beat()
	beat()
	env.Now = now.Add(phoneBeat - time.Second)
	beat()
	if len(api.views) != 1 || !api.views[0] {
		t.Fatalf("beats within phoneBeat: %v", api.views)
	}
	env.Now = now.Add(phoneBeat)
	beat()
	if len(api.views) != 2 {
		t.Fatalf("no beat after phoneBeat: %v", api.views)
	}
	env.Foreground = false
	env.Now = now.Add(3 * phoneBeat)
	beat()
	if len(api.views) != 2 {
		t.Fatalf("a beat in the background: %v", api.views)
	}
	env.Foreground = true
	env.Now = now.Add(3*phoneBeat + time.Second)
	beat()
	if len(api.views) != 3 {
		t.Fatalf("no beat at once back in the foreground: %v", api.views)
	}
	env.Online = false
	env.Now = now.Add(5 * phoneBeat)
	beat()
	if len(api.views) != 3 {
		t.Fatalf("a beat with the stream down: %v", api.views)
	}
}

// TestAwayCardYieldsToKeyboard: the Since you left card hides while the
// composer has focus, so a long draft is not pushed under the keyboard,
// and comes back when the field lets go.
func TestAwayCardYieldsToKeyboard(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	at := time.Unix(1e9, 0)
	env := chatEnv{Online: true, Open: true, Tab: remote.Tab{Item: remote.Item{Pane: "p1", Agent: "claude", State: "completed", Tab: "t"}, Send: true,
		Away: &model.Away{Chat: "c", Since: at.Add(-26 * time.Minute), At: at, Status: "Nine workers run."}}}
	c.away.tall = true
	var r input.Router
	var ops op.Ops
	card := func() int {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2},
			Constraints: layout.Exact(image.Pt(800, 1000)), Now: at}
		c.composer(gtx, th, env) // registers the field, so it can take focus
		h := c.awayCard(gtx, th, env).Size.Y
		r.Frame(&ops)
		return h
	}
	if card() == 0 {
		t.Fatal("no card at rest")
	}
	r.Source().Execute(key.FocusCmd{Tag: &c.cmp.ed})
	if h := card(); h != 0 {
		t.Fatalf("card is %dpx tall while the field has the keyboard", h)
	}
	r.Source().Execute(key.FocusCmd{})
	if card() == 0 {
		t.Fatal("card did not come back after the field let go")
	}
}
