package session

import (
	"reflect"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

var skillTestCommands = []Command{
	{Name: "compact", Description: "Summarize history"},
	{Name: "btw", Description: "Ask a side question"},
	{Name: "review", Description: "Review changes"},
	{Name: "config", Description: "Open settings", Terminal: true},
	{Name: "fleet", Description: "Run a fleet of workers", Source: "user"},
	{Name: "ship", Description: "Ship the branch", Source: "project"},
	{Name: "demo:skill", Description: "Plugin skill", Source: "plugin"},
	{Name: "imagegen", Description: "System skill", Source: "system"},
	{Name: "term-skill", Source: "user", Terminal: true},
}

func TestRewriteSkills(t *testing.T) {
	userPrompt := "I just want polish, keep stuff thats not yet in there, in there. we are testing this internaly. do not bother with 200% yet. fix everything else using /fleet"
	for _, tc := range []struct {
		name string
		prov model.Provider
		in   string
		want string
	}{
		// Antigravity: mid-text /skill is prepended; leading /skill is unchanged.
		{"agy mid-text /fleet", model.ProviderAntigravity, userPrompt, "/fleet " + userPrompt},
		{"agy leading /fleet", model.ProviderAntigravity, "/fleet fix everything", "/fleet fix everything"},
		{"agy leading spaced /fleet", model.ProviderAntigravity, "  /fleet fix everything", "  /fleet fix everything"},
		{"agy leading /fleet with repeat", model.ProviderAntigravity, "/fleet fix using /fleet", "/fleet fix using /fleet"},
		{"agy leading built-in keeps text", model.ProviderAntigravity, "/btw what does /fleet do?", "/btw what does /fleet do?"},
		{"agy two mid-text skills", model.ProviderAntigravity, "polish with /fleet and /ship.", "/fleet /ship polish with /fleet and /ship."},
		{"agy duplicate mid-text skill", model.ProviderAntigravity, "use /fleet first, then /fleet again", "/fleet use /fleet first, then /fleet again"},
		{"agy uppercase mid-text skill", model.ProviderAntigravity, "run /FLEET now", "/fleet run /FLEET now"},
		{"agy plugin skill with colon", model.ProviderAntigravity, "try /demo:skill:", "/demo:skill try /demo:skill:"},
		{"agy built-in mid-text ignored", model.ProviderAntigravity, "then /compact", "then /compact"},
		{"agy terminal skill ignored", model.ProviderAntigravity, "open /term-skill", "open /term-skill"},
		{"agy path ignored", model.ProviderAntigravity, "check /tmp/fleet and a/fleet", "check /tmp/fleet and a/fleet"},
		{"agy leading path plus mid-text skill", model.ProviderAntigravity, "/tmp/x fix with /fleet", "/fleet /tmp/x fix with /fleet"},
		{"agy inline code ignored", model.ProviderAntigravity, "why did `/fleet` and `run /fleet` not run?", "why did `/fleet` and `run /fleet` not run?"},
		{"agy attached inline code ignored", model.ProviderAntigravity, "Compare:`run /fleet now` and foo`bar`/fleet", "Compare:`run /fleet now` and foo`bar`/fleet"},
		{"agy unmatched backtick still matches", model.ProviderAntigravity, "it's a `typo, use /fleet", "/fleet it's a `typo, use /fleet"},
		{"agy fenced code ignored", model.ProviderAntigravity, "example:\n```\n/fleet\n```\nplain text", "example:\n```\n/fleet\n```\nplain text"},
		{"agy blockquote ignored", model.ProviderAntigravity, "> Assistant quote:\n> run /fleet\n\nwhy did it fail?", "> Assistant quote:\n> run /fleet\n\nwhy did it fail?"},
		{"agy blockquote plus user skill", model.ProviderAntigravity, "> Assistant quote:\n> hello\n\nfix with /fleet", "/fleet > Assistant quote:\n> hello\n\nfix with /fleet"},

		// Claude Code: same leading-only rule as agy.
		{"claude mid-text /fleet", model.ProviderClaude, "fix everything using /fleet", "/fleet fix everything using /fleet"},
		{"claude leading /fleet", model.ProviderClaude, "/fleet fix everything", "/fleet fix everything"},
		{"claude leading /btw with /fleet", model.ProviderClaude, "/btw explain /fleet", "/btw explain /fleet"},

		// Codex: natively takes $skill anywhere and ignores /skill.
		{"codex mid-text $fleet unchanged", model.ProviderCodex, "fix everything using $fleet", "fix everything using $fleet"},
		{"codex leading $fleet unchanged", model.ProviderCodex, "$fleet fix everything", "$fleet fix everything"},
		{"codex mid-text /fleet unchanged", model.ProviderCodex, "fix everything using /fleet", "fix everything using /fleet"},
		{"codex leading /fleet unchanged", model.ProviderCodex, "/fleet fix everything", "/fleet fix everything"},

		// Other providers are untouched.
		{"opencode unchanged", model.ProviderOpenCode, "fix everything using /fleet", "fix everything using /fleet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RewriteSkills(tc.prov, skillTestCommands, tc.in)
			if got != tc.want {
				t.Errorf("RewriteSkills(%q, %q) = %q, want %q", tc.prov, tc.in, got, tc.want)
			}
			// Rewriting a second time must be a no-op.
			if again := RewriteSkills(tc.prov, skillTestCommands, got); again != got {
				t.Errorf("RewriteSkills not idempotent: second pass %q != %q", again, got)
			}
		})
	}
}

