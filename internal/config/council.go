package config

import (
	"fmt"
	"slices"
	"strings"
)

// Council is [council]: the presets that sit on a council, which one
// chairs, and how it ends.
type Council struct {
	Seats       []string `toml:"seats" doc:"The [[agents.preset]] names that answer a council's question, two to five. Seats run read only in the tab's folder"`
	Chair       string   `toml:"chair" doc:"The seat that writes the verdict from both rounds. Empty is the first seat"`
	Rounds      *float64 `toml:"rounds" min:"1" max:"2" doc:"1 is answers only. 2 adds one rebuttal, where each seat reads the others' answers. The default is 2"`
	SendVerdict *bool    `toml:"send_verdict" doc:"Queue the verdict for the tab's agent, as pitwall send does, under a line asking it to check each point against the code first. Off holds it until you send it. On by default"`
	SitOutAt    *float64 `toml:"sit_out_at" min:"0" max:"100" doc:"A seat with a usage window at or past this percent sits out, as auto routing skips a preset. 0 is off. The default is 85"`
}

// Council limits and defaults.
const (
	MinCouncilSeats        = 2
	MaxCouncilSeats        = 5
	DefaultCouncilRounds   = 2
	DefaultCouncilSitOutAt = 85
)

// CouncilSettings is [council] resolved.
type CouncilSettings struct {
	Seats       []string // preset names, each loaded, at most MaxCouncilSeats; none when [council] sets none
	Chair       string   // a seat's name, the first seat's when [council] chair is empty or no seat
	Rounds      int      // 1 or 2
	SendVerdict bool
	SitOutAt    float64 // percent, 0 for off
}

// resolveCouncil is c resolved against presets, the presets that loaded.
func resolveCouncil(c Council, presets []AgentPreset) (CouncilSettings, []issue) {
	out := CouncilSettings{Rounds: DefaultCouncilRounds, SendVerdict: c.SendVerdict == nil || *c.SendVerdict, SitOutAt: DefaultCouncilSitOutAt}
	var issues []issue
	settings := Settings{Presets: presets}
	for _, raw := range c.Seats {
		name := strings.TrimSpace(raw)
		if _, ok := settings.FindPreset(name); !ok {
			issues = append(issues, issue{"council.seats", fmt.Sprintf("no [[agents.preset]] named %q", name)})
		} else if slices.Contains(out.Seats, name) {
			issues = append(issues, issue{"council.seats", fmt.Sprintf("preset %q is listed twice", name)})
		} else {
			out.Seats = append(out.Seats, name)
		}
	}
	if n := len(out.Seats); n > 0 && n < MinCouncilSeats || n > MaxCouncilSeats {
		word := "seats"
		if n == 1 {
			word = "seat"
		}
		issues = append(issues, issue{"council.seats", fmt.Sprintf("%d %s; a council takes %d to %d", n, word, MinCouncilSeats, MaxCouncilSeats)})
		out.Seats = out.Seats[:min(n, MaxCouncilSeats)]
	}
	if len(out.Seats) > 0 {
		out.Chair = out.Seats[0]
		if chair := strings.TrimSpace(c.Chair); slices.Contains(out.Seats, chair) {
			out.Chair = chair
		} else if chair != "" {
			issues = append(issues, issue{"council.chair", fmt.Sprintf("%q is no seat; using %s", chair, out.Chair)})
		}
	}
	if v := c.Rounds; v != nil {
		if *v == 1 || *v == 2 {
			out.Rounds = int(*v)
		} else {
			issues = append(issues, issue{"council.rounds", fmt.Sprintf("%g is not 1 or 2", *v)})
		}
	}
	if v := c.SitOutAt; v != nil {
		if *v >= 0 && *v <= 100 {
			out.SitOutAt = *v
		} else {
			issues = append(issues, issue{"council.sit_out_at", fmt.Sprintf("%g is not a percent from 0 to 100", *v)})
		}
	}
	return out, issues
}
