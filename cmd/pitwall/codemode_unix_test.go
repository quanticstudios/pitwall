//go:build unix

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// codeModeProxy starts `pitwall codemode` with an upstream that cannot start,
// so the proxy serves an empty catalog.
func codeModeProxy(t *testing.T) (*exec.Cmd, io.WriteCloser, io.ReadCloser) {
	t.Helper()
	dir := t.TempDir()
	config := filepath.Join(dir, "servers.json")
	missing := filepath.Join(dir, "missing")
	if err := os.WriteFile(config, fmt.Appendf(nil, `{"mcpServers":{"gone":{"command":%q}}}`, missing), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "codemode", "--config", config)
	cmd.Env = append(os.Environ(), "PITWALL_TEST_MAIN=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); in.Close() })
	return cmd, in, out
}

func exits(t *testing.T, cmd *exec.Cmd) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy kept running")
		return nil
	}
}

// A signal ends the proxy while the client still holds stdin open.
func TestCodeModeSignalWithOpenStdin(t *testing.T) {
	cmd, in, out := codeModeProxy(t)
	io.WriteString(in, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n")
	out.(*os.File).SetReadDeadline(time.Now().Add(5 * time.Second))
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || !strings.Contains(line, `"id":1`) {
		t.Fatalf("%q %v", line, err)
	}
	cmd.Process.Signal(syscall.SIGTERM)
	if err := exits(t, cmd); err != nil {
		t.Fatal(err)
	}
}

// A second signal ends the proxy while a reply write blocks on a client that stopped reading.
func TestCodeModeSecondSignal(t *testing.T) {
	cmd, in, _ := codeModeProxy(t)
	go func() {
		ping := strings.Repeat(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n", 1000)
		for range 10 {
			if _, err := io.WriteString(in, ping); err != nil {
				return
			}
		}
	}()
	time.Sleep(time.Second)
	cmd.Process.Signal(syscall.SIGTERM)
	time.Sleep(200 * time.Millisecond)
	cmd.Process.Signal(syscall.SIGTERM)
	exits(t, cmd)
}
