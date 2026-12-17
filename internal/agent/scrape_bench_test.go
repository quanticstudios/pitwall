package agent

import (
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

// BenchmarkScrapeScreen is the screen read checkWaiting makes per working
// pane per poll.
func BenchmarkScrapeScreen(b *testing.B) {
	for _, tc := range []struct {
		file     string
		provider model.Provider
	}{
		{"claude-spinner.txt", model.ProviderClaude},
		{"claude-permission.txt", model.ProviderClaude},
		{"codex-idle.txt", model.ProviderCodex},
	} {
		g := screenFixture(b, tc.file)
		b.Run(tc.file, func(b *testing.B) {
			for b.Loop() {
				ScrapeScreen(tc.provider, g)
			}
		})
	}
}
