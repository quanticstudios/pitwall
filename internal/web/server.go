package web

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

const (
	// Protocol is the version of docs/web-protocol.md this server speaks.
	Protocol = 1
	// DeltaVersion is aide's SESSION_DELTA_VERSION, in every delta.
	DeltaVersion = 1
)

var (
	helloTimeout = 10 * time.Second // a var for tests
	pingInterval = 30 * time.Second // how often WebSocket connections send opPing; a var for tests
	pongTimeout  = 60 * time.Second // read deadline refreshed on every received WebSocket frame; a var for tests
)

// Server serves the web protocol at /ws: it checks Host and Origin before
// the upgrade, then the token in hello. Commands other than the
// subscriptions get unsupported until ENG-2696 adds them.
type Server struct {
	// Token is the token hello must carry. It is read on every hello, so
	// a rotated token works at once. nil takes only Client's tokens.
	Token func() (string, error)
	// GitWrite is the token that also carries the git.write scope (git.go),
	// read on every hello; nil or "" grants it to no one.
	GitWrite func() (string, error)
	// FleetAct is GitWrite for the fleet.act scope (fleet_act.go).
	FleetAct func() (string, error)
	// Scopes is the token of each other scope granted (scopes.go), read on
	// every hello; nil grants none.
	Scopes  func() (map[string]string, error)
	Version string // pitwall's, for welcome
	// Client, when set, is the bundle Handler serves at /, and hello also
	// takes the tokens its sessions were given.
	Client *Client
	// OpenPath is the code file /_pitwall/open redeems for a session.
	OpenPath string
	Chats    Chats // what subscriptions stream; nil serves none
	// Usage, when set, answers readUsage with the plan limits and
	// the calls since since.
	Usage func(since time.Time) Usage
	// Control serves the control commands (control.go); nil serves none.
	// Only the daemon's own socket sets it.
	Control Control
	// Fleet reads plans on both transports. Only Control on the socket can change them.
	Fleet FleetReader
	// HostCheck answers hostCheck on both transports without mutating the daemon.
	HostCheck HostChecker
	// Diag answers the read-only diagnostics and config reads (diag.go) on
	// both transports; nil serves none.
	Diag Diagnostics

	mu     sync.Mutex
	conns  map[*conn]bool
	ctl    map[*conn]*ctl
	closed bool
}

// Handler serves /ws, and Client's bundle, behind the Host and Origin
// checks.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws", s.ws)
	mux.HandleFunc("POST /_pitwall/upload", s.upload)
	if s.Client != nil {
		mux.Handle("GET /", s.Client.Bundle())
		mux.HandleFunc("GET /_pitwall/bootstrap", s.Client.Bootstrap)
		mux.HandleFunc("GET /_pitwall/open", s.open)
	}
	return local(mux)
}

// WebSocket serves the web protocol without Handler's Host and Origin
// checks, for a server that makes its own, such as the phone page.
func (s *Server) WebSocket() http.Handler { return http.HandlerFunc(s.ws) }

// open trades the one-time code pitwall web open put in the URL for a
// session cookie, and sends the browser on to /, so the page it shows has
// no code in its URL. The code is never logged.
func (s *Server) open(w http.ResponseWriter, r *http.Request) {
	tok := ""
	if s.Token != nil {
		tok, _ = s.Token()
	}
	if tok == "" || redeem(s.OpenPath, r.URL.Query().Get("code"), time.Now()) != nil {
		log.Printf("web: a bad or used open code from %s refused", r.RemoteAddr)
		http.Error(w, "this link opens pitwall once, within a minute: run pitwall web open again", http.StatusUnauthorized)
		return
	}
	s.Client.Start(w, r, tok)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	log.Printf("web: browser session started from %s", r.RemoteAddr)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// local refuses, with 403, a request whose Host is not this listener's
// loopback address (DNS rebinding) or whose Origin is set and is not this
// listener (a page on another site). It sets no CORS headers.
func local(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		port := ""
		if addr != nil {
			_, port, _ = net.SplitHostPort(addr.String())
		}
		if port == "" || r.Host != "127.0.0.1:"+port && r.Host != "localhost:"+port {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://127.0.0.1:"+port && o != "http://localhost:"+port {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	c, err := upgrade(w, r)
	if err != nil {
		return
	}
	s.run(c, r.RemoteAddr)
}

// run serves c from its hello until it ends; from names the peer in logs.
func (s *Server) run(c *conn, from string) {
	pingEvery, pongWait := pingInterval, pongTimeout
	if !s.add(c) {
		c.closeDrain(1001, "daemon exiting")
		return
	}
	defer s.remove(c)
	name, err := s.hello(c, pongWait)
	if err != nil {
		var ce closeErr
		if errors.As(err, &ce) {
			log.Printf("web: %s refused: %q", from, ce.reason)
			c.closeDrain(ce.code, ce.reason)
		}
		return
	}
	log.Printf("web: %q connected from %s", name, from)
	c.name = name
	done := make(chan struct{})
	go func() {
		defer close(c.dead)
		err := s.writer(c, done)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			c.close(1008, "client too slow")
		} else if err != nil {
			c.nc.Close()
		}
	}()
	if !c.lines && pingEvery > 0 {
		go func() {
			t := time.NewTicker(pingEvery)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-c.dead:
					return
				case <-t.C:
					if err := c.write(opPing, nil); err != nil {
						c.nc.Close()
						return
					}
				}
			}
		}()
	}
	err = s.serve(c)
	s.endControl(c)
	close(done)
	if c.lines {
		<-c.dead // a script that sent its commands and closed its end still reads the results
	}
	if s.Chats != nil {
		s.unsubscribeAll(c)
	}
	log.Printf("web: %q disconnected: %v", name, err)
}

