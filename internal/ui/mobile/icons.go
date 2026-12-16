package mobile

import (
	"context"
	"errors"
	"time"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// iconFetch is a repo icon asked of a machine: its bytes once done, none
// for a machine that serves no such icon.
type iconFetch struct {
	data       []byte
	svg        bool
	done, busy bool
	retry      time.Time // after a failed fetch, when to ask again
}

// iconRetry is how long a fetch that failed, the machine down, waits.
const iconRetry = time.Minute

// repoIcon is the sidebar's RepoIcons: a row's repo is the folder
// phone.State gave it, and its icon the one its hash names, fetched once
// from its machine. A repo without one, or a machine that will not serve
// it, gets the sidebar's letter tile; false while the fetch runs.
func (a *App) repoIcon(_, dir string) (proto.FaviconResult, bool) {
	machine, hash, ok := phone.ParseIconDir(dir)
	if !ok {
		return proto.FaviconResult{Dir: dir}, true
	}
	r := proto.FaviconResult{Dir: dir, Root: dir}
	if hash == remote.NoIcon {
		return r, true
	}
	if a.icons == nil {
		a.icons = map[string]*iconFetch{}
	}
	k := machine + "\x00" + hash
	f := a.icons[k]
	if f == nil {
		f = &iconFetch{}
		a.icons[k] = f
	}
	switch {
	case f.done:
		if f.data != nil {
			name := "icon"
			if f.svg {
				name = "icon.svg" // why: the sidebar tells an SVG by its name
			}
			r.Files = []proto.FaviconFile{{Name: name, Data: f.data}}
		}
		return r, true
	case f.busy || time.Now().Before(f.retry):
		return r, false
	}
	f.busy = true
	var data []byte
	var svg bool
	a.do(machine, func(ctx context.Context, c *phone.Client) (err error) {
		data, svg, err = c.Icon(ctx, hash)
		return err
	}, func(err error) {
		f.busy = false
		switch {
		case err == nil:
			f.data, f.svg, f.done = data, svg, true
		case errors.Is(err, phone.ErrNoIcon):
			f.done = true
		default:
			f.retry = time.Now().Add(iconRetry)
		}
	})
	return r, false
}

// machineIDForHost resolves a sidebar host label (machine ID, machine name, or
// "" when showing one machine) back to its paired machine ID.
func (a *App) machineIDForHost(host string) string {
	if a.fleet == nil {
		return host
	}
	if host == "" {
		if l := a.shown(); l != nil {
			return l.m.ID
		}
		if len(a.fleet.Machines) > 0 {
			return a.fleet.Machines[0].ID
		}
		return ""
	}
	for _, m := range a.fleet.Machines {
		if m.ID == host || m.Name == host {
			return m.ID
		}
	}
	return host
}

// agentAvatar is a.faces.Fetch: retrieves a named agent's portrait bytes by
// content hash over GET /api/icon/{hash}, sharing the per-machine icon cache.
func (a *App) agentAvatar(host, hash string) (name string, data []byte, ok bool) {
	if hash == "" || hash == remote.NoIcon {
		return "", nil, true
	}
	machine := a.machineIDForHost(host)
	if machine == "" {
		return "", nil, false
	}
	if a.icons == nil {
		a.icons = map[string]*iconFetch{}
	}
	k := machine + "\x00" + hash
	f := a.icons[k]
	if f == nil {
		f = &iconFetch{}
		a.icons[k] = f
	}
	switch {
	case f.done:
		if f.svg {
			return "avatar.svg", f.data, true
		}
		return "avatar", f.data, true
	case f.busy || time.Now().Before(f.retry):
		return "", nil, false
	}
	f.busy = true
	var got []byte
	var svg bool
	a.do(machine, func(ctx context.Context, c *phone.Client) (err error) {
		got, svg, err = c.Icon(ctx, hash)
		return err
	}, func(err error) {
		f.busy = false
		switch {
		case err == nil:
			f.data, f.svg, f.done = got, svg, true
		case errors.Is(err, phone.ErrNoIcon):
			f.done = true
		default:
			f.retry = time.Now().Add(iconRetry)
		}
	})
	return "", nil, false
}

// tabIconDir is the synthetic icon folder for tab t on machine, or "" when t
// carries no icon hash (outside a repo or from an older daemon).
func tabIconDir(machine string, t remote.Tab) string {
	if t.Icon == "" {
		return ""
	}
	return phone.IconDir(machine, t.Icon, t.Repo)
}

// drawRepoIcon draws tab id's repo icon at dir scaled into a size-pixel square
// via the sidebar's shared decode, scale and letter-tile path.
func (a *App) drawRepoIcon(gtx C, id, dir, name string, size int) D {
	if a.sb.RepoIcons == nil {
		a.sb.RepoIcons = a.repoIcon
	}
	return a.sb.DrawRepoIcon(gtx, a.th, id, dir, name, "", size)
}

// drawAgentRepoIcon draws the project icon for an agent card or row on machine
// at size px, returning zero dimensions when the tab has no repo or icon.
func (a *App) drawAgentRepoIcon(gtx C, machine string, t remote.Tab, size int) D {
	if t.Icon == "" && t.Repo == "" {
		return D{}
	}
	name := t.Repo
	if name == "" {
		name = t.Tab
	}
	return a.drawRepoIcon(gtx, phone.NS(machine, t.ID), tabIconDir(machine, t), name, size)
}
