package codex

import (
	"fmt"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
)

// LimitLines are Codex's limits at at in its /status's words, a line a
// window: "Weekly limit: 99% left (resets 11:03 PM on 26 Dec)", a named
// limit's under its name. "" without any.
func LimitLines(ls []flow.Limit, at time.Time) string {
	var out []string
	for _, l := range ls {
		for _, w := range l.Windows {
			w = w.Now(at)
			name := strings.TrimSpace(l.Name + " " + windowName(w.Minutes))
			s := fmt.Sprintf("%s: %.0f%% left", name, max(0, min(100, 100-w.Used)))
			if !w.Resets.IsZero() {
				r, f := w.Resets.Local(), "3:04 PM"
				if y, m, d := r.Date(); y != at.Local().Year() || m != at.Local().Month() || d != at.Local().Day() {
					f += " on 2 Jan"
				}
				s += " (resets " + r.Format(f) + ")"
			}
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n")
}

// windowName is a window as /status names it: "5h limit", "Weekly limit".
func windowName(minutes int64) string {
	switch {
	case minutes == 7*24*60:
		return "Weekly limit"
	case minutes >= 28*24*60 && minutes <= 31*24*60:
		return "Monthly limit"
	case minutes%(24*60) == 0:
		return fmt.Sprintf("%dd limit", minutes/(24*60))
	}
	return fmt.Sprintf("%dh limit", max(1, (minutes+30)/60))
}
