package remote

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
)

// WorkerEvent is one state transition in a worker's Crew lane history.
type WorkerEvent struct {
	State model.LaneState `json:"state"`
	At    time.Time       `json:"at"`
}

// WorkerCheck is one CI check on a worker's pull request.
type WorkerCheck struct {
	Name  string           `json:"name"`
	State model.CheckState `json:"state"`
}

// WorkerPR is the pull request and CI status of a worker tab.
type WorkerPR struct {
	Number   int           `json:"number"`
	State    model.PRState `json:"state"`
	Draft    bool          `json:"draft,omitempty"`
	URL      string        `json:"url,omitempty"`
	Checks   []WorkerCheck `json:"checks,omitempty"`
	MergedAt time.Time     `json:"mergedAt,omitzero"`
}

// WorkerPRFromModel converts a model.PR into its phone wire shape, redacting
// check names.
func WorkerPRFromModel(pr *model.PR) *WorkerPR {
	if pr == nil {
		return nil
	}
	out := &WorkerPR{
		Number:   pr.Number,
		State:    pr.State,
		Draft:    pr.Draft,
		URL:      pr.URL,
		MergedAt: pr.MergedAt,
	}
	if len(pr.Checks) > 0 {
		out.Checks = make([]WorkerCheck, len(pr.Checks))
		for i, c := range pr.Checks {
			out.Checks[i] = WorkerCheck{Name: logs.Redact(c.Name), State: c.State}
		}
	}
	return out
}

// ToModel converts p back to a model.PR for shared Crew helpers.
func (p *WorkerPR) ToModel() *model.PR {
	if p == nil {
		return nil
	}
	out := &model.PR{
		Number:   p.Number,
		State:    p.State,
		Draft:    p.Draft,
		URL:      p.URL,
		MergedAt: p.MergedAt,
	}
	if len(p.Checks) > 0 {
		out.Checks = make([]model.Check, len(p.Checks))
		for i, c := range p.Checks {
			out.Checks[i] = model.Check{Name: c.Name, State: c.State}
		}
	}
	return out
}

// WorkerFormButton is one button on a button-only waiting pitwall form.
type WorkerFormButton struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Cancel bool   `json:"cancel,omitempty"`
}

// Worker is one child worker tab shown as a lane in the phone's Crew sheet.
// It embeds model.Worker so older clients and older daemons remain wire
// compatible; all Crew fields are optional and omitempty.
type Worker struct {
	model.Worker
	Title         string             `json:"title,omitempty"`
	Ticket        string             `json:"ticket,omitempty"`
	Pane          string             `json:"pane,omitempty"`
	Chat          string             `json:"chat,omitempty"`
	Agent         string             `json:"agent,omitempty"`
	Role          string             `json:"role,omitempty"`
	Face          *model.AgentFace   `json:"face,omitempty"`
	Model         string             `json:"model,omitempty"`
	Effort        string             `json:"effort,omitempty"`
	Driver        string             `json:"driver,omitempty"`
	Stage         fleet.Stage        `json:"stage,omitempty"`
	Timebox       time.Duration      `json:"timebox,omitempty"`
	Elapsed       time.Duration      `json:"elapsed,omitempty"`
	StateSince    time.Time          `json:"stateSince,omitzero"`
	Idle          fleet.IdleKind     `json:"idle,omitempty"`
	ReportLine    string             `json:"reportLine,omitempty"`
	Silent        bool               `json:"silent,omitempty"`
	FailedChecks  []string           `json:"failedChecks,omitempty"`
	Additions     int                `json:"additions,omitempty"`
	Deletions     int                `json:"deletions,omitempty"`
	QueuedTask    bool               `json:"queuedTask,omitempty"`
	WaitsFor      string             `json:"waitsFor,omitempty"`
	Ended         string             `json:"ended,omitempty"`
	State         model.LaneState    `json:"state,omitempty"`
	StartedAt     time.Time          `json:"startedAt,omitzero"`
	History       []WorkerEvent      `json:"history,omitempty"`
	PR            *WorkerPR          `json:"pr,omitempty"`
	Queued        int                `json:"queued,omitempty"`
	Queue         []QueueRow         `json:"queue,omitempty"`
	At            int64              `json:"at,string,omitempty"`
	ActivityState string             `json:"activityState,omitempty"`
	Detail        string             `json:"detail,omitempty"`
	Command       string             `json:"command,omitempty"`
	Answer        bool               `json:"answer,omitempty"`
	AllowBlocked  string             `json:"allowBlocked,omitempty"`
	Buttons       []string           `json:"buttons,omitempty"`
	Options       []string           `json:"options,omitempty"`
	Menu          bool               `json:"menu,omitempty"`
	Question      *agent.Question    `json:"question,omitempty"`
	Requests      []Request          `json:"requests,omitempty"`
	FormID        string             `json:"formId,omitempty"`
	FormTitle     string             `json:"formTitle,omitempty"`
	FormButtons   []WorkerFormButton `json:"formButtons,omitempty"`
}

