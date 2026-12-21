package agent

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/vt"
)

func TestReadQuestion(t *testing.T) {
	for _, tc := range []struct {
		file, prompt         string
		options              int
		multi, other, submit bool
		tabs                 int
		review               bool
	}{
		{"single", "Which color?", 2, false, true, false, 1, false},
		{"multi", "Which toppings?", 3, true, true, true, 1, false},
		{"several", "Which drink?", 2, false, true, false, 2, false},
		{"second", "Which size?", 2, false, true, false, 2, false},
		{"other", "Which size?", 2, false, true, false, 2, false},
		{"review", "Review your answers", 2, false, false, false, 1, true},
		{"review-short", "Review your answers", 2, false, false, false, 2, true}, // 2.1.330 in 24 rows: no hint line
		{"3q-step1", "Which color?", 2, false, true, false, 3, false},
		{"3q-step2-multi", "Which toppings?", 3, true, true, true, 3, false},
		{"3q-step2-multi-checked", "Which toppings?", 3, true, true, true, 3, false},
		{"3q-step3", "Which size?", 2, false, true, false, 3, false},
		{"3q-step3-other", "Which size?", 2, false, true, false, 3, false},
		{"3q-review", "Review your answers", 2, false, false, false, 3, true},
		{"preview", "Which layout?", 2, false, true, false, 1, false},
		{"preview-opt2", "Which layout?", 2, false, true, false, 1, false},
		{"21339-single", "Email sign-in codes need a sender.", 3, false, true, false, 1, false},
		{"21339-multi", "Users can sign in with an email code and OAuth.", 2, false, true, false, 2, false},
		{"21339-review", "Review your answers", 2, false, false, false, 2, true},
		{"2352-review", "Color:", 2, false, false, false, 3, true},           // 2.1.352: "Header:  answer" rows, no title
		{"2352-review-wrap", "Layout:", 2, false, false, false, 2, true},     // a long answer wraps under its column
		{"2352-review-colon", "Q1: Color:", 2, false, false, false, 2, true}, // a header with a colon of its own
	} {
		t.Run(tc.file, func(t *testing.T) {
			g := screenFixture(t, "claude-ask-"+tc.file+".txt")
			q := ReadQuestion(model.ProviderClaude, g)
			if q == nil {
				t.Fatal("no question")
			}
			if !strings.HasPrefix(q.Prompt, tc.prompt) || len(q.Options) != tc.options || q.Multi != tc.multi || q.Other != tc.other || q.Submit != tc.submit || len(q.Tabs) != tc.tabs || q.Review != tc.review {
				t.Fatalf("question: %+v", q)
			}
			if StateOf(model.ProviderClaude, g) != model.StateAwaitingInput || ReadScreenOf(model.ProviderClaude, g) != ScreenForm {
				t.Fatal("question does not wait for input")
			}
			if !FormUp(model.ProviderClaude, g, "") {
				t.Fatal("question does not hold messages")
			}
			if ReadQuestion(model.ProviderCodex, g) != nil {
				t.Fatal("Claude form matched Codex")
			}
			if ReadQuestion(model.ProviderAntigravity, g) != nil {
				t.Fatal("Claude form matched Antigravity")
			}
			if FormUp(model.ProviderAntigravity, g, "") {
				t.Fatal("Claude form matched Antigravity FormUp")
			}
		})
	}
	// Preview options keep clean labels without the preview box.
	if q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-preview.txt")); q == nil || q.Options[0].Label != "Split" || q.Options[1].Label != "Stack" || q.Cursor != 0 {
		t.Fatalf("preview: %+v", q)
	}
	if q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-preview-opt2.txt")); q == nil || q.Cursor != 1 {
		t.Fatalf("preview opt2: %+v", q)
	}
	// The preview layout has no "Type something": a custom answer goes
	// through "Chat about this", the row under the options.
	for _, file := range []string{"preview", "preview-opt2", "preview-tall", "single", "multi"} {
		q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-"+file+".txt"))
		chat := strings.HasPrefix(file, "preview")
		if q == nil || q.Chat != chat || !q.Other || chat && q.OtherIndex != len(q.Options) {
			t.Errorf("%s: chat other %+v", file, q)
		}
	}
	// Multi-select checked state, Next button, and tab answered flags.
	if q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-3q-step2-multi-checked.txt")); q == nil ||
		!q.Options[0].Selected || q.Options[1].Selected || !q.Options[2].Selected || q.SubmitIndex != 4 || !q.Tabs[0].Answered || !q.Tabs[1].Answered || q.Tabs[2].Answered {
		t.Fatalf("3q step2 checked: %+v", q)
	}
	// Review page extracts each question's answer.
	if q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-3q-review.txt")); q == nil ||
		!q.Review || q.Index != 3 || q.ReviewAns["Which color?"] != "Blue" || q.ReviewAns["Which toppings?"] != "Cheese, Onion" || q.ReviewAns["Which size?"] != "Medium" {
		t.Fatalf("3q review: %+v", q)
	}
	// Claude Code 2.1.352's review lists "Header:  answer", keyed by the header.
	if q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-2352-review.txt")); q == nil ||
		!q.Review || q.Index != 3 || q.CanNext || q.Options[0].Label != "Submit answers" || q.Cursor != 0 ||
		!maps.Equal(q.ReviewAns, map[string]string{"Color": "Blue (Recommended)", "Size": "Medium (Recommended)", "Font": "Serif (Recommended)"}) {
		t.Fatalf("2.1.352 review: %+v", q)
	}
	if q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-2352-review-wrap.txt")); q == nil || !q.Review ||
		!maps.Equal(q.ReviewAns, map[string]string{"Layout": "A two-column layout with the navigation on the left and the content filling the rest of the width (Recommended)", "Theme": "Light (Recommended)"}) {
		t.Fatalf("2.1.352 wrapped review: %+v", q)
	}
	if q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-2352-review-colon.txt")); q == nil || !q.Review ||
		!maps.Equal(q.ReviewAns, map[string]string{"Q1: Color": "Blue (Recommended)", "Q2: Size": "Medium (Recommended)"}) {
		t.Fatalf("2.1.352 review, colon in a header: %+v", q)
	}
	for _, f := range []string{"claude-idle.txt", "claude-permission.txt", "claude-spinner.txt"} {
		if q := ReadQuestion(model.ProviderClaude, screenFixture(t, f)); q != nil {
			t.Fatalf("%s: %+v", f, q)
		}
	}
	e := vt.New(100, 30, nil)
	e.Write([]byte("❯ What is your plan?"))
	if ReadQuestion(model.ProviderClaude, e.Snapshot()) != nil {
		t.Fatal("matched plain text")
	}
}

