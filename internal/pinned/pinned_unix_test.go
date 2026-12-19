//go:build unix

package pinned

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// children counts this process's unreaped children: 0 when wait4 finds none.
func children(t *testing.T) int {
	t.Helper()
	n := 0
	for {
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG, nil)
		switch {
		case errors.Is(err, unix.ECHILD):
			return n
		case err != nil:
			t.Fatal(err)
		case pid == 0:
			return n + 1 // one still running
		}
		n++
	}
}