// ToCrew converts w into the shared crew.Worker representation. When w comes
// from an older daemon without LaneState, State is inferred from Group/Chip.
func (w Worker) ToCrew() crew.Worker {
	st := w.State
	if st == "" {
		st = inferLaneState(w.Worker)
	}
	started := w.StartedAt
	if started.IsZero() {
		started = w.Since
	}
	var hist []model.WorkerEvent
	if len(w.History) > 0 {
		hist = make([]model.WorkerEvent, len(w.History))
		for i, ev := range w.History {
			hist[i] = model.WorkerEvent{State: ev.State, At: ev.At}
		}
	}
	var act *model.Activity
	if w.ActivityState != "" || w.Detail != "" || w.Command != "" || len(w.Buttons) > 0 || len(w.Options) > 0 || w.At != 0 || w.Question != nil {
		upd := w.Since
		if w.At != 0 {
			upd = time.Unix(0, w.At)
		}
		detail := w.Detail
		if detail == "" && w.Question != nil {
			detail = w.Question.Prompt
		}
		actState := model.AgentState(w.ActivityState)
		if actState == "" && w.Question != nil {
			actState = model.StateAwaitingInput
		}
		act = &model.Activity{
			PaneID:      w.Pane,
			WorkspaceID: w.ID,
			Provider:    model.Provider(w.Agent),
			State:       actState,
			Detail:      detail,
			Command:     w.Command,
			Buttons:     w.Buttons,
			Options:     w.Options,
			Menu:        w.Menu,
			UpdatedAt:   upd,
		}
	}
	var formBtns []crew.FormButton
	if len(w.FormButtons) > 0 {
		formBtns = make([]crew.FormButton, len(w.FormButtons))
		for i, b := range w.FormButtons {
			formBtns[i] = crew.FormButton{ID: b.ID, Label: b.Label, Cancel: b.Cancel}
		}
	}
	return crew.Worker{
		Worker:       w.Worker,
		Title:        w.Title,
		Ticket:       w.Ticket,
		Agent:        w.Role,
		Face:         w.Face,
		Provider:     model.Provider(w.Agent),
		Model:        w.Model,
		Effort:       w.Effort,
		Driver:       w.Driver,
		Stage:        w.Stage,
		Timebox:      w.Timebox,
		Elapsed:      w.Elapsed,
		StateSince:   w.StateSince,
		Idle:         w.Idle,
		ReportLine:   w.ReportLine,
		Silent:       w.Silent,
		FailedChecks: w.FailedChecks,
		Additions:    w.Additions,
		Deletions:    w.Deletions,
		QueuedTask:   w.QueuedTask,
		WaitsFor:     w.WaitsFor,
		Ended:        w.Ended,
		PaneID:       w.Pane,
		ChatID:       w.Chat,
		State:        st,
		Activity:     act,
		PR:           w.PR.ToModel(),
		Queued:       w.Queued,
		History:      hist,
		StartedAt:    started,
		FormID:       w.FormID,
		FormTitle:    w.FormTitle,
		FormButtons:  formBtns,
		AllowBlocked: w.AllowBlocked,
	}
}

