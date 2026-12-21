package codemode_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func interpret(t *testing.T, code string) (rusage *syscall.Rusage, stderr string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "codemode")
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"Code":%q,"Timeout":%d}`+"\n", code, 20*time.Second))
	var errs bytes.Buffer
	cmd.Stderr = &errs
	cmd.Run()
	return cmd.ProcessState.SysUsage().(*syscall.Rusage), errs.String()
}

// One native allocation far past the cap fails at the OS limit instead of being made.
func TestOneAllocationStaysBounded(t *testing.T) {
	ru, stderr := interpret(t, `let s="x".repeat(2**20); return s.repeat(3000).length`)
	if ru.Maxrss > 1<<20 { // KiB
		t.Fatalf("interpreter peaked at %d KiB", ru.Maxrss)
	}
	if !strings.Contains(stderr, "out of memory") && !strings.Contains(stderr, "failed to allocate") {
		t.Fatalf("%.300s", stderr)
	}
}

// Native recursion stops at the Go stack cap, not at the deadline or 1 GB.
func TestNativeRecursionStackCap(t *testing.T) {
	if race {
		t.Skip("under -race the OS limit ends it first")
	}
	_, stderr := interpret(t, `let a=[];for(let i=0;i<1e6;i++)a=[a];return String(a).length`)
	if !strings.Contains(stderr, "stack exceeds 67108864-byte limit") {
		t.Fatalf("%.300s", stderr)
	}
}
