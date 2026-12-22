// Package race scores branches that try to improve one number: it runs
// the check, keeps a race's record and decides whether a branch won.
package race

import (
	"math"
	"slices"
)

// Verdict is what Decide says of one branch.
type Verdict string

const (
	Winner       Verdict = "winner"
	Tie          Verdict = "tie"           // beats the base, and so does another branch it can't be told from
	Behind       Verdict = "behind"        // beats the base, but another branch beats it
	NoGain       Verdict = "no clear gain" // the difference from the base may be noise
	Worse        Verdict = "worse"         // the base beats it
	TooFew       Verdict = "too few runs"
	Disqualified Verdict = "disqualified"
)

// MinRuns is how many runs each side needs before one can beat the other:
// fewer do not show how much the check varies. At 3, one of two branches
// that change nothing beat the base in 18% of simulated races, at 5 in 7%
// and at the default 7 in 2%.
const MinRuns = 5

// Decide is the winner rule. Medians are compared, and a beats b only when
//
//   - a's median is better than b's by more than the larger of the two
//     spreads (interquartile ranges), and
//   - a's worst run is better than b's median.
//
// A branch must beat the base. Of the branches that do, the one that beats
// all the others wins; when the best ones do not beat each other, they tie.
// branches holds each branch's runs, none for a disqualified one.
func Decide(lower bool, base []float64, branches [][]float64) []Verdict {
	out := make([]Verdict, len(branches))
	var ahead []int // the branches that beat the base
	for i, runs := range branches {
		switch {
		case len(runs) == 0:
			out[i] = Disqualified
		case min(len(runs), len(base)) < MinRuns:
			out[i] = TooFew
		case beats(lower, runs, base):
			ahead = append(ahead, i)
		case beats(lower, base, runs):
			out[i] = Worse
		default:
			out[i] = NoGain
		}
	}
	var best []int
	for _, i := range ahead {
		if slices.ContainsFunc(ahead, func(j int) bool { return beats(lower, branches[j], branches[i]) }) {
			out[i] = Behind
		} else {
			best = append(best, i)
		}
	}
	// why: beats is transitive, so a lone best beats every other one.
	for _, i := range best {
		out[i] = Tie
		if len(best) == 1 {
			out[i] = Winner
		}
	}
	return out
}

func beats(lower bool, a, b []float64) bool {
	gain, worst := Median(a)-Median(b), slices.Min(a)-Median(b)
	if lower {
		gain, worst = -gain, Median(b)-slices.Max(a)
	}
	return gain > max(Spread(a), Spread(b)) && worst > 0
}

// Median is the middle of runs, which must not be empty.
func Median(runs []float64) float64 { return quantile(runs, 0.5) }

// Spread is the interquartile range of runs, which must not be empty.
func Spread(runs []float64) float64 { return quantile(runs, 0.75) - quantile(runs, 0.25) }

// quantile interpolates between the two runs nearest to q.
func quantile(runs []float64, q float64) float64 {
	s := slices.Sorted(slices.Values(runs))
	at := q * float64(len(s)-1)
	lo := int(math.Floor(at))
	hi := min(lo+1, len(s)-1)
	return s[lo] + (s[hi]-s[lo])*(at-float64(lo))
}
