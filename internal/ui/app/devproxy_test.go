package app

import (
	"slices"
	"strconv"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

type remoteDevBackend struct {
	*FakeBackend
	hostOf    func(string) string
	proxyPort int
	allowed   []string
	level     int
}

func (b *remoteDevBackend) SessionHost(id string) string { return b.hostOf(id) }
func (b *remoteDevBackend) Hosts() []sidebar.HostInfo    { return nil }
func (b *remoteDevBackend) HostOf(id string) string      { return b.hostOf(id) }
func (b *remoteDevBackend) RemoteDevProxyPort() int      { return b.proxyPort }
func (b *remoteDevBackend) AllowRemotePort(host string, port int) {
	b.allowed = append(b.allowed, host+":"+strconv.Itoa(port))
}
func (b *remoteDevBackend) Link() Link {
	lvl := b.level
	if lvl == 0 {
		lvl = proto.Level
	}
	return Link{State: LinkUp, Epoch: 1, Level: lvl}
}
func (b *remoteDevBackend) Reconnect() {}
func (b *remoteDevBackend) Restart()   {}

func TestRemoteLocalhostLinkRewrite(t *testing.T) {
	localWS := model.Workspace{
		ID:           "lw",
		SessionID:    "s1",
		Path:         "/srv/web-app/.worktrees/local-fix",
		WorktreeRoot: "/srv/web-app",
		Ports:        model.PortBlock{First: 3010, Last: 3019},
	}
	remoteWS := model.Workspace{
		ID:           "rw",
		SessionID:    "s1",
		Path:         "/home/me/web-app/.worktrees/remote-fix",
		WorktreeRoot: "/home/me/web-app",
		Ports:        model.PortBlock{First: 3010, Last: 3019},
	}
	plainRemoteWS := model.Workspace{
		ID:        "pw",
		SessionID: "s1",
		Path:      "/home/me/app",
	}
	st := model.State{
		Sessions:   []model.Session{{ID: "s1"}},
		Workspaces: []model.Workspace{localWS, remoteWS, plainRemoteWS},
		Panes: []model.Pane{
			{ID: "lp", WorkspaceID: "lw"},
			{ID: "rp", WorkspaceID: "rw"},
			{ID: "pp", WorkspaceID: "pw"},
		},
		Chats: []model.Chat{
			{ID: "rc", WorkspaceID: "rw"},
		},
		Listening: map[string][]int{"rw": {3012, 3015}},
		Servers: map[string][]model.Server{
			"rw": {{PID: 10, Name: "node", Ports: []int{3012}}},
			"pw": {{PID: 11, Name: "vite", Ports: []int{5173}}},
		},
		DevProxyPort: 7778,
	}
	owners := map[string]string{
		"rw": "box", "rp": "box", "rc": "box",
		"pw": "box", "pp": "box",
	}
	fb := NewFakeBackend()
	fb.st = st
	b := &remoteDevBackend{
		FakeBackend: fb,
		hostOf:      func(id string) string { return owners[id] },
		proxyPort:   7778,
	}
	u := &ui{b: b}

	var opened []string
	prev := linkOpener
	linkOpener = func(url string) error {
		opened = append(opened, url)
		return nil
	}
	t.Cleanup(func() { linkOpener = prev })

	// 1. Remote worktree first open port rewrites to folder.repo.localhost:7778.
	u.openPaneLink(&st, "rp", "http://localhost:3012/login?next=%2Fhome#top")
	// 2. Remote worktree non-first port in block rewrites to <n>.folder.repo.localhost:7778.
	u.openPaneLink(&st, "rp", "http://127.0.0.1:3015/api")
	// 3. Remote worktree out-of-block port registers AllowRemotePort and uses p<port>.<host>.host.localhost.
	u.openPaneLink(&st, "rp", "http://[::1]:5173/dashboard")
	u.openPaneLink(&st, "rp", "http://0.0.0.0:8080/health")
	// 4. Remote non-worktree tab (pitwall new --host box) registers AllowRemotePort and forwards.
	u.openPaneLink(&st, "pp", "http://localhost:3000/")
	// 5. Remote PITWALL_URL with a different remote proxy port rewrites to local proxy port.
	u.openPaneLink(&st, "rp", "http://remote-fix.web-app.localhost:8888/preview")
	// 6. Chat transcript link on remote tab rewrites through the same forward.
	u.openChatTarget(&st, "rc", remoteWS.Path, "http://localhost:3012/chat")
	// 7. Local pane localhost link stays untouched.
	u.openPaneLink(&st, "lp", "http://localhost:3012/local")
	// 8. External URL and HTTPS localhost stay untouched.
	u.openPaneLink(&st, "rp", "https://example.com/docs")
	u.openPaneLink(&st, "rp", "https://localhost:3012/tls")

	wantOpened := []string{
		"http://2.remote-fix.web-app.localhost:7778/login?next=%2Fhome#top",
		"http://5.remote-fix.web-app.localhost:7778/api",
		"http://p5173.box.host.localhost:7778/dashboard",
		"http://p8080.box.host.localhost:7778/health",
		"http://p3000.box.host.localhost:7778/",
		"http://remote-fix.web-app.localhost:7778/preview",
		"http://2.remote-fix.web-app.localhost:7778/chat",
		"http://localhost:3012/local",
		"https://example.com/docs",
		"https://localhost:3012/tls",
	}
	if !slices.Equal(opened, wantOpened) {
		t.Fatalf("opened:\n got %q\nwant %q", opened, wantOpened)
	}
	wantAllowed := []string{"box:5173", "box:8080", "box:3000"}
	if !slices.Equal(b.allowed, wantAllowed) {
		t.Fatalf("allowed:\n got %q\nwant %q", b.allowed, wantAllowed)
	}

	// 9. When local and remote tabs collide on DevHost, clicking localhost falls back
	// to the direct host-port route instead of hitting 409 Conflict.
	stDup := st
	stDup.Workspaces = append(slices.Clone(st.Workspaces), model.Workspace{
		ID:           "dup",
		SessionID:    "s1",
		Path:         "/srv/web-app/.worktrees/remote-fix",
		WorktreeRoot: "/srv/web-app",
		Ports:        model.PortBlock{First: 3020, Last: 3029},
	})
	opened = nil
	b.allowed = nil
	u.openPaneLink(&stDup, "rp", "http://localhost:3012/dup")
	if !slices.Equal(opened, []string{"http://p3012.box.host.localhost:7778/dup"}) || !slices.Equal(b.allowed, []string{"box:3012"}) {
		t.Fatalf("collision fallback: opened=%q allowed=%q", opened, b.allowed)
	}

	// 10. Servers view enables Open on remote tabs when proxy is active, disables when off.
	if sl := u.serverList(&st, &remoteWS, "rp"); sl.Remote {
		t.Fatal("remote serverList marked Remote=true while dev proxy forwards it")
	}
	b.proxyPort = 0
	if sl := u.serverList(&st, &remoteWS, "rp"); !sl.Remote {
		t.Fatal("remote serverList did not mark Remote=true when proxy is off")
	}
	opened = nil
	u.openPaneLink(&st, "rp", "http://localhost:3012/off")
	if !slices.Equal(opened, []string{"http://localhost:3012/off"}) {
		t.Fatalf("proxy off rewrote URL: %q", opened)
	}

	// 11. Standalone pitwall --host box window (non-Hoster backend + package Host)
	// pins localhost links to host-and-port routes so they never 409 with unseen
	// local worktrees of the same name.
	prevHost := Host
	Host = "box"
	t.Cleanup(func() { Host = prevHost })
	sb := &standaloneDevBackend{FakeBackend: fb, proxyPort: 7778}
	su := &ui{b: sb}
	opened = nil
	su.openPaneLink(&st, "rp", "http://localhost:3012/standalone")
	su.openPaneLink(&st, "pp", "http://localhost:4100/other")
	if !slices.Equal(opened, []string{
		"http://p3012.box.host.localhost:7778/standalone",
		"http://p4100.box.host.localhost:7778/other",
	}) || !slices.Equal(sb.allowed, []string{"box:3012", "box:4100"}) {
		t.Fatalf("standalone --host: opened=%q allowed=%q", opened, sb.allowed)
	}
}

type standaloneDevBackend struct {
	*FakeBackend
	proxyPort int
	allowed   []string
}

func (b *standaloneDevBackend) RemoteDevProxyPort() int { return b.proxyPort }
func (b *standaloneDevBackend) AllowRemotePort(host string, port int) {
	b.allowed = append(b.allowed, host+":"+strconv.Itoa(port))
}
