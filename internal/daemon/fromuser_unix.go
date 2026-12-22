//go:build !windows

package daemon

import "net"

func socketPeer(nc net.Conn) int { return peerPID(nc) }

func treeParent(pid int) (ppid, group int) { return parentOf(pid) }
