// Package devshot captures pages and console errors over DevTools using an
// installed Chromium browser. Captures can share a project browser or run headless.
package devshot

import (
	"bufio"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/childproc"
)

// Shot is one capture of a page.
type Shot struct {
	// PNG is the viewport, width by height pixels.
	PNG []byte
	// Errors is what went wrong while the page loaded, in order: each
	// console.error, uncaught exception and HTTP response of 400 or more.
	Errors []string
}

// ErrNoBrowser is Capture's error when no Chromium-family browser is
// installed.
var ErrNoBrowser = errors.New("no Chromium, Chrome, Brave or Edge found: install one to capture pages")

// The viewport, and how long a page has to fire load before it is shot
// anyway and to log errors after it.
const (
	width, height = 1280, 800
	settle        = 500 * time.Millisecond
	closeWait     = 3 * time.Second // for Browser.close before the kill
	maxErrors     = 40
	maxError      = 2000 // bytes of one error
)

// loadWait, and maxCapture, Capture's limit whatever its caller's
// context, are vars for tests.
var (
	loadWait   = 8 * time.Second
	maxCapture = time.Minute
)

// flags start the browser headless, so no window ever opens, with no
// first-run work; a var so tests can add --no-sandbox.
var flags = []string{"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
	"--disable-extensions", "--disable-background-networking", "--disable-sync", "--hide-scrollbars", "--mute-audio",
	fmt.Sprintf("--window-size=%d,%d", width, height)}

// findBrowser is the browser Capture starts, "" for none; a var for tests.
var findBrowser = func() string { return lookBrowser(installed()) }

// lookBrowser is the first Chromium-family browser on PATH, else the
// first of paths that exists.
func lookBrowser(paths []string) string {
	for _, n := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "brave-browser", "brave", "microsoft-edge", "msedge", "chrome"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// installed is where browsers install off PATH on macOS and Windows.
func installed() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"}
	case "windows":
		var out []string
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if dir := os.Getenv(env); dir != "" {
				for _, exe := range []string{`Google\Chrome\Application\chrome.exe`, `BraveSoftware\Brave-Browser\Application\brave.exe`, `Microsoft\Edge\Application\msedge.exe`} {
					out = append(out, filepath.Join(dir, exe))
				}
			}
		}
		return out
	}
	return nil
}

// Capture starts a headless browser with a throwaway profile, loads page
// in it, and returns its screenshot and errors. The browser, its helpers
// and the profile are gone when it returns, ctx's end included.
func Capture(ctx context.Context, page string) (Shot, error) {
	return CaptureProject(ctx, page, "")
}

// CaptureProject reuses the project folder's profile. An empty folder selects a temporary profile.
func CaptureProject(ctx context.Context, page, project string) (Shot, error) {
	ctx, stop := context.WithTimeout(ctx, maxCapture)
	defer stop()
	bin := findBrowser()
	if bin == "" {
		return Shot{}, ErrNoBrowser
	}
	if _, err := os.Stat(project); project != "" && os.IsNotExist(err) {
		project = "" // a removed worktree has no profile to reuse
	}
	if project != "" {
		dir, lock, err := lockProfile(ctx, project)
		if err != nil {
			return Shot{}, err
		}
		defer lock.Close()
		if ws := endpoint(ctx, dir); ws != "" {
			return withBrowser(ctx, ws, func(c *cdp) (Shot, error) { return c.run(ctx, page, true) })
		}
		if err = prepare(dir); err != nil {
			return Shot{}, err
		}
		return headless(ctx, bin, page, dir, true)
	}
	dir, err := os.MkdirTemp("", "pitwall-shot-")
	if err != nil {
		return Shot{}, err
	}
	defer func() {
		for range 40 { // Windows keeps the profile locked while the helpers die
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	return headless(ctx, bin, page, dir, false)
}

func headless(ctx context.Context, bin, page, dir string, persistent bool) (Shot, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return Shot{}, err
	}
	defer r.Close()
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := slices.Clone(flags)
	cmd := exec.CommandContext(bctx, bin, browserArgs(args, dir, "about:blank")...)
	childproc.Bound(cmd) // cancel takes its helpers too
	dieWithParent(cmd)
	cmd.Stderr = w
	if !persistent && socketFits(dir) { // its own temp files go with the profile, even when it is killed
		cmd.Env = append(os.Environ(), "TMPDIR="+dir, "TMP="+dir, "TEMP="+dir)
	}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return Shot{}, fmt.Errorf("start %s: %w", filepath.Base(bin), err)
	}
	exited := make(chan struct{})
	go func() {
		cmd.Wait()
		close(exited)
	}()
	defer func() { // a browser that closed itself took its temp files along; a killed one leaves them
		select {
		case <-exited:
		case <-ctx.Done():
		case <-time.After(closeWait):
		}
		cancel()
		<-exited
		if persistent {
			clearBrowserLock(dir, cmd.Process.Pid)
		}
	}()
	context.AfterFunc(bctx, func() { r.Close() }) // a helper holding stderr open can't block the read
	br := bufio.NewReader(r)
	ws, err := devToolsURL(br)
	if err != nil {
		if ctx.Err() != nil {
			return Shot{}, ctx.Err()
		}
		return Shot{}, fmt.Errorf("%s: %w", filepath.Base(bin), err)
	}
	go io.Copy(io.Discard, br) // a full stderr pipe would stall the browser
	return drive(ctx, ws, page)
}

