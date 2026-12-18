package devshot

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCDP is a DevTools endpoint that answers the calls drive makes the
// way Chromium does, and after Page.navigate sends events.
type fakeCDP struct {
	t       *testing.T
	events  []string // sent, in order, after Page.navigate's answer
	answers map[string]string
	mu      sync.Mutex
	calls   []string // method and its params
}

func (f *fakeCDP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Upgrade") != "websocket" {
		http.Error(w, "not a websocket", http.StatusBadRequest)
		return
	}
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + wsGUID))
	nc, brw, err := w.(http.Hijacker).Hijack()
	if err != nil {
		f.t.Error(err)
		return
	}
	defer nc.Close()
	io.WriteString(nc, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+base64.StdEncoding.EncodeToString(sum[:])+"\r\n\r\n")
	for {
		p, err := readMessage(brw.Reader)
		if err != nil {
			return
		}
		var m struct {
			ID        int64           `json:"id"`
			Method    string          `json:"method"`
			SessionID string          `json:"sessionId"`
			Params    json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(p, &m); err != nil {
			f.t.Errorf("bad message %q: %v", p, err)
			return
		}
		f.mu.Lock()
		f.calls = append(f.calls, strings.TrimSpace(m.Method+" "+string(m.Params)))
		f.mu.Unlock()
		res, ok := f.answers[m.Method]
		if !ok {
			res = `"result":{}`
		}
		ans := `{"id":` + jsonInt(m.ID) + `,` + res
		if m.SessionID != "" {
			ans += `,"sessionId":"` + m.SessionID + `"`
		}
		writeFrame(nc, opText, []byte(ans+`}`), false)
		if m.Method == "Page.navigate" {
			for _, e := range f.events {
				writeFrame(nc, opText, []byte(e), false)
			}
		}
	}
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }

// tinyPNG is a 2x2 picture.
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func serveCDP(t *testing.T, f *fakeCDP) string {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/browser/abc"
}

