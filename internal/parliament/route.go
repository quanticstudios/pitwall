package parliament

import (
	"slices"

	"github.com/quanticstudios/pitwall/internal/model"
)

// specialists are each domain's default specialist.
var specialists = map[string]string{
	"general": "pragmatist", "architecture": "examiner", "implementation": "examiner",
	"debugging": "examiner", "startup": "researcher", "pricing": "pragmatist",
	"design": "pragmatist", "research": "researcher", "strategy": "examiner",
	"writing": "pragmatist",
}

type limit struct{ rounds, checks, calls int }

var limits = map[string]limit{
	"quick":    {0, 1, 7},
	"standard": {1, 1, 12},
	"deep":     {2, 2, 18},
}

// depths are the depths, cheapest first.
var depths = []string{"quick", "standard", "deep"}

// plan is what route decides.
type plan struct {
	domain, depth string
	roles         []string
	limit
}

// route picks the depth and the opening roles for motion m. depth is auto or
// a fixed one; riskFloor 2 is a policy that makes every run deep.
func route(m model.Motion, depth string, required []string, pins map[string]string, riskFloor int) plan {
	impact := max(m.Consequence, riskFloor)
	score := m.Complexity + impact + m.Uncertainty
	auto := "quick"
	switch {
	case impact == 2 || score >= 5:
		auto = "deep"
	case score >= 2 || m.EvidenceNeeded || m.HasProposal:
		auto = "standard"
	}
	if riskFloor == 2 {
		depth = "deep"
	} else if depth == "" || depth == "auto" {
		depth = auto
	}
	specialist := specialists[m.Domain]
	if m.EvidenceNeeded && !m.Testable {
		specialist = "researcher"
	} else if m.Secondary != nil && m.Domain == "general" {
		specialist = specialists[*m.Secondary]
	}
	roles := []string{"sponsor", "opposition"}
	switch depth {
	case "standard":
		roles = []string{"sponsor", "alternative", "opposition", specialist}
	case "deep":
		roles = slices.Clone(model.OpeningRoles)
	}
	for _, r := range model.OpeningRoles {
		if (slices.Contains(required, r) || pins[r] != "") && !slices.Contains(roles, r) {
			roles = append(roles, r)
		}
	}
	return plan{m.Domain, depth, roles, limits[depth]}
}

// fit is how well a seat suits a job, each part from 0 to 1.
type fit struct{ role, domain, format, reliability, speed, economy float64 }

// neutral is the fit of every seat for every job. pitwall has no measured
// results to rank models by yet, so a model's name never decides; pins do.
var neutral = fit{.5, .5, .5, .5, .5, .5}

// score is the fit's weight for job.
func (f fit) score(job string) int {
	w := [6]float64{40, 20, 10, 12, 9, 9}
	switch job {
	case "speaker":
		w = [6]float64{50, 20, 12, 12, 3, 3}
	case "router", "repair":
		w = [6]float64{25, 10, 25, 15, 13, 12}
	}
	sum := 0.0
	for i, x := range [6]float64{f.role, f.domain, f.format, f.reliability, f.speed, f.economy} {
		sum += x * w[i]
	}
	return int(100*sum + .5)
}

// row is a seat that may do a job.
type row struct {
	seat model.ParliamentSeat
	fit  fit
}

// assign gives every job in roles, the Clerk and the Speaker a seat, all
// together: Sponsor and Opposition never share a model and prefer different
// makers, the Speaker prefers a third model, and openings spread out. It
// returns nil when no slate fits. It tries every combination, five seats on
// eight jobs at most.
func assign(roles []string, rows map[string][]row, fits func(map[string]model.ParliamentSeat) bool) map[string]string {
	jobs := append([]string{"speaker", "clerk"}, roles...)
	pick := map[string]model.ParliamentSeat{}
	names, bestNames := make([]string, len(jobs)), []string(nil)
	best := 0
	var search func(i, utility int)
	search = func(i, utility int) {
		if i == len(jobs) {
			a, b, z := pick["sponsor"], pick["opposition"], pick["speaker"]
			if a.Model == b.Model {
				return
			}
			if a.Family != "" && b.Family != "" && a.Family != b.Family {
				utility += 500
			}
			if z.Model != a.Model && z.Model != b.Model {
				utility += 350
			}
			for x, r := range roles {
				for _, q := range roles[:x] {
					if pick[r].Model == pick[q].Model {
						utility -= 150
					}
				}
			}
			if bestNames != nil && (utility < best || utility == best && slices.Compare(names, bestNames) >= 0) || !fits(pick) {
				return
			}
			best, bestNames = utility, slices.Clone(names)
			return
		}
		for _, r := range rows[jobs[i]] {
			pick[jobs[i]], names[i] = r.seat, r.seat.Name
			search(i+1, utility+r.fit.score(jobs[i]))
		}
	}
	search(0, 0)
	if bestNames == nil {
		return nil
	}
	out := map[string]string{}
	for i, j := range jobs {
		out[j] = bestNames[i]
	}
	return out
}