func TestCodexQuestion(t *testing.T) {
	for _, tc := range []struct {
		file, first, stepPrompt string
		index, total            int
		canBack, canNext, draft bool
	}{
		{"codex-ask-single.txt", "Tea", "Which drink?", 0, 1, false, false, false},
		{"codex-ask-notes.txt", "Tea", "Which drink?", 0, 1, false, false, false},
		{"codex-ask-several.txt", "Small", "Which size?", 1, 2, true, false, false},
		{"codex-ask-3q-step1.txt", "Red (Recommended)", "Which color?", 0, 3, false, true, false},
		{"codex-ask-3q-step2.txt", "Tea (Recommended)", "Which drink?", 1, 3, true, true, false},
		{"codex-ask-3q-step3.txt", "Small (Recommended)", "Which size?", 2, 3, true, false, false},
		{"codex-ask-3q-step3-other.txt", "Small (Recommended)", "Which size?", 2, 3, true, false, true},
	} {
		t.Run(tc.file, func(t *testing.T) {
			g := screenFixture(t, tc.file)
			q := ReadQuestion(model.ProviderCodex, g)
			if q == nil || len(q.Options) != 2 || q.Options[0].Label != tc.first || q.StepPrompt != tc.stepPrompt ||
				q.Index != tc.index || q.Total != tc.total || q.CanBack != tc.canBack || q.CanNext != tc.canNext || q.Draft != tc.draft ||
				q.OtherIndex != 2 || !q.Other {
				t.Fatalf("%s: %+v", tc.file, q)
			}
			if StateOf(model.ProviderCodex, g) != model.StateAwaitingInput || ReadScreenOf(model.ProviderCodex, g) != ScreenForm {
				t.Fatal("Codex question did not wait")
			}
			if !FormUp(model.ProviderCodex, g, "") {
				t.Errorf("%s: question does not hold messages", tc.file)
			}
			if ReadQuestion(model.ProviderClaude, g) != nil {
				t.Errorf("%s: Codex form matched Claude", tc.file)
			}
			if ReadQuestion(model.ProviderAntigravity, g) != nil {
				t.Errorf("%s: Codex form matched Antigravity", tc.file)
			}
			if FormUp(model.ProviderAntigravity, g, "") {
				t.Errorf("%s: Codex form matched Antigravity FormUp", tc.file)
			}
		})
	}
}

