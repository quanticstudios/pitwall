package settings

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestUsageFormats(t *testing.T) {
	for _, c := range []struct {
		n    int64
		want string
	}{{0, "0"}, {950, "950"}, {35_800, "35.8K"}, {64_700_000, "64.7M"}, {220_000_000, "220M"}, {7_990_000_000, "7.99B"},
		{30_800_000_000, "30.8B"}, {999_600, "1M"}, {8_000_000_000, "8B"}, {1_500, "1.5K"}} {
		if got := compact(c.n); got != c.want {
			t.Errorf("compact(%d) = %q, want %q", c.n, got, c.want)
		}
	}
	for c, want := range map[float64]string{16624.19: "$16,624.19", 0: "$0.00", 0.004: "$0.00", 1234567.891: "$1,234,567.89", 999.999: "$1,000.00"} {
		if got := money(c); got != want {
			t.Errorf("money(%v) = %q, want %q", c, got, want)
		}
	}
	if got := percent(0.30123); got != "30.1%" {
		t.Errorf("percent = %q", got)
	}
	if got := plural(1664, "session"); got != "1,664 sessions" {
		t.Errorf("plural = %q", got)
	}
	if top, step := niceScale(730, 4); top != 800 || step != 200 {
		t.Errorf("niceScale(730) = %v, %v", top, step)
	}
	if got := axisMoney(1200, 200); got != "$1,200" {
		t.Errorf("axisMoney = %q", got)
	}
}

