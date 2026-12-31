package fleet

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/form"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
)

func TestStageChainFromBuiltins(t *testing.T) {
	agents := roster.Builtin()
	cases := []struct {
		start string
		want  []string
	}{
		{"designer", []string{"designer", "frontend", "reviewer", "qa"}},
		{"frontend", []string{"frontend", "reviewer", "qa"}},
		{"engineer", []string{"engineer", "reviewer"}},
		{"mechanic", []string{"mechanic", "reviewer"}},
		{"docs", []string{"docs", "reviewer"}},
		{"investigator", []string{"investigator", "engineer", "reviewer"}},
		{"reviewer", []string{"reviewer"}},
		{"qa", []string{"qa"}},
		{"orchestrator", []string{"orchestrator"}},
	}
	for _, tc := range cases {
		got := StageChain(agents, tc.start)
		if !slices.Equal(got, tc.want) {
			t.Errorf("StageChain(%q) = %v, want %v", tc.start, got, tc.want)
		}
	}

	// Custom agents: empty hands_off_to ends immediately; cycles do not loop.
	custom := []roster.Agent{
		{Name: "solo", HandsOffTo: ""},
		{Name: "alpha", HandsOffTo: "beta"},
		{Name: "beta", HandsOffTo: "alpha"},
	}
	if got := StageChain(custom, "solo"); !slices.Equal(got, []string{"solo"}) {
		t.Errorf("solo chain = %v, want [solo]", got)
	}
	if got := StageChain(custom, "alpha"); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Errorf("cycle chain = %v, want [alpha beta]", got)
	}
	if !NeedsSignOff("designer", "frontend") {
		t.Error("designer -> frontend must need sign-off")
	}
	for _, pair := range [][2]string{{"frontend", "reviewer"}, {"reviewer", "qa"}, {"engineer", "reviewer"}, {"designer", "engineer"}} {
		if NeedsSignOff(pair[0], pair[1]) {
			t.Errorf("%s -> %s should not need sign-off", pair[0], pair[1])
		}
	}
}

