package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
)

// A restart reserves the folder for the same socket across stop and start.
// Ordinary starts hold the reservation only until they own daemon.lock.
func lockState(path string) (*os.File, error) {
	gate, err := stateFile("restart", path, true)
	if err != nil {
		return nil, err
	}
	if gate != nil {
		defer gate.Close()
	}
	return stateFile("daemon", path, false)
}

func stateFile(name, path string, joining bool) (*os.File, error) {
	dir := stateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := tryLock(f)
	if err == nil && !ok {
		owner, readErr := io.ReadAll(io.LimitReader(f, 4096))
		if readErr != nil {
			f.Close()
			return nil, readErr
		}
		if joining && string(owner) == ownerLine("restart", os.Getppid(), path) {
			f.Close()
			return nil, nil
		}
		if name == "restart" && len(owner) == 0 {
			// Another ordinary start is still publishing its daemon pid.
			err = waitLock(f)
		} else {
			f.Close()
			return nil, fmt.Errorf("state folder %q is in use by %s", dir, owner)
		}
	}
	if err == nil && !joining {
		err = writeOwner(f, name, path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func ownerLine(role string, pid int, path string) string {
	return fmt.Sprintf("%s pid %d on socket %q", role, pid, path)
}

func writeOwner(f *os.File, role, path string) error {
	n, err := f.WriteAt([]byte(ownerLine(role, os.Getpid(), path)), 0)
	if err != nil {
		return err
	}
	return f.Truncate(int64(n))
}

func replaceDaemon(path, bin string) (net.Conn, error) {
	gate, err := stateFile("restart", path, false)
	if err != nil {
		return nil, err
	}
	defer gate.Close()
	defer gate.Truncate(0)
	if err := stopIncompatibleDaemon(path); err != nil {
		return nil, err
	}
	if bin == "" {
		return startDaemon(path)
	}
	return startDaemonOf(path, bin)
}

// The caller closes the received descriptor even when the handoff fails.
func takeoverLock(lock *os.File, path string) (*os.File, error) {
	if lock == nil {
		// Releases through v0.6.11 only lock the socket.
		return lockState(path)
	}
	info, err := lock.Stat()
	if err != nil {
		return lock, err
	}
	local, err := os.Stat(filepath.Join(stateDir(), "daemon.lock"))
	if err != nil || !os.SameFile(info, local) {
		return lock, fmt.Errorf("the running daemon uses a different state folder than %q", stateDir())
	}
	return lock, nil
}
