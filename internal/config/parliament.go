package config

import (
	"fmt"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Parliament is [parliament]: the council's second mode, where the [council]
// seats get roles. It uses [council] seats, send_verdict and sit_out_at.
type Parliament struct {
	Enabled   *bool    `toml:"enabled" doc:"Offer Parliament beside Council: the [council] seats take roles, argue for and against, have the disputes checked, and one Speaker rules. Off by default"`
	Depth     string   `toml:"depth" enum:"auto,quick,standard,deep" doc:"How thorough a run is. auto picks by the question. A quick run takes at most 7 agent turns, a standard one 12, a deep one 18"`
	MinDepth  string   `toml:"min_depth" enum:"quick,standard,deep" doc:"The least a run may be, whatever depth it was asked for. The default is quick, which is no floor"`
	TimeLimit *float64 `toml:"time_limit" min:"0" max:"240" doc:"Minutes a run may take, 15 to 240. 0, the default, is 20 for quick, 40 for standard and 60 for deep"`
	Pins      Pins     `toml:"pins" doc:"The [council] seat held to each role. pitwall picks the seat for a role left empty"`
}

// Pins is [parliament.pins]: a [council] seat for a role, "" to let pitwall
// pick.
type Pins struct {
	Router      string `toml:"router" doc:"The seat that reads the question and sorts it"`
	Sponsor     string `toml:"sponsor" doc:"The seat that makes the main proposal"`
	Alternative string `toml:"alternative" doc:"The seat that proposes another way"`
	Opposition  string `toml:"opposition" doc:"The seat that argues against"`
	Examiner    string `toml:"examiner" doc:"The seat that looks for technical failures"`
	Researcher  string `toml:"researcher" doc:"The seat that looks for evidence"`
	Pragmatist  string `toml:"pragmatist" doc:"The seat that weighs cost and effort"`
	Clerk       string `toml:"clerk" doc:"The seat that lists the disputes"`
	Verifier    string `toml:"verifier" doc:"The seat that checks a disputed fact"`
	Speaker     string `toml:"speaker" doc:"The seat that writes the ruling"`
}

// ParliamentSettings is [parliament] resolved.
type ParliamentSettings struct {
	Enabled   bool
	Depth     string            // auto, quick, standard or deep
	MinDepth  string            // quick, standard or deep
	TimeLimit time.Duration     // 0 for the depth's own
	Pins      map[string]string // seat by role
}

// PinRoles are the roles [parliament.pins] can hold a seat to, in the order
// a run uses them.
var PinRoles = []string{"router", "sponsor", "alternative", "opposition", "examiner", "researcher", "pragmatist", "clerk", "verifier", "speaker"}

func (p Pins) seats() []string {
	return []string{p.Router, p.Sponsor, p.Alternative, p.Opposition, p.Examiner, p.Researcher, p.Pragmatist, p.Clerk, p.Verifier, p.Speaker}
}

// resolveParliament is p resolved against the council's seats.
func resolveParliament(p Parliament, seats []string) (ParliamentSettings, []issue) {
	out := ParliamentSettings{Enabled: p.Enabled != nil && *p.Enabled, Depth: "auto", MinDepth: "quick", Pins: map[string]string{}}
	var issues []issue
	depth := func(key, v string, to *string, known ...string) {
		if slices.Contains(known, v) {
			*to = v
		} else if v != "" {
			issues = append(issues, issue{"parliament." + key, fmt.Sprintf("%q is no depth; using %s", v, *to)})
		}
	}
	depth("depth", p.Depth, &out.Depth, "auto", "quick", "standard", "deep")
	depth("min_depth", p.MinDepth, &out.MinDepth, "quick", "standard", "deep")
	if v := p.TimeLimit; v != nil {
		if *v == 0 || *v >= 15 && *v <= 240 {
			out.TimeLimit = time.Duration(*v * float64(time.Minute))
		} else {
			issues = append(issues, issue{"parliament.time_limit", fmt.Sprintf("%g is not 0 or 15 to 240 minutes", *v)})
		}
	}
	for i, seat := range p.Pins.seats() {
		if slices.Contains(seats, seat) {
			out.Pins[PinRoles[i]] = seat
		} else if seat != "" {
			issues = append(issues, issue{"parliament.pins." + PinRoles[i], fmt.Sprintf("%q is no [council] seat, so pitwall picks the %s", seat, model.ParliamentRole(PinRoles[i]))})
		}
	}
	return out, issues
}
