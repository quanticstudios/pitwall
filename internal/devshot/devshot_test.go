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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeCDP is a DevTools endpoint that answers the calls drive makes the
// way Chromium does, and after Page.navigate sends events.
type fakeCDP struct {
	onNavigate func()
	t          *testing.T
	events     []string // sent, in order, after Page.navigate's answer
	answers    map[string]string
	mu         sync.Mutex
	calls      []string // method and its params
	// A dialog event blocks the page as Chromium does: nothing more comes
	// until Page.handleJavaScriptDialog.
	dialog bool
	held   []string
	// reply, when set, answers first; ok false falls back to answers.
	reply func(method, session string, params json.RawMessage) (res string, ok bool)
}

// send writes s, or holds it while a dialog is open.
func (f *fakeCDP) send(nc io.Writer, s string) {
	if f.dialog {
		f.held = append(f.held, s)
		return
	}
	writeFrame(nc, opText, []byte(s), false)
	if strings.Contains(s, `"Page.javascriptDialogOpening"`) {
		f.dialog = true
	}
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
		res, ok := "", false
		if f.reply != nil {
			res, ok = f.reply(m.Method, m.SessionID, m.Params)
		}
		if !ok {
			res, ok = f.answers[m.Method]
		}
		if !ok {
			res = `"result":{}`
		}
		ans := `{"id":` + jsonInt(m.ID) + `,` + res
		if m.SessionID != "" {
			ans += `,"sessionId":"` + m.SessionID + `"`
		}
		if m.Method == "Page.handleJavaScriptDialog" {
			f.dialog = false
			writeFrame(nc, opText, []byte(ans+`}`), false)
			held := f.held
			f.held = nil
			for _, h := range held {
				f.send(nc, h)
			}
			continue
		}
		f.send(nc, ans+`}`)
		if m.Method == "Page.navigate" {
			if f.onNavigate != nil {
				f.onNavigate()
			}
			for _, e := range f.events {
				f.send(nc, e)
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

// TestDriveAnswersDialogs: an alert or confirm blocks the page until it
// is answered; drive accepts each and notes it.
func TestDriveAnswersDialogs(t *testing.T) {
	f := &fakeCDP{
		answers: map[string]string{
			"Target.createTarget":    `"result":{"targetId":"T1"}`,
			"Target.attachToTarget":  `"result":{"sessionId":"S1"}`,
			"Page.captureScreenshot": `"result":{"data":"` + base64.StdEncoding.EncodeToString(tinyPNG(t)) + `"}`,
		},
		events: []string{
			`{"method":"Page.javascriptDialogOpening","sessionId":"S1","params":{"url":"http://localhost:5173/","message":"Leave this page?","type":"confirm"}}`,
			`{"method":"Page.loadEventFired","sessionId":"S1","params":{"timestamp":1}}`,
		},
	}
	ws := serveCDP(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := drive(ctx, ws, "http://localhost:5173/")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Errors, []string{"dialog: Leave this page?"}) {
		t.Fatalf("Errors = %q", got.Errors)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.calls, `Page.handleJavaScriptDialog {"accept":true}`) {
		t.Fatalf("the dialog was not accepted: %q", f.calls)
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

// liveBrowser skips t without a browser to start.
func liveBrowser(t *testing.T) {
	t.Helper()
	if findBrowser() == "" || testing.Short() {
		t.Skip("no Chromium")
	}
	if os.Getenv("CI") != "" {
		old := flags
		t.Cleanup(func() { flags = old })
		flags = append(slices.Clone(flags), "--no-sandbox") // why: CI runners' AppArmor refuses Chromium's sandbox; the page is our own, on loopback
	}
}

// hangingPage serves a page whose load never ends.
func hangingPage(t *testing.T) string {
	t.Helper()
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<!doctype html><h1>loading</h1><script src="/never.js"></script>`)
		if r.URL.Path == "/never.js" {
			select {
			case <-stop:
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(func() { close(stop); srv.Close() })
	return srv.URL + "/"
}

// shortTemp points TMPDIR at a new folder short enough for Chromium's
// socket inside a profile inside it, and returns it.
func shortTemp(t *testing.T) string {
	t.Helper()
	tmp, err := os.MkdirTemp("", "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	if !socketFits(filepath.Join(tmp, "pitwall-shot-1234567890")) {
		t.Skipf("TMPDIR %s is too long for Chromium's socket", tmp)
	}
	t.Setenv("TMPDIR", tmp)
	return tmp
}

// TestCaptureHangingPage: a page that never loads ends at Capture's own
// limit whatever the caller's context, and the killed browser leaves
// nothing in TMPDIR.
func TestCaptureHangingPage(t *testing.T) {
	liveBrowser(t)
	page := hangingPage(t)
	tmp := shortTemp(t)
	defer func(l, w time.Duration) { maxCapture, loadWait = l, w }(maxCapture, loadWait)
	maxCapture, loadWait = 2*time.Second, time.Minute
	start := time.Now()
	_, err := Capture(context.Background(), page)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("Capture took %s", d)
	}
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		t.Errorf("the killed browser left %s in TMPDIR", left[0].Name())
	}
}

// TestCaptureShortSocket: Chromium's temp files go in the profile only
// when its socket's path still fits.
func TestCaptureShortSocket(t *testing.T) {
	if !socketFits("/tmp/pitwall-shot-1234567890") {
		t.Fatal("a profile in /tmp is too long")
	}
	if socketFits("/" + strings.Repeat("d", 60) + "/pitwall-shot-1234567890") {
		t.Fatal("a socket over 104 bytes fits")
	}
}

// TestCaptureLive shoots a real page in headless Chromium when one is
// installed.
func TestCaptureLive(t *testing.T) {
	liveBrowser(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<!doctype html><body style="background:#c00"><h1>hi</h1><script src="/gone.js"></script><script>alert("hi"); console.error("broken", 7); setTimeout(() => { throw new Error("late") }, 0)</script></body>`)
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
	for _, w := range []string{"dialog: hi", "console.error: broken 7", "Uncaught Error: late", "HTTP 404 Not Found: " + srv.URL + "/gone.js"} {
		if !strings.Contains(joined, w) {
			t.Errorf("Errors lack %q:\n%s", w, joined)
		}
	}
	if strings.Contains(joined, "favicon") {
		t.Errorf("the browser's own favicon request is not the page's error:\n%s", joined)
	}
}

func TestProjectProfile(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	dir := t.TempDir()
	p, err := ProfilePath(dir)
	if err != nil {
		t.Fatal(err)
	}
	same, _ := ProfilePath(dir + string(os.PathSeparator) + ".")
	other, _ := ProfilePath(t.TempDir())
	if p != same || p == other || filepath.Dir(p) != filepath.Join(state, "pitwall", "browser") || len(filepath.Base(p)) != 64 {
		t.Fatal(p, same, other)
	}
}

func TestConcurrentProjectCaptures(t *testing.T) {
	liveBrowser(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<!doctype html><script>console.error(localStorage.visited || "new");localStorage.visited="returning"</script>`)
	}))
	defer srv.Close()
	results := make(chan string, 2)
	capture := func(project string) {
		shot, err := CaptureProject(t.Context(), srv.URL, project)
		if err != nil {
			results <- err.Error()
			return
		}
		results <- strings.Join(shot.Errors, ",")
	}
	go capture(dir)
	go capture(dir)
	got := []string{<-results, <-results}
	slices.Sort(got)
	if !strings.Contains(got[0], "console.error: new") || !strings.Contains(got[1], "console.error: returning") {
		t.Fatal(got)
	}
	capture("")
	if s := <-results; !strings.Contains(s, "console.error: new") {
		t.Fatal(s)
	}
}

func TestManagedBrowser(t *testing.T) {
	liveBrowser(t)
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	old := openFlags
	defer func() { openFlags = old }()
	openFlags = flags
	project := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ws, err := Open(ctx, project, "about:blank")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		browser := lockOwner(t, project)
		nc, _, err := dialWS(ctx, ws)
		if err == nil {
			writeFrame(nc, opText, []byte(`{"id":1,"method":"Browser.close"}`), true)
			nc.Close()
		}
		// Chromium writes the profile until it exits, which fails t.TempDir's one-shot cleanup.
		for i := 0; browser != nil && browser.Signal(syscall.Signal(0)) == nil; i++ {
			if i == 250 {
				t.Fatal("the browser is still running 5s after Browser.close")
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Windows has no SingletonLock to read the process from, so retry there.
		for range 250 {
			if os.RemoveAll(state) == nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("the browser still writes its profile after 5s")
	}()
	if !strings.HasPrefix(ws, "ws://127.0.0.1:") {
		t.Fatal(ws)
	}
	if again, err := Open(ctx, project, "about:blank"); err != nil || again != ws {
		t.Fatal(again, err)
	}
	if err := Reset(ctx, project); err == nil {
		t.Fatal("reset live browser")
	}
	if _, err := CaptureProject(ctx, "about:blank", project); err != nil {
		t.Fatal(err)
	}
	if status, err := Status(ctx, project); err != nil || status.Endpoint != ws {
		t.Fatal(status, err)
	}
}

// lockOwner is the browser holding project's profile, from its SingletonLock
// link ("host-PID"), or nil where there is none (Windows).
func lockOwner(t *testing.T, project string) *os.Process {
	t.Helper()
	dir, err := ProfilePath(project)
	if err != nil {
		t.Fatal(err)
	}
	link, err := os.Readlink(filepath.Join(dir, "SingletonLock"))
	if err != nil {
		return nil
	}
	pid, err := strconv.Atoi(link[strings.LastIndex(link, "-")+1:])
	if err != nil {
		t.Fatal(link, err)
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCaptureRemovedFolder(t *testing.T) {
	liveBrowser(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	gone := filepath.Join(t.TempDir(), "removed-worktree")
	if _, err := CaptureProject(t.Context(), "about:blank", gone); err != nil {
		t.Fatal(err)
	}
}

func TestStatusReadOnly(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	project := t.TempDir()
	status, err := Status(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(status.Dir)); !os.IsNotExist(err) {
		t.Fatal("status created browser directory")
	}
}

func TestSharedTargetCleanup(t *testing.T) {
	for _, mode := range []string{"success", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			f := &fakeCDP{answers: map[string]string{
				"Target.createTarget":    `"result":{"targetId":"T1"}`,
				"Target.attachToTarget":  `"result":{"sessionId":"S1"}`,
				"Page.captureScreenshot": `"result":{"data":"YQ=="}`,
			}}
			// The user's P0 is in front until the capture's T1 closes and Chromium shows P1.
			closed := false
			f.reply = func(method, session string, params json.RawMessage) (string, bool) {
				switch method {
				case "Target.getTargets":
					return `"result":{"targetInfos":[{"targetId":"W1","type":"service_worker"},{"targetId":"P0","type":"page"},{"targetId":"P1","type":"page"}]}`, true
				case "Target.attachToTarget":
					var p struct{ TargetID string }
					json.Unmarshal(params, &p)
					if p.TargetID != "T1" {
						return `"result":{"sessionId":"S` + p.TargetID + `"}`, true
					}
				case "Target.closeTarget":
					closed = true
				case "Runtime.evaluate":
					if session == "SP0" && !closed || session == "SP1" && closed {
						return `"result":{"result":{"type":"string","value":"visible"}}`, true
					}
					return `"result":{"result":{"type":"string","value":"hidden"}}`, true
				}
				return "", false
			}
			limit := 5 * time.Second
			if mode == "timeout" {
				limit = 200 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			if mode == "success" {
				f.events = []string{`{"method":"Page.loadEventFired","sessionId":"S1"}`}
			}
			if mode == "cancel" {
				f.onNavigate = cancel
			}
			ws := serveCDP(t, f)
			shot, err := withBrowser(ctx, ws, func(c *cdp) (Shot, error) { return c.run(ctx, "about:blank", true) })
			if mode == "success" && (err != nil || string(shot.PNG) != "a") {
				t.Fatal(shot, err)
			}
			if mode != "success" && (ctx.Err() == nil || !errors.Is(err, ctx.Err())) {
				t.Fatal(err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if !slices.Contains(f.calls, `Target.createTarget {"background":true,"url":"about:blank"}`) || !slices.Contains(f.calls, `Target.closeTarget {"targetId":"T1"}`) || slices.Contains(f.calls, "Browser.close") {
				t.Fatal(f.calls)
			}
			if a := slices.Index(f.calls, `Target.activateTarget {"targetId":"T1"}`); mode == "success" && (a < 0 || a > slices.Index(f.calls, `Page.captureScreenshot {"format":"png"}`)) {
				t.Fatal("screenshot of a tab that was not brought to the front:", f.calls)
			}
			if back := slices.Index(f.calls, `Target.activateTarget {"targetId":"P0"}`); back < slices.Index(f.calls, `Target.closeTarget {"targetId":"T1"}`) || slices.Contains(f.calls, `Target.activateTarget {"targetId":"P1"}`) {
				t.Fatal("the user's tab was not brought back after the capture:", f.calls)
			}
		})
	}
}

func TestEndpointLoopback(t *testing.T) {
	dir := t.TempDir()
	ws := serveCDP(t, &fakeCDP{})
	port, _, _ := strings.Cut(strings.TrimPrefix(ws, "ws://127.0.0.1:"), "/")
	valid := port + "\n/devtools/browser/abc"
	for _, value := range []string{"0\n/devtools/browser/abc", "65536\n/devtools/browser/abc", "host:" + valid, port + "\nws://example.org/", port + "\n/devtools/browser/", valid + "/../other", valid + " extra", valid} {
		if err := os.WriteFile(filepath.Join(dir, "DevToolsActivePort"), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		want := ""
		if value == valid {
			want = ws
		}
		if got := endpoint(t.Context(), dir); got != want {
			t.Errorf("%q: %q", value, got)
		}
	}
}

func TestLockProfile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	project := t.TempDir()
	dir, lock, err := lockProfile(t.Context(), project)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := lockProfile(ctx, project); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	probe, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if _, err := Status(probe, project); err != nil || probe.Err() != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Skip(err)
	}
	if _, _, err := lockProfile(probe, project); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatal("accepted symlink")
	}
}

func TestOpenInvalidURL(t *testing.T) {
	old := findBrowser
	defer func() { findBrowser = old }()
	findBrowser = func() string { return "" }
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, page := range []string{"https://", "http://:80", "file:///tmp", "javascript:alert(1)", "about:config", "--no-sandbox"} {
		if _, err := Open(t.Context(), t.TempDir(), page); err == nil || !strings.Contains(err.Error(), "HTTP or HTTPS") {
			t.Error(page, err)
		}
	}
}

func TestFirefoxBackupOutsideDownloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	downloads := filepath.Join(home, "Downloads")
	if err := os.Mkdir(downloads, 0700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(home, "private.json")
	if err := os.WriteFile(backup, []byte(`{"uri":"https://example.org"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(backup, filepath.Join(downloads, "bookmarks.json")); err != nil {
		t.Skip(err)
	}
	if _, err := firefoxBookmarks(); err == nil {
		t.Fatal("read outside Downloads")
	}
}

func TestSharedCancelBlockedWrite(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &cdp{nc: client}
	result := make(chan error, 1)
	go func() { _, err := c.run(ctx, "about:blank", true); result <- err }()
	peer.SetReadDeadline(time.Now().Add(time.Second))
	var header [1]byte
	if _, err := peer.Read(header[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked writing to DevTools")
	}
}
