package web

import "testing"

func TestSidebarFeedIgnoresLoadSequence(t *testing.T) {
	var feed sidebarFeed
	state := SidebarState{}
	load := MachineLoad{CPU: 10, Mem: 20, DiskFree: 30, Seq: 1}
	if got := feed.frames(state, &load, nil, true); len(got) != 2 {
		t.Fatalf("initial sidebar pushes = %q, want notice and load", got)
	}
	next := load
	next.Seq++
	if got := feed.frames(state, &next, nil, false); len(got) != 0 {
		t.Fatalf("sequence-only update pushed %q", got)
	}
	next.CPU++
	if got := feed.frames(state, &next, nil, false); len(got) != 1 {
		t.Fatalf("CPU update pushed %q, want one load frame", got)
	}
}
