package main

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// remoteDevHostFromState extracts a host's dev-proxy worktree tabs and scanned
// server ports from its daemon state in deterministic order.
func remoteDevHostFromState(host, ssh string, st model.State) proto.RemoteDevHost {
	var tabs []proto.RemoteDevTab
	for _, w := range st.Workspaces {
		if dh := w.DevHost(); dh != "" {
			tabs = append(tabs, proto.RemoteDevTab{
				ID:        w.ID,
				DevHost:   dh,
				Ports:     w.Ports,
				Listening: slices.Clone(st.Listening[w.ID]),
			})
		}
	}
	slices.SortFunc(tabs, func(a, b proto.RemoteDevTab) int { return cmp.Compare(a.ID, b.ID) })

	var ports []int
	for _, servers := range st.Servers {
		for _, srv := range servers {
			for _, p := range srv.Ports {
				if p >= 1 && p <= 65535 {
					ports = append(ports, p)
				}
			}
		}
	}
	slices.Sort(ports)
	ports = slices.Compact(ports)
	return proto.RemoteDevHost{Host: host, SSH: ssh, Tabs: tabs, Ports: ports}
}

// fetchRemoteDev connects to host's daemon over the existing ssh connection
// (non-interactively) to read its current worktree tabs and server ports.
// Used by the local daemon only when no window is streaming that host's state.
var fetchRemoteDev = func(ctx context.Context, host, sshDest string) (proto.RemoteDevHost, error) {
	s, _ := config.Load()
	hosts := s.Hosts
	if sshDest != "" {
		hosts = append(slices.Clone(hosts), config.Host{Name: host, SSH: sshDest})
	}
	r, err := newSSHHost(host, hosts)
	if err != nil {
		return proto.RemoteDevHost{}, err
	}
	defer r.close()
	r.batch = true
	nc, err := r.socketCtx(ctx, false)
	if err != nil {
		return proto.RemoteDevHost{}, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = nc.SetDeadline(deadline)
	} else {
		_ = nc.SetDeadline(time.Now().Add(5 * time.Second))
	}
	conn, err := hello(nc, "cli")
	if err != nil {
		return proto.RemoteDevHost{}, err
	}
	defer conn.Close()
	st, err := syncCLI(conn)
	if err != nil {
		return proto.RemoteDevHost{}, err
	}
	return remoteDevHostFromState(host, r.dest, st), nil
}

func sshDestForHost(name string, hosts []config.Host) string {
	for _, h := range hosts {
		if h.Name == name && h.SSH != "" {
			return h.SSH
		}
	}
	return name
}