// socketFits reports whether Chromium's singleton socket, in a temp folder
// it makes inside dir, stays within the 104 bytes macOS allows a socket
// path (Linux allows 108).
func socketFits(dir string) bool {
	return len(dir)+len("/org.chromium.Chromium.XXXXXX/SingletonSocket") < 104
}

// devToolsURL reads the browser's stderr up to the line that gives its
// DevTools address. An exit before it is an error with its last words.
func devToolsURL(br *bufio.Reader) (string, error) {
	var last string
	for {
		line, err := br.ReadString('\n')
		if ws, ok := strings.CutPrefix(strings.TrimSpace(line), "DevTools listening on "); ok {
			return ws, nil
		}
		if s := strings.TrimSpace(line); s != "" {
			last = s
		}
		if err != nil {
			return "", fmt.Errorf("exited before DevTools started: %s", trim(cmp.Or(last, err.Error())))
		}
	}
}

// cdp is a DevTools connection, attached to one page's session.
type cdp struct {
	nc      net.Conn
	msgs    chan []byte
	rerr    error // why msgs closed
	id      atomic.Int64
	session string
	shot    Shot
}

// message is a DevTools answer or event.
type message struct {
	ID        int64           `json:"id"`
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// drive opens a page in the browser whose DevTools endpoint is ws, loads
// page and shoots it.
func drive(ctx context.Context, ws, page string) (Shot, error) {
	return withBrowser(ctx, ws, func(c *cdp) (Shot, error) {
		shot, err := c.run(ctx, page, false)
		c.write(ctx, []byte(`{"id":0,"method":"Browser.close"}`))
		return shot, err
	})
}

func withBrowser(ctx context.Context, ws string, fn func(*cdp) (Shot, error)) (Shot, error) {
	nc, br, err := dialWS(ctx, ws)
	if err != nil {
		return Shot{}, err
	}
	nc.SetDeadline(time.Time{})
	c := &cdp{nc: nc, msgs: make(chan []byte, 64)}
	go func() {
		for {
			p, err := readMessage(br)
			if err != nil {
				c.rerr = err
				close(c.msgs)
				return
			}
			c.msgs <- p
		}
	}()
	defer func() { // let the reader finish once the connection closes
		nc.Close()
		for range c.msgs {
		}
	}()
	shot, err := fn(c)
	if ctx.Err() != nil {
		return Shot{}, ctx.Err()
	}
	return shot, err
}

func (c *cdp) run(ctx context.Context, page string, shared bool) (Shot, error) {
	var shown []string
	if shared {
		shown = c.shownPages(ctx, nil)
	}
	var target struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "Target.createTarget", map[string]any{"url": "about:blank", "background": shared}, &target); err != nil {
		return Shot{}, err
	}
	if shared {
		defer func() {
			c.session = ""
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			c.call(cleanup, "Target.closeTarget", map[string]string{"targetId": target.TargetID}, nil)
			// Chromium shows the closed tab's neighbour, so bring back the user's tab.
			still := c.shownPages(cleanup, shown)
			for _, id := range shown {
				if !slices.Contains(still, id) {
					c.call(cleanup, "Target.activateTarget", map[string]string{"targetId": id}, nil)
				}
			}
		}()
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &att); err != nil {
		return Shot{}, err
	}
	c.session = att.SessionID
	for _, m := range []string{"Page.enable", "Runtime.enable", "Network.enable"} {
		if err := c.call(ctx, m, nil, nil); err != nil {
			return Shot{}, err
		}
	}
	if err := c.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 1, "mobile": false}, nil); err != nil {
		return Shot{}, err
	}
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	if err := c.call(ctx, "Page.navigate", map[string]any{"url": page}, &nav); err != nil {
		return Shot{}, err
	}
	if nav.ErrorText != "" {
		return Shot{}, fmt.Errorf("can't load %s: %s", page, nav.ErrorText)
	}
	if err := c.events(ctx, loadWait, "Page.loadEventFired"); err != nil {
		return Shot{}, err
	}
	if err := c.events(ctx, settle, ""); err != nil {
		return Shot{}, err
	}
	var pic struct {
		Data string `json:"data"`
	}
	if shared { // a visible browser draws no frames for a background tab, so the screenshot would wait forever
		session := c.session
		c.session = ""
		err := c.call(ctx, "Target.activateTarget", map[string]string{"targetId": target.TargetID}, nil)
		c.session = session
		if err != nil {
			return Shot{}, err
		}
	}
	if err := c.call(ctx, "Page.captureScreenshot", map[string]any{"format": "png"}, &pic); err != nil {
		return Shot{}, err
	}
	b, err := base64.StdEncoding.DecodeString(pic.Data)
	if err != nil || len(b) == 0 {
		return Shot{}, errors.New("the browser sent no screenshot")
	}
	c.shot.PNG = b
	return c.shot, nil
}

