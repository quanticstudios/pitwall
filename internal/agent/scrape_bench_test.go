package agent

import (
	"os"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// BenchmarkScrapeScreen is the screen read checkWaiting makes per working
// pane per poll.
func BenchmarkScrapeScreen(b *testing.B) {
	for _, f := range []string{"claude-spinner.txt", "claude-permission.txt", "codex-idle.txt"} {
		raw, err := os.ReadFile("testdata/" + f)
		if err != nil {
			b.Fatal(err)
		}
		e := vt.New(100, 30, nil)
		e.Write([]byte(strings.ReplaceAll(strings.TrimRight(string(raw), "\n"), "\n", "\r\n")))
		g := e.Snapshot()
		b.Run(f, func(b *testing.B) {
			for b.Loop() {
				ScrapeScreen(model.ProviderClaude, g)
			}
		})
	}
}
