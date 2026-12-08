package panel

import (
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

// TestBlankFor: Timeline says it is reading while the session file has not
// answered, and shows an empty state once it has and there is nothing, or its
// rows when there are some.
func TestBlankFor(t *testing.T) {
	claude := &model.Pane{Provider: model.ProviderClaude, Transcript: "/t"}
	feed := &flow.Feed{}
	full := &flow.Feed{Plan: []flow.Step{{Text: "a"}}, Subagents: []flow.Subagent{{ID: "s"}}, Turns: []flow.Turn{{Prompt: "go"}}}
	for _, tc := range []struct {
		name string
		in   Input
		v    View
		want string // "wait:" for a loading line, "" for rows
	}{
		{"no pane timeline", Input{}, ViewTimeline, "terminal:No pane is focused."},
		{"shell timeline", Input{Pane: &model.Pane{}}, ViewTimeline, "bot:"},
		{"no session file pitwall reads", Input{Pane: &model.Pane{Provider: model.ProviderAmp}}, ViewTimeline, "book-open:Amp keeps no session file pitwall reads."},
		{"reading the session", Input{Pane: claude, WaitFeed: true}, ViewTimeline, "wait:Reading the session file…"},
		{"no session file", Input{Pane: claude}, ViewTimeline, "book-open:"},
		{"no timeline", Input{Pane: claude, Feed: feed}, ViewTimeline, "zap:Nothing has happened in this session yet."},
		{"timeline", Input{Pane: claude, Feed: full}, ViewTimeline, ""},
	} {
		b := blankFor(&tc.in, tc.v)
		got := ""
		if b != nil {
			got = b.icon + ":" + b.text
			if b.wait {
				got = "wait:" + b.text
			}
		}
		if tc.want == "" && got != "" || !strings.HasPrefix(got, tc.want) || strings.Contains(got, "Changes") {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
