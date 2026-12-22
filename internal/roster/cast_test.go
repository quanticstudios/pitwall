package roster

import "testing"

func builtinByName(t *testing.T, name string) Agent {
	t.Helper()
	for _, a := range Builtin() {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("missing builtin agent %q", name)
	return Agent{}
}

func rankedByModel(t *testing.T, p Pick, id string) Ranked {
	t.Helper()
	for _, r := range p.Ranked {
		if r.Model == id {
			return r
		}
	}
	t.Fatalf("model %q not found in Pick.Ranked", id)
	return Ranked{}
}

func TestCastMinIntel(t *testing.T) {
	a, errs := parseAgent("worker.md", []byte("---\nname: worker\nmin_intel: 6.5\nprefer: [haiku, opus]\n---\n"))
	if len(errs) != 0 || a.MinIntel != 6.5 {
		t.Fatalf("parsed floor = %g, errors = %v; want 6.5 and no errors", a.MinIntel, errs)
	}

	env := Env{
		Scores: ComputeScores(Boards(), nil, map[string]map[Axis]float64{
			"opus":  {AxisIntel: 6.5},
			"fable": {AxisIntel: 5},
		}),
		FamiliesOn: map[string]bool{"claude": true},
		OverQuota:  func(id string) bool { return id == "haiku" },
	}
	p := Cast(a, env)
	if p.Model != "opus" || p.Reason != "auto" {
		t.Fatalf("pick = (%q, %q), want (opus, auto)", p.Model, p.Reason)
	}
	for id, want := range map[string]string{"haiku": "below min intel", "fable": "thinker", "luna": "provider off"} {
		if r := rankedByModel(t, p, id); r.Out != want {
			t.Errorf("%s Out = %q, want %q", id, r.Out, want)
		}
	}

	env.OverQuota = nil
	env.Cycle = map[string]string{a.Name: "haiku"}
	if p := Cast(a, env); p.Model != "opus" || p.Reason != "auto" {
		t.Errorf("cycle cast below floor = (%q, %q), want (opus, auto)", p.Model, p.Reason)
	}
	a.Model = "haiku"
	if p := Cast(a, env); p.Model != "haiku" || p.Reason != "pinned" {
		t.Errorf("pin below floor = (%q, %q), want (haiku, pinned)", p.Model, p.Reason)
	}
}

// TestCastThinkerRule checks that pure thinkers (fable, carbon) are never cast
// for doer agents and are labeled "thinker", while a thinker with a doer effort
// (astra) may play doers at that effort.
func TestCastThinkerRule(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	// Pure intelligence doer: opus leads at 30, and fable must be excluded.
	doer := Agent{
		Name:    "pure-intel",
		RanksBy: map[Axis]int{AxisIntel: 3},
	}
	p := Cast(doer, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if p.Model != "opus" || p.Reason != "auto" {
		t.Fatalf("doer pick = (%q, %q); want (opus, auto)", p.Model, p.Reason)
	}
	astra, _ := ModelByID("astra")
	if got := astra.EffortFor(doer); got != "medium" {
		t.Errorf("astra effort as doer = %q, want medium", got)
	}
	thinkerAgent := Agent{Name: "t", Thinks: true, Effort: "xhigh"}
	if got := astra.EffortFor(thinkerAgent); got != "xhigh" || !astra.Plays(thinkerAgent) {
		t.Errorf("astra as thinker: effort %q, plays %v; want xhigh, true", got, astra.Plays(thinkerAgent))
	}
	if astra.Role() != "thinker, doer at medium" {
		t.Errorf("astra role = %q", astra.Role())
	}
	for _, thinker := range []string{"fable", "carbon"} {
		if r := rankedByModel(t, p, thinker); r.Out != "thinker" {
			t.Errorf("%s Out = %q, want \"thinker\"", thinker, r.Out)
		}
	}
	if r := rankedByModel(t, p, "opus"); r.Out != "" || r.Total != 30 || r.Parts[AxisIntel] != 30 {
		t.Errorf("opus Ranked = %+v", r)
	}
}

// TestCastPinAndPinFallbackWhenClaudeOff checks that orchestrator stays pinned
// to fable when Claude is on, and falls back to the best thinker on when Claude
// is off.
func TestCastPinAndPinFallbackWhenClaudeOff(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	orch := builtinByName(t, "orchestrator")

	// All providers on: pinned to fable.
	p := Cast(orch, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if p.Model != "fable" || p.Reason != "pinned" {
		t.Fatalf("all on: pick = (%q, %q); want (fable, pinned)", p.Model, p.Reason)
	}

	// Claude off, GPT + Gemini on: astra (50) beats carbon (43.5).
	pOff := Cast(orch, Env{Scores: scores, FamiliesOn: FamiliesOn([]string{"claude"})})
	if pOff.Model != "astra" || pOff.Reason != "pin-fallback" {
		t.Fatalf("claude off: pick = (%q, %q); want (astra, pin-fallback)", pOff.Model, pOff.Reason)
	}
	if r := rankedByModel(t, pOff, "fable"); r.Out != "provider off" {
		t.Errorf("fable Out = %q, want \"provider off\"", r.Out)
	}
	if r := rankedByModel(t, pOff, "neon"); r.Out != "not a thinker" {
		t.Errorf("neon Out = %q, want \"not a thinker\"", r.Out)
	}

	// Claude and Gemini off, only GPT on: falls back to astra.
	pGPT := Cast(orch, Env{Scores: scores, FamiliesOn: map[string]bool{"gpt": true}})
	if pGPT.Model != "astra" || pGPT.Reason != "pin-fallback" {
		t.Fatalf("gpt only: pick = (%q, %q); want (astra, pin-fallback)", pGPT.Model, pGPT.Reason)
	}

	// All providers off: no model.
	pNone := Cast(orch, Env{Scores: scores, FamiliesOn: map[string]bool{}})
	if pNone.Model != "" || pNone.Reason != "" {
		t.Fatalf("none on: pick = (%q, %q); want empty", pNone.Model, pNone.Reason)
	}
}

func TestCastPinRespectsThinkerRule(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)

	// Doer pinned to a pure thinker falls back to the top eligible doer.
	doer := Agent{
		Name:    "bad-doer",
		Model:   "fable",
		RanksBy: map[Axis]int{AxisIntel: 3},
	}
	pDoer := Cast(doer, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if pDoer.Model != "opus" || pDoer.Reason != "pin-fallback" {
		t.Fatalf("doer pinned to thinker = (%q, %q); want (opus, pin-fallback)", pDoer.Model, pDoer.Reason)
	}
	doer.Model = "astra"
	if p := Cast(doer, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)}); p.Model != "astra" || p.Reason != "pinned" {
		t.Fatalf("doer pinned to astra = (%q, %q); want (astra, pinned)", p.Model, p.Reason)
	}

	// Thinker pinned to a doer falls back to the top eligible thinker.
	thinker := Agent{
		Name:    "bad-thinker",
		Thinks:  true,
		Model:   "opus",
		RanksBy: map[Axis]int{AxisIntel: 3},
	}
	pThinker := Cast(thinker, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if pThinker.Model != "fable" || pThinker.Reason != "pin-fallback" {
		t.Fatalf("thinker pinned to doer = (%q, %q); want (fable, pin-fallback)", pThinker.Model, pThinker.Reason)
	}
}

// TestCastOtherFamilyReviewer checks that the reviewer picks the top model
// from a family other than the author's and marks author-family models as
// "same family as author".
func TestCastOtherFamilyReviewer(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	rev := builtinByName(t, "reviewer")

	// Author is neon (gemini): the reviewer excludes gemini and picks astra,
	// first in its prefer list.
	p := Cast(rev, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		Author:     "neon",
	})
	if p.Model != "astra" || p.Reason != "other-family" || p.Author != "neon" {
		t.Fatalf("pick = (%q, %q, author=%q); want (astra, other-family, neon)", p.Model, p.Reason, p.Author)
	}
	if r := rankedByModel(t, p, "neon"); r.Out != "same family as author" {
		t.Errorf("neon Out = %q, want \"same family as author\"", r.Out)
	}
	if r := rankedByModel(t, p, "helium"); r.Out != "same family as author" {
		t.Errorf("helium Out = %q, want \"same family as author\"", r.Out)
	}
	if r := rankedByModel(t, p, "carbon"); r.Out != "thinker" {
		t.Errorf("carbon Out = %q, want \"thinker\" (thinker check precedes family check)", r.Out)
	}
}

// TestCastReviewerSameFamilyFallback checks that when only the author's family
// is enabled (or all other families are unavailable), the reviewer falls back
// to a fresh session in the same family.
func TestCastReviewerSameFamilyFallback(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	rev := builtinByName(t, "reviewer")

	p := Cast(rev, Env{
		Scores:     scores,
		FamiliesOn: map[string]bool{"claude": true},
		Author:     "opus",
	})
	if p.Model != "opus" || p.Reason != "same-family" || p.Author != "opus" {
		t.Fatalf("pick = (%q, %q, author=%q); want (opus, same-family, opus)", p.Model, p.Reason, p.Author)
	}
	if r := rankedByModel(t, p, "neon"); r.Out != "provider off" {
		t.Errorf("neon Out = %q, want \"provider off\"", r.Out)
	}
	if r := rankedByModel(t, p, "opus"); r.Out != "" {
		t.Errorf("opus Out = %q, want empty in same-family fallback", r.Out)
	}
}

// TestCastReviewerUnknownAuthor checks that an unrecognized Author string
// (such as a raw preset model id that was not resolved to a roster id or family)
// reports "author-unknown" rather than quietly falling through to "auto".
func TestCastReviewerUnknownAuthor(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	rev := builtinByName(t, "reviewer")

	p := Cast(rev, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		Author:     "claude-opus-5-6",
	})
	if p.Model != "astra" || p.Reason != "author-unknown" || p.Author != "claude-opus-5-6" {
		t.Fatalf("unknown author pick = (%q, %q, author=%q); want (astra, author-unknown, claude-opus-5-6)", p.Model, p.Reason, p.Author)
	}
}

