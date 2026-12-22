package remote

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/web"
)

// call makes one request to h and returns the status and body.
func call(t *testing.T, h http.Handler, method, path, token, body string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	b, _ := io.ReadAll(w.Result().Body)
	return w.Code, string(b)
}

func newServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	s := &Server{
		Dir:    t.TempDir(),
		Items:  func() []Item { return []Item{{Pane: "p1", Detail: "Run the tests"}} },
		Answer: func(string, int64, bool) error { return nil },
		Reply:  func(string, int64, string) error { return nil },
	}
	return s, s.Handler()
}

func pairDevice(t *testing.T, s *Server, h http.Handler, name string) (token string) {
	t.Helper()
	code, err := Pair(s.Dir, name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	st, body := call(t, h, "POST", "/api/pair", "", `{"code":"`+code+`"}`)
	if st != 200 {
		t.Fatalf("pair: %d %s", st, body)
	}
	var r struct{ Token, Device string }
	json.Unmarshal([]byte(body), &r)
	if r.Token == "" || r.Device == "" {
		t.Fatalf("pair reply %s", body)
	}
	return r.Token
}

func TestTabSettings(t *testing.T) {
	st := model.State{
		Sessions:   []model.Session{{ID: "s", Name: "main"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Chat: "c"}},
		Chats:      []model.Chat{{ID: "c", Provider: model.ProviderClaude, Model: "opus[1m]", Effort: "high"}},
	}
	tab, ok := tabOf(st, st.Sessions[0], st.Workspaces[0])
	if !ok || tab.Model != "opus[1m]" || tab.Effort != "high" {
		t.Fatalf("tab %+v, ok %v", tab, ok)
	}
	b, err := json.Marshal(tab)
	if err != nil || !strings.Contains(string(b), `"model":"opus[1m]"`) {
		t.Fatalf("wire %s, %v", b, err)
	}
}

func TestPairThenToken(t *testing.T) {
	s, h := newServer(t)
	if st, _ := call(t, h, "GET", "/api/items", "", ""); st != 401 {
		t.Fatalf("no token: %d", st)
	}
	code, err := Pair(s.Dir, "pixel", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token := redeemCode(t, h, code)
	st, body := call(t, h, "GET", "/api/items", token, "")
	if st != 200 || !strings.Contains(body, "Run the tests") || !strings.Contains(body, `"device":"pixel"`) {
		t.Fatalf("items: %d %s", st, body)
	}
	// The code works once.
	if st, _ := call(t, h, "POST", "/api/pair", "", `{"code":"`+code+`"}`); st != 401 {
		t.Fatalf("second use of a code: %d", st)
	}
	// Neither the token nor the code is on disk, only their hashes.
	filepath.WalkDir(s.Dir, func(p string, e os.DirEntry, err error) error {
		if e != nil && !e.IsDir() {
			data, _ := os.ReadFile(p)
			_, secret, _ := strings.Cut(token, ".")
			if strings.Contains(string(data), secret) || strings.Contains(string(data), code) {
				t.Errorf("%s holds a secret", p)
			}
			if fi, _ := os.Stat(p); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
				t.Errorf("%s mode %v", p, fi.Mode().Perm())
			}
		}
		return nil
	})
	// An expired code pairs nothing.
	code, _ = Pair(s.Dir, "old", time.Now().Add(-PairTTL-time.Second))
	if st, _ := call(t, h, "POST", "/api/pair", "", `{"code":"`+code+`"}`); st != 401 {
		t.Fatalf("expired code: %d", st)
	}
	// A taken name gets a number.
	pairDevice(t, s, h, "pixel")
	devs, _ := Devices(s.Dir)
	if len(devs) != 2 || devs[0].Name != "pixel" || devs[1].Name != "pixel 2" {
		t.Fatalf("devices %+v", devs)
	}
}

func redeemCode(t *testing.T, h http.Handler, code string) string {
	t.Helper()
	st, body := call(t, h, "POST", "/api/pair", "", `{"code":"`+code+`"}`)
	if st != 200 {
		t.Fatalf("pair: %d %s", st, body)
	}
	var r struct{ Token string }
	json.Unmarshal([]byte(body), &r)
	return r.Token
}

func TestBadTokenLimited(t *testing.T) {
	s, h := newServer(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	token := pairDevice(t, s, h, "")
	id, _, _ := strings.Cut(token, ".")
	for i, bad := range []string{"nope", id + ".wrong", "../../x.y", token + "x", strings.ToUpper(token)} {
		if st, _ := call(t, h, "GET", "/api/items", bad, ""); st != 401 {
			t.Fatalf("bad token %d: %d", i, st)
		}
	}
	for range maxFails - 5 {
		call(t, h, "POST", "/api/pair", "", `{"code":"AAAA"}`)
	}
	// Now every attempt is refused, the good token too, until a minute
	// has passed since the oldest failure.
	if st, _ := call(t, h, "GET", "/api/items", token, ""); st != 429 {
		t.Fatalf("good token while limited: %d", st)
	}
	if st, _ := call(t, h, "POST", "/api/pair", "", `{"code":"AAAA"}`); st != 429 {
		t.Fatalf("pairing while limited: %d", st)
	}
	now = now.Add(failWindow)
	if st, _ := call(t, h, "GET", "/api/items", token, ""); st != 200 {
		t.Fatalf("good token after the window: %d", st)
	}
}

func TestRevoke(t *testing.T) {
	s, h := newServer(t)
	a := pairDevice(t, s, h, "a")
	b := pairDevice(t, s, h, "b")
	if _, err := Revoke(s.Dir, "a"); err != nil {
		t.Fatal(err)
	}
	if st, _ := call(t, h, "GET", "/api/items", a, ""); st != 401 {
		t.Fatalf("revoked token: %d", st)
	}
	if st, _ := call(t, h, "POST", "/api/answer", a, `{"pane":"p1","allow":true}`); st != 401 {
		t.Fatalf("revoked token answers: %d", st)
	}
	if st, _ := call(t, h, "GET", "/api/items", b, ""); st != 200 {
		t.Fatalf("other device: %d", st)
	}
	devs, _ := Devices(s.Dir)
	if _, err := Revoke(s.Dir, devs[0].ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := call(t, h, "GET", "/api/items", b, ""); st != 401 {
		t.Fatalf("token revoked by id: %d", st)
	}
	if _, err := Revoke(s.Dir, "a"); err == nil {
		t.Fatal("revoked a device twice")
	}
}

// TestRevokeIDFirst: an id names its own device even when an older device is
// named that id, so unpair never revokes another phone.
func TestRevokeIDFirst(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	pairAt := func(name string, at time.Time) Device {
		code, err := Pair(dir, name, at)
		if err != nil {
			t.Fatal(err)
		}
		_, d, err := redeem(dir, code, at)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a := pairAt("a", now)
	pairAt(a.ID, now.Add(-time.Hour)) // older, so listed first
	if d, err := Revoke(dir, a.ID); err != nil || d.Name != "a" {
		t.Fatalf("revoked %+v, %v", d, err)
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"fix the tests":                   "fix the tests",
		"a\x1b[201~\x03rm -rf /\x1b[200~": "a[201~rm -rf /[200~",
		"line one\r\nline two\rthree":     "line one\nline two\nthree",
		"tab\there\x7f\u009b31m\x00":      "tab here31m",
		"  \x1b  ":                        "",
		"bad \xff utf8":                   "bad  utf8",
	} {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPage(t *testing.T) {
	_, h := newServer(t)
	r := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `<script src="app.js">`) ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("page: %d %v", w.Code, w.Header())
	}
	if st, body := call(t, h, "GET", "/app.js", "", ""); st != 200 || !strings.Contains(body, "textContent") || strings.Contains(body, "innerHTML") {
		t.Fatalf("app.js: %d", st)
	} else if !strings.Contains(body, "Object.hasOwn(FACE_GLYPHS") || !strings.Contains(body, "Object.hasOwn(FAMILY_BADGE") {
		t.Fatalf("app.js must guard FACE_GLYPHS and FAMILY_BADGE lookups with Object.hasOwn")
	}
}

func TestAppJSGlyphPrototypeSafe(t *testing.T) {
	_, h := newServer(t)
	st, body := call(t, h, "GET", "/app.js", "", "")
	if st != 200 {
		t.Fatalf("GET /app.js = %d", st)
	}
	start := strings.Index(body, "const faceBlobs = new Map();")
	end := strings.Index(body, "function pillOf(")
	if start < 0 || end <= start {
		t.Fatalf("could not locate face helpers in app.js")
	}
	snippet := body[start:end]
	if !strings.Contains(snippet, "Object.hasOwn(FACE_GLYPHS") || !strings.Contains(snippet, "Object.hasOwn(FAMILY_BADGE") {
		t.Fatal("face helpers missing Object.hasOwn guard")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return // static Object.hasOwn check above already ran
	}
	script := `
const mk = (tag) => ({
  tag, attrs: {}, children: [], textContent: '',
  setAttribute(k, v) { this.attrs[k] = v; },
  append(...xs) { this.children.push(...xs); },
});
globalThis.document = { createElementNS: (_, tag) => mk(tag), createElement: (tag) => mk(tag) };
globalThis.el = (tag, cls) => { const n = mk(tag); n.className = cls; return n; };
globalThis.authHeaders = () => ({});
globalThis.renderList = () => {};
` + snippet + `
for (const bad of ['__proto__', 'constructor', 'toString', 'valueOf']) {
  const svg = glyphFaceSVG({ name: 'custom', color: '#2BB3B1', glyph: bad });
  const textNode = svg.children.find((c) => c.tag === 'text');
  if (!textNode || textNode.textContent !== 'CU') throw new Error('expected initials fallback for ' + bad);
  const wrap = faceEl({ name: 'custom', color: '#2BB3B1', glyph: bad }, bad);
  if (wrap.children.length !== 1) throw new Error('unexpected badge rendered for prototype key ' + bad);
}
const ok = faceEl({ name: 'designer', color: '#CF8A28', glyph: 'pen' }, 'claude');
if (ok.children.length !== 2) throw new Error('expected face + claude badge');
`
	cmd := exec.Command(node, "-e", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node prototype check failed: %v\n%s", err, out)
	}
}

func TestItems(t *testing.T) {
	now := time.Now()
	st := model.State{
		Sessions:   []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Label: "fix auth"}},
		Activities: []model.Activity{
			{PaneID: "a", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: now},
			{PaneID: "b", WorkspaceID: "w", Provider: model.ProviderCodex, State: model.StateCompleted, Detail: "done", UpdatedAt: now},
			{PaneID: "c", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StatePendingApproval, Detail: "Push", UpdatedAt: now},
			{PaneID: "d", WorkspaceID: "w", Provider: model.ProviderPi, State: model.StatePendingApproval, UpdatedAt: now},
		},
	}
	got := Items(st)
	if len(got) != 3 || got[0].Pane != "c" || got[2].Pane != "b" {
		t.Fatalf("items %+v", got)
	}
	c := got[0]
	if !c.Answer || c.Reply || c.Tab != "fix auth" || c.Session != "work" || c.At != now.UnixNano() {
		t.Errorf("approval %+v", c)
	}
	if got[1].Answer { // no known prompt keys for pi
		t.Errorf("pi approval %+v", got[1])
	}
	if b := got[2]; b.Answer || !b.Reply || b.Label != "Done" {
		t.Errorf("done %+v", b)
	}
	st.PRs = map[string]model.PR{"w": {Number: 7, State: model.PROpen}}
	if b := Items(st)[2]; b.State != string(model.StatePROpen) || b.Label != "PR open" || !b.Reply {
		t.Errorf("done with an open pull request %+v", b)
	}
	if n := NoticeOf(st, st.Activities[1]); n.State != string(model.StatePROpen) || !strings.HasPrefix(n.Body, "PR open") {
		t.Errorf("notice %+v", n)
	}
	// A chat's approval is answered through its Requests, not the pane's keys.
	st.Chats = []model.Chat{{ID: "c"}}
	if c := Items(st)[0]; c.Pane != "c" || c.Answer || c.Reply {
		t.Errorf("chat approval %+v", c)
	}
}

func TestCertAndURL(t *testing.T) {
	dir := t.TempDir()
	_, fp, err := Cert(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, again, err := Cert(dir); err != nil || again != fp || len(fp) != 95 {
		t.Fatalf("second load %q, %v; first %q", again, err, fp)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "tls.pem")); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("tls.pem mode %v", fi.Mode().Perm())
	}
	for _, tc := range []struct {
		s    config.RemoteSettings
		want string
	}{
		{config.RemoteSettings{Listen: "127.0.0.1:7777"}, "http://127.0.0.1:7777/"},
		{config.RemoteSettings{Listen: "127.0.0.1:7777", URL: "https://box.ts.net/"}, "https://box.ts.net/"},
		{config.RemoteSettings{Listen: "[::1]:9000", TLS: true}, "https://[::1]:9000/"},
	} {
		if got := URL(tc.s); got != tc.want {
			t.Errorf("URL(%+v) = %q, want %q", tc.s, got, tc.want)
		}
	}
	if got := URL(config.RemoteSettings{Listen: "0.0.0.0:7777", TLS: true}); strings.Contains(got, "0.0.0.0") || !strings.HasPrefix(got, "https://") {
		t.Errorf("unspecified host: %q", got)
	}
	if got := PairURL(config.RemoteSettings{Listen: "127.0.0.1:7777"}, "ABC"); got != "http://127.0.0.1:7777/#pair=ABC" {
		t.Errorf("PairURL = %q", got)
	}
}

// A paired device opens the web client with its token and gets a session
// cookie; the session gets the bundle, its bootstrap and /ws until the
// device is revoked.
func TestWebClient(t *testing.T) {
	s, _ := newServer(t)
	bundle := t.TempDir()
	os.WriteFile(filepath.Join(bundle, "index.html"), []byte("fixture"), 0o644)
	s.Web = &web.Client{Dir: bundle, Live: func(id string) bool { return Paired(s.Dir, id) }}
	s.WS = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ws") })
	h := s.Handler()
	token := pairDevice(t, s, h, "pixel")
	if _, body := call(t, h, "GET", "/api/items", token, ""); !strings.Contains(body, `"web":true`) {
		t.Fatalf("items: %s", body)
	}
	req := func(method, path, cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if st, _ := call(t, h, "POST", "/api/web", "", ""); st != 401 {
		t.Fatalf("web without a token: %d", st)
	}
	if w := req("GET", "/app/", "", ""); w.Code != 401 {
		t.Fatalf("bundle without a session: %d", w.Code)
	}
	r := httptest.NewRequest("POST", "/api/web", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	cks := w.Result().Cookies()
	if w.Code != 200 || len(cks) != 1 || !cks[0].HttpOnly || strings.Contains(cks[0].Value, token) || !strings.Contains(w.Body.String(), `"/app/"`) {
		t.Fatalf("web: %d %v %s", w.Code, cks, w.Body)
	}
	cookie := cks[0].Name + "=" + cks[0].Value
	if w := req("GET", "/app/", cookie, ""); w.Code != 200 || w.Body.String() != "fixture" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "style-src 'self';") {
		t.Fatalf("bundle: %d %q %v", w.Code, w.Body, w.Header())
	}
	w = req("GET", "/_pitwall/bootstrap", cookie, "")
	var b struct{ URL, Token string }
	json.Unmarshal(w.Body.Bytes(), &b)
	if w.Code != 200 || b.URL != "/ws" || len(b.Token) != 64 || strings.Contains(token, b.Token) || !s.Web.Check(b.Token) {
		t.Fatalf("bootstrap: %d %s", w.Code, w.Body)
	}
	if w := req("GET", "/ws", "", "http://evil.example"); w.Code != 403 {
		t.Fatalf("ws from another site: %d", w.Code)
	}
	if w := req("GET", "/ws", "", "http://example.com"); w.Code != 200 { // httptest's Host
		t.Fatalf("ws from the page: %d %s", w.Code, w.Body)
	}
	if _, err := Revoke(s.Dir, "pixel"); err != nil {
		t.Fatal(err)
	}
	if w := req("GET", "/app/", cookie, ""); w.Code != 401 {
		t.Fatalf("bundle after revoke: %d", w.Code)
	}
	if s.Web.Check(b.Token) {
		t.Fatal("hello token works after revoke")
	}
}

func TestRequests(t *testing.T) {
	str := func(s string) *string { return &s }
	s := session.Snapshot{
		PendingApprovals: []session.Approval{
			{ID: "r1", RequestType: session.RequestCommand, Detail: str("Run it"), Request: &session.ToolRequest{ToolName: "Bash", Command: "deploy --token=hunter2"}},
			{ID: "r2", RequestType: session.RequestPlan, Detail: str("1. Fix\n2. Test")},
			{ID: "r3", RequestType: session.RequestFileChange, Request: &session.ToolRequest{ToolName: "Edit", FilePath: "a.go"}},
			{ID: "r4", RequestType: session.RequestCommand, Request: &session.ToolRequest{ToolName: "Bash", Command: "ls"}, NoSession: true},
		},
		PendingUserInputs: []session.InputRequest{{ID: "i1", Questions: []session.Question{{ID: "q", Prompt: "Use hunter2?", Options: []session.PromptOption{{ID: "y", Label: "Yes"}}}}}},
	}
	got := Requests(s, func(s string) string { return strings.ReplaceAll(s, "hunter2", "…") })
	want := []Request{
		{ID: "r1", Kind: "approval", Detail: "Run it", Tool: "Bash", Command: "deploy --token=…"},
		{ID: "r2", Kind: "plan", Detail: "1. Fix\n2. Test"},
		{ID: "r3", Kind: "approval", Tool: "Edit", Path: "a.go"},
		{ID: "r4", Kind: "approval", Tool: "Bash", Command: "ls", NoSession: true}, // the page leaves out Allow for session
		{ID: "i1", Kind: "input", Questions: []session.Question{{ID: "q", Prompt: "Use …?", Options: []session.PromptOption{{ID: "y", Label: "Yes"}}}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests\n%+v\nwant\n%+v", got, want)
	}
	if s.PendingUserInputs[0].Questions[0].Prompt != "Use hunter2?" {
		t.Error("Requests changed the snapshot")
	}
}

// TestChatAnswers answers a fake chat's approval and question from a
// paired phone; the first answer wins.
func TestChatAnswers(t *testing.T) {
	s, _ := newServer(t)
	pending := map[string]bool{"r1": true, "i1": true}
	var got []string
	take := func(chat, request string) error {
		if chat != "c" || !pending[request] {
			return errors.New("the request is no longer pending")
		}
		delete(pending, request)
		return nil
	}
	s.Approve = func(chat, request, decision, reason string) error {
		got = append(got, strings.Join([]string{request, decision, reason}, " "))
		return take(chat, request)
	}
	s.AnswerInput = func(chat, request string, answers map[string][]string) error {
		got = append(got, request+" "+strings.Join(answers["q"], ","))
		return take(chat, request)
	}
	h := s.Handler()
	if st, _ := call(t, h, "POST", "/api/approve", "", `{"chat":"c","request":"r1","decision":"allow"}`); st != 401 || got != nil {
		t.Fatalf("no token: %d %v", st, got)
	}
	token := pairDevice(t, s, h, "pixel")
	if st, _ := call(t, h, "POST", "/api/approve", token, `{"chat":"c","decision":"allow"}`); st != 400 || got != nil {
		t.Fatalf("no request named: %d %v", st, got)
	}
	if st, body := call(t, h, "POST", "/api/approve", token, `{"chat":"c","request":"r1","decision":"deny","reason":"not now"}`); st != 200 {
		t.Fatalf("deny: %d %s", st, body)
	}
	if st, body := call(t, h, "POST", "/api/approve", token, `{"chat":"c","request":"r1","decision":"allow"}`); st != 409 || !strings.Contains(body, "no longer pending") {
		t.Fatalf("second answer: %d %s", st, body)
	}
	if st, body := call(t, h, "POST", "/api/input", token, `{"chat":"c","request":"i1","answers":{"q":["Continue"]}}`); st != 200 {
		t.Fatalf("input: %d %s", st, body)
	}
	want := []string{"r1 deny not now", "r1 allow ", "i1 Continue"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("answers %q, want %q", got, want)
	}
}

// TestTabsParent sends each tab's sidebar root as its parent: a worker of
// a worker names the top tab, and a tab the user opened names none.
func TestTabsParent(t *testing.T) {
	st := model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Workspaces: []model.Workspace{
			{ID: "lead", SessionID: "s", Tabs: []model.Tab{{Layout: &layout.Node{Pane: "p1"}}}},
			{ID: "w1", SessionID: "s", Parent: "lead", Tabs: []model.Tab{{Layout: &layout.Node{Pane: "p2"}}}},
			{ID: "w2", SessionID: "s", Parent: "w1", Tabs: []model.Tab{{Layout: &layout.Node{Pane: "p3"}}}},
		},
		Panes: []model.Pane{{ID: "p1", WorkspaceID: "lead"}, {ID: "p2", WorkspaceID: "w1"}, {ID: "p3", WorkspaceID: "w2"}},
	}
	var got []string
	for _, tb := range Tabs(st, nil) {
		got = append(got, tb.ID+"<"+tb.Parent)
	}
	if want := []string{"lead<", "w1<lead", "w2<lead"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tabs %v; want %v", got, want)
	}
}

// With [remote] url unset and built-in Tailscale running, the pairing link
// points at the tailnet's HTTPS address, which a phone reaches, never the
// loopback listen address; [remote] url still wins when set.
func TestPairURLInPrefersTailnet(t *testing.T) {
	dir := t.TempDir()
	loop := config.RemoteSettings{Listen: "127.0.0.1:7777", Tailscale: config.RemoteTailscaleSettings{Enabled: true}}
	if got := PairURLIn(dir, loop, "ABC"); got != "http://127.0.0.1:7777/#pair=ABC" {
		t.Errorf("no status yet: %q", got)
	}
	if err := WriteTailscaleStatus(dir, TailscaleStatus{Enabled: true, State: TailscaleStarting}); err != nil {
		t.Fatal(err)
	}
	if got := PairURLIn(dir, loop, "ABC"); got != "http://127.0.0.1:7777/#pair=ABC" {
		t.Errorf("starting: %q", got)
	}
	if err := WriteTailscaleStatus(dir, TailscaleStatus{Enabled: true, State: TailscaleRunning, URL: "https://pitwall.tail1.ts.net", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if got := PairURLIn(dir, loop, "ABC"); got != "https://pitwall.tail1.ts.net/#pair=ABC" {
		t.Errorf("running: %q", got)
	}
	set := loop
	set.Enabled, set.URL = true, "https://box.example.com"
	if got := PairURLIn(dir, set, "ABC"); got != "https://box.example.com/#pair=ABC" {
		t.Errorf("[remote] url: %q", got)
	}
	off := loop
	off.Tailscale.Enabled = false
	if got := PairURLIn(dir, off, "ABC"); got != "http://127.0.0.1:7777/#pair=ABC" {
		t.Errorf("tailscale off: %q", got)
	}
	// [remote] off: its url names a listener that does not run, so the
	// tailnet, the one place the page is served, wins.
	if got := PairURLIn(dir, set, "ABC"); got != "https://box.example.com/#pair=ABC" {
		t.Errorf("[remote] url, listener on: %q", got)
	}
	unserved := set
	unserved.Enabled = false
	if got := PairURLIn(dir, unserved, "ABC"); got != "https://pitwall.tail1.ts.net/#pair=ABC" {
		t.Errorf("[remote] url, listener off: %q", got)
	}
}

// TestTailnetURLDeadDaemon: a status file left by a daemon that is gone
// gives no tailnet address, so no pairing link points at a dead node.
func TestTailnetURLDeadDaemon(t *testing.T) {
	dir := t.TempDir()
	s := config.RemoteSettings{Tailscale: config.RemoteTailscaleSettings{Enabled: true}}
	gone := exec.Command(os.Args[0], "-test.run=^$")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pid  int
		want string
	}{{os.Getpid(), "https://pitwall.tail1.ts.net/"}, {gone.Process.Pid, ""}, {0, ""}} {
		if err := WriteTailscaleStatus(dir, TailscaleStatus{Enabled: true, State: TailscaleRunning, URL: "https://pitwall.tail1.ts.net", PID: c.pid}); err != nil {
			t.Fatal(err)
		}
		if got := TailnetURL(dir, s); got != c.want {
			t.Errorf("pid %d: %q, want %q", c.pid, got, c.want)
		}
	}
}

// TestUnpair: POST /api/unpair takes a device's token on the same terms as
// the other device routes, refuses a missing or wrong one, and unpairs the
// device it belongs to, so the token stops working at once.
func TestUnpair(t *testing.T) {
	s, h := newServer(t)
	keep := pairDevice(t, s, h, "tablet")
	token := pairDevice(t, s, h, "pixel")
	if st, _ := call(t, h, "POST", "/api/unpair", "", `{}`); st != http.StatusUnauthorized {
		t.Errorf("no token: %d, want 401", st)
	}
	id, _, _ := strings.Cut(token, ".")
	if st, _ := call(t, h, "POST", "/api/unpair", id+".wrong", `{}`); st != http.StatusUnauthorized {
		t.Errorf("wrong token: %d, want 401", st)
	}
	if st, body := call(t, h, "POST", "/api/unpair", token, `{}`); st != 200 {
		t.Fatalf("unpair: %d %s", st, body)
	}
	if st, _ := call(t, h, "GET", "/api/items", token, ""); st != http.StatusUnauthorized {
		t.Errorf("after unpair the token still works: %d", st)
	}
	if st, _ := call(t, h, "POST", "/api/unpair", token, `{}`); st != http.StatusUnauthorized {
		t.Errorf("unpair twice: %d, want 401", st)
	}
	if st, _ := call(t, h, "GET", "/api/items", keep, ""); st != 200 {
		t.Errorf("another device lost its pairing: %d", st)
	}
}

// TestTabAutoMerge: the phone gets Merge when green for an open pull request,
// while it is on, and with why it turned off after the pull request went.
func TestTabAutoMerge(t *testing.T) {
	for name, c := range map[string]struct {
		pr   model.PRState
		am   model.AutoMerge
		want *AutoMerge
	}{
		"no pull request":       {"", model.AutoMerge{}, nil},
		"closed":                {model.PRClosed, model.AutoMerge{}, nil},
		"open":                  {model.PROpen, model.AutoMerge{}, &AutoMerge{CanOn: true}},
		"on":                    {model.PROpen, model.AutoMerge{On: true, Why: "checks are running"}, &AutoMerge{On: true, CanOn: true, Why: "checks are running"}},
		"on, pull request gone": {"", model.AutoMerge{On: true}, &AutoMerge{On: true}},
		"turned off by a close": {model.PRClosed, model.AutoMerge{Why: "the pull request was closed"}, &AutoMerge{Why: "the pull request was closed"}},
	} {
		st := model.State{Sessions: []model.Session{{ID: "s"}}, Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Chat: "c", AutoMerge: c.am}},
			Chats: []model.Chat{{ID: "c"}}, PRs: map[string]model.PR{}}
		if c.pr != "" {
			st.PRs["w"] = model.PR{State: c.pr}
		}
		if tab, ok := tabOf(st, st.Sessions[0], st.Workspaces[0]); !ok || !reflect.DeepEqual(tab.AutoMerge, c.want) {
			t.Errorf("%s: %+v, want %+v", name, tab.AutoMerge, c.want)
		}
	}
}

// TestAppJSMergeGreen: the page shows why pitwall turned Merge when green
// off, with a button that clears it, also without an open pull request.
func TestAppJSMergeGreen(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node")
	}
	_, h := newServer(t)
	_, body := call(t, h, "GET", "/app.js", "", "")
	start, end := strings.Index(body, "function mergeGreen(t)"), strings.Index(body, "$('tmenu').onclick")
	if start < 0 || end <= start {
		t.Fatal("no mergeGreen in app.js")
	}
	script := `const hello = { mergeWhenGreen: true };
` + body[start:end] + `
const acts = (m) => mergeGreenActs(mergeGreen({ autoMerge: m })).map((a) => a.text + '>' + a.on).join();
for (const [m, want] of [
  [undefined, ''],
  [{ on: false, canOn: false }, ''],
  [{ on: false, canOn: true }, 'Merge when green: off>true'],
  [{ on: true, canOn: false, why: 'draft' }, 'Merge when green: on>false'],
  [{ on: false, canOn: false, why: 'closed' }, 'Clear merge alert>false'],
  [{ on: false, canOn: true, why: 'refused' }, 'Merge when green: off>true,Clear merge alert>false'],
]) if (acts(m) !== want) throw new Error(JSON.stringify(m) + ': ' + acts(m) + ', want ' + want);
`
	if out, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
