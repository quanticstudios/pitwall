package panel

import (
	"testing"

	"github.com/quanticstudios/pitwall/internal/session"
)

// TestDestructive: commands that delete or rewrite what cannot be got
// back read as destructive; everyday ones, and look-alikes, do not.
func TestDestructive(t *testing.T) {
	yes := []string{
		"rm -rf build",
		"rm -fr /",
		"sudo rm -r ~/old",
		"cd x && rm --recursive y",
		"git push --force origin main",
		"git push -f",
		"git push origin +main",
		"git -C repo push --force-with-lease",
		"git reset --hard HEAD~3",
		"git clean -fdx",
		"git branch -D feature",
		"psql -c 'DROP TABLE users'",
		"echo 'drop database prod;' | mysql",
		"TRUNCATE TABLE logs",
		"mkfs.ext4 /dev/sdb1",
		"dd if=/dev/zero of=/dev/sda bs=1M",
		"terraform destroy -auto-approve",
		"kubectl delete ns prod",
	}
	no := []string{
		"ls -la",
		"rm notes.txt",
		"rm -f stale.lock",
		"git push origin main",
		"git stash push -m wip",
		"git reset HEAD file.go",
		"git branch -d merged",
		"go test ./...",
		"grep -rn dropTable src",
		"echo format",
		"npm run reset",
	}
	for _, c := range yes {
		if !destructive(c) {
			t.Errorf("%q does not read as destructive", c)
		}
	}
	for _, c := range no {
		if destructive(c) {
			t.Errorf("%q reads as destructive", c)
		}
	}
}

// TestApprovalDanger: a command approval that runs a destructive command
// is a danger card; a file edit with a scary name is not.
func TestApprovalDanger(t *testing.T) {
	if !approvalDanger(bashApproval("r1", "git reset --hard")) {
		t.Fatal("git reset --hard is not a danger card")
	}
	if approvalDanger(bashApproval("r2", "go build ./...")) {
		t.Fatal("go build is a danger card")
	}
	edit := session.Approval{ID: "r3", RequestType: session.RequestFileChange, Request: &session.ToolRequest{ToolName: "Edit", FilePath: "/w/rm -rf.md"}}
	if approvalDanger(edit) {
		t.Fatal("a file edit is a danger card")
	}
}