// TestCastOverQuotaSkip checks that models at or above the 85% usage threshold
// are marked "over quota" and skipped in favor of the next best model.
func TestCastOverQuotaSkip(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	fe := builtinByName(t, "frontend")
	fe.Prefer = nil // scores only; TestCastBuiltinPrefer covers the shipped list

	// Normally frontend picks sol (41) over neon (39.5).
	pBase := Cast(fe, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if pBase.Model != "sol" || pBase.Reason != "auto" {
		t.Fatalf("baseline frontend = (%q, %q); want (sol, auto)", pBase.Model, pBase.Reason)
	}

	// Mark sol over quota -> neon wins.
	pSkip := Cast(fe, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		OverQuota:  func(id string) bool { return id == "sol" },
	})
	if pSkip.Model != "neon" || pSkip.Reason != "auto" {
		t.Fatalf("sol over quota: frontend = (%q, %q); want (neon, auto)", pSkip.Model, pSkip.Reason)
	}
	if r := rankedByModel(t, pSkip, "sol"); r.Out != "over quota" {
		t.Errorf("sol Out = %q, want \"over quota\"", r.Out)
	}
}

// TestCastCycleCastAndPrefer checks cycle-cast precedence over auto, thinker
// enforcement on cycle casts, and Prefer fixed ordering.
func TestCastCycleCastAndPrefer(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	fe := builtinByName(t, "frontend")

	// Cycle cast overrides auto (sol -> neon).
	pCast := Cast(fe, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		Cycle:      map[string]string{"frontend": "neon"},
	})
	if pCast.Model != "neon" || pCast.Reason != "cast" {
		t.Fatalf("cycle cast = (%q, %q); want (neon, cast)", pCast.Model, pCast.Reason)
	}

	// Cycle cast to a disabled family falls through to auto, which takes frontend's prefer list.
	pOff := Cast(fe, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn([]string{"gemini"}),
		Cycle:      map[string]string{"frontend": "neon"},
	})
	if pOff.Model != "astra" || pOff.Reason != "auto" {
		t.Fatalf("cycle cast family off = (%q, %q); want (astra, auto)", pOff.Model, pOff.Reason)
	}

	// Cycle cast to a thinker for a doer agent is rejected and falls through to auto.
	pThinker := Cast(fe, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		Cycle:      map[string]string{"frontend": "fable"},
	})
	if pThinker.Model != "astra" || pThinker.Reason != "auto" {
		t.Fatalf("cycle cast thinker for doer = (%q, %q); want (astra, auto)", pThinker.Model, pThinker.Reason)
	}

	// Prefer picks first eligible model in the fixed list.
	prefAgent := Agent{
		Name:   "custom",
		Prefer: []string{"neon", "opus"},
	}
	pPref := Cast(prefAgent, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if pPref.Model != "neon" || pPref.Reason != "auto" {
		t.Fatalf("prefer = (%q, %q); want (neon, auto)", pPref.Model, pPref.Reason)
	}
	pPrefFallback := Cast(prefAgent, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		OverQuota:  func(id string) bool { return id == "neon" },
	})
	if pPrefFallback.Model != "opus" || pPrefFallback.Reason != "auto" {
		t.Fatalf("prefer fallback = (%q, %q); want (opus, auto)", pPrefFallback.Model, pPrefFallback.Reason)
	}
}

