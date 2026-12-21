package devshot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// browsers counts the capture browsers whose profile is under tmp, by a
// pattern that can't match pgrep itself.
func browsers(t *testing.T, tmp string) int {
	t.Helper()
	pat := "[" + tmp[:1] + "]" + regexp.QuoteMeta(tmp[1:]) + "/pitwall-shot-"
	out, _ := exec.Command("pgrep", "-c", "-f", pat).Output() // exit 1 when none
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// TestCaptureDiesWithParent: a pitwall that dies mid-capture, running no
// cleanup, takes the browser with it.
func TestCaptureDiesWithParent(t *testing.T) {
	liveBrowser(t)
	if page := os.Getenv("DEVSHOT_ORPHAN"); page != "" { // the dying pitwall
		failed := make(chan error, 1)
		go func() { _, err := Capture(context.Background(), page); failed <- err }()
		for range 300 { // a loaded machine can take far longer than 10s to start Chromium
			select {
			case err := <-failed:
				fmt.Println("capture ended before its browser was seen:", err)
				os.Exit(4)
			default:
			}
			if browsers(t, os.Getenv("TMPDIR")) > 0 {
				time.Sleep(500 * time.Millisecond) // its helpers start too
				os.Exit(0)
			}
			time.Sleep(100 * time.Millisecond)
		}
		os.Exit(3)
	}
	tmp := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCaptureDiesWithParent$")
	cmd.Env = append(os.Environ(), "DEVSHOT_ORPHAN="+hangingPage(t), "TMPDIR="+tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the capture never started a browser: %v\n%s", err, out)
	}
	for range 100 {
		if browsers(t, tmp) == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	pat := "[" + tmp[:1] + "]" + regexp.QuoteMeta(tmp[1:]) + "/pitwall-shot-"
	exec.Command("pkill", "-KILL", "-f", pat).Run()
	t.Fatal("the browser outlived the pitwall that started it")
}