func TestAntigravityQuestion(t *testing.T) {
	for _, tc := range []struct {
		file, prompt                  string
		index, total, options         int
		multi, other, submit, writeIn bool
		canBack, canNext              bool
	}{
		{"antigravity-question.txt", "Which color do you like?", 0, 1, 2, false, true, false, false, false, false},
		{"agy-ask-3q-step1.txt", "Which color?", 0, 3, 2, false, true, false, false, false, true},
		{"agy-ask-3q-step2-multi.txt", "Which toppings?", 1, 3, 3, true, true, true, false, true, true},
		{"agy-ask-3q-step2-multi-checked.txt", "Which toppings?", 1, 3, 3, true, true, true, false, true, true},
		{"agy-ask-3q-step3.txt", "Which size?", 2, 3, 2, false, true, false, false, true, false},
		{"agy-ask-3q-step3-other.txt", "Which toppings?", 1, 3, 3, true, true, false, true, false, false},
	} {
		t.Run(tc.file, func(t *testing.T) {
			g := screenFixture(t, tc.file)
			q := ReadQuestion(model.ProviderAntigravity, g)
			if q == nil {
				t.Fatal("no question")
			}
			if q.Prompt != tc.prompt || q.Index != tc.index || q.Total != tc.total || len(q.Options) != tc.options ||
				q.Multi != tc.multi || q.Other != tc.other || q.Submit != tc.submit || q.WriteIn != tc.writeIn ||
				q.CanBack != tc.canBack || q.CanNext != tc.canNext {
				t.Fatalf("%s: %+v", tc.file, q)
			}
			if StateOf(model.ProviderAntigravity, g) != model.StateAwaitingInput || ReadScreenOf(model.ProviderAntigravity, g) != ScreenForm {
				t.Fatalf("%s: did not wait", tc.file)
			}
			if !FormUp(model.ProviderAntigravity, g, "") {
				t.Errorf("%s: question does not hold messages", tc.file)
			}
			if ReadQuestion(model.ProviderClaude, g) != nil || ReadQuestion(model.ProviderCodex, g) != nil {
				t.Errorf("%s: Antigravity form matched another provider", tc.file)
			}
		})
	}
	if q := ReadQuestion(model.ProviderAntigravity, screenFixture(t, "agy-ask-3q-step1.txt")); q == nil || len(q.AllPrompts) != 3 || q.AllPrompts[0] != "Which color?" || q.AllPrompts[1] != "Which toppings?" || q.AllPrompts[2] != "Which size?" {
		t.Fatalf("agy all prompts: %+v", q)
	}
	if q := ReadQuestion(model.ProviderAntigravity, screenFixture(t, "agy-ask-3q-step2-multi-checked.txt")); q == nil || !q.Options[0].Selected || !q.Options[1].Selected || q.Options[2].Selected || q.Cursor != 1 {
		t.Fatalf("agy checked: %+v", q)
	}
	for _, f := range []string{"antigravity-idle.txt", "antigravity-approval.txt", "antigravity-working.txt", "antigravity-trust.txt", "antigravity-model-menu.txt", "antigravity-settings-menu.txt"} {
		if q := ReadQuestion(model.ProviderAntigravity, screenFixture(t, f)); q != nil {
			t.Fatalf("%s: %+v", f, q)
		}
	}
}

