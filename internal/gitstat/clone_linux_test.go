package gitstat

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestCloneNoTerminal: the person's core.sshCommand sets -o BatchMode=no,
// which wins over the BatchMode=yes pitwall appends, and its ssh tries to
// prompt on /dev/tty. The clone runs in a child of this test that has a
// pty as its controlling terminal, as a daemon started by hand might; git
// runs in a session of its own, so ssh finds no terminal, and the clone
// fails inside the deadline with nothing asked (C3, Sol cl-s3).
func TestCloneNoTerminal(t *testing.T) {
	log := os.Getenv("PITWALL_TEST_TTY_LOG")
	if log != "" { // the child, on the pty
		if f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err != nil {
			appendLine(t, log, "child-without-tty")
		} else {
			f.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := cloneIn(t, ctx, t.TempDir(), "ssh://example.invalid/r.git", "r", func(string, int) {})
		appendLine(t, log, "clone: "+map[bool]string{true: "failed", false: "ok"}[err != nil]+" deadline: "+map[bool]string{true: "hit", false: "kept"}[ctx.Err() != nil])
		return
	}
	bin := t.TempDir()
	log = filepath.Join(bin, "log")
	ssh := filepath.Join(bin, "ssh")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\nif (exec 3<>/dev/tty) 2>/dev/null; then echo tty >> " + log + "; read x < /dev/tty; else echo notty >> " + log + "; fi\nexit 255\n"
	if err := os.WriteFile(ssh, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, bin, "gitconfig", "[core]\n\tsshCommand = "+ssh+" -o BatchMode=no\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(bin, "gitconfig"))
	pty, tty := openPTY(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestCloneNoTerminal$", "-test.count=1")
	cmd.Env = append(os.Environ(), "PITWALL_TEST_TTY_LOG="+log)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tty.Close()
	var out strings.Builder
	read := make(chan struct{})
	go func() { io.Copy(&out, pty); close(read) }()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the child: %v", err)
		}
	case <-time.After(60 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the child still runs: ssh is waiting on its terminal")
	}
	pty.Close()
	<-read
	b, _ := os.ReadFile(log)
	got := string(b)
	if strings.Contains(got, "child-without-tty") {
		t.Fatalf("the child had no terminal, so this test checks nothing: %q", got)
	}
	if !strings.Contains(got, "-o BatchMode=no -o BatchMode=yes") {
		t.Errorf("ssh's arguments in %q: want the person's BatchMode=no first", got)
	}
	if !strings.Contains(got, "notty") || !strings.Contains(got, "clone: failed deadline: kept") {
		t.Errorf("log %q, want ssh without a terminal and the clone failing inside the deadline\nchild: %s", got, out.String())
	}
}

func appendLine(t *testing.T, name, line string) {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(line + "\n")
	f.Close()
}

// openPTY opens a pty's two ends.
func openPTY(t *testing.T) (pty, tty *os.File) {
	t.Helper()
	pty, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { pty.Close() })
	if err := unix.IoctlSetPointerInt(int(pty.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(pty.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	tty, err = os.OpenFile("/dev/pts/"+itoa(n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return pty, tty
}

func itoa(n int) string { return strconv.Itoa(n) }