func (s *Server) add(c *conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.conns == nil {
		s.conns = map[*conn]bool{}
	}
	s.conns[c] = true
	return true
}

func (s *Server) remove(c *conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	c.nc.Close()
}

// Close ends every connection with 1001 and refuses new ones.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	conns := s.conns
	s.conns = nil
	s.mu.Unlock()
	for c := range conns {
		c.close(1001, "daemon exiting")
	}
}

type hello struct {
	Type     string `json:"type"`
	Protocol int    `json:"protocol"`
	Token    string `json:"token"`
	// ScopeTokens add the scopes of more tokens to the connection. One
	// that carries none adds nothing: welcome's capabilities say what c got.
	ScopeTokens []string `json:"scopeTokens"`
	// Capabilities are what the client asks for beyond protocol 1:
	// "allProviders" and RichChecks.
	Capabilities       []string `json:"capabilities"`
	ExtendedChatFrames bool     `json:"extendedChatFrames"`
	Client             struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"client"`
}

// hello reads the client's hello, checks its token (WebSocket only), then
// its protocol, and answers welcome. It returns the client's name.
func (s *Server) hello(c *conn, pongWait time.Duration) (string, error) {
	c.nc.SetReadDeadline(time.Now().Add(helloTimeout))
	msg, err := c.read()
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return "", closeErr{4003, "no hello within 10s"}
	}
	if err != nil {
		return "", err
	}
	var h hello
	if json.Unmarshal(msg, &h) != nil || h.Type != "hello" {
		return "", closeErr{4000, "expected hello"}
	}
	good := false
	if !c.lines { // the socket has no scopes: any agent can open it
		for i, t := range append([]string{h.Token}, h.ScopeTokens...) {
			c.gitWrite = c.gitWrite || s.gitWrite(t)
			c.fleetAct = c.fleetAct || s.fleetAct(t)
			c.scopes = append(c.scopes, s.scoped(t)...)
			if i == 0 { // only the first token may sign in by its scopes
				good = c.gitWrite || c.fleetAct || len(c.scopes) > 0
			}
		}
	}
	c.richChecks = slices.Contains(h.Capabilities, RichChecks)
	if !c.lines && !good && !s.check(h.Token) { // the socket's folder is its check
		return "", closeErr{4001, "bad token: read web.json again"}
	}
	if h.Protocol != Protocol {
		return "", closeErr{4002, fmt.Sprintf("pitwall speaks protocol %d, client sent %d: update aide or pitwall", Protocol, h.Protocol)}
	}
	c.allProviders = slices.Contains(h.Capabilities, "allProviders")
	c.extendedChatFrames = h.ExtendedChatFrames
	c.sidebar = slices.Contains(h.Capabilities, sidebarCapability)
	c.refs = slices.Contains(h.Capabilities, refsCapability)
	if !c.lines && pongWait > 0 {
		c.readTimeout = pongWait
		c.nc.SetReadDeadline(time.Now().Add(pongWait))
	} else {
		c.nc.SetReadDeadline(time.Time{})
	}
	caps := append(s.capabilities(c.lines), s.worktreeWriteCapabilities(c)...)
	if _, ok := s.Chats.(Sidebar); ok && c.sidebar {
		caps = append(caps, sidebarCommands...)
		caps = append(caps, refsCapability)
	}
	caps = append(caps, s.worktreeWriteCapabilities(c)...)
	caps = append(caps, s.handoffCapabilities(c)...)
	caps = append(caps, s.fleetCapabilities(c)...)
	err = s.send(c, map[string]any{
		"type": "welcome", "protocol": Protocol, "deltaVersion": DeltaVersion,
		"server":       map[string]string{"name": "pitwall", "version": s.Version},
		"capabilities": s.withAccounts(c, s.withScopes(c, s.withFleet(c, s.withFiles(c, s.withGit(c, caps))))),
	})
	return h.Client.Name, err
}

// check reports whether hello's token is web.json's or a session's.
func (s *Server) check(token string) bool {
	if s.Client != nil && s.Client.Check(token) {
		return true
	}
	if s.Token == nil {
		return false
	}
	want, err := s.Token()
	if err != nil {
		log.Printf("web: token: %q", err)
	}
	return err == nil && want != "" && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
}

// capabilities are the commands this server accepts.
func (s *Server) capabilities(lines bool) []string {
	out := []string{}
	if s.Chats != nil {
		out = append([]string{"subscribeSessions", "unsubscribeSessions", "subscribe", "unsubscribe"}, commands...)
		out = append(out, s.extraChatCapabilities()...)
		out = append(out, s.searchCapabilities()...)
		out = append(out, "extendedChatFrames")
		if _, ok := s.Chats.(AttachmentUploader); !lines && ok {
			out = append(out, "uploadAttachments")
		}
		out = append(out, s.worktreeCapabilities()...)
	}
	if s.Usage != nil {
		out = append(out, "readUsage")
	}
	if _, ok := s.Chats.(GitDiffReader); ok {
		out = append(out, gitDiffCommands...)
	}
	if _, ok := s.Chats.(Forge); ok {
		out = append(out, forgeCommands...)
	}
	if s.Fleet != nil {
		out = append(out, fleetReads...)
	}
	if !lines && s.HostCheck != nil {
		out = append(out, "hostCheck")
	}
	if s.Diag != nil {
		out = append(out, diagCommands...)
	}
	if lines && s.Control != nil {
		out = append(out, controlCommands...)
		if _, ok := s.Control.(fleetControl); ok {
			out = append(out, fleetWrites...)
		}
	}
	return out
}

// serve reads commands until the connection ends; the writer sends what
// they answer.
func (s *Server) serve(c *conn) error {
	for {
		if !c.wait() {
			return errors.New("writer stopped")
		}
		msg, err := c.read()
		var ce closeErr
		if errors.As(err, &ce) {
			c.closeDrain(ce.code, ce.reason)
			return err
		}
		if err != nil {
			return err
		}
		var f struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		switch {
		case json.Unmarshal(msg, &f) != nil:
			c.reply(map[string]any{"type": "error", "code": "invalid", "message": "frame is not a JSON object"})
		case f.ID == "":
			c.reply(map[string]any{"type": "error", "code": "invalid", "message": "frame has no id"})
		case s.Chats != nil && (s.command(c, f.Type, f.ID, msg) || s.sidebarCommand(c, f.Type, f.ID, msg) || s.gitDiffCommand(c, f.Type, f.ID, msg) || s.chatCommand(c, f.Type, f.ID, msg) || s.extraChatCommand(c, f.Type, f.ID, msg) || s.searchCommand(c, f.Type, f.ID, msg) || s.forgeCommand(c, f.Type, f.ID, msg) || s.gitCommand(c, f.Type, f.ID, msg) || s.worktreeCommand(c, f.Type, f.ID, msg) || s.cloneCommand(c, f.Type, f.ID, msg) || s.requestCommand(c, f.Type, f.ID, msg) || s.accountCommand(c, f.Type, f.ID, msg) || s.workspaceCommand(c, f.Type, f.ID, msg)):
		case s.usage(c, f.Type, f.ID, msg), s.fleet(c, f.Type, f.ID, msg), s.diag(c, f.Type, f.ID, msg), !c.lines && s.webHostCheck(c, f.Type, f.ID, msg), !c.lines && s.fleetActCommand(c, f.Type, f.ID, msg), c.lines && s.control(c, f.Type, f.ID, msg):
		default:
			c.reply(result(f.ID, "unsupported", fmt.Sprintf("pitwall does not serve %q yet", f.Type)))
		}
	}
}

func (s *Server) send(c *conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.write(opText, data)
}