func TestDriveCollectsPageErrorsAndShot(t *testing.T) {
	shot := tinyPNG(t)
	f := &fakeCDP{
		answers: map[string]string{
			"Target.createTarget":    `"result":{"targetId":"T1"}`,
			"Target.attachToTarget":  `"result":{"sessionId":"S1"}`,
			"Page.navigate":          `"result":{"frameId":"F1","loaderId":"L1"}`,
			"Page.captureScreenshot": `"result":{"data":"` + base64.StdEncoding.EncodeToString(shot) + `"}`,
		},
		events: []string{
			`{"method":"Runtime.consoleAPICalled","sessionId":"S1","params":{"type":"log","args":[{"type":"string","value":"hello"}]}}`,
			`{"method":"Runtime.consoleAPICalled","sessionId":"S1","params":{"type":"error","args":[{"type":"string","value":"boom"},{"type":"number","value":42},{"type":"object","description":"Error: deep"}]}}`,
			`{"method":"Runtime.exceptionThrown","sessionId":"S1","params":{"exceptionDetails":{"text":"Uncaught","exception":{"type":"object","description":"TypeError: x is undefined\n    at app.js:3:7"}}}}`,
			`{"method":"Runtime.exceptionThrown","sessionId":"S1","params":{"exceptionDetails":{"text":"Uncaught SyntaxError: Unexpected token"}}}`,
			`{"method":"Network.responseReceived","sessionId":"S1","params":{"type":"Script","response":{"url":"http://localhost:5173/missing.js","status":404,"statusText":"Not Found"}}}`,
			`{"method":"Network.responseReceived","sessionId":"S1","params":{"type":"Fetch","response":{"url":"http://localhost:5173/api/x","status":500,"statusText":""}}}`,
			`{"method":"Network.responseReceived","sessionId":"S1","params":{"type":"Document","response":{"url":"http://localhost:5173/","status":200,"statusText":"OK"}}}`,
			`{"method":"Network.responseReceived","sessionId":"S1","params":{"type":"Other","response":{"url":"http://localhost:5173/favicon.ico","status":404,"statusText":"Not Found"}}}`,
			`{"method":"Runtime.consoleAPICalled","sessionId":"OTHER","params":{"type":"error","args":[{"type":"string","value":"another tab"}]}}`,
			`{"method":"Page.loadEventFired","sessionId":"S1","params":{"timestamp":1}}`,
		},
	}
	ws := serveCDP(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, err := drive(ctx, ws, "http://localhost:5173/settings")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.PNG, shot) {
		t.Fatalf("PNG = %d bytes, want the screenshot's %d", len(got.PNG), len(shot))
	}
	want := []string{
		"console.error: boom 42 Error: deep",
		"Uncaught TypeError: x is undefined\n    at app.js:3:7",
		"Uncaught SyntaxError: Unexpected token",
		"HTTP 404 Not Found: http://localhost:5173/missing.js",
		"HTTP 500: http://localhost:5173/api/x",
	}
	if !slices.Equal(got.Errors, want) {
		t.Fatalf("Errors =\n%q\nwant\n%q", got.Errors, want)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.ContainsFunc(f.calls, func(c string) bool {
		return strings.HasPrefix(c, "Page.navigate ") && strings.Contains(c, `"url":"http://localhost:5173/settings"`)
	}) {
		t.Fatalf("no navigate to the page: %q", f.calls)
	}
}

func TestDriveNavigateFailure(t *testing.T) {
	f := &fakeCDP{answers: map[string]string{
		"Target.createTarget":   `"result":{"targetId":"T1"}`,
		"Target.attachToTarget": `"result":{"sessionId":"S1"}`,
		"Page.navigate":         `"result":{"frameId":"F1","errorText":"net::ERR_CONNECTION_REFUSED"}`,
	}}
	ws := serveCDP(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := drive(ctx, ws, "http://localhost:1/")
	if err == nil || !strings.Contains(err.Error(), "net::ERR_CONNECTION_REFUSED") {
		t.Fatalf("err = %v, want the load's error", err)
	}
}

func TestDriveProtocolError(t *testing.T) {
	f := &fakeCDP{answers: map[string]string{
		"Target.createTarget": `"error":{"code":-32000,"message":"Target closed"}`,
	}}
	ws := serveCDP(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := drive(ctx, ws, "http://localhost:1/")
	if err == nil || !strings.Contains(err.Error(), "Target closed") {
		t.Fatalf("err = %v, want the browser's error", err)
	}
}

// A page that never fires load is still shot once loadWait passes.
func TestDriveShootsWithoutLoad(t *testing.T) {
	defer func(d time.Duration) { loadWait = d }(loadWait)
	loadWait = 50 * time.Millisecond
	f := &fakeCDP{answers: map[string]string{
		"Target.createTarget":    `"result":{"targetId":"T1"}`,
		"Target.attachToTarget":  `"result":{"sessionId":"S1"}`,
		"Page.captureScreenshot": `"result":{"data":"` + base64.StdEncoding.EncodeToString(tinyPNG(t)) + `"}`,
	}}
	ws := serveCDP(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, err := drive(ctx, ws, "http://localhost:1/")
	if err != nil || len(got.PNG) == 0 {
		t.Fatalf("drive = %d bytes, %v", len(got.PNG), err)
	}
}

func TestDriveHonoursContext(t *testing.T) {
	f := &fakeCDP{answers: map[string]string{
		"Target.createTarget":   `"result":{"targetId":"T1"}`,
		"Target.attachToTarget": `"result":{"sessionId":"S1"}`,
	}}
	ws := serveCDP(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := drive(ctx, ws, "http://localhost:1/") // loadWait outlasts ctx
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("drive took %s past its deadline", d)
	}
}

func TestCaptureWithoutBrowser(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	defer func(f func() string) { findBrowser = f }(findBrowser)
	findBrowser = func() string { return lookBrowser(nil) }
	_, err := Capture(context.Background(), "http://localhost:1/")
	if !errors.Is(err, ErrNoBrowser) {
		t.Fatalf("err = %v, want ErrNoBrowser", err)
	}
}

func TestDevToolsURL(t *testing.T) {
	stderr := "[1:2:ERROR:foo.cc] something\n\nDevTools listening on ws://127.0.0.1:41234/devtools/browser/9f2e\nmore\n"
	got, err := devToolsURL(bufio.NewReader(strings.NewReader(stderr)))
	if err != nil || got != "ws://127.0.0.1:41234/devtools/browser/9f2e" {
		t.Fatalf("devToolsURL = %q, %v", got, err)
	}
	_, err = devToolsURL(bufio.NewReader(strings.NewReader("crashed\n")))
	if err == nil || !strings.Contains(err.Error(), "crashed") {
		t.Fatalf("err = %v, want what the browser said", err)
	}
}

// TestCaptureLive shoots a real page in headless Chromium when one is
// installed.
func TestCaptureLive(t *testing.T) {
	if findBrowser() == "" || testing.Short() {
		t.Skip("no Chromium")
	}
	if os.Getenv("CI") != "" {
		defer func(f []string) { flags = f }(flags)
		flags = append(slices.Clone(flags), "--no-sandbox") // why: CI runners' AppArmor refuses Chromium's sandbox; the page is our own, on loopback
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<!doctype html><body style="background:#c00"><h1>hi</h1><script src="/gone.js"></script><script>console.error("broken", 7); setTimeout(() => { throw new Error("late") }, 0)</script></body>`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, err := Capture(ctx, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		t.Errorf("Capture left %s behind", left[0].Name())
	}
	img, err := png.Decode(bytes.NewReader(got.PNG))
	if err != nil {
		t.Fatalf("not a PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != width || b.Dy() != height {
		t.Fatalf("shot is %v, want %dx%d", b, width, height)
	}
	joined := strings.Join(got.Errors, "\n")
	for _, w := range []string{"console.error: broken 7", "Uncaught Error: late", "HTTP 404 Not Found: " + srv.URL + "/gone.js"} {
		if !strings.Contains(joined, w) {
			t.Errorf("Errors lack %q:\n%s", w, joined)
		}
	}
	if strings.Contains(joined, "favicon") {
		t.Errorf("the browser's own favicon request is not the page's error:\n%s", joined)
	}
}
