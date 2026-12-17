package panel

import (
	"testing"
	"time"

	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// BenchmarkTranscriptLedger is one idle frame of a long chat in the Ledger
// layout, nothing scrolled or changed since the last frame.
func BenchmarkTranscriptLedger(b *testing.B) {
	th := theme.Dark()
	s := codeChat(200)
	tr := Transcript{ChatLayout: LayoutLedger}
	var ops op.Ops
	now := time.Now()
	transcriptFrame(&tr, th, s, &ops, now)
	transcriptFrame(&tr, th, s, &ops, now)
	for i := 0; b.Loop(); i++ {
		transcriptFrame(&tr, th, s, &ops, now.Add(time.Duration(i)*time.Millisecond))
	}
}