// shownPages is which of ids, or of all pages when ids is nil, are on
// screen: DevTools has no flag for a window's front tab, so each page is asked.
func (c *cdp) shownPages(ctx context.Context, ids []string) []string {
	session := c.session
	defer func() { c.session = session }()
	c.session = ""
	if ids == nil {
		var list struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
			} `json:"targetInfos"`
		}
		if c.call(ctx, "Target.getTargets", nil, &list) != nil {
			return nil
		}
		for _, t := range list.TargetInfos {
			if t.Type == "page" {
				ids = append(ids, t.TargetID)
			}
		}
	}
	var shown []string
	for _, id := range ids {
		var att struct {
			SessionID string `json:"sessionId"`
		}
		if c.call(ctx, "Target.attachToTarget", map[string]any{"targetId": id, "flatten": true}, &att) != nil {
			continue
		}
		var r struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		c.session = att.SessionID
		ask, cancel := context.WithTimeout(ctx, 500*time.Millisecond) // a frozen tab never answers
		err := c.call(ask, "Runtime.evaluate", map[string]any{"expression": "document.visibilityState", "returnByValue": true}, &r)
		cancel()
		c.session = ""
		c.call(ctx, "Target.detachFromTarget", map[string]string{"sessionId": att.SessionID}, nil)
		if err == nil && r.Result.Value == "visible" {
			shown = append(shown, id)
		}
	}
	return shown
}

// Interrupt a blocked write without closing the connection needed by Target.closeTarget.
func (c *cdp) write(ctx context.Context, b []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		c.nc.SetWriteDeadline(time.Now())
		close(done)
	})
	err := writeFrame(c.nc, opText, b, true)
	if !stop() {
		<-done
		c.nc.SetWriteDeadline(time.Time{})
		if err != nil {
			return ctx.Err()
		}
	}
	return err
}

