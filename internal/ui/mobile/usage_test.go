package mobile

import (
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// usageDaemon serves rep as a daemon's /api/usage.
func usageDaemon(t *testing.T, rep remote.UsageReport) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/usage" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(rep)
	}))
	t.Cleanup(s.Close)
	return s.URL + "/"
}

// claudeAt is a Claude plan limit at used percent of its five-hour window.
func claudeAt(used float64) flow.Limit {
	return flow.Limit{Provider: model.ProviderClaude, Seen: time.Now(), Windows: []flow.Window{{Minutes: 300, Used: used, Resets: time.Now().Add(time.Hour)}}}
}

// usageApp is an app paired with ms, each online with usage unless its
// name is in offline, on the Usage tab.
func usageApp(ms []phone.Machine, offline ...string) *App {
	a := &App{th: theme.Dark(), fleet: phone.NewFleet(ms), links: map[string]*link{}, w: new(app.Window), ui: make(chan func(), 16)}
	for _, m := range ms {
		l := &link{m: m, online: true, hello: phone.Hello{Usage: true}}
		for _, o := range offline {
			if o == m.Name {
				l.online, l.offline = false, "connection refused"
			}
		}
		a.links[m.ID] = l
	}
	a.list.usage = true
	return a
}

// answer runs n answers on their way to the UI.
func (a *App) answer(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case f := <-a.ui:
			f()
		case <-time.After(3 * time.Second):
			t.Fatal("a machine never answered")
		}
	}
}

// usageFrame lays the Usage tab out once at 360 by 780.
func usageFrame(a *App, r *input.Router) {
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 780))}
	a.usageLayout(gtx)
	r.Frame(&ops)
}

// TestUsagePerMachine keeps two machines with different Claude accounts
// apart, one tab each, says an offline machine is offline in its tab, and
// keeps the picked tab across a fresh read.
func TestUsagePerMachine(t *testing.T) {
	desktop := remote.UsageReport{ShowCost: true, Limits: []flow.Limit{claudeAt(42)},
		Models: []remote.ModelUse{{Provider: model.ProviderClaude, Model: "claude-opus-5-5", Priced: true, Cost: 12, Tokens: 1000}}}
	box := remote.UsageReport{ShowCost: true, Limits: []flow.Limit{claudeAt(81)},
		Models: []remote.ModelUse{{Provider: model.ProviderClaude, Model: "claude-sonnet-5-5", Priced: true, Cost: 3, Tokens: 500}}}
	ms := []phone.Machine{
		{ID: "m1", Name: "desktop", Creds: phone.Creds{Server: usageDaemon(t, desktop)}},
		{ID: "m2", Name: "box", Creds: phone.Creds{Server: usageDaemon(t, box)}},
		{ID: "m3", Name: "laptop"},
	}
	a := usageApp(ms, "laptop")
	a.readUsage()
	a.answer(t, 2)
	var r input.Router
	usageFrame(a, &r)

	u := &a.usage
	if len(u.machines) != 3 {
		t.Fatalf("%d machine tabs, want 3", len(u.machines))
	}
	// The first tab is desktop's, with only desktop's numbers.
	check := func(machine string, used float64, model string) {
		t.Helper()
		if len(u.sum.Limits) != 1 || u.sum.Limits[0].Windows[0].Used != used || len(u.sum.Agents) != 1 || u.sum.Agents[0].Models[0].Model != model {
			t.Fatalf("%s's tab shows %+v", machine, u.sum)
		}
	}
	check("desktop", 42, "claude-opus-5-5")

	u.machines[1].Click()
	usageFrame(a, &r)
	check("box", 81, "claude-sonnet-5-5")

	u.machines[2].Click()
	usageFrame(a, &r)
	if len(u.sum.Limits) != 0 || len(u.sum.Agents) != 0 || !strings.Contains(a.usageNote(), "laptop is offline") {
		t.Fatalf("laptop's tab shows %+v, note %q", u.sum, a.usageNote())
	}

	// The pick holds across a fresh read, as on a reconnect.
	u.machines[1].Click()
	usageFrame(a, &r)
	a.resetUsage()
	a.answer(t, 2)
	usageFrame(a, &r)
	check("box", 81, "claude-sonnet-5-5")
}

// TestUsageOneMachine shows no machine tabs for one machine, and its
// numbers as before.
func TestUsageOneMachine(t *testing.T) {
	rep := remote.UsageReport{Limits: []flow.Limit{claudeAt(42)}}
	a := usageApp([]phone.Machine{{ID: "m1", Name: "desktop", Creds: phone.Creds{Server: usageDaemon(t, rep)}}})
	a.readUsage()
	a.answer(t, 1)
	var r input.Router
	usageFrame(a, &r)
	if len(a.usage.machines) != 0 {
		t.Fatalf("%d machine tabs for one machine", len(a.usage.machines))
	}
	if len(a.usage.sum.Limits) != 1 || a.usageNote() != "" {
		t.Fatalf("desktop shows %+v, note %q", a.usage.sum, a.usageNote())
	}
}
