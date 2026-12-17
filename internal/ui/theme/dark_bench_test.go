package theme

import "testing"

// BenchmarkDark is building the default theme, fonts and all, as the
// window does at start.
func BenchmarkDark(b *testing.B) {
	for b.Loop() {
		Dark()
	}
}

// BenchmarkDarkCold is the first theme of a process: its fonts parsed.
func BenchmarkDarkCold(b *testing.B) {
	for b.Loop() {
		fontMu.Lock()
		fontCache = map[string]fontSet{}
		fontMu.Unlock()
		Dark()
	}
}
