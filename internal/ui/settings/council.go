package settings

import (
	"fmt"
	"strings"

	gl "gioui.org/layout"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ShowCategory opens the category named name, as the nav lists it.
func (p *Page) ShowCategory(name string) {
	for i, c := range categories {
		if c.name == name {
			p.cat, p.dd, p.conflict = i, "", nil
			p.search.SetText("")
		}
	}
}

// saveSeats writes list as [council] seats, removing the key when empty.
func (p *Page) saveSeats(list []string) {
	if len(list) > config.MaxCouncilSeats {
		p.err = fmt.Sprintf("A council has at most %d seats. Remove one first.", config.MaxCouncilSeats)
		return
	}
	if len(list) == 0 {
		p.save("council", "seats", nil)
		return
	}
	q := make([]string, len(list))
	for i, s := range list {
		q[i] = config.Quote(s)
	}
	p.saveValue("council", "seats", "["+strings.Join(q, ", ")+"]")
}

func (p *Page) council() []section {
	c := p.s.Council
	chair := gl.Widget(func(gtx gl.Context) gl.Dimensions {
		return p.text(gtx, p.th.UIFont, p.th.Sp(theme.Body), p.th.Muted, "Add seats first")
	})
	if len(c.Seats) > 0 {
		chair = p.dropdownOf("pick:council.chair", c.Seats, c.Seats, c.Chair, func(o string) {
			if o == c.Seats[0] {
				p.save("council", "chair", nil)
			} else {
				p.saveValue("council", "chair", config.Quote(o))
			}
		})
	}
	return []section{{rows: []row{
		{label: "Seats", desc: "Each seat is a preset from Settings, Agents. Seats run read only, in the tab's folder. Two to five seats.",
			extra: "council seats preset order", wide: true,
			control: p.presetList("council.seats", c.Seats, "No seats. Add two presets to ask a council.", p.saveSeats),
			below:   p.problemsAt("council.seats")},
		{label: "Chair", desc: "Writes the verdict from both rounds. Empty is the first seat.",
			extra: "council chair verdict", control: chair, below: p.problemsAt("council.chair")},
		{label: "Rounds", desc: "1 is answers only. 2 adds one rebuttal, where each seat reads the others' answers.",
			extra:   "council rounds rebuttal answers",
			control: p.numStepper("council", "rounds", "Rounds", float64(c.Rounds), 1, 2, 1, config.DefaultCouncilRounds, true),
			below:   p.problemsAt("council.rounds")},
		{label: "Send the verdict to the tab's agent", desc: "Queued as pitwall send does, under a line asking the agent to check each point against the code first.",
			extra: "council send_verdict hand off queue", control: p.toggle("council", "send_verdict", c.SendVerdict)},
		{label: "Sit out a seat at its limit", desc: "A seat with a usage window at or past this percent sits out, as auto routing skips a preset.",
			extra:   "council sit_out_at usage limit percent threshold",
			control: p.numStepper("council", "sit_out_at", "Sit out", c.SitOutAt, 0, 100, 5, config.DefaultCouncilSitOutAt, true),
			below:   p.problemsAt("council.sit_out_at")},
	}}}
}
