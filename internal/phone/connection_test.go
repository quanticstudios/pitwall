package phone

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSavedAddressKeepsTLSName(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "box.invalid" {
			t.Errorf("TLS name %q", r.TLS.ServerName)
		}
	}))
	defer ts.Close()
	c := Creds{Server: strings.Replace(ts.URL, "127.0.0.1", "box.invalid", 1) + "/", Pin: Fingerprint(ts.Certificate().Raw), LastIP: "127.0.0.1"}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := NewClient(c).Key(ctx, "p", "Enter"); err != nil {
		t.Fatal(err)
	}
	c.Pin = "wrong"
	if err := NewClient(c).Key(ctx, "p", "Enter"); err == nil {
		t.Fatal("accepted wrong pin")
	}
}

func TestSendDropsAfterDelivery(t *testing.T) {
	seen := make(chan string, 4)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.URL.Path
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer ts.Close()
	c := NewClient(Creds{Server: ts.URL + "/"})
	_, err := c.Send(t.Context(), "p", "hello")
	if len(seen) != 1 || err == nil || !strings.Contains(Why(err), "before trying again") {
		t.Fatalf("%d requests, %v", len(seen), err)
	}
}

func TestSilentStream(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte("event: hello\ndata: {}\n\n"))
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	err := NewClient(Creds{Server: ts.URL + "/"}).Stream(ctx, "", func(Event) {})
	if ctx.Err() != nil || err == nil {
		t.Fatalf("silent stream lasted until deadline: %v", err)
	}
}

func TestResumeAndNetworkChange(t *testing.T) {
	streams := make(chan string, 8)
	probes := make(chan string, 8)
	hello := make(chan string, 8)
	var dead atomic.Bool
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			if dead.Load() {
				w.WriteHeader(502)
			}
			probes <- r.RemoteAddr
			return
		}
		streams <- r.RemoteAddr
		w.Write([]byte("event: hello\ndata: {}\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	ts.EnableHTTP2 = true
	ts.StartTLS()
	defer ts.Close()
	k := &Conn{Client: NewClient(Creds{Server: ts.URL + "/", Pin: Fingerprint(ts.Certificate().Raw)}), On: func(e Event) { hello <- e.Name }, Status: func(bool, error, time.Time) {}}
	k.Start("")
	defer k.Stop()
	next := func(ch chan string) string {
		t.Helper()
		select {
		case addr := <-ch:
			return addr
		case <-time.After(3 * time.Second):
			t.Fatal("no request")
			return ""
		}
	}
	live := next(streams)
	next(hello) // bytes read during a probe count as an answer to it
	k.Foreground(false)
	k.Foreground(true)
	if next(probes) != live {
		t.Fatal("resume replaced a live stream")
	}
	dead.Store(true)
	k.Foreground(false)
	k.Foreground(true)
	if next(probes) != live {
		t.Fatal("probe missed the old stream")
	}
	fresh := next(streams)
	if fresh == live {
		t.Fatal("dead socket reused")
	}
	k.Retry()
	if next(streams) == fresh {
		t.Fatal("network change reused old socket")
	}
}

func TestNetworkChangeEndsBackoff(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte("event: hello\ndata: {}\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer ts.Close()
	states := make(chan bool, 4)
	k := &Conn{Client: NewClient(Creds{Server: ts.URL + "/"}), Wait: Backoff{Min: time.Hour, Max: time.Hour}, On: func(Event) {}, Status: func(on bool, _ error, _ time.Time) { states <- on }}
	k.Start("")
	defer k.Stop()
	select {
	case on := <-states:
		if on {
			t.Fatal("expected backoff")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no initial attempt")
	}
	k.Foreground(false)
	k.Retry()
	select {
	case <-states:
		t.Fatal("retried in background")
	case <-time.After(100 * time.Millisecond):
	}
	k.Foreground(true)
	select {
	case on := <-states:
		if !on {
			t.Fatal("failed to connect")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("still in backoff")
	}
}

func TestPairRefreshesAddress(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer ts.Close()
	server := strings.Replace(ts.URL, "127.0.0.1", "localhost", 1) + "/"
	creds, err := Pair(t.Context(), server, "", Fingerprint(ts.Certificate().Raw))
	if err != nil || creds.LastIP != "127.0.0.1" {
		t.Fatalf("paired address %q, %v", creds.LastIP, err)
	}
	creds.LastIP = "192.0.2.1"
	client := NewClient(creds)
	if err := client.Answer(t.Context(), "p", 1, true); err != nil || client.LastAddress() != "127.0.0.1" {
		t.Fatalf("resolved address %q, %v", client.LastAddress(), err)
	}
}

func TestUploadAfterNetworkChange(t *testing.T) {
	reading := make(chan string, 1)
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			reading <- r.RemoteAddr
			<-r.Context().Done()
			return
		}
		w.Write([]byte(`{"image":"` + r.RemoteAddr + `"}`))
	}))
	ts.EnableHTTP2 = true
	ts.StartTLS()
	defer ts.Close()
	client := NewClient(Creds{Server: ts.URL + "/", Pin: Fingerprint(ts.Certificate().Raw)})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go client.File(ctx, "tab", "file")
	select {
	case old := <-reading:
		addr, err := client.Upload(ctx, "p", []byte("image"))
		if err != nil || addr == old {
			t.Fatalf("upload reused the read connection: %q, old socket %q, %v", addr, old, err)
		}
		k := Conn{Client: client}
		k.Retry()
		go client.File(ctx, "tab", "file")
		select {
		case fresh := <-reading:
			if fresh == old {
				t.Fatal("read reused old connection after network change")
			}
		case <-ctx.Done():
			t.Fatal("second file request never arrived")
		}
	case <-ctx.Done():
		t.Fatal("file request never arrived")
	}
}

func TestSlowConnectAfterLookup(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()
	server := strings.Replace(ts.URL, "127.0.0.1", "localhost", 1) + "/"
	client := NewClient(Creds{Server: server, Pin: Fingerprint(ts.Certificate().Raw), LastIP: "127.0.0.2"})
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		ConnectStart: func(_, addr string) {
			if strings.HasPrefix(addr, "127.0.0.1:") {
				time.Sleep(1100 * time.Millisecond)
			}
		},
	})
	if err := client.Key(ctx, "p", "Enter"); err != nil {
		t.Fatal(err)
	}
}

func TestSlowResetSurvivesStalledProbe(t *testing.T) {
	t.Parallel()
	probed := make(chan struct{}, 1)
	chunk := strings.Repeat("a", 8192)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			select {
			case probed <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		w.Write([]byte("event: reset\ndata: {\"model\":\""))
		w.(http.Flusher).Flush()
		select {
		case <-probed:
		case <-r.Context().Done():
			return
		}
		for range 10 {
			time.Sleep(400 * time.Millisecond)
			if _, err := w.Write([]byte(chunk)); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
		w.Write([]byte("\"}\n\n"))
	}))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var got string
	err := NewClient(Creds{Server: ts.URL + "/"}).Stream(ctx, "p", func(e Event) { got = e.Entries.Model })
	if got != strings.Repeat(chunk, 10) {
		t.Fatalf("received %d bytes of reset: %v", len(got), err)
	}
}