func TestExtractDesignSpecAndImages(t *testing.T) {
	dir := t.TempDir()
	designDir := filepath.Join(dir, "design")
	if err := os.MkdirAll(designDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ENG-3600.md", "empty.png", "extra.webp"} {
		if err := os.WriteFile(filepath.Join(designDir, name), []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outsideDir := t.TempDir()
	absOutside := filepath.Join(outsideDir, "shot.png")
	if err := os.WriteFile(absOutside, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	absInside := filepath.Join(designDir, "inside.png")
	if err := os.WriteFile(absInside, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkOut := filepath.Join(designDir, "escape.png")
	_ = os.Symlink(absOutside, linkOut)
	report := strings.Join([]string{
		"Built spec at `design/ENG-3600.md`.",
		"Screenshots:",
		"![Empty state](design/empty.png)",
		"![Inside](" + filepath.ToSlash(absInside) + ")",
		"- " + filepath.ToSlash(absOutside),
		"![Escape](design/escape.png)",
		"- ../../etc/passwd.png",
		"- https://example.com/remote.png",
	}, "\n")

	if spec := ExtractDesignSpec(report, dir, "ENG-3600"); spec != "design/ENG-3600.md" {
		t.Fatalf("ExtractDesignSpec = %q, want design/ENG-3600.md", spec)
	}
	// Falls back to design/<ticket>.md when report omits the path.
	if spec := ExtractDesignSpec("Ready for review.", dir, "ENG-3600"); spec != "design/ENG-3600.md" {
		t.Fatalf("ExtractDesignSpec fallback = %q, want design/ENG-3600.md", spec)
	}
	if got := cleanReportPath(absOutside, dir); got != "" {
		t.Fatalf("cleanReportPath allowed outside path %q -> %q", absOutside, got)
	}

	imgs, more := ExtractDesignImages(report, dir)
	want := []string{"design/empty.png", "design/inside.png", "design/extra.webp"}
	if !slices.Equal(imgs, want) || more {
		t.Fatalf("ExtractDesignImages = %v, more %v, want %v", imgs, more, want)
	}
	many := t.TempDir()
	os.Mkdir(filepath.Join(many, "design"), 0o755)
	for i := range maxSignOffImages + 1 {
		if got, more := ExtractDesignImages("", many); len(got) != i || more {
			t.Fatalf("%d images: got %d, more %v", i, len(got), more)
		}
		os.WriteFile(filepath.Join(many, "design", string(rune('a'+i))+".png"), []byte("png"), 0o644)
	}
	if got, more := ExtractDesignImages("", many); len(got) != maxSignOffImages || !more {
		t.Fatalf("%d images: got %d, more %v", maxSignOffImages+1, len(got), more)
	}

	summary := "**Status.** Summary with <angle> & quotes.\n\n- one\n- two\n\n| a | b |\n|---|---|\n| 1 | 2 |"
	xmlSpec := BuildSignOffFormSpec("ENG-3600", summary, "design/ENG-3600.md", imgs)
	parsed, err := form.Parse([]byte(xmlSpec))
	if err != nil {
		t.Fatalf("BuildSignOffFormSpec failed form.Parse: %v\n%s", err, xmlSpec)
	}
	if !parsed.Waits() {
		t.Fatal("sign-off form must wait")
	}
	var gotImgs []string
	var hasNote bool
	for _, it := range parsed.Items {
		if it.Kind == form.Image {
			gotImgs = append(gotImgs, it.Src)
		}
		if it.Kind == form.Input && it.ID == "note" {
			hasNote = true
		}
		if it.Kind == form.Text && (!it.Markdown || it.Text != summary) {
			t.Fatalf("summary text = %+v, want the markdown kept line for line", it)
		}
	}
	if !slices.Equal(gotImgs, want) || !hasNote {
		t.Fatalf("parsed form imgs=%v hasNote=%v", gotImgs, hasNote)
	}
	btns := parsed.Buttons()
	if len(btns) != 2 || btns[0].ID != "build" || btns[0].Text != "Build it" || btns[1].ID != "send-back" || btns[1].Text != "Send back" || btns[1].Cancel {
		t.Fatalf("buttons = %+v, want Build it + Send back (non-cancel)", btns)
	}

	errSpec := BuildSignOffFormSpecWithError("ENG-3600", "Summary", "design/ENG-3600.md", imgs, "no eligible preset for frontend")
	parsedErr, err := form.Parse([]byte(errSpec))
	if err != nil {
		t.Fatalf("BuildSignOffFormSpecWithError failed form.Parse: %v\n%s", err, errSpec)
	}
	if !strings.Contains(errSpec, "no eligible preset for frontend") || !slices.ContainsFunc(parsedErr.Items, func(it form.Item) bool {
		return it.Kind == form.Status && it.State == form.StateFail
	}) {
		t.Fatalf("error sign-off form missing fail status or error text:\n%s", errSpec)
	}
}

func TestStageAuthorModelUsesFrontendStage(t *testing.T) {
	s := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5"}},
			{Name: "Neon high", Agent: "agy", Args: []string{"--model", "gemini-4-neon"}},
		},
	}
	lane := model.Lane{
		Stages: []model.StageStep{
			{Agent: "designer", Model: "opus", Driver: "Opus high"},
			{Agent: "frontend", Model: "neon", Driver: "Neon high"},
			{Agent: "reviewer"},
			{Agent: "qa"},
		},
		StageIndex: 2,
	}
	if got := StageAuthorModel(lane, s, 2); got != "neon" {
		t.Fatalf("StageAuthorModel(reviewer) = %q, want neon", got)
	}
	// Falls back to preset lookup when Model is empty.
	lane.Stages[1].Model = ""
	if got := StageAuthorModel(lane, s, 2); got != "neon" {
		t.Fatalf("StageAuthorModel(from driver) = %q, want neon", got)
	}
	if got := StageAuthorIndex(lane, 2); got != 1 {
		t.Fatalf("StageAuthorIndex(reviewer) = %d, want 1", got)
	}
	if got := StageAuthorIndex(lane, 3); got != 1 {
		t.Fatalf("StageAuthorIndex(qa) = %d, want 1", got)
	}
}

func TestParseReviewVerdictStrict(t *testing.T) {
	cases := []struct {
		name   string
		report string
		want   string
	}{
		{"bare FIX", "FIX\n- foo.go:10: nil deref\nDONE", "FIX"},
		{"FIX colon", "FIX: 2 findings\n- foo.go:10: bug\nDONE", "FIX"},
		{"bold FIX colon", "**FIX:** missing guard\nDONE", "FIX"},
		{"heading verdict FIX", "## Verdict: FIX\n1. foo.go:10\nDONE", "FIX"},
		{"bold label verdict FIX", "**Verdict:** FIX\nDONE", "FIX"},
		{"bold wrapped verdict FIX", "**Verdict: FIX**\nDONE", "FIX"},
		{"verdict bold FIX", "Verdict: **FIX**\nDONE", "FIX"},
		{"SHIP colon", "SHIP: looks clean.\nDONE", "SHIP"},
		{"prose mention fix", "Looks good. A follow-up could fix the naming.\nDONE", ""},
		{"prose uppercase FIX", "No FIX needed, everything passes.\nDONE", ""},
		{"sentence starting FIX", "FIX the typo later if you want.\nDONE", ""},
		{"bullet list FIX", "Findings:\n- FIX: not a verdict line\nDONE", ""},
		{"lowercase fix colon", "fix: small nit\nDONE", ""},
		{"code fence FIX", "```\nFIX\n```\nSHIP\nDONE", "SHIP"},
		{"code fence only FIX", "```\nVerdict: FIX\n```\nAll clean.\nDONE", ""},
		{"SHIP then prose FIX", "Verdict: SHIP\nNo FIX items remain.\nDONE", "SHIP"},

		// ENG-4044: more text after the verdict on its line.
		{"label comma", "Verdict: FIX, two blocking findings\nDONE", "FIX"},
		{"label words", "Verdict: FIX two blocking findings\nDONE", "FIX"},
		{"label period", "Verdict: SHIP. Nothing blocks.\nDONE", "SHIP"},
		{"label semicolon", "Verdict: FIX; see below\nDONE", "FIX"},
		{"label em dash", "Verdict: FIX — two findings\nDONE", "FIX"},
		{"label tight em dash", "Verdict: FIX—two findings\nDONE", "FIX"},
		{"label parens", "Verdict: SHIP (after round 2)\nDONE", "SHIP"},
		{"bold value then text", "Verdict: **FIX**, two findings\nDONE", "FIX"},
		{"bold line with text", "**Verdict: FIX, two findings**\nDONE", "FIX"},
		{"bold label then text", "**Verdict:** FIX, two findings\nDONE", "FIX"},
		{"heading with text", "## Verdict: SHIP, one nit\nDONE", "SHIP"},
		{"code value then text", "Verdict: `FIX`, two findings\nDONE", "FIX"},
		{"bare comma", "FIX, two blocking findings\nDONE", "FIX"},
		{"bare dash", "**FIX** - two findings\nDONE", "FIX"},
		{"ship not fix", "Verdict: SHIP, not FIX\nDONE", "SHIP"},
		{"CRLF", "Verdict: FIX, two findings\r\nDONE\r\n", "FIX"},

		{"both words", "Verdict: SHIP or FIX\nDONE", ""},
		{"both words, capitals", "Verdict: SHIP OR FIX\nDONE", ""},
		{"indented fence", "Example:\n\n    ```\n\nVerdict: FIX\nDONE", "FIX"},
		{"tab-indented fence", "Example:\n\n\t```\n\nVerdict: FIX\nDONE", "FIX"},
		{"fence with an indented mark in it", "```\n    ```\nVerdict: FIX\n```\nDONE", ""},
		{"both with slash", "Verdict: SHIP / FIX\nDONE", ""},
		{"both with pipe", "Verdict: SHIP|FIX\nDONE", ""},
		{"longer word", "Verdict: FIXED\nDONE", ""},
		{"file name", "FIX.md is out of date.\nDONE", ""},
		{"hyphenated", "FIX-level findings: none\nDONE", ""},
		{"label in prose", "The verdict: FIX was from round 1.\nDONE", ""},
		{"labelled list item", "- Verdict: FIX, two findings\nDONE", ""},
		{"numbered list item", "1. Verdict: FIX, two findings\nDONE", ""},
		{"code fence with text", "```\nVerdict: FIX, two findings\n```\nDONE", ""},
		{"nested fence", "````md\n```\nVerdict: FIX\n```\nVerdict: FIX\n````\nVerdict: SHIP\nDONE", "SHIP"},
		{"one-line fence", "```make test```\nVerdict: FIX, it fails\nDONE", "FIX"},
		{"indented code", "Example:\n\n    Verdict: FIX, two findings\n\nDONE", ""},
	}
	for _, tc := range cases {
		if got := ParseReviewVerdict(tc.report); got != tc.want {
			t.Errorf("%s: ParseReviewVerdict = %q, want %q", tc.name, got, tc.want)
		}
	}
}
