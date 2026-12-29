package app

import (
	"cmp"
	"context"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// Host is the ssh host whose daemon the window shows, set by main for
// pitwall --host; "" is this machine. Paths in the state are the host's
// then, so the window reads no files, runs no git and opens no file links
// for them here.
var Host string

// shownHost is the host of the session a window of several hosts shows,
// "" for this machine. The window's goroutine sets it every frame and is
// the only one to read it.
var shownHost string

// curHost is the host the window's session is on: Host, else shownHost.
// Paths, repos and agents of a session there are not on this machine.
func curHost() string {
	if Host != "" {
		return Host
	}
	return shownHost
}

// Hoster is optionally implemented by a Backend whose sessions are on
// several machines: this one and the [[hosts]] with window = true.
type Hoster interface {
	SessionHost(session string) string // "" for this machine
	Hosts() []sidebar.HostInfo         // this machine first
	// HostOf is the host of a tab, group or pane id, "" for this machine.
	// A shared session's tabs are on several.
	HostOf(id string) string
}

// NewTabOn opens Tab on Host, "" for this machine, through a Hoster
// backend. Tab.SessionID is the window's session; on another host the
// backend opens it in that host's part of the shared session, which it
// makes first when there is none.
type NewTabOn struct {
	Host string
	Tab  proto.NewSession
}

// NewTaskOn starts or queues Task on Host through a Hoster backend, in
// that host's part of the window's shared session.
type NewTaskOn struct {
	Host string
	Task proto.NewTask
}

// Refusal is a Send error a Hoster backend returns when it will not do
// what the user asked, such as open a tab on a host that is down. The
// window shows it in the notice box; other Send errors only go to the log.
type Refusal struct{ Err error }

func (r Refusal) Error() string { return r.Err.Error() }
func (r Refusal) Unwrap() error { return r.Err }

// fromTab is a tab that tab opens for itself, as Create PR, Merge PR and
// Rerun checks do. send opens it on tab's host: in a shared session an
// ungrouped tab of another host names no id of that host, and the command
// must run where the tab's checkout is.
type fromTab struct {
	tab string
	ns  proto.NewSession
}

// open is f as the backend takes it.
func (f fromTab) open(b Backend) any {
	if h, ok := b.(Hoster); ok {
		if host := h.HostOf(f.tab); host != "" {
			return NewTabOn{Host: host, Tab: f.ns}
		}
	}
	return f.ns
}

// hostOf is the host of a tab, group or pane id, "" for this machine.
func (u *ui) hostOf(id string) string {
	if h, ok := u.b.(Hoster); ok {
		return h.HostOf(id)
	}
	return Host
}

// showHost sets shownHost to the host of the session the window shows.
// In a shared session it is the shown tab's host, so folders, links and
// repos of a tab on another host are not looked for here.
func (u *ui) showHost() {
	if _, ok := u.b.(Hoster); ok {
		shownHost = cmp.Or(u.sessionHost(u.nav.session), u.hostOf(u.nav.workspace))
	}
}

// hostPrefix is "<host> · " for a session on another machine in a window
// of several machines, so the switcher and notifications say where it is.
func hostPrefix(b Backend, session string) string {
	if h, ok := b.(Hoster); ok {
		if name := h.SessionHost(session); name != "" {
			return name + " · "
		}
	}
	return ""
}

// sessionHost is the host session is on, "" for this machine.
func (u *ui) sessionHost(session string) string {
	if h, ok := u.b.(Hoster); ok {
		return h.SessionHost(session)
	}
	return Host
}

// Iconer is optionally implemented by a Backend: the daemon's answer to
// a proto.Favicon for dir, asked for the first time it is wanted.
type Iconer interface {
	Favicon(dir string) (proto.FaviconResult, bool)
}

// HostIconer is optionally implemented by a Hoster backend: host's
// daemon's answer to a proto.Favicon for dir, "" asking the window's.
type HostIconer interface {
	FaviconOn(host, dir string) (proto.FaviconResult, bool)
}

// Avatarer is optionally implemented by a Backend: the daemon's answer to a
// proto.AgentAvatar for hash, asked for the first time it is wanted.
type Avatarer interface {
	AgentAvatar(hash string) (proto.AgentAvatarResult, bool)
}

// HostAvatarer is optionally implemented by a Hoster backend: host's
// daemon's answer to a proto.AgentAvatar for hash, "" asking the window's.
type HostAvatarer interface {
	AgentAvatarOn(host, hash string) (proto.AgentAvatarResult, bool)
}

// WorkspaceImager is optionally implemented by a Backend: the owning daemon's
// answer to a proto.WorkspaceImage for ws and path, asked for when wanted.
type WorkspaceImager interface {
	WorkspaceImage(ws, path string, maxWidth int, modTime int64) (proto.WorkspaceImageResult, bool)
}

// FileReader is optionally implemented by a Backend: the file at path,
// absolute or below ~/, on the machine that owns the tab, pane or chat id.
// It waits for the daemon's answer, so it is called off the window's
// goroutine.
type FileReader interface {
	ReadFile(ctx context.Context, id, path string) ([]byte, error)
}

// workspaceImage fetches an image from the daemon that owns ws. Returns
// (result, true) once answered or errored, or (zero, false) while in flight.
func (u *ui) workspaceImage(ws, path string, maxWidth int, modTime int64) (proto.WorkspaceImageResult, bool) {
	if wi, ok := u.b.(WorkspaceImager); ok {
		return wi.WorkspaceImage(ws, path, maxWidth, modTime)
	}
	return proto.WorkspaceImageResult{Workspace: ws, Path: path, MaxWidth: maxWidth, Err: "remote images unavailable"}, true
}

// repoIcons is the sidebar's RepoIcons: each host's lookup in a window of
// several machines, the daemon's when the repos are on Host, nil when
// they are all on this machine's disk.
func (u *ui) repoIcons() func(host, dir string) (proto.FaviconResult, bool) {
	if hi, ok := u.b.(HostIconer); ok {
		return hi.FaviconOn
	}
	if ic, ok := u.b.(Iconer); ok && curHost() != "" {
		return func(_, dir string) (proto.FaviconResult, bool) { return ic.Favicon(dir) }
	}
	return nil
}

// agentAvatars fetches named agent portrait bytes by content hash from the
// owning daemon, never reading raw filesystem paths in the GUI process.
func (u *ui) agentAvatars() func(host, hash string) (string, []byte, bool) {
	if ha, ok := u.b.(HostAvatarer); ok {
		return func(host, hash string) (string, []byte, bool) {
			r, ok := ha.AgentAvatarOn(host, hash)
			return r.Name, r.Data, ok
		}
	}
	if av, ok := u.b.(Avatarer); ok {
		return func(_, hash string) (string, []byte, bool) {
			r, ok := av.AgentAvatar(hash)
			return r.Name, r.Data, ok
		}
	}
	return nil
}

// Numberer is optionally implemented by a Backend of several machines:
// a tab's number as its host's pitwall ls gives it, "box:3" on another
// host.
type Numberer interface {
	TabNumber(id string) string
}

// Snapshotter is optionally implemented by a Backend that returns a state
// snapshot together with the host names ("" for this machine) whose own
// daemon snapshots are confirmed in that state.
type Snapshotter interface {
	Snapshot() (model.State, []string)
}
