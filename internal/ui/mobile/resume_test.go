//go:build !android

package mobile

import (
	"errors"
	"image"
	"net"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// TestResumeGrace: back in the foreground the app reconnects quietly for a
// moment, so a stream that comes straight back never flashes Connecting;
// one still down after the grace shows it.
func TestResumeGrace(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	l := a.links["b"]
	a.list.lastMachine = "b"
	l.online, l.offline, l.since = false, "network lost", now
	height := func(at time.Time) int {
		var ops op.Ops
		gtx := layout.Context{Ops: &ops, Now: at, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(360, 760)}}
		return a.offlineLine(gtx).Size.Y
	}
	if h := height(now.Add(time.Second)); h != 0 {
		t.Errorf("1s after resume the offline line takes %d px", h)
	}
	if h := height(now.Add(resumeGrace + time.Second)); h == 0 {
		t.Error("still offline after the grace, and nothing says so")
	}
}

func TestNetworkBannerAndLog(t *testing.T) {
	a := proposalTabsApp(Theme(), time.Now())
	l := a.links["b"]
	l.m.Server = "https://box.example.ts.net/"
	l.online = false
	a.networkChanged(false, false)
	if l.offline != "this phone has no network" {
		t.Fatal(l.offline)
	}
	a.networkChanged(true, false)
	if l.offline != "Tailscale is off on this phone" {
		t.Fatal(l.offline)
	}
	a.networkChanged(true, true)
	l.disconnected(a.network, &net.OpError{Op: "dial", Err: errors.New("private message")}, time.Time{})
	if l.offline != "this phone cannot reach the computer" {
		t.Fatal(l.offline)
	}
	for range 40 {
		l.disconnected(a.network, errors.New("private message"), time.Time{})
	}
	if len(l.history) != 32 || l.offline != "pitwall on the computer is not responding" {
		t.Fatal(l.history)
	}
	if strings.Contains(strings.Join(l.history, "\n"), "private message") {
		t.Fatal("logged response body")
	}
}
