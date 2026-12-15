package forge

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestRunIgnoresGHRepoAndHangs: gh runs for dir's repository, whatever
// GH_REPO says, with no askpass, and a gh whose child keeps its output
// open does not hold Run past the deadline.
func TestRunIgnoresGHRepoAndHangs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh scripts")
	}
	bin := t.TempDir()
	gh := filepath.Join(bin, "gh")
	os.WriteFile(gh, []byte("#!/bin/sh\nif [ \"$1\" = hang ]; then sleep 30 & sleep 30; fi\necho \"repo=$GH_REPO askpass=$GIT_ASKPASS\"\n"), 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_REPO", "someone/else")
	t.Setenv("GIT_ASKPASS", "/bin/askpass")
	dir := t.TempDir()
	out, err := Run(context.Background(), dir, "env")
	if err != nil || strings.TrimSpace(string(out)) != "repo= askpass=" {
		t.Fatalf("gh saw %q, %v", out, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	Run(ctx, dir, "hang")
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Run took %v with a gh that hangs", d)
	}
}