func TestQuestionTranscriptIsNotAForm(t *testing.T) {
	for _, tc := range []struct {
		file     string
		provider model.Provider
		prompt   string
	}{{"claude-ask-single.txt", model.ProviderClaude, "❯ New prompt"}, {"claude-ask-review.txt", model.ProviderClaude, "❯ New prompt"}, {"claude-ask-review-short.txt", model.ProviderClaude, "❯ New prompt"}, {"claude-ask-21339-single.txt", model.ProviderClaude, "❯ New prompt"}, {"claude-ask-21339-multi.txt", model.ProviderClaude, "❯ New prompt"}, {"codex-ask-single.txt", model.ProviderCodex, "› New prompt"}} {
		g := screenFixture(t, tc.file)
		e := vt.New(100, 40, nil)
		e.Write([]byte(strings.ReplaceAll(ScreenText(g, 30)+"\n"+tc.prompt, "\n", "\r\n")))
		if ReadQuestion(tc.provider, e.Snapshot()) != nil {
			t.Fatalf("%s matched transcript above a prompt", tc.file)
		}
	}
}

// TestClaudeQuestionTallPreview: a preview box taller than the options
// starts on the question's header row, beside the prompt. The prompt is
// the question alone: its box rows once made the drive stop with
// `Claude Code is on "│ Codex chat tabs don't exist…"`.
func TestClaudeQuestionTallPreview(t *testing.T) {
	q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-preview-tall.txt"))
	if q == nil {
		t.Fatal("no question")
	}
	const want = "Which providers get a chat tab?"
	if q.Prompt != want || q.StepPrompt != want {
		t.Errorf("prompt %q, step prompt %q, want %q", q.Prompt, q.StepPrompt, want)
	}
	if len(q.Tabs) != 1 || q.Tabs[0].Label != "Chat tabs" {
		t.Errorf("tabs %+v", q.Tabs)
	}
	if len(q.Options) != 2 || q.Options[0].Label != "Claude and agy" || q.Options[1].Label != "Every provider" || q.Cursor != 0 {
		t.Errorf("options %+v, cursor %d", q.Options, q.Cursor)
	}
}

// TestClaudeQuestionQuoteBar: Claude Code 2.1.332 draws a │ bar down the
// left of the question's text. The prompt leaves it out, so answering
// from the card matches the hook's question: with it, the drive stopped
// with `Claude Code is on "│ The brief wants…"`.
func TestClaudeQuestionQuoteBar(t *testing.T) {
	q := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-quote-bar.txt"))
	if q == nil {
		t.Fatal("no question")
	}
	const want = "The brief wants a real Codex run under a temp CODEX_HOME to see where it loads skills and\nwhether a mention picks one. How should I run Codex?"
	if q.Prompt != want || q.StepPrompt != want {
		t.Errorf("prompt %q, step prompt %q", q.Prompt, q.StepPrompt)
	}
	if len(q.Options) != 3 || q.Options[1].Label != "Only via temp pitwall daemon" || q.Cursor != 0 {
		t.Errorf("options %+v, cursor %d", q.Options, q.Cursor)
	}
}

