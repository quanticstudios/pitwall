//go:build !android

package mobile

import (
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"
)

func labels(r *input.Router) []string {
	var out []string
	for _, n := range r.AppendSemantics(nil) {
		out = append(out, n.Desc.Label)
	}
	return out
}

// TestWaitingFilterShows: with Waiting only on, the Agents list says so in a
// bar with Clear filter, which turns it off.
func TestWaitingFilterShows(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.list.feed, a.triage.onlyWaiting = true, true
	var r input.Router
	runShellFrame(a, &r, now)
	if got := labels(&r); !slices.Contains(got, "Clear filter") {
		t.Fatalf("no Clear filter in %q", got)
	}
	a.triage.clearFilter.Click()
	runShellFrame(a, &r, now)
	runShellFrame(a, &r, now)
	if a.triage.onlyWaiting {
		t.Fatal("Clear filter left Waiting only on")
	}
	if got := labels(&r); slices.Contains(got, "Clear filter") {
		t.Fatalf("Clear filter still shown: %q", got)
	}
}

// TestOfflineEmptyTabs: a machine that went offline before it sent any tabs
// says so in the body instead of leaving it blank.
func TestOfflineEmptyTabs(t *testing.T) {
	now := time.Date(2026, 12, 16, 9, 41, 0, 0, time.UTC)
	a := proposalTabsApp(Theme(), now)
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.st.Workspaces = nil
	for _, l := range a.links {
		l.online, l.offline, l.retryAt = false, "connection refused", now.Add(5*time.Second)
	}
	var r input.Router
	runShellFrame(a, &r, now)
	if got := labels(&r); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "Tabs show here once it connects") }) {
		t.Fatalf("offline body says nothing: %q", got)
	}
}