func inferLaneState(w model.Worker) model.LaneState {
	chip := strings.ToLower(strings.TrimSpace(w.Chip))
	switch w.Group {
	case model.WorkNeedsYou:
		if strings.Contains(chip, "fail") {
			return model.LaneFailed
		}
		return model.LaneNeedsYou
	case model.WorkBlocked:
		return model.LaneFailed
	case model.WorkDone:
		if chip == "merged" {
			return model.LaneMerged
		}
		return model.LaneDone
	default:
		switch chip {
		case "working":
			return model.LaneWorking
		case "ci running":
			return model.LaneCI
		case "pr open", "ready to merge", "review":
			return model.LanePROpen
		default:
			return model.LaneIdle
		}
	}
}

// CrewWorkers converts a slice of wire workers into shared crew.Worker values.
func CrewWorkers(ws []Worker) []crew.Worker {
	if len(ws) == 0 {
		return nil
	}
	out := make([]crew.Worker, len(ws))
	for i, w := range ws {
		out[i] = w.ToCrew()
	}
	return out
}

// PeekLine is one redacted output peek line returned by GET /api/peek.
type PeekLine struct {
	Text string `json:"text"`
	Tone string `json:"tone,omitempty"`
}

// PeekLinesFromCrew converts crew.ScreenLine values into redacted PeekLine values.
func PeekLinesFromCrew(lines []crew.ScreenLine) []PeekLine {
	out := make([]PeekLine, len(lines))
	for i, ln := range lines {
		tone := ""
		if ln.Tone != crew.TonePlain {
			tone = ln.Tone.String()
		}
		out[i] = PeekLine{Text: logs.Redact(ln.Text), Tone: tone}
	}
	return out
}

// ToCrewLines converts wire peek lines back into crew.ScreenLine values.
func ToCrewLines(lines []PeekLine) []crew.ScreenLine {
	if len(lines) == 0 {
		return nil
	}
	out := make([]crew.ScreenLine, len(lines))
	for i, ln := range lines {
		out[i] = crew.ScreenLine{Text: ln.Text, Tone: crew.ParseTone(ln.Tone)}
	}
	return out
}

