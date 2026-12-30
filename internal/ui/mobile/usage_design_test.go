//go:build !android

package mobile

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
)

var usageNow = time.Date(2026, 12, 8, 9, 41, 0, 0, time.UTC)

func limitAt(name string, minutes int64, used float64, resets, age time.Duration) phone.LimitReading {
	l := flow.Limit{Provider: model.ProviderCodex, Name: name, Seen: usageNow.Add(-age)}
	l.Windows = []flow.Window{{Minutes: minutes, Used: used, Resets: usageNow.Add(resets)}}
	return phone.LimitReading{Limit: l}
}

// The alert takes a used up limit, then the first to run out, then one over
// 90%, and the rows go fullest first.
func TestUsageAlert(t *testing.T) {
	const week = 7 * 24 * 60
	calm := limitAt("Calm", 300, 42, 134*time.Minute, 0)
	soon := limitAt("Soon", week, 96, 30*time.Hour, 3*time.Hour)
	later := limitAt("Later", week, 81, 72*time.Hour, 0)
	stale := limitAt("Stale", week, 99, 30*time.Hour, 10*time.Hour)
	full := limitAt("Full", week, 100, 30*time.Hour, 0)
	lasts := limitAt("Lasts", 300, 92, 3*time.Minute, 0)
	for _, tc := range []struct {
		limits []phone.LimitReading
		want   string
	}{
		{[]phone.LimitReading{calm}, ""},
		{nil, ""},
		{[]phone.LimitReading{calm, later, soon}, "Soon runs out at "},
		{[]phone.LimitReading{later, calm}, "Later runs out "},
		{[]phone.LimitReading{later, stale}, "Stale has probably run out"},
		{[]phone.LimitReading{soon, full}, "Full is used up"},
		{[]phone.LimitReading{calm, lasts}, "Lasts is at 92%"},
	} {
		rows := usageRows(tc.limits, usageNow)
		for i := 1; i < len(rows); i++ {
			if rows[i].win.Used > rows[i-1].win.Used {
				t.Errorf("%v%% under %v%%", rows[i].win.Used, rows[i-1].win.Used)
			}
		}
		title, sub := "", ""
		if i := usageAlert(rows); i >= 0 {
			title, sub = rows[i].alertText(usageNow)
		}
		if !strings.HasPrefix(title, tc.want) || (title == "") != (tc.want == "") {
			t.Errorf("alert %q, want %q", title, tc.want)
		}
		if title != "" && !strings.Contains(sub, "It resets ") {
			t.Errorf("%q does not say when it resets", sub)
		}
	}
	// A window that reset since its reading warns of nothing.
	past := usageRows([]phone.LimitReading{limitAt("Past", 300, 99, -time.Minute, time.Hour)}, usageNow)
	if i := usageAlert(past); i >= 0 {
		t.Error("a window that reset raised the alert")
	}
	if _, ok := past[0].even(usageNow); ok {
		t.Error("a window with an unknown start has a tick")
	}
	if x, ok := usageRows([]phone.LimitReading{calm}, usageNow)[0].even(usageNow); !ok || x < 0.55 || x > 0.56 {
		t.Errorf("tick at %v, want 166 of 300 minutes", x)
	}
}

// The bars fill once: a later read shows them full at once.
func TestUsageFillsOnce(t *testing.T) {
	a := usageDesignApp()
	var r input.Router
	frame := func(now time.Time) float32 {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 780))}
		a.usageLayout(zoomedDp(gtx))
		r.Frame(&ops)
		x, _ := a.usage.fill.Eval(now)
		return x
	}
	if x := frame(usageNow); x != 0 {
		t.Errorf("first frame filled to %v", x)
	}
	if x := frame(usageNow.Add(60 * time.Millisecond)); x <= 0 || x >= 1 {
		t.Errorf("at 60ms filled to %v", x)
	}
	frame(usageNow.Add(time.Second))
	a.resetNumbers()
	if x := frame(usageNow.Add(2 * time.Second)); x != 1 {
		t.Errorf("after a second read filled to %v", x)
	}
	if small := smallNodes(&r); len(small) > 0 {
		t.Errorf("Usage: %v", small)
	}
}

func (a *App) resetNumbers() {
	a.usage.sum = phone.UsageSum{}
	a.sumUsage()
}

