package roster

import (
	"math"
	"slices"
	"testing"
)

// TestComputeScoresShippedDefaults verifies that shipped boards.json and
// ComputeScores reproduce every model and axis score from the tuning design.
func TestComputeScoresShippedDefaults(t *testing.T) {
	want := map[string]map[Axis]float64{
		"opus":     {AxisIntel: 9.5, AxisUITaste: 9.5, AxisWriting: 5, AxisCost: 6},
		"fable":    {AxisIntel: 10, AxisUITaste: 10, AxisWriting: 5, AxisCost: 1.5},
		"sonnet":   {AxisIntel: 6.5, AxisUITaste: 8, AxisWriting: 5, AxisCost: 6.5},
		"haiku":    {AxisIntel: 3, AxisUITaste: 4.5, AxisWriting: 5, AxisCost: 10},
		"sol":      {AxisIntel: 8, AxisUITaste: 9, AxisWriting: 8, AxisCost: 9},
		"astra":    {AxisIntel: 9, AxisUITaste: 8.5, AxisWriting: 8.5, AxisCost: 5},
		"luna":     {AxisIntel: 1, AxisUITaste: 5, AxisWriting: 5, AxisCost: 10},
		"neon":     {AxisIntel: 9.5, AxisUITaste: 9, AxisWriting: 10, AxisCost: 7.5},
		"carbon":   {AxisIntel: 9, AxisUITaste: 8.5, AxisWriting: 10, AxisCost: 6.5},
		"hydrogen": {AxisIntel: 6.5, AxisUITaste: 7, AxisWriting: 5, AxisCost: 8.5},
	}

	got := ComputeScores(Boards(), nil, nil)
	for _, m := range Models() {
		for _, ax := range Axes {
			sc := got[m.ID][ax]
			w := want[m.ID][ax]
			if sc.Value != w || sc.Default != w {
				t.Errorf("%s.%s = (val %v, def %v), want %v (sources %v)", m.ID, ax, sc.Value, sc.Default, w, sc.Sources)
			}
			if sc.Overridden {
				t.Errorf("%s.%s unexpectedly marked overridden", m.ID, ax)
			}
		}
	}

	// Verify Terminal-Bench starts off so it is excluded from default sources,
	// and can be turned back on via off["tb"] = false.
	if slices.Contains(got["opus"][AxisIntel].Sources, "tb") {
		t.Errorf("tb should start off; sources = %v", got["opus"][AxisIntel].Sources)
	}
	withTB := ComputeScores(Boards(), map[string]bool{"tb": false}, nil)
	if !slices.Contains(withTB["opus"][AxisIntel].Sources, "tb") {
		t.Errorf("off[tb]=false should enable tb; sources = %v", withTB["opus"][AxisIntel].Sources)
	}
}

// TestBoardScoreKinds checks all four board kinds: bench, elo, winrate and price.
func TestBoardScoreKinds(t *testing.T) {
	t.Run("elo", func(t *testing.T) {
		b := Board{
			ID: "e", Axis: AxisUITaste, Kind: "elo", Dir: 1,
			Values: map[string]float64{"lead": 1800, "behind": 1400},
		}
		sLead, ok := BoardScore(b, "lead")
		if !ok || math.Abs(sLead-10) > 1e-9 {
			t.Fatalf("lead = %v, %v; want 10", sLead, ok)
		}
		// 400 Elo behind -> 20 / (1 + 10^1) = 20/11
		sBehind, ok := BoardScore(b, "behind")
		want := 20.0 / 11.0
		if !ok || math.Abs(sBehind-want) > 1e-9 {
			t.Fatalf("behind = %v, %v; want %v", sBehind, ok, want)
		}
	})

	t.Run("winrate", func(t *testing.T) {
		b := Board{
			ID: "w", Axis: AxisUITaste, Kind: "winrate", Dir: 1,
			Values: map[string]float64{"opus": 50, "fable": 54, "sonnet": 42},
		}
		sFable, ok := BoardScore(b, "fable")
		if !ok || math.Abs(sFable-10) > 1e-9 {
			t.Fatalf("fable = %v, %v; want 10", sFable, ok)
		}
		// Verify exact formula: elo(x) = 400*log10(x/(100-x)), 20/(1+10^((lead-elo)/400))
		lead := 400 * math.Log10(54.0/46.0)
		opusElo := 400 * math.Log10(50.0/50.0)
		wantOpus := 20 / (1 + math.Pow(10, (lead-opusElo)/400))
		sOpus, ok := BoardScore(b, "opus")
		if !ok || math.Abs(sOpus-wantOpus) > 1e-9 {
			t.Fatalf("opus = %v, %v; want %v", sOpus, ok, wantOpus)
		}
	})

	t.Run("bench", func(t *testing.T) {
		b := Board{
			ID: "b", Axis: AxisIntel, Kind: "bench", Dir: 1,
			Values: map[string]float64{"hi": 100, "mid": 70, "lo": 40},
		}
		// min=40 < 0.6*100=60 -> worst=40, best=100; mid=70 -> 1 + 9*(30/60) = 5.5
		sHi, _ := BoardScore(b, "hi")
		sMid, _ := BoardScore(b, "mid")
		sLo, _ := BoardScore(b, "lo")
		if math.Abs(sHi-10) > 1e-9 || math.Abs(sMid-5.5) > 1e-9 || math.Abs(sLo-1) > 1e-9 {
			t.Fatalf("got hi=%v mid=%v lo=%v; want 10, 5.5, 1", sHi, sMid, sLo)
		}
	})

	t.Run("price", func(t *testing.T) {
		b := Board{
			ID: "p", Axis: AxisCost, Kind: "price", Dir: -1,
			Values: map[string]float64{"cheap": 1, "mid": 5.5, "exp": 10},
		}
		// best=1, worst=max(10, 1/0.6)=10; mid=5.5 -> 1 + 9*(5.5-10)/(1-10) = 5.5
		sCheap, _ := BoardScore(b, "cheap")
		sMid, _ := BoardScore(b, "mid")
		sExp, _ := BoardScore(b, "exp")
		if math.Abs(sCheap-10) > 1e-9 || math.Abs(sMid-5.5) > 1e-9 || math.Abs(sExp-1) > 1e-9 {
			t.Fatalf("got cheap=%v mid=%v exp=%v; want 10, 5.5, 1", sCheap, sMid, sExp)
		}
	})
}

