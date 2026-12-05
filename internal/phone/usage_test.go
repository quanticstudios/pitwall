package phone

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func TestSumUsage(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	lim := func(p model.Provider, profile, name string, seen time.Time, used float64) flow.Limit {
		return flow.Limit{Provider: p, Profile: profile, Name: name, Seen: seen, Windows: []flow.Window{{Minutes: 300, Used: used}}}
	}
	mu := func(p model.Provider, m string, priced bool, cost float64, tokens int64) remote.ModelUse {
		return remote.ModelUse{Provider: p, Model: m, Priced: priced, Cost: cost, Tokens: tokens}
	}
	sonnet, opus, gpt := "claude-sonnet-5-5", "claude-opus-5-5", "gpt-6.1-sol"
	for _, c := range []struct {
		name string
		in   []MachineUsage
		// want: the limits' "provider/profile/name used machines", the
		// models' "model cost tokens costed", the agents' totals, and the
		// grand total.
		limits []string
		models []UseSum
		total  UseSum
	}{
		{name: "nothing yet", in: []MachineUsage{{Machine: "desktop", UsageReport: remote.UsageReport{ShowCost: true}}}},
		{
			name: "one machine",
			in: []MachineUsage{{Machine: "desktop", UsageReport: remote.UsageReport{ShowCost: true,
				Limits: []flow.Limit{lim(model.ProviderCodex, "", "", t0, 10), lim(model.ProviderClaude, "", "", t0, 40)},
				Models: []remote.ModelUse{mu(model.ProviderClaude, sonnet, true, 2, 100), mu(model.ProviderClaude, opus, true, 5, 50)}}}},
			limits: []string{"claude// 40 [desktop]", "codex// 10 [desktop]"},
			models: []UseSum{
				{Provider: model.ProviderClaude, Model: opus, Priced: true, Costed: true, Cost: 5, Tokens: 50},
				{Provider: model.ProviderClaude, Model: sonnet, Priced: true, Costed: true, Cost: 2, Tokens: 100},
			},
			total: UseSum{Priced: true, Costed: true, Cost: 7, Tokens: 150},
		},
		{
			name: "the same limit on two machines shows the freshest once",
			in: []MachineUsage{
				{Machine: "desktop", UsageReport: remote.UsageReport{ShowCost: true, Limits: []flow.Limit{lim(model.ProviderClaude, "work", "", t0, 40), lim(model.ProviderCodex, "", "Spark", t0, 5)}}},
				{Machine: "box", UsageReport: remote.UsageReport{ShowCost: true, Limits: []flow.Limit{lim(model.ProviderClaude, "work", "", t0.Add(time.Hour), 55), lim(model.ProviderClaude, "", "", t0, 1)}}},
			},
			limits: []string{"claude// 1 [box]", "claude/work/ 55 [desktop box]", "codex//Spark 5 [desktop]"},
		},
		{
			name: "models sum across machines; show_cost off adds no cost; unpriced is not $0",
			in: []MachineUsage{
				{Machine: "desktop", UsageReport: remote.UsageReport{ShowCost: true, Models: []remote.ModelUse{mu(model.ProviderClaude, sonnet, true, 3, 100), mu(model.ProviderCodex, gpt, false, 0, 900)}}},
				{Machine: "box", UsageReport: remote.UsageReport{ShowCost: false, Models: []remote.ModelUse{mu(model.ProviderClaude, sonnet, true, 8, 200), mu(model.ProviderClaude, opus, true, 9, 10)}}},
			},
			models: []UseSum{
				{Provider: model.ProviderClaude, Model: sonnet, Priced: true, Costed: true, Cost: 3, Tokens: 300, Machines: []MachineUse{
					{Machine: "desktop", Priced: true, Costed: true, Cost: 3, Tokens: 100}, {Machine: "box", Priced: true, Tokens: 200}}},
				{Provider: model.ProviderClaude, Model: opus, Priced: true, Tokens: 10, Machines: []MachineUse{{Machine: "box", Priced: true, Tokens: 10}}},
				{Provider: model.ProviderCodex, Model: gpt, Tokens: 900, Machines: []MachineUse{{Machine: "desktop", Tokens: 900}}},
			},
			total: UseSum{Priced: true, Costed: true, Cost: 3, Tokens: 1210},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := SumUsage(c.in)
			var limits []string
			for _, l := range got.Limits {
				limits = append(limits, string(l.Provider)+"/"+l.Profile+"/"+l.Name+" "+ftoa(l.Windows[0].Used)+" "+fmtList(l.Machines))
			}
			if !reflect.DeepEqual(limits, c.limits) {
				t.Errorf("limits = %q, want %q", limits, c.limits)
			}
			var models []UseSum
			for _, ag := range got.Agents {
				var sum UseSum
				for _, m := range ag.Models {
					if c.name != "one machine" && m.Machines == nil {
						t.Errorf("%s has no machine split", m.Model)
					}
					if c.name == "one machine" {
						m.Machines = nil
					}
					sum.add(m.Priced, m.Costed, m.Cost, m.Tokens)
					models = append(models, m)
				}
				sum.Provider = ag.Total.Provider
				if !reflect.DeepEqual(sum, ag.Total) {
					t.Errorf("%s total = %+v, want %+v", ag.Total.Provider, ag.Total, sum)
				}
			}
			if !reflect.DeepEqual(models, c.models) {
				t.Errorf("models =\n%+v\nwant\n%+v", models, c.models)
			}
			if !reflect.DeepEqual(got.Total, c.total) {
				t.Errorf("total = %+v, want %+v", got.Total, c.total)
			}
		})
	}
}

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func fmtList(s []string) string { return "[" + strings.Join(s, " ") + "]" }