// TestClaudeQuestion21339Header checks Claude Code 2.1.339's AskUserQuestion
// header bars without ☐/☒ checkboxes: "Ask · <Header>" for one question,
// "Ask  <Tab1>  <Tab2>  Submit" for several, review pages, and false-positive
// rejection when prose mentions "Ask ·" without a rule above it.
func TestClaudeQuestion21339Header(t *testing.T) {
	single := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-21339-single.txt"))
	if single == nil {
		t.Fatal("2.1.339 single question not detected")
	}
	const wantSingle = "Email sign-in codes need a sender. Free plans only deliver to verified addresses.\nWhich sender should the app use?"
	if single.Prompt != wantSingle || single.StepPrompt != wantSingle {
		t.Errorf("single prompt = %q, want %q", single.Prompt, wantSingle)
	}
	if len(single.Tabs) != 1 || single.Tabs[0].Label != "Email" || single.Total != 1 {
		t.Errorf("single tabs = %+v total=%d", single.Tabs, single.Total)
	}
	if len(single.Options) != 3 || single.Options[0].Label != "Paid sender (Recommended)" || !single.Other || single.OtherIndex != 3 || single.Cursor != 0 {
		t.Errorf("single options = %+v other=%v idx=%d cursor=%d", single.Options, single.Other, single.OtherIndex, single.Cursor)
	}

	multi := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-21339-multi.txt"))
	if multi == nil {
		t.Fatal("2.1.339 multi question not detected")
	}
	if len(multi.Tabs) != 2 || multi.Tabs[0].Label != "OAuth" || multi.Tabs[1].Label != "Passkeys" || multi.Total != 2 {
		t.Errorf("multi tabs = %+v total=%d", multi.Tabs, multi.Total)
	}
	if !multi.CanBack || !multi.CanNext {
		t.Errorf("multi nav CanBack=%v CanNext=%v, want both true", multi.CanBack, multi.CanNext)
	}

	rev := ReadQuestion(model.ProviderClaude, screenFixture(t, "claude-ask-21339-review.txt"))
	if rev == nil || !rev.Review || rev.Index != 2 || rev.CanNext || len(rev.Options) != 2 || rev.Options[0].Label != "Submit answers" {
		t.Fatalf("2.1.339 review = %+v", rev)
	}
	if rev.ReviewAns["Users can sign in with an email code and OAuth. Which OAuth providers should they get?"] != "Google only" {
		t.Errorf("review answers = %+v", rev.ReviewAns)
	}

	// Answered tab checkmark in the new header bar marks the tab done.
	checked := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask  ✓ OAuth  Passkeys  Submit",
		"",
		"  │ Do passkeys stay?",
		"  ❯ 1. Keep",
		"    2. Drop",
		"    3. Type something else",
		"",
		"  ←/→ to switch · ↑/↓ to navigate · Enter to select · Esc to cancel",
	)
	q := ReadQuestion(model.ProviderClaude, checked)
	if q == nil || len(q.Tabs) != 2 || !q.Tabs[0].Answered || q.Tabs[1].Answered {
		t.Fatalf("checked 2.1.339 tabs = %+v", q)
	}

	// Prose starting with "Ask ·" without a horizontal rule above it is not a question header.
	prose := gridOf(
		"Some explanation above.",
		"  Ask · Email",
		"  ❯ 1. Option A",
		"    2. Option B",
		"  ↑/↓ to navigate · Enter to select · Esc to cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, prose); got != nil {
		t.Errorf("prose without rule matched as question: %+v", got)
	}

	// A prompt mentioning "Tab or Enter to select?" is not mistaken for the footer,
	// while a real Tab footer closes the question.
	tabPrompt := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask · Shortcut",
		"",
		"  │ Tab or Enter to select?",
		"  ❯ 1. Tab",
		"    2. Enter",
		"",
		"  Tab to switch · ↑/↓ to navigate · Enter to select · Esc to cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, tabPrompt); got == nil || got.Prompt != "Tab or Enter to select?" || len(got.Options) != 2 {
		t.Fatalf("tab prompt = %+v, want prompt preserved with 2 options", got)
	}

	// A 2.1.339 prompt ending in │ is not discarded as a preview box row, with or without a preview box.
	barPrompt := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask · Delimiter",
		"",
		"  │ Should the delimiter be │",
		"  ❯ 1. Yes",
		"    2. No",
		"",
		"  ↑/↓ to navigate · Enter to select · Esc to cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, barPrompt); got == nil || got.Prompt != "Should the delimiter be │" {
		t.Fatalf("trailing bar prompt = %+v, want prompt ending in │", got)
	}
	barWithPreview := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask · Delimiter                 ┌────────────────┐",
		"                                  │ preview line 1 │",
		"  │ Should the delimiter be │     │ preview line 2 │",
		"  ❯ 1. Yes                        │ preview line 3 │",
		"    2. No                         └────────────────┘",
		"",
		"  ↑/↓ to navigate · Enter to select · Esc to cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, barWithPreview); got == nil || got.Prompt != "Should the delimiter be │" || len(got.Options) != 2 || got.Options[0].Label != "Yes" {
		t.Fatalf("trailing bar with preview = %+v", got)
	}

	// An ordinary question whose first option is "Submit answers" must not be read as a review page.
	ordinarySubmit := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask  Action  Confirm  Submit",
		"",
		"  │ What should the button do?",
		"  ❯ 1. Submit answers",
		"    2. Save draft",
		"    3. Type something else",
		"",
		"  ↑/↓ to navigate · Enter to select · Esc to cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, ordinarySubmit); got == nil || got.Review || got.Index != 0 || !got.CanNext || len(got.Options) != 2 {
		t.Fatalf("ordinary Submit answers option = %+v, want non-review question", got)
	}
	ordinaryTwoOpts := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask  Action  Confirm  Submit",
		"",
		"  │ What should the button do?",
		"  ❯ 1. Submit answers",
		"    2. Cancel",
		"",
		"  ↑/↓ to navigate · Enter to select · Esc to cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, ordinaryTwoOpts); got == nil || got.Review || got.Index != 0 || !got.CanNext {
		t.Fatalf("ordinary 2-option Submit answers/Cancel = %+v, want non-review question", got)
	}

	// A review page without "Review your answers" (e.g. short pane) is still detected
	// when the header has a Submit tab, Q/A summary rows, and Submit answers / Cancel.
	shortReview := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask  OAuth  Passkeys  Submit",
		"",
		"   ● Which OAuth providers?",
		"     → Google only",
		"   ● Keep passkeys?",
		"     → Keep",
		"",
		"  ❯ 1. Submit answers",
		"    2. Cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, shortReview); got == nil || !got.Review || got.Index != 2 || got.CanNext || got.ReviewAns["Which OAuth providers?"] != "Google only" || got.ReviewAns["Keep passkeys?"] != "Keep" {
		t.Fatalf("review without title = %+v", got)
	}

	// Alternate 2.1.339 multi-tab headers: dot-separated multi with Submit,
	// dot-separated overflow with →, space-separated overflow with →, and single-visible →.
	for _, tc := range []struct {
		name     string
		header   string
		wantTabs []string
		canBack  bool
		canNext  bool
	}{
		{"dot multi submit", "  Ask · OAuth  Passkeys  Submit", []string{"OAuth", "Passkeys"}, true, true},
		{"dot multi arrow", "  Ask · OAuth  Passkeys  →", []string{"OAuth", "Passkeys"}, true, true},
		{"space multi arrow", "  Ask  OAuth  Passkeys  →", []string{"OAuth", "Passkeys"}, true, true},
		{"space single arrow", "  Ask  OAuth  →", []string{"OAuth"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []string{
				"────────────────────────────────────────────────────────────────────────────────",
				tc.header,
				"",
				"  │ Pick one?",
				"  ❯ 1. Alpha",
				"    2. Beta",
				"",
				"  ↑/↓ to navigate · Enter to select · Esc to cancel",
			}
			got := ReadQuestion(model.ProviderClaude, gridOf(rows...))
			if got == nil || got.CanBack != tc.canBack || got.CanNext != tc.canNext || len(got.Tabs) != len(tc.wantTabs) {
				t.Fatalf("ReadQuestion(%q) = %+v, want CanBack=%v CanNext=%v tabs=%v", tc.header, got, tc.canBack, tc.canNext, tc.wantTabs)
			}
			for i, want := range tc.wantTabs {
				if got.Tabs[i].Label != want {
					t.Errorf("tab[%d] = %q, want %q", i, got.Tabs[i].Label, want)
				}
			}
		})
	}

	// An arrow-only header without a Submit tab does not trigger the submit-tab review fallback.
	arrowOnly := gridOf(
		"────────────────────────────────────────────────────────────────────────────────",
		"  Ask  OAuth  Passkeys  →",
		"",
		"   ● Which OAuth providers?",
		"     → Google only",
		"",
		"  ❯ 1. Submit answers",
		"    2. Cancel",
	)
	if got := ReadQuestion(model.ProviderClaude, arrowOnly); got != nil {
		t.Fatalf("arrow-only header without Submit or footer matched as review: %+v", got)
	}
}