// TestBoardScoreSixtyPercentFloor checks that narrow spreads anchor worst at
// 60% of best (higher-is-better) or best/0.6 (lower-is-better).
func TestBoardScoreSixtyPercentFloor(t *testing.T) {
	// Higher is better: 98 vs 100 must NOT put 98 at score 1.
	// worst = 0.6*100 = 60 -> score(98) = 1 + 9*(98-60)/(100-60) = 9.55
	hi := Board{
		ID: "narrow-hi", Axis: AxisIntel, Kind: "bench", Dir: 1,
		Values: map[string]float64{"a": 100, "b": 98},
	}
	sb, ok := BoardScore(hi, "b")
	wantB := 1 + 9*(98.0-60.0)/(100.0-60.0)
	if !ok || math.Abs(sb-wantB) > 1e-9 {
		t.Fatalf("higher-is-better floor: got %v, want %v", sb, wantB)
	}

	// Lower is better: 10 vs 12 -> worst = max(12, 10/0.6) = 16.6667
	// score(12) = 1 + 9*(12 - 10/0.6)/(10 - 10/0.6) = 7.3
	lo := Board{
		ID: "narrow-lo", Axis: AxisCost, Kind: "price", Dir: -1,
		Values: map[string]float64{"cheap": 10, "close": 12},
	}
	sClose, ok := BoardScore(lo, "close")
	worst := 10.0 / 0.6
	wantClose := 1 + 9*(12.0-worst)/(10.0-worst)
	if !ok || math.Abs(sClose-wantClose) > 1e-9 {
		t.Fatalf("lower-is-better floor: got %v, want %v", sClose, wantClose)
	}
}

// TestComputeScoresNoBoard verifies that a model on no active board scores 5
// with NoBoard set.
func TestComputeScoresNoBoard(t *testing.T) {
	scores := ComputeScores(Boards(), nil, nil)
	for _, tc := range []struct {
		model string
		axis  Axis
	}{
		{"luna", AxisUITaste},
		{"luna", AxisWriting},
		{"haiku", AxisWriting},
		{"hydrogen", AxisWriting},
	} {
		sc := scores[tc.model][tc.axis]
		if !sc.NoBoard || sc.Value != 5 || sc.Default != 5 || len(sc.Sources) != 0 {
			t.Errorf("%s.%s = %+v; want NoBoard=true, Value=5, Default=5, empty Sources", tc.model, tc.axis, sc)
		}
	}

	// A board with only one model does not score and still yields NoBoard.
	single := ComputeScores([]Board{{
		ID: "one", Axis: AxisIntel, Kind: "bench", Dir: 1,
		Values: map[string]float64{"opus": 99},
	}}, nil, nil)
	if sc := single["opus"][AxisIntel]; !sc.NoBoard || sc.Value != 5 {
		t.Errorf("single-model board = %+v; want NoBoard=true, Value=5", sc)
	}
}

// TestComputeScoresOverride verifies that a user override replaces Value while
// preserving Default, Sources and NoBoard.
func TestComputeScoresOverride(t *testing.T) {
	ov := map[string]map[Axis]float64{
		"sol":  {AxisCost: 5},
		"luna": {AxisWriting: 7.5},
	}
	scores := ComputeScores(Boards(), nil, ov)

	solCost := scores["sol"][AxisCost]
	if solCost.Value != 5 || solCost.Default != 9 || !solCost.Overridden || solCost.NoBoard || len(solCost.Sources) == 0 {
		t.Errorf("sol.cost = %+v; want Value=5, Default=9, Overridden=true, NoBoard=false, non-empty Sources", solCost)
	}

	lunaWrite := scores["luna"][AxisWriting]
	if lunaWrite.Value != 7.5 || lunaWrite.Default != 5 || !lunaWrite.Overridden || !lunaWrite.NoBoard {
		t.Errorf("luna.writing = %+v; want Value=7.5, Default=5, Overridden=true, NoBoard=true", lunaWrite)
	}

	// Unoverridden axes stay untouched.
	if solIntel := scores["sol"][AxisIntel]; solIntel.Overridden || solIntel.Value != 8 {
		t.Errorf("sol.intel = %+v; want untouched Value=8", solIntel)
	}
}
