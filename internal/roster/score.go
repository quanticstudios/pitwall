package roster

import (
	_ "embed"
	"encoding/json"
	"maps"
	"math"
	"sync"
)

//go:embed boards.json
var boardsJSON []byte

// Board is one public benchmark, vote board, or price table behind model scores.
type Board struct {
	ID     string             `json:"id"`
	Name   string             `json:"name"`
	Short  string             `json:"short"`
	URL    string             `json:"url"`
	Date   string             `json:"date"`
	Note   string             `json:"note"`
	Unit   string             `json:"unit"`
	Axis   Axis               `json:"axis"`
	Kind   string             `json:"kind"` // "bench", "elo", "winrate", "price"
	Dir    int                `json:"dir"`  // 1 higher is better, -1 lower is better
	Off    bool               `json:"off"`  // starts unticked
	Values map[string]float64 `json:"values"`
}

var (
	boardsOnce    sync.Once
	shippedBoards []Board
)

// Boards returns a fresh copy of the embedded evidence boards.
func Boards() []Board {
	boardsOnce.Do(func() {
		if err := json.Unmarshal(boardsJSON, &shippedBoards); err != nil {
			panic("roster: invalid embedded boards.json: " + err.Error())
		}
	})
	out := make([]Board, len(shippedBoards))
	for i, b := range shippedBoards {
		b.Values = maps.Clone(b.Values)
		out[i] = b
	}
	return out
}

// Score is one model's resolved score on one axis.
type Score struct {
	Value, Default float64  // Value includes the user's override
	Sources        []string // ids of the boards behind Default
	NoBoard        bool
	Overridden     bool
}

// Scores maps model ID -> axis -> Score.
type Scores map[string]map[Axis]Score

// DefaultScore is the score assigned when no active board covers a model on an axis.
const DefaultScore = 5.0

// BoardScore converts modelID's raw reading on b to a 1..10 score.
// It returns false when the model is absent or the board has fewer than two models.
func BoardScore(b Board, modelID string) (float64, bool) {
	v, ok := b.Values[modelID]
	if !ok || len(b.Values) < 2 {
		return 0, false
	}
	switch b.Kind {
	case "elo", "winrate":
		toElo := func(x float64) (float64, bool) {
			if b.Kind == "elo" {
				return x, true
			}
			if x <= 0 || x >= 100 {
				return 0, false
			}
			return 400 * math.Log10(x/(100-x)), true
		}
		mv, ok := toElo(v)
		if !ok {
			return 0, false
		}
		lead := math.Inf(-1)
		for _, raw := range b.Values {
			e, ok := toElo(raw)
			if !ok {
				return 0, false
			}
			if e > lead {
				lead = e
			}
		}
		return 20 / (1 + math.Pow(10, (lead-mv)/400)), true
	default:
		// Benchmark and price boards use a 60% floor so narrow gaps do not stretch across 1..10.
		var best, worst float64
		first := true
		if b.Dir < 0 {
			for _, raw := range b.Values {
				if first || raw < best {
					best = raw
				}
				if first || raw > worst {
					worst = raw
				}
				first = false
			}
			if floor := best / 0.6; floor > worst {
				worst = floor
			}
		} else {
			for _, raw := range b.Values {
				if first || raw > best {
					best = raw
				}
				if first || raw < worst {
					worst = raw
				}
				first = false
			}
			if floor := 0.6 * best; floor < worst {
				worst = floor
			}
		}
		if best == worst {
			return 10, true
		}
		return 1 + 9*(v-worst)/(best-worst), true
	}
}

func boardOff(b Board, off map[string]bool) bool {
	if v, ok := off[b.ID]; ok {
		return v
	}
	return b.Off
}

// ComputeScores calculates every model's score per axis from boards, off flags,
// and user overrides. A board's own Off default applies unless off[b.ID] sets it.
func ComputeScores(boards []Board, off map[string]bool, overrides map[string]map[Axis]float64) Scores {
	modelIDs := make([]string, 0, len(shippedModels))
	seen := make(map[string]bool, len(shippedModels))
	addModel := func(id string) {
		if !seen[id] {
			seen[id] = true
			modelIDs = append(modelIDs, id)
		}
	}
	for _, m := range shippedModels {
		addModel(m.ID)
	}
	for _, b := range boards {
		for id := range b.Values {
			addModel(id)
		}
	}
	for id := range overrides {
		addModel(id)
	}

	active := make([]Board, 0, len(boards))
	for _, b := range boards {
		if !boardOff(b, off) {
			active = append(active, b)
		}
	}

	out := make(Scores, len(modelIDs))
	for _, id := range modelIDs {
		perAxis := make(map[Axis]Score, len(Axes))
		for _, ax := range Axes {
			var sum float64
			var sources []string
			for _, b := range active {
				if b.Axis != ax {
					continue
				}
				if sc, ok := BoardScore(b, id); ok {
					sum += sc
					sources = append(sources, b.ID)
				}
			}
			var s Score
			if len(sources) == 0 {
				s.Default = DefaultScore
				s.NoBoard = true
			} else {
				d := math.Round(2*(sum/float64(len(sources)))) / 2
				if d < 1 {
					d = 1
				} else if d > 10 {
					d = 10
				}
				s.Default = d
				s.Sources = sources
			}
			s.Value = s.Default
			if ov, ok := overrides[id][ax]; ok {
				s.Value = ov
				s.Overridden = true
			}
			perAxis[ax] = s
		}
		out[id] = perAxis
	}
	return out
}