// TestUsagePage: opening the category scans in the background, the page
// draws while it runs and once the report lands, and both breakdowns lay
// out.
func TestUsagePage(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	var lines string
	for d := range 10 {
		ts := now.Add(-time.Duration(d) * 24 * time.Hour).UTC().Format(time.RFC3339)
		lines += fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"s%d","requestId":"r%d","message":{"id":"m%d","model":"claude-opus-5-5","usage":{"input_tokens":1000000,"output_tokens":0}}}`+"\n", ts, d%3, d, d)
	}
	os.MkdirAll(filepath.Join(dir, "p"), 0o755)
	os.WriteFile(filepath.Join(dir, "p", "s.jsonl"), []byte(lines), 0o644)
	usageSources = func() []flow.Source { return []flow.Source{{Provider: model.ProviderClaude, Dir: dir}} }
	defer func() { usageSources = func() []flow.Source { return nil } }()

	var p Page
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.cat = catUsage
	var ops op.Ops
	draw := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1000, 700)), Now: time.Now()}
		p.Layout(gtx, theme.Dark(), p.s, nil)
	}
	draw()
	var r *flow.Report
	for range 200 {
		if r = p.us.shown(); r != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r == nil || r.Sessions != 3 || r.Cost != 40 || len(r.Days) != 30 {
		t.Fatalf("report = %+v", r)
	}
	draw()
	p.us.byDay = true
	draw()
	// A narrow window stacks the chart under the summary.
	ops.Reset()
	p.Layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(600, 700)), Now: time.Now()}, theme.Dark(), p.s, nil)
	// Reopening scans again.
	before := p.us.of
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	if p.us.shown() == nil {
		t.Error("the last report should stay up while the next scan runs")
	}
	draw()
	p.us.mu.Lock()
	scanning := p.us.scanning || p.us.of != before
	p.us.mu.Unlock()
	if !scanning {
		t.Error("reopening did not scan again")
	}
}

// TestUsagePageUnpricedProvider verifies that an unpriced Antigravity provider
// renders tokens and marks cost as Unpriced (never $0.00), mixed priced and
// unpriced providers render together, and Limits includes the Antigravity row.
func TestUsagePageUnpricedProvider(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	fixtureAt := now.Add(-time.Hour)
	ts := fixtureAt.UTC().Format(time.RFC3339)
	convDir := filepath.Join(dir, "brain", "conv-unpriced", ".system_generated", "logs")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyLine := fmt.Sprintf(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":%q,"model":"gemini-4-neon-high","input_tokens":3000,"cache_read_tokens":7000,"output_tokens":500}`+"\n", ts)
	if err := os.WriteFile(filepath.Join(convDir, "transcript_full.jsonl"), []byte(agyLine), 0o644); err != nil {
		t.Fatal(err)
	}
	// Duplicate transcript.jsonl next to it must not be counted.
	if err := os.WriteFile(filepath.Join(convDir, "transcript.jsonl"), []byte(agyLine), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := usageSources
	usageSources = func() []flow.Source { return []flow.Source{{Provider: model.ProviderAntigravity, Dir: dir}} }
	defer func() { usageSources = prev }()

	var p Page
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.cat = catUsage
	var ops op.Ops
	draw := func(w int) {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(w, 700)), Now: time.Now()}
		p.Layout(gtx, theme.Dark(), p.s, nil)
	}
	draw(1000)
	var r *flow.Report
	for range 200 {
		if r = p.us.shown(); r != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r == nil || r.Sessions != 1 || r.Cost != 0 || r.Tokens.Total() != 10_500 || r.Unpriced != 10_500 {
		t.Fatalf("report = %+v", r)
	}
	if len(r.Providers) != 1 || r.Providers[0].Provider != model.ProviderAntigravity {
		t.Fatalf("providers = %+v", r.Providers)
	}
	if len(r.Models) != 1 || r.Models[0].Model != "gemini-4-neon" || r.Models[0].Priced {
		t.Fatalf("models = %+v", r.Models)
	}
	if head, unpriced := reportHeadline(r); !unpriced || head != "Unpriced" {
		t.Errorf("reportHeadline = %q, %v; want Unpriced, true", head, unpriced)
	}
	if right, sub, unpriced := providerSummaryText(r.Providers[0], r.Cost); !unpriced || right != "Unpriced" || sub != "10.5K tokens" {
		t.Errorf("providerSummaryText = (%q, %q, %v), want (Unpriced, 10.5K tokens, true)", right, sub, unpriced)
	}
	// Match the report day containing fixtureAt so the test passes even in the
	// first local hour after midnight when fixtureAt falls on yesterday.
	dayIdx := -1
	fy, fm, fd := fixtureAt.In(r.Days[0].Location()).Date()
	for i, d := range r.Days {
		if y, m, day := d.Date(); y == fy && m == fm && day == fd {
			dayIdx = i
			break
		}
	}
	if dayIdx < 0 || !dayUnpriced(r.Daily[dayIdx]) {
		t.Errorf("fixture day (idx=%d) should be marked unpriced: %+v", dayIdx, r.Daily)
	}
	// Render Model breakdown, Day breakdown, and narrow stacked layout.
	draw(1000)
	p.us.byDay = true
	draw(1000)
	draw(520)

	// Mixed report: priced Claude alongside unpriced Antigravity (Gemini) and
	// mixed Antigravity (Claude + Gemini).
	mixed := flow.NewReport([]flow.Record{
		{Time: now, Provider: model.ProviderClaude, Model: "claude-opus-5-5", Session: "c1", Tokens: flow.Tokens{Input: 1_000_000}},
		{Time: now, Provider: model.ProviderAntigravity, Model: "gemini-4-neon", Session: "a1", Tokens: flow.Tokens{Input: 2_000, CacheRead: 8_000}},
	}, now, 7)
	if head, unpriced := reportHeadline(&mixed); unpriced || head != "$4.00" {
		t.Errorf("mixed headline = %q, %v; want $4.00, false", head, unpriced)
	}
	if right, sub, unpriced := providerSummaryText(mixed.Providers[1], mixed.Cost); !unpriced || right != "Unpriced" || sub != "10K tokens" {
		t.Errorf("unpriced provider beside priced = (%q, %q, %v)", right, sub, unpriced)
	}
	agyMixed := flow.NewReport([]flow.Record{
		{Time: now, Provider: model.ProviderAntigravity, Model: "claude-opus-5-5", Session: "a2", Tokens: flow.Tokens{Input: 1_000_000}},
		{Time: now, Provider: model.ProviderAntigravity, Model: "gemini-4-neon", Session: "a2", Tokens: flow.Tokens{Input: 2_000, CacheRead: 8_000}},
	}, now, 7)
	right, detail, unpriced := providerSummaryText(agyMixed.Providers[0], agyMixed.Cost)
	if unpriced || right != "$4.00" || detail != "100.0% of cost · 1.01M tokens · 10K unpriced" {
		t.Errorf("mixed single provider = (%q, %q, %v)", right, detail, unpriced)
	}
	// At the 220dp summary column width, the mixed detail wraps onto multiple
	// lines so the trailing "unpriced" note is never clipped.
	ops.Reset()
	col220 := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Constraints{Min: image.Pt(220, 0), Max: image.Pt(220, 700)}, Now: time.Now()}
	col400 := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Constraints{Min: image.Pt(400, 0), Max: image.Pt(400, 700)}, Now: time.Now()}
	sum220 := p.summary(col220, &agyMixed)
	sum400 := p.summary(col400, &agyMixed)
	if sum220.Size.X > 220 {
		t.Errorf("summary width = %d, exceeds 220dp column", sum220.Size.X)
	}
	if sum220.Size.Y <= sum400.Size.Y {
		t.Errorf("mixed agy summary did not wrap at 220dp: height at 220dp (%d) <= height at 400dp (%d)", sum220.Size.Y, sum400.Size.Y)
	}
	// Shared Claude model under Claude Code and Antigravity stays two rows.
	shared := flow.NewReport([]flow.Record{
		{Time: now, Provider: model.ProviderClaude, Model: "claude-opus-5-5", Session: "c1", Tokens: flow.Tokens{Input: 2_000_000}},
		{Time: now, Provider: model.ProviderAntigravity, Model: "claude-opus-5-5", Session: "a1", Tokens: flow.Tokens{Input: 1_000_000}},
	}, now, 7)
	if len(shared.Models) != 2 || shared.Models[0].Provider != model.ProviderClaude || shared.Models[1].Provider != model.ProviderAntigravity {
		t.Errorf("shared models = %+v", shared.Models)
	}
	p.us.mu.Lock()
	p.us.report = &shared
	p.us.days = 7
	p.us.of = [2]int{p.us.gen, 7}
	p.us.mu.Unlock()
	p.us.byDay = false
	draw(1000)
	p.us.mu.Lock()
	p.us.report = &mixed
	p.us.days = 7
	p.us.of = [2]int{p.us.gen, 7}
	p.us.mu.Unlock()
	p.us.byDay = false
	draw(1000)

	// Limits section includes an Antigravity row explaining quota is unknown
	// when no Antigravity limits are present.
	lim := p.limits()
	var foundAgy bool
	for _, row := range lim.rows {
		if row.label == "Antigravity" {
			foundAgy = true
			if row.desc == "" {
				t.Error("Antigravity limits row has empty description")
			}
		}
	}
	if !foundAgy {
		t.Errorf("Limits section missing Antigravity row: %+v", lim.rows)
	}

	// When agy usage --json returns quota groups, Limits displays each group in
	// place of the fallback row and triggers RefreshLimits once per Usage open.
	data, err := os.ReadFile(filepath.Join("..", "..", "flow", "testdata", "antigravity", "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	agyLims, ok := flow.AntigravityUsage(data, now)
	if !ok || len(agyLims) != 2 {
		t.Fatalf("AntigravityUsage = %+v, %v", agyLims, ok)
	}
	p.Limits = agyLims
	lim = p.limits()
	var titles []string
	for _, row := range lim.rows {
		titles = append(titles, row.label)
		if row.label == "Antigravity" {
			t.Errorf("unexpected fallback Antigravity row when groups exist: %+v", row)
		}
	}
	if len(titles) < 2 || titles[0] != "Antigravity Gemini Models" || titles[1] != "Antigravity Claude and GPT models" {
		t.Errorf("limits titles = %v, want Antigravity group titles first", titles)
	}
	refreshes := 0
	p.RefreshLimits = func() { refreshes++ }
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.cat = catUsage
	draw(1000)
	draw(1000)
	if refreshes != 1 {
		t.Errorf("RefreshLimits calls after opening Usage = %d, want 1", refreshes)
	}
	// Switching away and back to Usage triggers RefreshLimits once more.
	p.cat = catAppearance
	draw(1000)
	p.cat = catUsage
	draw(1000)
	if refreshes != 2 {
		t.Errorf("RefreshLimits calls after returning to Usage = %d, want 2", refreshes)
	}
}
