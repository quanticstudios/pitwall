package sidebar

import (
	"cmp"

	"github.com/quanticstudios/pitwall/internal/model"
)

func (s *Sidebar) tabHost(id string) string {
	return cmp.Or(s.Host, s.hostOf(id))
}

func (s *Sidebar) devURL(ws model.Workspace) string {
	if s.tabHost(ws.ID) != "" {
		return ws.DevURL(s.RemoteDevProxyPort)
	}
	return ws.DevURL(s.DevProxyPort)
}

func (s *Sidebar) remotePortURL(wsID string, port int) string {
	if host := s.tabHost(wsID); host != "" {
		return model.HostPortDevURL(host, port, s.RemoteDevProxyPort)
	}
	return ""
}