// Codex 0.179 holds the questions request_user_input_async asks under its
// "Queued follow-up inputs" panel, above the input box, until Shift+Left.
func TestCodexQueuedQuestions(t *testing.T) {
	const prov = model.ProviderCodex
	g := screenFixture(t, "codex-ask-queued.txt")
	if s := StateOf(prov, g); s != model.StateAwaitingInput || ScreenDetail(prov, s, g) != "2 questions" {
		t.Fatalf("queued banner: %q %q", s, ScreenDetail(prov, s, g))
	}
	if n, ok := CodexQueued(g); !ok || n != "2 questions" {
		t.Fatalf("CodexQueued = %q %v", n, ok)
	}
	const banner = "• Queued follow-up inputs\r\n  ? 1 question · 3s\r\n    shift+← to answer"
	for _, tc := range []struct{ screen, want string }{
		{banner, "1 question"},
		{banner + "\r\n\r\n› Ask Codex to do anything", "1 question"},
		// Back from the questions with Shift+Right, the banner has no timer.
		{"• Queued follow-up inputs\r\n  ? 2 questions\r\n    shift+← to answer\r\n\r\n› ", "2 questions"},
		{"• Queued follow-up inputs\r\n  ? 2 questionsx\r\n    shift+← to answer\r\n\r\n› ", ""},
		{"• Queued follow-up inputs\r\n  ↳ check the tests too\r\n  ? 3 questions · 1m 2s\r\n    shift+← to answer\r\n\r\n› ", "3 questions"},
		// A banner quoted in the transcript has more transcript under it.
		{banner + "\r\nMore transcript text\r\n› ", ""},
		{"> Queued follow-up inputs\r\n> ? 1 question · 3s\r\n> shift+← to answer", ""},
		// Quoted, then a later prompt of the user's, then the input box.
		{banner + "\r\n\r\n› ok, thanks\r\n\r\n• Done.\r\n\r\n› ", ""},
		{banner + "\r\n\r\n» Ask Codex to do anything", "1 question"},
		{"  ? 1 question · 3s\r\n    shift+← to answer", ""},
		// Without the panel's title over it, the line is someone's text.
		{"• Working (3s • esc to interrupt)\r\n  ? 1 question · 3s\r\n    shift+← to answer\r\n\r\n› ", ""},
	} {
		e := vt.New(100, 30, nil)
		e.Write([]byte(tc.screen))
		g := e.Snapshot()
		s := StateOf(prov, g)
		if (s == model.StateAwaitingInput) != (tc.want != "") || ScreenDetail(prov, s, g) != tc.want {
			t.Errorf("%q: %q %q", tc.screen, s, ScreenDetail(prov, s, g))
		}
	}
}