func TestCommandSpans(t *testing.T) {
	for _, tc := range []struct {
		name string
		prov model.Provider
		in   string
		want []CommandSpan
	}{
		{
			"agy leading /fleet",
			model.ProviderAntigravity,
			"/fleet fix it",
			[]CommandSpan{{Start: 0, End: 6, Token: "/fleet", Name: "fleet"}},
		},
		{
			"agy mid-text /fleet with punctuation",
			model.ProviderAntigravity,
			"fix it using /fleet.",
			[]CommandSpan{{Start: 13, End: 19, Token: "/fleet", Name: "fleet"}},
		},
		{
			"agy stacked leading skills",
			model.ProviderAntigravity,
			"/fleet /ship fix it",
			[]CommandSpan{
				{Start: 0, End: 6, Token: "/fleet", Name: "fleet"},
				{Start: 7, End: 12, Token: "/ship", Name: "ship"},
			},
		},
		{
			"agy leading built-in does not chip mid-text skill",
			model.ProviderAntigravity,
			"/btw what is /fleet?",
			[]CommandSpan{{Start: 0, End: 4, Token: "/btw", Name: "btw"}},
		},
		{
			"agy leading skill does not chip later non-contiguous skill",
			model.ProviderAntigravity,
			"/fleet do X then /ship",
			[]CommandSpan{{Start: 0, End: 6, Token: "/fleet", Name: "fleet"}},
		},
		{
			"claude mid-text /fleet",
			model.ProviderClaude,
			"please run /fleet now",
			[]CommandSpan{{Start: 11, End: 17, Token: "/fleet", Name: "fleet"}},
		},
		{
			"codex leading built-in chipped",
			model.ProviderCodex,
			"/review the diff",
			[]CommandSpan{{Start: 0, End: 7, Token: "/review", Name: "review"}},
		},
		{
			"codex leading /skill not chipped",
			model.ProviderCodex,
			"/fleet fix it",
			nil,
		},
		{
			"codex leading /skill prose still chips later $skill",
			model.ProviderCodex,
			"/fleet is old; use $ship instead",
			[]CommandSpan{{Start: 19, End: 24, Token: "$ship", Name: "ship"}},
		},
		{
			"codex leading and mid-text $skill chipped",
			model.ProviderCodex,
			"use $fleet then $ship.",
			[]CommandSpan{
				{Start: 4, End: 10, Token: "$fleet", Name: "fleet"},
				{Start: 16, End: 21, Token: "$ship", Name: "ship"},
			},
		},
		{
			"codex $HOME not chipped",
			model.ProviderCodex,
			"echo $HOME",
			nil,
		},
		{
			"multibyte rune offsets",
			model.ProviderAntigravity,
			"héllo /fleet",
			[]CommandSpan{{Start: 6, End: 12, Token: "/fleet", Name: "fleet"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := CommandSpans(tc.prov, skillTestCommands, tc.in)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("CommandSpans(%q, %q) = %+v, want %+v", tc.prov, tc.in, got, tc.want)
			}
		})
	}
}

func TestAllowMidSlash(t *testing.T) {
	for _, tc := range []struct {
		prov   model.Provider
		before string
		want   bool
	}{
		{model.ProviderAntigravity, "fix using ", true},
		{model.ProviderAntigravity, "/tmp/x fix using ", true},
		{model.ProviderAntigravity, "/fleet ", true},
		{model.ProviderAntigravity, "/fleet /ship ", true},
		{model.ProviderAntigravity, "/btw explain ", false},
		{model.ProviderAntigravity, "/fleet explain ", false},
		{model.ProviderClaude, "fix using ", true},
		{model.ProviderClaude, "/btw explain ", false},
		{model.ProviderCodex, "fix using ", false},
	} {
		if got := AllowMidSlash(tc.prov, skillTestCommands, tc.before); got != tc.want {
			t.Errorf("AllowMidSlash(%q, %q) = %v, want %v", tc.prov, tc.before, got, tc.want)
		}
	}
}
