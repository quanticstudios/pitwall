package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/session"
)

func TestLastCacheExpiry(t *testing.T) {
	at := func(s string) time.Time { tm, _ := time.Parse(time.RFC3339Nano, s); return tm }
	for _, tc := range []struct {
		file string
		want time.Time
		hour bool
		ok   bool
	}{
		// A subagent's later reply keeps the main thread's cache.
		{"hour.jsonl", at("2026-12-08T11:00:05Z"), true, true},
		// The last reply wrote five-minute tokens: five minutes from it.
		{"five.jsonl", at("2026-12-08T10:35:00.5Z"), false, true},
		// The last reply only read the cache, which keeps the hour an earlier write gave it.
		{"read.jsonl", at("2026-12-08T11:30:00.5Z"), true, true},
		{"none.jsonl", time.Time{}, false, false},
		{"missing.jsonl", time.Time{}, false, false},
	} {
		got, hour, ok := lastCacheExpiry("testdata/cache/" + tc.file)
		if !got.Equal(tc.want) || hour != tc.hour || ok != tc.ok {
			t.Errorf("%s: got %v %v %v, want %v %v %v", tc.file, got, hour, ok, tc.want, tc.hour, tc.ok)
		}
	}
}

func TestCacheRecap(t *testing.T) {
	turn := func(s string) *string { return &s }
	edit := func(p string) *session.ToolCall {
		return &session.ToolCall{ToolName: "Edit", Input: []byte(`{"file_path":"` + p + `"}`)}
	}
	s := session.Snapshot{Content: []session.Item{
		{Kind: session.KindUserPrompt, Text: "Fix the login bug in auth.go", TurnID: turn("t1")},
		{Kind: session.KindToolCall, Tool: edit("/w/auth.go"), TurnID: turn("t1")},
		{Kind: session.KindAssistantText, Text: "Fixed it.", TurnID: turn("t1")},
		{Kind: session.KindUserPrompt, Text: strings.Repeat("long ", 100), TurnID: turn("t2")},
		{Kind: session.KindToolCall, Tool: edit("/w/auth.go"), TurnID: turn("t2")},
		{Kind: session.KindToolCall, Tool: &session.ToolCall{ToolName: "Write", Input: []byte(`{"file_path":"/w/auth_test.go"}`)}, TurnID: turn("t2")},
		{Kind: session.KindToolCall, Tool: &session.ToolCall{ToolName: "TodoWrite", Tasks: []session.Task{
			{Status: "completed", Subject: "Write the test"}, {Status: "in_progress", Subject: "Run CI"}, {Status: "pending", Subject: "Open the PR"}}}, TurnID: turn("t2")},
		{Kind: session.KindAssistantText, Text: "Tests pass; CI next.", TurnID: turn("t2")},
	}}
	got := cacheRecap(s, "fix-login", "abc-123")
	for _, want := range []string{
		"Branch: fix-login",
		"claude --resume abc-123",
		"- Fix the login bug in auth.go",
		"- " + strings.Repeat("long ", 60)[:recapPromptRunes-1] + "…",
		"Tests pass; CI next.",
		"- [in_progress] Run CI",
		"- [pending] Open the PR",
		"- /w/auth.go\n- /w/auth_test.go\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("recap lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"Write the test", "Fixed it."} {
		if strings.Contains(got, not) {
			t.Errorf("recap has %q:\n%s", not, got)
		}
	}
}
