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

// TestCastThinkerRule checks that thinkers (fable, astra, carbon) are never
// cast for doer agents and are labeled "thinker", while doers are excluded for
// thinkers.
func TestCastThinkerRule(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	// Pure intelligence doer: fable (30) beats opus/neon (28.5), but must be excluded.
	doer := Agent{
		Name:    "pure-intel",
		RanksBy: map[Axis]int{AxisIntel: 3},
	}
	p := Cast(doer, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if p.Model != "opus" || p.Reason != "auto" {
		t.Fatalf("doer pick = (%q, %q); want (opus, auto)", p.Model, p.Reason)
	}
	for _, thinker := range []string{"fable", "astra", "carbon"} {
		if r := rankedByModel(t, p, thinker); r.Out != "thinker" {
			t.Errorf("%s Out = %q, want \"thinker\"", thinker, r.Out)
		}
	}
	if r := rankedByModel(t, p, "opus"); r.Out != "" || r.Total != 28.5 || r.Parts[AxisIntel] != 28.5 {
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

	// Doer pinned to a thinker falls back to the top eligible doer.
	doer := Agent{
		Name:    "bad-doer",
		Model:   "fable",
		RanksBy: map[Axis]int{AxisIntel: 3},
	}
	pDoer := Cast(doer, Env{Scores: scores, FamiliesOn: FamiliesOn(nil)})
	if pDoer.Model != "opus" || pDoer.Reason != "pin-fallback" {
		t.Fatalf("doer pinned to thinker = (%q, %q); want (opus, pin-fallback)", pDoer.Model, pDoer.Reason)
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

	// Author is neon (gemini): reviewer top overall is neon (35.5), so it must
	// exclude gemini and pick opus (34.5, claude).
	p := Cast(rev, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		Author:     "neon",
	})
	if p.Model != "opus" || p.Reason != "other-family" || p.Author != "neon" {
		t.Fatalf("pick = (%q, %q, author=%q); want (opus, other-family, neon)", p.Model, p.Reason, p.Author)
	}
	if r := rankedByModel(t, p, "neon"); r.Out != "same family as author" {
		t.Errorf("neon Out = %q, want \"same family as author\"", r.Out)
	}
	if r := rankedByModel(t, p, "hydrogen"); r.Out != "same family as author" {
		t.Errorf("hydrogen Out = %q, want \"same family as author\"", r.Out)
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
		Author:     "claude-opus-5-5",
	})
	if p.Model != "neon" || p.Reason != "author-unknown" || p.Author != "claude-opus-5-5" {
		t.Fatalf("unknown author pick = (%q, %q, author=%q); want (neon, author-unknown, claude-opus-5-5)", p.Model, p.Reason, p.Author)
	}
}

// TestCastOverQuotaSkip checks that models at or above the 85% usage threshold
// are marked "over quota" and skipped in favor of the next best model.
func TestCastOverQuotaSkip(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	fe := builtinByName(t, "frontend")

	// Normally frontend picks sol (44) over neon (42.5).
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

	// Cycle cast to a disabled family falls through to auto.
	pOff := Cast(fe, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn([]string{"gemini"}),
		Cycle:      map[string]string{"frontend": "neon"},
	})
	if pOff.Model != "sol" || pOff.Reason != "auto" {
		t.Fatalf("cycle cast family off = (%q, %q); want (sol, auto)", pOff.Model, pOff.Reason)
	}

	// Cycle cast to a thinker for a doer agent is rejected and falls through to auto.
	pThinker := Cast(fe, Env{
		Scores:     scores,
		FamiliesOn: FamiliesOn(nil),
		Cycle:      map[string]string{"frontend": "fable"},
	})
	if pThinker.Model != "sol" || pThinker.Reason != "auto" {
		t.Fatalf("cycle cast thinker for doer = (%q, %q); want (sol, auto)", pThinker.Model, pThinker.Reason)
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
// Sol's cost score from 9 to 5 moves frontend and engineer to Neon, QA to Hydrogen.
func TestCastScoreOverrideMovesCast(t *testing.T) {
	base := ComputeScores(Boards(), nil, nil)
	tuned := ComputeScores(Boards(), nil, map[string]map[Axis]float64{
		"sol": {AxisCost: 5},
	})
	for name, want := range map[string]string{"frontend": "neon", "engineer": "neon", "qa": "hydrogen"} {
		a := builtinByName(t, name)
		if got := Cast(a, Env{Scores: base, FamiliesOn: FamiliesOn(nil)}).Model; got != "sol" {
			t.Errorf("baseline %s = %q, want sol", name, got)
		}
		if got := Cast(a, Env{Scores: tuned, FamiliesOn: FamiliesOn(nil)}).Model; got != want {
			t.Errorf("tuned %s = %q, want %s", name, got, want)
		}
	}
}