// SendResult is POST /api/send's response when the server reports immediate
// delivery vs queuing. ID is always present for backward compatibility.
type SendResult struct {
	ID        uint64 `json:"id"`
	Delivered bool   `json:"delivered,omitempty"`
	Queued    bool   `json:"queued,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// SubagentCall is one tool call recorded for a chat subagent.
type SubagentCall struct {
	Tool    string    `json:"tool"`
	Arg     string    `json:"arg,omitempty"`
	Time    time.Time `json:"time,omitzero"`
	Running bool      `json:"running,omitempty"`
	Failed  bool      `json:"failed,omitempty"`
}

// Subagent is one subagent spawned in the open chat, redacted for the phone.
type Subagent struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Type   string         `json:"type,omitempty"`
	Model  string         `json:"model,omitempty"`
	Prompt string         `json:"prompt,omitempty"`
	Start  time.Time      `json:"start,omitzero"`
	End    time.Time      `json:"end,omitzero"`
	Failed bool           `json:"failed,omitempty"`
	Latest string         `json:"latest,omitempty"`
	Calls  []SubagentCall `json:"calls,omitempty"`
}

// FeedTurn carries the latest turn's bounds and subagent indices so the phone
// runs the exact same active-turn and expiry rules as desktop Crew.
type FeedTurn struct {
	Start        time.Time `json:"start,omitzero"`
	End          time.Time `json:"end,omitzero"`
	LastActivity time.Time `json:"lastActivity,omitzero"`
	Subagents    []int     `json:"subagents,omitempty"`
}

// Feed is the subagent slice of a chat's flow.Feed sent on event "feed".
type Feed struct {
	Subagents []Subagent `json:"subagents,omitempty"`
	LastTurn  *FeedTurn  `json:"lastTurn,omitempty"`
}

// FeedFromFlow extracts the redacted Crew subagent feed from f at time.Now,
// sending only subagents that crew.SubagentWindow keeps.
func FeedFromFlow(f flow.Feed) *Feed {
	return FeedFromFlowAt(f, time.Now())
}

// FeedFromFlowAt extracts the redacted Crew subagent feed from f evaluated at
// now, sending only subagents that crew.SubagentWindow keeps and remapping
// LastTurn.Subagents indices accordingly.
func FeedFromFlowAt(f flow.Feed, now time.Time) *Feed {
	if now.IsZero() {
		now = time.Now()
	}
	out := &Feed{}
	var remap map[int]int
	for i := range f.Subagents {
		s := &f.Subagents[i]
		if keep, _ := crew.SubagentWindow(&f, i, s, now); !keep {
			continue
		}
		if remap == nil {
			remap = map[int]int{}
		}
		remap[i] = len(out.Subagents)
		calls := s.Calls
		if len(calls) > 8 {
			calls = calls[len(calls)-8:]
		}
		var wcalls []SubagentCall
		if len(calls) > 0 {
			wcalls = make([]SubagentCall, len(calls))
			for j, c := range calls {
				wcalls[j] = SubagentCall{
					Tool:    c.Tool,
					Arg:     cutRunes(logs.Redact(c.Arg), 120),
					Time:    c.Time,
					Running: c.Running,
					Failed:  c.Failed,
				}
			}
		}
		out.Subagents = append(out.Subagents, Subagent{
			ID:     s.ID,
			Name:   cutRunes(logs.Redact(s.Name), 200),
			Type:   s.Type,
			Model:  cutRunes(logs.Redact(s.Model), 120),
			Prompt: cutRunes(logs.Redact(s.Prompt), 600),
			Start:  s.Start,
			End:    s.End,
			Failed: s.Failed,
			Latest: cutRunes(logs.Redact(s.Latest), 600),
			Calls:  wcalls,
		})
	}
	if len(f.Turns) > 0 && len(out.Subagents) > 0 {
		cur := &f.Turns[len(f.Turns)-1]
		var subs []int
		for _, oldIdx := range cur.Subagents {
			if newIdx, ok := remap[oldIdx]; ok {
				subs = append(subs, newIdx)
			}
		}
		out.LastTurn = &FeedTurn{
			Start:        cur.Start,
			End:          cur.End,
			LastActivity: crew.TurnLastActivity(&f, cur),
			Subagents:    subs,
		}
	}
	return out
}

// ToFlow converts f back into a *flow.Feed suitable for crew.BuildItems and
// crew.HasCrew.
func (f *Feed) ToFlow() *flow.Feed {
	if f == nil || (len(f.Subagents) == 0 && f.LastTurn == nil) {
		return nil
	}
	out := &flow.Feed{}
	if len(f.Subagents) > 0 {
		out.Subagents = make([]flow.Subagent, len(f.Subagents))
		for i, s := range f.Subagents {
			var calls []flow.Call
			if len(s.Calls) > 0 {
				calls = make([]flow.Call, len(s.Calls))
				for j, c := range s.Calls {
					calls[j] = flow.Call{
						Tool:    c.Tool,
						Arg:     c.Arg,
						Time:    c.Time,
						Running: c.Running,
						Failed:  c.Failed,
					}
				}
			}
			out.Subagents[i] = flow.Subagent{
				ID:     s.ID,
				Name:   s.Name,
				Type:   s.Type,
				Model:  s.Model,
				Prompt: s.Prompt,
				Start:  s.Start,
				End:    s.End,
				Failed: s.Failed,
				Latest: s.Latest,
				Calls:  calls,
			}
		}
	}
	if f.LastTurn != nil {
		t := flow.Turn{
			Start:     f.LastTurn.Start,
			End:       f.LastTurn.End,
			Subagents: append([]int(nil), f.LastTurn.Subagents...),
		}
		if !f.LastTurn.LastActivity.IsZero() {
			t.Calls = []flow.Call{{Time: f.LastTurn.LastActivity}}
		}
		out.Turns = []flow.Turn{t}
	}
	return out
}

func cutRunes(s string, maxLen int) string {
	if r := []rune(s); len(r) > maxLen {
		return string(r[:maxLen]) + "…"
	}
	return s
}

// feedEvent sends pane's subagent feed as "feed" when it changed since v sent it.
func (s *Server) feedEvent(v *chatView, pane string, send func(string, any) bool) bool {
	if s.ChatFeed == nil {
		return true
	}
	feed, ok := s.ChatFeed(pane)
	if !ok || feed == nil {
		if v.lastFeed == nil {
			return true
		}
		feed = &Feed{}
	}
	if v.lastFeed == nil && len(feed.Subagents) == 0 {
		return true
	}
	b, _ := json.Marshal(feed)
	if bytes.Equal(b, v.lastFeed) {
		return true
	}
	v.lastFeed = b
	return send("feed", feed)
}

// press presses a structured TUI menu option on pane's waiting form (proto.Press).
func (s *Server) press(w http.ResponseWriter, r *http.Request, d Device) {
	var req struct {
		Pane  string `json:"pane"`
		At    int64  `json:"at,string"`
		Label string `json:"label"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Pane == "" || req.Label == "" {
		http.Error(w, "name the pane and the button", http.StatusBadRequest)
		return
	}
	if err := s.Press(req.Pane, req.At, req.Label); err != nil {
		log.Printf("remote: %q: press in pane %s refused: %q", d.Name, req.Pane, err)
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	log.Printf("remote: %q: menu option pressed in pane %s", d.Name, req.Pane)
	writeJSON200(w, map[string]any{})
}

// formAnswer answers a button-only waiting pitwall form (proto.FormAnswer).
func (s *Server) formAnswer(w http.ResponseWriter, r *http.Request, d Device) {
	var req struct {
		ID     string `json:"id"`
		Button string `json:"button"`
		Cancel bool   `json:"cancel"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.ID == "" || (!req.Cancel && req.Button == "") {
		http.Error(w, "name the form and the button", http.StatusBadRequest)
		return
	}
	if err := s.FormAnswer(req.ID, req.Button, req.Cancel); err != nil {
		log.Printf("remote: %q: form %s refused: %q", d.Name, req.ID, err)
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	log.Printf("remote: %q: form %s answered", d.Name, req.ID)
	writeJSON200(w, map[string]any{})
}

// askStatus sends the status prompt to a worker's agent pane (proto.AskStatus).
func (s *Server) askStatus(w http.ResponseWriter, r *http.Request, d Device) {
	var req struct {
		Tab  string `json:"tab"`
		Pane string `json:"pane"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Tab == "" && req.Pane == "" {
		http.Error(w, "name the tab or pane", http.StatusBadRequest)
		return
	}
	if err := s.AskStatus(req.Tab, req.Pane); err != nil {
		log.Printf("remote: %q: ask-status tab=%s pane=%s refused: %q", d.Name, req.Tab, req.Pane, err)
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	log.Printf("remote: %q: asked status for tab=%s pane=%s", d.Name, req.Tab, req.Pane)
	writeJSON200(w, map[string]any{})
}

// peek serves a worker's redacted latest output peek on demand.
func (s *Server) peek(w http.ResponseWriter, r *http.Request, _ Device) {
	tab := r.URL.Query().Get("tab")
	pane := r.URL.Query().Get("pane")
	if tab == "" && pane == "" {
		http.Error(w, "name the tab or pane", http.StatusBadRequest)
		return
	}
	lines, err := s.Peek(tab, pane)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if lines == nil {
		lines = []PeekLine{}
	}
	writeJSON200(w, map[string]any{"lines": lines})
}
