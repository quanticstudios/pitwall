//go:build unix

package codemode_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/codemode"
)

// A helper an upstream left running ends with the proxy, even when the upstream exits cleanly.
func TestServeEndsUpstreamHelpers(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "helper")
	servers := map[string]codemode.Server{"math": {Command: os.Args[0], Args: []string{"fake", filepath.Join(dir, "closed"), pidFile}}}
	if err := codemode.Serve(t.Context(), servers, time.Second, strings.NewReader(""), new(strings.Builder)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the upstream's helper outlived the proxy")
		}
	}
}
