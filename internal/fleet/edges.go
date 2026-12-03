package fleet

import (
	"cmp"
	"slices"
	"time"
)

// Messages is which messages the map draws as arrows.
type Messages int

const (
	MessagesOff   Messages = iota
	MessagesLive           // the last LiveWindow, plus the selected lane's older ones, dimmed
	MessagesToday          // since local midnight
)

// LiveWindow is how far back Live reaches.
const LiveWindow = 15 * time.Minute

// Message is one message between actors: tab ids, NodeYou or NodePitwall.
// A broadcast is one Message per recipient fixed when it was sent, each
// with All set.
type Message struct {
	From, To  string
	At        time.Time
	Kind      string // "brief", "ci", "ask", "answer", ...
	Delivered bool   // queued, failed and dropped ones draw no arrow
	All       bool
}

// Edge is the arrow for every delivered message from one actor to another.
type Edge struct {
	From, To string
	Count    int
	Last     time.Time
	Kind     string // the latest message's
	All      bool   // every message on it was a broadcast
	// Dim marks an edge Live keeps only because it touches the selected
	// lane: none of its messages are in the window.
	Dim bool
}

// Edges aggregates msgs into arrows for mode at now, sorted by From then To.
// selected is the selected lane's id, "" for none.
func Edges(msgs []Message, mode Messages, now time.Time, selected string) []Edge {
	if mode == MessagesOff {
		return nil
	}
	since := now.Add(-LiveWindow)
	if mode == MessagesToday {
		y, m, d := now.Date()
		since = time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	}
	type key struct{ from, to string }
	edges := map[key]*Edge{}
	for _, m := range msgs {
		if !m.Delivered || m.At.After(now) {
			continue
		}
		fresh := m.At.After(since) // gone at the window's edge, when the view's wakeup lands
		mine := selected != "" && (m.From == selected || m.To == selected)
		if !fresh && !(mode == MessagesLive && mine) {
			continue
		}
		k := key{m.From, m.To}
		e := edges[k]
		if e == nil {
			e = &Edge{From: m.From, To: m.To, All: true, Dim: true}
			edges[k] = e
		}
		e.Count++
		if !m.At.Before(e.Last) {
			e.Last, e.Kind = m.At, m.Kind
		}
		e.All = e.All && m.All
		e.Dim = e.Dim && !fresh
	}
	out := make([]Edge, 0, len(edges))
	for _, e := range edges {
		out = append(out, *e)
	}
	slices.SortFunc(out, func(a, b Edge) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To)) })
	return out
}
