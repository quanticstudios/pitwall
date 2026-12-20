package antigravity

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
)

// LimitLines are agy's quota groups at at in its /usage's words: each
// group's name and models, then each limit, longest first, with what
// remains and when it refreshes. "" without any.
func LimitLines(ls []flow.Limit, at time.Time) string {
	var groups []string
	for _, l := range ls {
		lines := []string{l.Name}
		if l.Description != "" {
			lines = append(lines, l.Description)
		}
		for _, w := range slices.Backward(l.Windows) {
			w = w.Now(at)
			s := fmt.Sprintf("%s: %.2f%%", bucketName(w.Minutes), max(0, min(100, 100-w.Used)))
			switch {
			case !w.Resets.IsZero():
				s += " · refreshes in " + span(w.Resets.Sub(at))
			case w.Used == 0:
				s += " · quota available"
			}
			lines = append(lines, s)
		}
		groups = append(groups, strings.Join(lines, "\n"))
	}
	return strings.Join(groups, "\n\n")
}

// bucketName is a window as agy names its bucket.
func bucketName(minutes int64) string {
	switch minutes {
	case 7 * 24 * 60:
		return "Weekly Limit Remaining"
	case 24 * 60:
		return "Daily Limit Remaining"
	case 5 * 60:
		return "Five Hour Limit Remaining"
	}
	return span(time.Duration(minutes)*time.Minute) + " Limit Remaining"
}

// span is d as agy writes it: "6d 23h 31m", "4h 9m".
func span(d time.Duration) string {
	m := max(1, int64(d/time.Minute))
	var parts []string
	for _, u := range []struct {
		n int64
		s string
	}{{m / (24 * 60), "d"}, {m / 60 % 24, "h"}, {m % 60, "m"}} {
		if u.n > 0 {
			parts = append(parts, fmt.Sprint(u.n, u.s))
		}
	}
	return strings.Join(parts, " ")
}
