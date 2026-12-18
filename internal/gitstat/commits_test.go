package gitstat

import (
	"context"
	"strings"
	"testing"
)

// TestBranchCommits lists the branch's commits since its merge base, newest
// first, and CommitDiff is one commit's change alone, in Diff's format.
func TestBranchCommits(t *testing.T) {
	parallel(t)
	dir := repo(t)
	ctx := context.Background()
	runGit(t, dir, "checkout", "-q", "-b", "feature")
	writeFile(t, dir, "one.txt", "1\n")
	commit(t, dir)
	writeFile(t, dir, "one.txt", "1\nmore\n")
	writeFile(t, dir, "two.txt", "2\n")
	runGit(t, dir, "add", "--all")
	runGit(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "Second one")
	writeFile(t, dir, "dirty.txt", "not committed\n")

	cs, err := BranchCommits(ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].Subject != "Second one" || cs[1].Subject != "Test change" || len(cs[0].SHA) < 40 || cs[0].ShortSHA == "" {
		t.Fatalf("commits %+v", cs)
	}
	p, err := CommitDiff(ctx, dir, cs[0].SHA)
	if err != nil {
		t.Fatal(err)
	}
	d := string(p.Diff)
	for _, w := range []string{"+++ b/two.txt", "+++ b/one.txt", "\n 1\n+more\n"} {
		if !strings.Contains(d, w) {
			t.Errorf("no %q in\n%s", w, d)
		}
	}
	if strings.Contains(d, "dirty.txt") || p.Root == "" || len(p.Untracked) != 0 {
		t.Errorf("root %q, untracked %q, diff\n%s", p.Root, p.Untracked, d)
	}
	if _, err := CommitDiff(ctx, dir, "--output=x"); err == nil {
		t.Error("an option as a rev ran")
	}
	main, err := BranchCommits(ctx, dir, "feature")
	if err != nil || len(main) != 0 {
		t.Errorf("no commits past the base: %+v %v", main, err)
	}
}

// TestBranchCommitsFirstParent leaves a merged side branch's commits out
// of the branch's own, and the merge commit's diff is against its first
// parent: the side branch's change.
func TestBranchCommitsFirstParent(t *testing.T) {
	parallel(t)
	dir := repo(t)
	ctx := context.Background()
	runGit(t, dir, "checkout", "-q", "-b", "feature")
	writeFile(t, dir, "one.txt", "1\n")
	commit(t, dir)
	runGit(t, dir, "checkout", "-q", "-b", "side")
	writeFile(t, dir, "side.txt", "s\n")
	runGit(t, dir, "add", "--all")
	runGit(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "Side work")
	runGit(t, dir, "checkout", "-q", "feature")
	runGit(t, dir, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "merge", "-q", "--no-ff", "-m", "Merge side", "side")

	cs, err := BranchCommits(ctx, dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, c := range cs {
		subjects = append(subjects, c.Subject)
	}
	if strings.Join(subjects, ",") != "Merge side,Test change" {
		t.Fatalf("commits %q", subjects)
	}
	p, err := CommitDiff(ctx, dir, cs[0].SHA)
	if err != nil {
		t.Fatal(err)
	}
	if d := string(p.Diff); !strings.Contains(d, "+++ b/side.txt") || strings.Contains(d, "one.txt") {
		t.Errorf("merge diff\n%s", d)
	}
}