// After Shift+Left Codex shows the queued questions one page at a time: "1
// of 2" over all but the last, an Other row that takes typed text in place.
func TestCodexQueuedQuestionPages(t *testing.T) {
	for _, tc := range []struct {
		file, prompt, step string
		opts               []string
		cursor             int
		draft              bool
	}{
		{"codex-ask-queued-open.txt", "1 of 2\nFavorite color?", "Favorite color?", []string{"Red", "Blue"}, 0, false},
		{"codex-ask-queued-last.txt", "Favorite fruit?", "Favorite fruit?", []string{"Apple", "Pear"}, 0, false},
		{"codex-ask-queued-typed.txt", "Favorite fruit?", "Favorite fruit?", []string{"Apple", "Pear"}, 2, true},
	} {
		q := ReadQuestion(model.ProviderCodex, screenFixture(t, tc.file))
		if q == nil {
			t.Fatalf("%s: no question", tc.file)
		}
		var labels []string
		for _, o := range q.Options {
			labels = append(labels, o.Label)
		}
		if q.Prompt != tc.prompt || q.StepPrompt != tc.step || !slices.Equal(labels, tc.opts) || q.Cursor != tc.cursor ||
			q.OtherIndex != 2 || !q.Other || !q.Inline || q.Draft != tc.draft || q.Total != 1 || q.Index != 0 || q.Notes || q.ID == "" {
			t.Errorf("%s: %+v", tc.file, q)
		}
	}
	// A free-text question has no options to read, but is still a page.
	e := vt.New(100, 30, nil)
	e.Write([]byte("• Queued follow-up inputs\r\n\r\n  What should the release be called?\r\n\r\n  enter submit   ^] skip   shift+→ main prompt"))
	if g := e.Snapshot(); ReadQuestion(model.ProviderCodex, g) != nil || !CodexQueuedPage(g) {
		t.Errorf("free-text page: read %v, page %v", ReadQuestion(model.ProviderCodex, g), CodexQueuedPage(g))
	}
	if CodexQueuedPage(screenFixture(t, "codex-ask-queued.txt")) {
		t.Error("the banner read as an open page")
	}
	// The same page quoted in the transcript, the input box under it.
	g := screenFixture(t, "codex-ask-queued-last.txt")
	e = vt.New(100, 30, nil)
	e.Write([]byte(strings.ReplaceAll(ScreenText(g, 30), "\n", "\r\n") + "\r\n\r\n› Ask Codex to do anything"))
	if q := ReadQuestion(model.ProviderCodex, e.Snapshot()); q != nil {
		t.Errorf("transcript page read as a question: %+v", q)
	}
}
