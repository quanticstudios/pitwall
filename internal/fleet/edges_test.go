package fleet

import (
	"testing"
	"time"
)

func TestEdges(t *testing.T) {
	now := time.Date(2026, 12, 3, 14, 40, 0, 0, time.Local)
	at := func(min int) time.Time { return now.Add(-time.Duration(min) * time.Minute) }
	msgs := []Message{
		{From: "o", To: "w3", At: at(120), Kind: "brief", Delivered: true},
		{From: "o", To: "w7", At: at(110), Kind: "brief", Delivered: true},
		{From: "w3", To: NodeYou, At: at(9), Kind: "ask", Delivered: true},
		{From: NodePitwall, To: "w5", At: at(16), Kind: "ci", Delivered: true},
		{From: NodePitwall, To: "w5", At: at(5), Kind: "ci", Delivered: true},
		{From: NodePitwall, To: "w5", At: at(2), Kind: "ci", Delivered: false}, // queued
		{From: "o", To: "w3", At: at(3), Kind: "send", Delivered: true, All: true},
		{From: "o", To: "w5", At: at(3), Kind: "send", Delivered: true, All: true},
		{From: "o", To: "w1", At: now.Add(-15 * time.Hour), Delivered: true}, // yesterday
	}
	if Edges(msgs, MessagesOff, now, "w3") != nil {
		t.Error("Off draws arrows")
	}
	live := Edges(msgs, MessagesLive, now, "w3")
	want := []Edge{
		{From: "o", To: "w3", Count: 2, Last: at(3), Kind: "send", All: false},
		{From: "o", To: "w5", Count: 1, Last: at(3), Kind: "send", All: true},
		{From: NodePitwall, To: "w5", Count: 1, Last: at(5), Kind: "ci", All: false},
		{From: "w3", To: NodeYou, Count: 1, Last: at(9), Kind: "ask"},
	}
	if !equal(live, want) {
		t.Errorf("live\n got %+v\nwant %+v", live, want)
	}
	// Without a selection, the old brief to w3 leaves; selecting w7 keeps
	// its own brief, dimmed.
	if e := Edges(msgs, MessagesLive, now, ""); len(e) != 4 || e[0].Count != 1 {
		t.Errorf("live, nothing selected: %+v", e)
	}
	sel := Edges(msgs, MessagesLive, now, "w7")
	if len(sel) != 5 || sel[2].To != "w7" || !sel[2].Dim || sel[1].Dim {
		t.Errorf("live, w7 selected: %+v", sel)
	}
	today := Edges(msgs, MessagesToday, now, "")
	if len(today) != 5 || today[0].Count != 2 || today[3].Count != 2 {
		t.Errorf("today: %+v", today)
	}
	for _, e := range today {
		if e.To == "w1" || e.Dim {
			t.Errorf("today: %+v", e)
		}
	}
}

func equal(a, b []Edge) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
