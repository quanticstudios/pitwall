//go:build !windows

package daemon

import "net"

func socketPeer(nc net.Conn) int { return peerPID(nc) }

// treeParent is a process's parent and group; tests swap parentOf, or this.
var treeParent = func(pid int) (ppid, group int) { return parentOf(pid) }
