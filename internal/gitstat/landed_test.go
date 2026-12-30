package gitstat

import (
	"maps"
	"slices"
	"testing"
	"time"
)

// TestLandedTickets: the tickets that main's newer commits start with have
// landed; ones only mentioned, reverted, older or on a branch have not.
func TestLandedTickets(t *testing.T) {
	dir := repo(t)
	runGit(t, dir, "branch", "-M", "main")
	at := func(when, subject string) {
		t.Helper()
		t.Setenv("GIT_COMMITTER_DATE", when)
		runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", subject)
	}
	at("2026-12-01T10:00:00Z", "DEMO-1: before the plan")
	at("2026-12-03T10:00:00Z", "DEMO-2: add the export")
	at("2026-12-03T11:00:00Z", "[DEMO-3] fix a crash found in DEMO-4")
	at("2026-12-03T12:00:00Z", "DEMO-5, DEMO-6: one pull request")
	at("2026-12-03T13:00:00Z", `Revert "DEMO-7: too early"`)
	at("2026-12-03T14:00:00Z", "docs: plan DEMO-8")
	runGit(t, dir, "checkout", "-q", "-b", "demo-9")
	at("2026-12-03T15:00:00Z", "DEMO-9: not merged")

	since := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	got, err := LandedTickets(t.Context(), dir, since)
	if err != nil {
		t.Fatal(err)
	}
	if ids, want := slices.Sorted(maps.Keys(got)), []string{"DEMO-2", "DEMO-3", "DEMO-5", "DEMO-6"}; !slices.Equal(ids, want) {
		t.Fatalf("landed %v, want %v", ids, want)
	}
	if want := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC); !got["DEMO-2"].Equal(want) {
		t.Errorf("DEMO-2 landed at %v, want %v", got["DEMO-2"], want)
	}
	runGit(t, dir, "branch", "-m", "main", "trunk")
	if got, err := LandedTickets(t.Context(), dir, since); err != nil || len(got) != 0 {
		t.Errorf("without a main branch: %v, %v", got, err)
	}
}
