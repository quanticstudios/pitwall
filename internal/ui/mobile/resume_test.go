//go:build !android

package mobile

import (
	"errors"
	"image"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/phone"
)

// TestResumeGrace: back in the foreground the app reconnects quietly for a
// moment, so a stream that comes straight back never flashes Connecting;
// one still down after the grace shows it.
func TestResumeGrace(t *testing.T) {
	now := time.Now()
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.list.lastMachine = "b"
	a.networkChanged(true, true)
	a.networkChanged(false, false)
	now = now.Add(10 * time.Minute)
	for _, link := range a.links {
		link.conn = &phone.Conn{}
	}
	a.setFocused(true, now)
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

func TestSlowIPDialReason(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer ts.Close()
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		ConnectStart: func(_, _ string) { time.Sleep(8500 * time.Millisecond) },
	})
	client := phone.NewClient(phone.Creds{Server: ts.URL + "/"})
	err := client.Stream(ctx, "", func(phone.Event) {})
	if got := connectionReason(networkState{}, ts.URL, err); got != "this phone cannot reach the computer" {
		t.Fatalf("%q for %v", got, err)
	}
}