// call sends method to the page's session, once attached, and decodes
// its result into out, taking the events that come before the answer.
func (c *cdp) call(ctx context.Context, method string, params, out any) error {
	id := c.id.Add(1)
	m := map[string]any{"id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	if c.session != "" {
		m["sessionId"] = c.session
	}
	b, _ := json.Marshal(m)
	if err := c.write(ctx, b); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case p, ok := <-c.msgs:
			if !ok {
				return fmt.Errorf("%s: DevTools closed: %v", method, c.rerr)
			}
			var r message
			if json.Unmarshal(p, &r) != nil {
				continue
			}
			if r.ID != id {
				c.event(ctx, r)
				continue
			}
			if r.Error != nil {
				return fmt.Errorf("%s: %s", method, r.Error.Message)
			}
			if out != nil {
				return json.Unmarshal(r.Result, out)
			}
			return nil
		}
	}
}

// events takes events for up to d, or until one named until comes.
func (c *cdp) events(ctx context.Context, d time.Duration, until string) error {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		case p, ok := <-c.msgs:
			if !ok {
				return fmt.Errorf("DevTools closed: %v", c.rerr)
			}
			var r message
			if json.Unmarshal(p, &r) != nil {
				continue
			}
			c.event(ctx, r)
			if until != "" && r.Method == until && r.SessionID == c.session {
				return nil
			}
		}
	}
}

// remoteObject is a console argument or a thrown value.
type remoteObject struct {
	Type        string          `json:"type"`
	Value       json.RawMessage `json:"value"`
	Unserial    string          `json:"unserializableValue"`
	Description string          `json:"description"`
}

func (o remoteObject) String() string {
	var s string
	if json.Unmarshal(o.Value, &s) == nil {
		return s
	}
	switch {
	case len(o.Value) > 0:
		return string(o.Value)
	case o.Unserial != "":
		return o.Unserial
	case o.Description != "":
		return o.Description
	}
	return o.Type
}

// event notes what went wrong in the page's session, and answers its
// dialogs.
func (c *cdp) event(ctx context.Context, m message) {
	if m.SessionID != c.session || c.session == "" {
		return
	}
	var line string
	switch m.Method {
	case "Runtime.consoleAPICalled":
		var p struct {
			Type string         `json:"type"`
			Args []remoteObject `json:"args"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.Type != "error" {
			return
		}
		args := make([]string, len(p.Args))
		for i, a := range p.Args {
			args[i] = a.String()
		}
		line = "console.error: " + strings.Join(args, " ")
	case "Runtime.exceptionThrown":
		var p struct {
			Details struct {
				Text      string        `json:"text"`
				Exception *remoteObject `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return
		}
		line = p.Details.Text
		if e := p.Details.Exception; e != nil && e.Description != "" {
			line = "Uncaught " + e.Description
		}
	case "Page.javascriptDialogOpening":
		// The page waits on an alert, confirm or prompt until it is
		// answered, so load and the shot would never come. The answer's
		// reply is skipped like any id call isn't waiting for.
		var p struct {
			Message string `json:"message"`
		}
		json.Unmarshal(m.Params, &p)
		b, _ := json.Marshal(map[string]any{"id": c.id.Add(1), "method": "Page.handleJavaScriptDialog", "params": map[string]any{"accept": true}, "sessionId": c.session})
		c.write(ctx, b)
		line = "dialog: " + p.Message
	case "Network.responseReceived":
		var p struct {
			Response struct {
				URL        string `json:"url"`
				Status     int    `json:"status"`
				StatusText string `json:"statusText"`
			} `json:"response"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.Response.Status < 400 {
			return
		}
		if u, err := url.Parse(p.Response.URL); err == nil && u.Path == "/favicon.ico" {
			return // the browser asks for it on its own; a page without one isn't broken
		}
		line = fmt.Sprintf("HTTP %d", p.Response.Status)
		if p.Response.StatusText != "" {
			line += " " + p.Response.StatusText
		}
		line += ": " + p.Response.URL
	default:
		return
	}
	if len(c.shot.Errors) < maxErrors {
		c.shot.Errors = append(c.shot.Errors, trim(line))
	}
}

// trim cuts s to maxError bytes on a rune boundary.
func trim(s string) string {
	if len(s) <= maxError {
		return s
	}
	s = s[:maxError]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}