// TestCastScoreOverrideMovesCast checks the tuning design's scenario: lowering
// Sol's cost score from 9 to 5 moves frontend to Neon, engineer to Sonnet and QA to Helium.
func TestCastScoreOverrideMovesCast(t *testing.T) {
	base := ComputeScores(Boards(), nil, nil)
	tuned := ComputeScores(Boards(), nil, map[string]map[Axis]float64{
		"sol": {AxisCost: 5},
	})
	for name, want := range map[string]string{"frontend": "neon", "engineer": "sonnet", "qa": "helium"} {
		a := builtinByName(t, name)
		a.Prefer = nil // scores only; TestCastBuiltinPrefer covers the shipped list
		if got := Cast(a, Env{Scores: base, FamiliesOn: FamiliesOn(nil)}).Model; got != "sol" {
			t.Errorf("baseline %s = %q, want sol", name, got)
		}
		if got := Cast(a, Env{Scores: tuned, FamiliesOn: FamiliesOn(nil)}).Model; got != want {
			t.Errorf("tuned %s = %q, want %s", name, got, want)
		}
	}
}

// TestCastBuiltinPrefer checks the shipped prefer lists: Opus designs, Astra
// builds at medium, Astra reviews and Neon reviews what Astra wrote, and each
// falls back to the scores.
func TestCastBuiltinPrefer(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	env := Env{Scores: scores, FamiliesOn: FamiliesOn(nil)}
	for name, want := range map[string]string{"designer": "opus", "frontend": "astra", "engineer": "astra"} {
		a := builtinByName(t, name)
		p := Cast(a, env)
		m, _ := ModelByID(p.Model)
		if p.Model != want || p.Reason != "auto" {
			t.Errorf("%s = (%q, %q), want (%s, auto)", name, p.Model, p.Reason, want)
		}
		if want == "astra" && m.EffortFor(a) != "medium" {
			t.Errorf("%s effort = %q, want medium", name, m.EffortFor(a))
		}
	}
	rev := builtinByName(t, "reviewer")
	if p := Cast(rev, Env{Scores: scores, FamiliesOn: FamiliesOn(nil), Author: "opus"}); p.Model != "astra" || p.Reason != "other-family" {
		t.Errorf("reviewer of opus = (%q, %q), want (astra, other-family)", p.Model, p.Reason)
	}
	if p := Cast(rev, Env{Scores: scores, FamiliesOn: FamiliesOn(nil), Author: "astra"}); p.Model != "neon" || p.Reason != "other-family" {
		t.Errorf("reviewer of astra = (%q, %q), want (neon, other-family)", p.Model, p.Reason)
	}
	if p := Cast(rev, Env{Scores: scores, FamiliesOn: FamiliesOn(nil), Author: "neon"}); p.Model != "astra" {
		t.Errorf("reviewer of neon = %q, want astra", p.Model)
	}

	// No preset starts astra: it is skipped like a model over quota.
	noAstra := Env{Scores: scores, FamiliesOn: FamiliesOn(nil), NoPreset: func(id string) bool { return id == "astra" }}
	if p := Cast(builtinByName(t, "engineer"), noAstra); p.Model != "sol" || rankedByModel(t, p, "astra").Out != "no preset" {
		t.Errorf("engineer without an astra preset = %q (astra Out %q), want sol and \"no preset\"", p.Model, rankedByModel(t, p, "astra").Out)
	}

	// Astra over quota: frontend and engineer fall back to the scores, which pick Sol.
	busy := Env{Scores: scores, FamiliesOn: FamiliesOn(nil), OverQuota: func(id string) bool { return id == "astra" }}
	for _, name := range []string{"frontend", "engineer"} {
		if p := Cast(builtinByName(t, name), busy); p.Model != "sol" {
			t.Errorf("%s with astra over quota = %q, want sol", name, p.Model)
		}
	}
}
