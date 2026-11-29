package vt

import (
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
	xvt "github.com/charmbracelet/x/vt"
)

// Clear clears the main screen and its scrollback, keeping the current prompt
// line at the top with the cursor at its column. It does nothing and reports
// false while the alternate screen is active. Callers find it through an
// interface check.
func (t *emulator) Clear() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.e.IsAltScreen() {
		return false
	}
	w, h := t.e.Width(), t.e.Height()
	lines, flags, cur, saved := t.e.MainLines()
	start, end := min(max(cur.Y, 0), h-1), min(max(cur.Y, 0), h-1)
	for start > 0 && flags[start-1]&xvt.LineWrapped != 0 {
		start--
	}
	for end+1 < h && flags[end]&xvt.LineWrapped != 0 {
		end++
	}
	top := t.st.hist.pushed
	// Keep a multi-line OSC 133 prompt whose 133;B landed on the cursor's
	// logical line with no output or end mark since its 133;A.
	var sawB bool
	for i := len(t.st.shell) - 1; i >= 0; i-- {
		m := t.st.shell[i]
		if m.Kind == "C" || m.Kind == "D" {
			break
		}
		if m.Kind == "B" && m.At.Line >= top+uint64(start) && m.At.Line <= top+uint64(end) {
			sawB = true
		}
		if m.Kind == "A" {
			if sawB && m.At.Line >= top && m.At.Line < top+uint64(start) {
				start = int(m.At.Line - top)
				for start > 0 && flags[start-1]&xvt.LineWrapped != 0 {
					start--
				}
			}
			break
		}
	}

	keep := end - start + 1
	screen := make([]uv.Line, h)
	soft := make([]xvt.LineFlags, h)
	for i := range keep {
		screen[i] = slices.Clone(lines[start+i])
		soft[i] = flags[start+i]
	}
	for i := keep; i < h; i++ {
		screen[i] = uv.NewLine(w)
	}
	cur.Y -= start
	if saved.Y >= start && saved.Y <= end {
		saved.Y -= start
	} else {
		saved = uv.Pos(0, 0)
	}
	t.e.SetMainLines(screen, soft, cur, saved)
	if sb := t.e.Scrollback(); sb.Len() > 0 {
		clear(sb.Lines())
		sb.Clear()
	}
	t.st.hist.clear()
	t.st.gfx.clear(t.e, t.st, "history")
	t.st.gfx.clear(t.e, t.st, "screen")

	lo, hi := top+uint64(start), top+uint64(end)
	kept := t.st.shell[:0]
	for _, m := range t.st.shell {
		if m.At.Line >= lo && m.At.Line <= hi {
			m.At.Line -= uint64(start)
			kept = append(kept, m)
		}
	}
	clear(t.st.shell[len(kept):])
	t.st.shell = kept
	t.st.hasPrompt = hasPromptMark(t.st.shell)
	t.st.last = nil
	t.st.writeSeq.Add(1)
	return true
}
