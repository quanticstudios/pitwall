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
	if h := height(now.Add(4 * time.Second)); h != 0 {
		t.Errorf("4s after resume the offline line takes %d px", h)
	}
	if h := height(now.Add(6 * time.Second)); h == 0 {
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
	if len(l.history) != 5 || l.offline != "pitwall on the computer is not responding" {
		t.Fatal(l.history)
	}
	if strings.Contains(strings.Join(l.history, "\n"), "private message") {
		t.Fatal("logged response body")
	}
	for range 20 {
		l.disconnected(a.network, phone.ErrPinChanged, time.Time{})
		l.disconnected(a.network, phone.ErrNoResponse, time.Time{})
	}
	if len(l.history) != 32 {
		t.Fatalf("log contains %d entries, want 32", len(l.history))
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

func TestNetworkChangeChecksLiveStream(t *testing.T) {
	requests := make(chan string, 4)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method
		if r.Method == "GET" {
			w.Write([]byte("event: hello\ndata: {}\n\n"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer ts.Close()
	k := &phone.Conn{Client: phone.NewClient(phone.Creds{Server: ts.URL + "/"}), On: func(phone.Event) {}, Status: func(bool, error, time.Time) {}}
	l := &link{online: true, conn: k}
	a := &App{links: map[string]*link{"b": l}, focused: true}
	a.networkChanged(true, true)
	k.Start("")
	defer k.Stop()
	want := func(method string) {
		t.Helper()
		select {
		case got := <-requests:
			if got != method {
				t.Fatalf("got %s, want %s", got, method)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no %s", method)
		}
	}
	want("GET")
	a.networkChanged(true, true)
	if !l.online {
		t.Fatal(l.offline)
	}
	want("HEAD")
	a.networkChanged(true, false)
	want("GET")
}
