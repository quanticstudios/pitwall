package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestGitReadWireSchema(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
	}
	git("init", "--initial-branch=main")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false",
		"commit", "--allow-empty", "-m", "initial")
	if err := os.WriteFile(filepath.Join(dir, "draft.txt"), []byte("draft\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root := loadSchema(t)
	for _, cmd := range gitDiffCommands {
		r := readGitDiff(cmd, cmd, dir, gitDiffRequest{Scope: "uncommitted", Path: "draft.txt"})
		if r["ok"] != true {
			t.Fatalf("%s: %v", cmd, r)
		}
		var frame any
		if err := json.Unmarshal(mustJSON(r), &frame); err != nil {
			t.Fatal(err)
		}
		if errs := validate(root, root, frame, cmd); len(errs) != 0 {
			t.Errorf("%s result fails the wire schema: %v", cmd, errs)
		}
	}
	for _, cmd := range []string{"gitFiles", "gitDiff"} {
		var frame any
		if err := json.Unmarshal(mustJSON(map[string]any{
			"type": cmd, "id": "too-many", "sessionId": "s1", "scope": "uncommitted",
			"paths": slices.Repeat([]string{"draft.txt"}, 1001),
		}), &frame); err != nil {
			t.Fatal(err)
		}
		if errs := validate(root, root, frame, cmd); len(errs) == 0 {
			t.Errorf("%s schema accepted more than 1000 paths", cmd)
		}
	}
}
