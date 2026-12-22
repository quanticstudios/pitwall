package daemon

import (
	"net"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sioGetPeerPID is SIO_AF_UNIX_GETPEERPID of afunix.h.
const sioGetPeerPID = 0x58000100

// socketPeer is the pid of the process on the other end of a unix socket,
// or 0. peerPID stays 0 here: the hook routing built on it expects that.
func socketPeer(nc net.Conn) int {
	sc, ok := nc.(syscall.Conn)
	if !ok {
		return 0
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0
	}
	var pid, n uint32
	raw.Control(func(h uintptr) {
		if windows.WSAIoctl(windows.Handle(h), sioGetPeerPID, nil, 0, (*byte)(unsafe.Pointer(&pid)), 4, &n, nil, 0) != nil {
			pid = 0
		}
	})
	return int(pid)
}

// treeParent is snapParent; tests swap it for a fake process tree. parentOf
// stays 0s here: the hook routing built on it expects that.
var treeParent = snapParent

// snapParent is pid's parent, with pid as its group, or 0s for a process
// that is gone. A parent that ended reads as 1, as on other systems.
func snapParent(pid int) (ppid, group int) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, 0
	}
	defer windows.CloseHandle(snap)
	parents := map[uint32]uint32{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		parents[e.ProcessID] = e.ParentProcessID
	}
	up, ok := parents[uint32(pid)]
	if !ok {
		return 0, 0
	}
	if _, alive := parents[up]; !alive || up == 0 {
		return 1, pid
	}
	return int(up), pid
}