// A toast rises once, stays put for the next one, and fades out.
func TestToastMoves(t *testing.T) {
	a := &App{th: Theme()}
	var r input.Router
	at := func(now time.Time) (rise, fade float32) {
		var ops op.Ops
		a.drawToast(layout.Context{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 780))})
		r.Frame(&ops)
		rise, _ = a.toastMove.rise.Eval(now)
		fade, _ = a.toastMove.fade.Eval(now)
		return
	}
	now := usageNow
	a.showToast(now, "Copied")
	if rise, fade := at(now); rise != 0 || fade != 0 {
		t.Errorf("starts at %v, %v", rise, fade)
	}
	now = now.Add(time.Second)
	a.showToast(now, "Copied again")
	if rise, fade := at(now); rise != 1 || fade != 1 {
		t.Errorf("a second toast moved: %v, %v", rise, fade)
	}
	now = now.Add(toastFor + fadeFor/4)
	a.showToast(now, "Caught going out")
	if rise, fade := at(now); rise != 1 || fade <= 0 || fade >= 1 {
		t.Errorf("caught on its way out: %v, %v", rise, fade)
	}
	if at(now.Add(toastFor + fadeFor/2)); a.toast == "" {
		t.Error("gone before it faded")
	}
	if at(now.Add(toastFor + fadeFor)); a.toast != "" {
		t.Error("still there after its fade")
	}
	a.showToast(now, strings.Repeat("x", 61))
	if got := a.toastUntil.Sub(now); got != 4*time.Second {
		t.Errorf("a long note shows for %v", got)
	}
}

func usageDesignApp() *App {
	use := func(p model.Provider, m string, priced bool, cost float64, tokens int64) remote.ModelUse {
		return remote.ModelUse{Provider: p, Model: m, Priced: priced, Cost: cost, Tokens: tokens}
	}
	claude := flow.Limit{Provider: model.ProviderClaude, Seen: usageNow, Windows: []flow.Window{
		{Minutes: 300, Used: 42, Resets: usageNow.Add(134 * time.Minute)},
		{Minutes: 10080, Used: 81, Resets: usageNow.Add(72 * time.Hour)}}}
	spark := limitAt("GPT-Spark", 10080, 96, 30*time.Hour, 3*time.Hour).Limit
	box := phone.MachineUsage{Machine: "box", UsageReport: remote.UsageReport{ShowCost: true, Limits: []flow.Limit{claude, spark},
		Models: []remote.ModelUse{use(model.ProviderClaude, "claude-opus-5-5", true, 120.5, 98_000_000), use(model.ProviderCodex, "gpt-6.1-terra", false, 0, 12_500_000)}}}
	a := &App{th: Theme(), links: map[string]*link{}}
	ms := []phone.Machine{{ID: "m1", Name: "box"}, {ID: "m2", Name: "laptop"}}
	for _, m := range ms {
		a.links[m.ID] = &link{m: m, online: true}
	}
	a.fleet = phone.NewFleet(ms)
	a.list.usage = true
	a.usage.got, a.usage.notes = []*phone.MachineUsage{&box, nil}, []string{"", ""}
	a.sumUsage()
	a.refresh()
	return a
}

// TestUsageDesignShots renders the Usage tab, its bars filling, and the
// toast coming and going, to PITWALL_USAGE_SHOTS.
func TestUsageDesignShots(t *testing.T) {
	dir := os.Getenv("PITWALL_USAGE_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_USAGE_SHOTS to render the phone's PNGs")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shot := func(name string, a *App, text float32, at ...time.Duration) {
		size := image.Pt(720, 1560)
		win, err := headless.NewWindow(size.X, size.Y)
		if err != nil {
			t.Skip(err)
		}
		defer win.Release()
		var r input.Router
		for _, d := range at {
			var ops op.Ops
			a.layoutFrame(layout.Context{Ops: &ops, Source: r.Source(), Now: usageNow.Add(d), Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2 * text}, Constraints: layout.Exact(size)})
			r.Frame(&ops)
			if err := win.Frame(&ops); err != nil {
				t.Fatal(err)
			}
			img := image.NewRGBA(image.Rectangle{Max: size})
			if err := win.Screenshot(img); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-%dms.png", name, d.Milliseconds())))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	ms := time.Millisecond
	shot("usage", usageDesignApp(), 1, 0, 60*ms, time.Second)
	shot("usage-200", usageDesignApp(), 2, 0, time.Second)
	toast := func(msg string) *App {
		a := proposalAgentsApp(Theme(), usageNow)
		a.showToast(usageNow, msg)
		return a
	}
	shot("toast", toast("Copied the link."), 1, 0, 50*ms, time.Second, toastFor+50*ms)
	shot("toast-long-200", toast("Copied the link: no app on this phone opens it."), 2, 0, time.Second)
	shot("toast-error", toast("Could not open Tailscale."), 1, 0, time.Second)
}
