package race

import (
	"slices"
	"testing"
)

func TestDecide(t *testing.T) {
	base := []float64{100, 101, 99, 100, 102}
	for _, tc := range []struct {
		name     string
		lower    bool
		base     []float64
		branches [][]float64
		want     []Verdict
	}{
		{"clear win, lower is better", true, base, [][]float64{{80, 81, 79, 80, 82}, {100, 101, 99, 100, 102}}, []Verdict{Winner, NoGain}},
		{"the same numbers, higher is better", false, base, [][]float64{{80, 81, 79, 80, 82}, {120, 121, 119, 120, 122}}, []Verdict{Worse, Winner}},
		{"gain inside the branch's own spread", true, base, [][]float64{{60, 99, 98, 70, 97}}, []Verdict{NoGain}},
		{"gain inside the base's spread", true, []float64{60, 140, 100, 70, 130}, [][]float64{{90, 91, 89, 90, 92}}, []Verdict{NoGain}},
		{"one bad run reaches the base median", true, base, [][]float64{{80, 81, 79, 80, 100}}, []Verdict{NoGain}},
		{"two wins too close to tell apart", true, base, [][]float64{{80, 81, 79, 80, 82}, {80, 82, 79, 81, 83}}, []Verdict{Tie, Tie}},
		{"two wins, one clearly better", true, base, [][]float64{{80, 81, 79, 80, 82}, {50, 51, 49, 50, 52}}, []Verdict{Behind, Winner}},
		{"a third behind a tie", true, base, [][]float64{{50, 51, 49, 50, 52}, {80, 81, 79, 80, 82}, {50, 52, 49, 51, 53}}, []Verdict{Tie, Behind, Tie}},
		{"deterministic check", true, []float64{10, 10, 10, 10, 10}, [][]float64{{9, 9, 9, 9, 9}, {10, 10, 10, 10, 10}}, []Verdict{Winner, NoGain}},
		{"four runs are too few", true, []float64{10, 10, 10, 10}, [][]float64{{1, 1, 1, 1}}, []Verdict{TooFew}},
		{"a disqualified branch blocks no one", true, base, [][]float64{nil, {80, 81, 79, 80, 82}}, []Verdict{Disqualified, Winner}},
		{"negative scores", false, []float64{-10, -10, -10, -10, -10}, [][]float64{{-5, -5, -5, -5, -5}}, []Verdict{Winner}},
	} {
		if got := Decide(tc.lower, tc.base, tc.branches); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMedianSpread(t *testing.T) {
	for _, tc := range []struct {
		runs           []float64
		median, spread float64
	}{
		{[]float64{7}, 7, 0},
		{[]float64{4, 1}, 2.5, 1.5},
		{[]float64{5, 1, 3}, 3, 2},
		{[]float64{5, 1, 2, 4, 3}, 3, 2},
		{[]float64{1, 2, 3, 4, 100}, 3, 2}, // one outlier does not widen it
	} {
		before := slices.Clone(tc.runs)
		if m, s := Median(tc.runs), Spread(tc.runs); m != tc.median || s != tc.spread {
			t.Errorf("%v: median %v spread %v, want %v %v", tc.runs, m, s, tc.median, tc.spread)
		}
		if !slices.Equal(before, tc.runs) {
			t.Errorf("%v was reordered to %v", before, tc.runs)
		}
	}
}
