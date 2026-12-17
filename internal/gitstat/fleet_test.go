package gitstat

import (
	"path/filepath"
	"testing"
)

func TestOriginDefaultBranch(t *testing.T) {
	parallel(t)
	dir := repo(t)
	if got := OriginDefaultBranch(t.Context(), dir); got != "" {
		t.Fatalf("with no origin/HEAD: %q, want unknown", got)
	}
	if got, err := defaultRef(t.Context(), dir); got != "refs/heads/main" || err != nil {
		t.Fatalf("diff base = %q, %v; want refs/heads/main", got, err)
	}
	runGit(t, dir, "update-ref", "refs/remotes/origin/team/trunk", "HEAD")
	runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/team/trunk")
	if got := OriginDefaultBranch(t.Context(), dir); got != "team/trunk" {
		t.Fatalf("origin/HEAD = %q, want team/trunk", got)
	}
	runGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/heads/main")
	if got := OriginDefaultBranch(t.Context(), dir); got != "" {
		t.Fatalf("origin/HEAD pointing outside origin: %q, want unknown", got)
	}
}

func TestDefaultBranchWithoutRemote(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty.gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	dir := repo(t)
	runGit(t, dir, "branch", "-m", "main", "master")
	st, err := Stats(t.Context(), dir)
	if err != nil || st.DefaultBranch != "master" {
		t.Fatalf("no remote on master: %+v, %v; want DefaultBranch master", st, err)
	}
	runGit(t, dir, "switch", "-c", "feature")
	writeFile(t, dir, "a.txt", "hi\n")
	commit(t, dir)
	st, err = Stats(t.Context(), dir)
	if err != nil || st.DefaultBranch != "master" || st.Pushed {
		t.Fatalf("no remote on feature: %+v, %v; want DefaultBranch master, Pushed false", st, err)
	}
	runGit(t, dir, "switch", "-c", "stacked")
	writeFile(t, dir, "b.txt", "next\n")
	commit(t, dir)
	st, err = StatsFrom(t.Context(), dir, "feature")
	if err != nil || st.DefaultBranch != "master" || st.Base != "refs/heads/feature" {
		t.Fatalf("no remote stacked: %+v, %v; want DefaultBranch master, Base refs/heads/feature", st, err)
	}

	// With no main/master, no init.defaultBranch, and a non-bare repo, the
	// main checkout's current feature branch must not be reported as default.
	runGit(t, dir, "branch", "-D", "master")
	wt := filepath.Join(t.TempDir(), "worker-feature")
	runGit(t, dir, "worktree", "add", "-b", "worker-feature", wt, "feature")
	writeFile(t, wt, "c.txt", "wt\n")
	commit(t, wt)
	st, err = Stats(t.Context(), dir)
	if err != nil || st.DefaultBranch != "" {
		t.Fatalf("non-bare without main/master: %+v, %v; want empty DefaultBranch", st, err)
	}
	st, err = StatsFrom(t.Context(), wt, "feature")
	if err != nil || st.DefaultBranch != "" {
		t.Fatalf("linked worktree without main/master: %+v, %v; want empty DefaultBranch", st, err)
	}

	// init.defaultBranch is used only when that branch exists in the repo.
	runGit(t, dir, "config", "init.defaultBranch", "trunk")
	st, err = Stats(t.Context(), dir)
	if err != nil || st.DefaultBranch != "" {
		t.Fatalf("missing init.defaultBranch target: %+v, %v; want empty DefaultBranch", st, err)
	}
	runGit(t, dir, "branch", "trunk", "feature")
	st, err = Stats(t.Context(), dir)
	if err != nil || st.DefaultBranch != "trunk" {
		t.Fatalf("init.defaultBranch trunk: %+v, %v; want DefaultBranch trunk", st, err)
	}
	st, err = StatsFrom(t.Context(), wt, "trunk")
	if err != nil || st.DefaultBranch != "trunk" || st.Base != "refs/heads/trunk" {
		t.Fatalf("linked worktree with init.defaultBranch: %+v, %v; want DefaultBranch trunk, Base refs/heads/trunk", st, err)
	}

	// A bare repository's HEAD is a valid default-branch fallback for its worktrees.
	bare := filepath.Join(t.TempDir(), "bare.git")
	runGit(t, dir, "clone", "--bare", dir, bare)
	runGit(t, bare, "symbolic-ref", "HEAD", "refs/heads/trunk")
	bwt := filepath.Join(t.TempDir(), "bare-worker")
	runGit(t, bare, "worktree", "add", "-b", "bare-worker", bwt, "trunk")
	writeFile(t, bwt, "d.txt", "bare\n")
	commit(t, bwt)
	st, err = StatsFrom(t.Context(), bwt, "trunk")
	if err != nil || st.DefaultBranch != "trunk" {
		t.Fatalf("bare repo worktree: %+v, %v; want DefaultBranch trunk", st, err)
	}
}

