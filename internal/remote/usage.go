package remote

import (
	"net/http"
	"strconv"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/web"
)

// UsageReport is what GET /api/usage answers: Settings, Usage's limits and
// its models over a window of days, as this machine reads them.
type UsageReport struct {
	ShowCost bool         `json:"showCost"` // [usage] show_cost
	Limits   []flow.Limit `json:"limits"`
	Models   []ModelUse   `json:"models"` // by cost, then tokens
}

// ModelUse is one provider and model pair's tokens and cost.
type ModelUse struct {
	Provider model.Provider `json:"provider"`
	Model    string         `json:"model"`
	Priced   bool           `json:"priced"`
	Cost     float64        `json:"cost"`
	Tokens   int64          `json:"tokens"`
}

const (
	maxUsageDays = 90
	// usageWait is how long the request waits for the session files. The
	// read goes on after it gives up, and its scanner keeps what it read,
	// so the next request answers sooner.
	usageWait = 20 * time.Second
)

// usage serves GET /api/usage?days=N, N from 1 to 90, 7 when left out.
func (s *Server) usage(w http.ResponseWriter, r *http.Request, _ Device) {
	days := 7
	if q := r.URL.Query().Get("days"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 || n > maxUsageDays {
			http.Error(w, "days is a whole number from 1 to 90", http.StatusBadRequest)
			return
		}
		days = n
	}
	now := s.now()
	read := make(chan web.Usage, 1)
	go func() { read <- s.Usage(flow.Since(now, days)) }()
	var u web.Usage
	select {
	case u = <-read:
	case <-time.After(usageWait):
		http.Error(w, "still reading the session files; try again in a moment", http.StatusServiceUnavailable)
		return
	case <-r.Context().Done():
		return
	}
	writeJSON200(w, usageReport(u, now, days))
}

// usageReport is u over the days days ending on now's local day.
func usageReport(u web.Usage, now time.Time, days int) UsageReport {
	out := UsageReport{ShowCost: u.ShowCost, Limits: u.Limits, Models: []ModelUse{}}
	if out.Limits == nil {
		out.Limits = []flow.Limit{}
	}
	for _, m := range flow.NewReport(u.Records, now, days).Models {
		out.Models = append(out.Models, ModelUse{Provider: m.Provider, Model: m.Model, Priced: m.Priced, Cost: m.Cost, Tokens: m.Tokens.Total()})
	}
	return out
}