func TestPushed(t *testing.T) {
	parallel(t)
	dir := repo(t)
	remote := t.TempDir()
	runGit(t, remote, "init", "--bare")
	runGit(t, dir, "remote", "add", "origin", remote)
	runGit(t, dir, "switch", "-c", "fleet/worker")
	check := func(want bool) {
		t.Helper()
		if got := Pushed(t.Context(), dir); got != want {
			t.Errorf("Pushed = %t, want %t", got, want)
		}
		got, err := Stats(t.Context(), dir)
		if err != nil || got.Pushed != want {
			t.Errorf("Stats.Pushed = %t, %v; want %t", got.Pushed, err, want)
		}
	}
	check(false)
	runGit(t, dir, "push", "origin", "fleet/worker")
	check(true)
	runGit(t, dir, "switch", "--detach")
	check(false)
	runGit(t, dir, "switch", "fleet/worker")
	writeFile(t, dir, "file.txt", "local work\n")
	commit(t, dir)
	check(false)
	runGit(t, dir, "push", "origin", "fleet/worker")
	runGit(t, dir, "reset", "--keep", "HEAD^")
	check(true)
}

func TestStatsFrom(t *testing.T) {
	parallel(t)
	dir := repo(t)
	runGit(t, dir, "switch", "-c", "fleet/data")
	writeFile(t, dir, "data.txt", "one\ntwo\n")
	commit(t, dir)
	runGit(t, dir, "switch", "-c", "fleet/ui")
	writeFile(t, dir, "ui.txt", "three\n")
	commit(t, dir)
	for _, c := range []struct {
		onto, base string
		add, ahead int
	}{
		{"", "refs/heads/main", 3, 2},
		{"fleet/data", "refs/heads/fleet/data", 1, 1},
		{"gone", "refs/heads/main", 3, 2},
	} {
		got, err := StatsFrom(t.Context(), dir, c.onto)
		if err != nil || got.Base != c.base || got.Additions != c.add || got.Ahead != c.ahead {
			t.Errorf("StatsFrom(%q) = %+v, %v; want base %s, %d added", c.onto, got, err, c.base, c.add)
		}
	}
	runGit(t, dir, "update-ref", "refs/remotes/origin/fleet/data", "fleet/data")
	if got, _ := StatsFrom(t.Context(), dir, "fleet/data"); got.Base != "refs/remotes/origin/fleet/data" {
		t.Errorf("origin's copy not preferred: base %s", got.Base)
	}
	for _, onto := range []string{"origin/fleet/data", "refs/heads/fleet/data"} {
		if got, _ := StatsFrom(t.Context(), dir, onto); got.Additions != 1 {
			t.Errorf("qualified onto %q: base %s, %d added", onto, got.Base, got.Additions)
		}
	}
	// A branch made with worktree new --from counts against that branch
	// before it has a PR or a task.
	runGit(t, dir, "config", "branch.fleet/ui."+fromKey, "fleet/data")
	for _, onto := range []string{"", "gone"} {
		if got, _ := StatsFrom(t.Context(), dir, onto); got.Base != "refs/remotes/origin/fleet/data" || got.Additions != 1 {
			t.Errorf("recorded base, onto %q: base %s, %d added", onto, got.Base, got.Additions)
		}
	}
}

func TestCommonDir(t *testing.T) {
	parallel(t)
	dir := repo(t)
	wt := t.TempDir() + "/linked"
	runGit(t, dir, "worktree", "add", "-b", "linked", wt)
	main, linked := CommonDir(t.Context(), dir), CommonDir(t.Context(), wt)
	if main == "" || main != linked {
		t.Fatalf("CommonDir = %q and %q, want one directory", main, linked)
	}
	if got := CommonDir(t.Context(), t.TempDir()); got != "" {
		t.Fatalf("outside a repo: %q", got)
	}
}
