package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/form"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// Forms from `pitwall form` live as long as the connection that opened
// one: the daemon sends that connection the user's answer and drops the
// form when it goes. A form that asks something stands in for its pane's
// activity as a question, so the tab's row and the inbox show that it
// waits on the user.

// openForm is proto.OpenForm from client c.
func (d *Daemon) openForm(c *client, m proto.OpenForm) error {
	f, err := form.Parse([]byte(m.Spec))
	if err != nil {
		return fmt.Errorf("form %s: %w", m.ID, err)
	}
	if m.ID == "" {
		return fmt.Errorf("a form needs an id")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	i := slices.IndexFunc(d.st.Forms, func(f model.Form) bool { return f.ID == m.ID })
	if m.Update {
		if i < 0 {
			return fmt.Errorf("no form %s is open; show it first with pitwall form --id %s", m.ID, m.ID)
		}
		cur := &d.st.Forms[i]
		if f.Waits() && !cur.Waits {
			cur.OpenedAt = time.Now() // a dashboard that starts asking is a new question
		}
		cur.Spec, cur.Title, cur.Waits = m.Spec, f.Title, f.Waits()
		d.changed()
		return nil
	}
	if i >= 0 {
		return fmt.Errorf("form %s is open already; update it with pitwall form --id %s --update", m.ID, m.ID)
	}
	return d.insertFormLocked(c, m, f, nil)
}

// openDaemonFormLocked opens a daemon-owned form through the same state and
// activity path as pitwall form, calling cb outside d.mu when answered.
// Callers hold d.mu.
func (d *Daemon) openDaemonFormLocked(id, pane, spec string, cb func(context.Context, proto.FormAnswer) error) error {
	f, err := form.Parse([]byte(spec))
	if err != nil {
		return fmt.Errorf("form %s: %w", id, err)
	}
	if id == "" {
		return fmt.Errorf("a form needs an id")
	}
	if slices.ContainsFunc(d.st.Forms, func(cur model.Form) bool { return cur.ID == id }) {
		return fmt.Errorf("form %s is open already", id)
	}
	return d.insertFormLocked(nil, proto.OpenForm{ID: id, Pane: pane, Spec: spec}, f, cb)
}

func (d *Daemon) insertFormLocked(c *client, m proto.OpenForm, f *form.Form, cb func(context.Context, proto.FormAnswer) error) error {
	ws, _, ok := d.formTarget(m.Pane)
	if !ok {
		return fmt.Errorf("no pane %s", m.Pane)
	}
	nf := model.Form{ID: m.ID, WorkspaceID: ws, PaneID: m.Pane, Spec: m.Spec, Title: f.Title, Waits: f.Waits(), OpenedAt: time.Now()}
	d.st.Forms = append(d.st.Forms, nf)
	if c != nil {
		if d.formOwner == nil {
			d.formOwner = map[string]*client{}
		}
		d.formOwner[m.ID] = c
	}
	if cb != nil {
		if d.formCallbacks == nil {
			d.formCallbacks = map[string]func(context.Context, proto.FormAnswer) error{}
		}
		d.formCallbacks[m.ID] = cb
	}
	if w := d.workspace(ws); w != nil && nf.Waits {
		w.UpdatedAt = nf.OpenedAt
		// This new question wakes its family even when clock timestamps tie.
		workers := d.workers()
		for i := range d.st.Workspaces {
			w := &d.st.Workspaces[i]
			if w.ID == ws || workers[w.ID][ws] {
				w.Settled, w.SnoozedAt, w.SnoozedUntil = time.Time{}, time.Time{}, time.Time{}
			}
		}
	}
	d.changed()
	return nil
}

// answerForm is proto.FormAnswer: the first answer goes to the form's
// owner (or daemon callback) and ends the form; later ones find it gone.
func (d *Daemon) answerForm(ctx context.Context, m proto.FormAnswer) error {
	d.mu.Lock()
	cb, err := d.takeFormLocked(m)
	d.mu.Unlock()
	if err != nil || cb == nil {
		return err
	}
	return cb(ctx, m)
}

// takeFormLocked ends the form m answers and gives m to the client that owns
// it. For a daemon form it returns the callback to run without d.mu. Callers
// hold d.mu.
func (d *Daemon) takeFormLocked(m proto.FormAnswer) (func(context.Context, proto.FormAnswer) error, error) {
	i := slices.IndexFunc(d.st.Forms, func(f model.Form) bool { return f.ID == m.ID })
	if i < 0 {
		return nil, fmt.Errorf("no form %s is open", m.ID)
	}
	f := d.st.Forms[i]
	d.st.Forms = slices.Delete(d.st.Forms, i, i+1)
	c := d.formOwner[m.ID]
	cb := d.formCallbacks[m.ID]
	delete(d.formOwner, m.ID)
	delete(d.formCallbacks, m.ID)
	if cb != nil && !m.Cancel && !m.Closed && m.ID == stageSignOffFormID(f.WorkspaceID) {
		// why: cb runs without d.mu, and until it is through the design still
		// waits in the state, so another answer could reopen the form.
		if d.signOffTaken == nil {
			d.signOffTaken = map[string]bool{}
		}
		d.signOffTaken[f.WorkspaceID] = true
	}
	if c != nil {
		c.queue(m)
	}
	if (c != nil || cb != nil) && f.Waits && !m.Closed && d.fleetJournal.path != "" {
		if text := formAnswerExcerpt(f.Spec, m); text != "" {
			fm := d.newFleetMessage(model.FleetActor{Kind: model.FleetYou}, f.PaneID, model.FleetForm, text)
			d.fleetJournal.add(fm, model.FleetDelivered)
		}
	}
	d.changed()
	return cb, nil
}

// Form inputs have no secret marker, so retain only the declared button.
func formAnswerExcerpt(spec string, m proto.FormAnswer) string {
	if m.Cancel {
		return "Cancel"
	}
	var selected struct {
		Button string `json:"button"`
	}
	if json.Unmarshal([]byte(m.Answers), &selected) != nil {
		return ""
	}
	f, err := form.Parse([]byte(spec))
	if err != nil {
		return ""
	}
	for _, b := range f.Buttons() {
		if b.ID == selected.Button {
			return b.Text
		}
	}
	return ""
}

// dropForms ends the forms client c opened, as it disconnects.
func (d *Daemon) dropForms(c *client) {
	if c == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	n := len(d.st.Forms)
	d.st.Forms = slices.DeleteFunc(d.st.Forms, func(f model.Form) bool { return d.formOwner[f.ID] == c })
	for id, o := range d.formOwner {
		if o == c {
			delete(d.formOwner, id)
		}
	}
	if len(d.st.Forms) != n && !d.closing {
		d.changed()
	}
}

// formTarget is the tab and provider of pane or managed chat id. Callers hold d.mu.
func (d *Daemon) formTarget(id string) (string, model.Provider, bool) {
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }); i >= 0 {
		prov := d.st.Panes[i].Provider
		if prov == "" {
			prov = model.ProviderTerminal
		}
		return d.st.Panes[i].WorkspaceID, prov, true
	}
	if i := slices.IndexFunc(d.st.Chats, func(c model.Chat) bool { return c.ID == id }); i >= 0 {
		return d.st.Chats[i].WorkspaceID, d.st.Chats[i].Provider, true
	}
	return "", "", false
}

// dropOrphanForms ends each form whose pane is gone, telling its owner
// Closed: nobody can answer it any more. Callers hold d.mu.
func (d *Daemon) dropOrphanForms() {
	d.st.Forms = slices.DeleteFunc(d.st.Forms, func(f model.Form) bool {
		if _, _, ok := d.formTarget(f.PaneID); ok {
			return false
		}
		if c := d.formOwner[f.ID]; c != nil {
			c.queue(proto.FormAnswer{ID: f.ID, Closed: true})
		}
		delete(d.formOwner, f.ID)
		if _, hasCB := d.formCallbacks[f.ID]; hasCB {
			delete(d.formCallbacks, f.ID)
			if w := d.workspace(f.WorkspaceID); w != nil && f.ID == stageSignOffFormID(w.ID) {
				w.Lane.SignOff = nil
			}
		}
		return true
	})
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		// why: a state from an older pitwall may not name the pane, and its sign-off must stay.
		if i := w.Lane.StageIndex; w.Lane.SignOff != nil && i >= 0 && i < len(w.Lane.Stages) && w.Lane.Stages[i].Pane != "" && d.stagePaneLocked(*w) == "" {
			w.Lane.SignOff = nil
		}
	}
}

// formActivity is the question activity form f puts on its pane.
func formActivity(f model.Form, prov model.Provider) model.Activity {
	detail := f.Title
	if detail == "" {
		detail = "A form waits for you"
	}
	return model.Activity{PaneID: f.PaneID, WorkspaceID: f.WorkspaceID, Provider: prov,
		State: model.StateAwaitingInput, Detail: detail, UpdatedAt: f.OpenedAt}
}

// formActivities is acts with each pane that has a form waiting on the
// user showing that form as its question. Callers hold d.mu.
func (d *Daemon) formActivities(acts []model.Activity) []model.Activity {
	for _, f := range d.st.Forms {
		if !f.Waits {
			continue
		}
		_, prov, ok := d.formTarget(f.PaneID)
		if !ok {
			continue
		}
		a := formActivity(f, prov)
		if i := slices.IndexFunc(acts, func(x model.Activity) bool { return x.PaneID == f.PaneID }); i >= 0 {
			a.SessionID = acts[i].SessionID
			acts[i] = a
		} else {
			acts = append(acts, a)
		}
	}
	for _, w := range d.st.Workspaces {
		if w.Lane.SignOff == nil || w.Lane.PendingAdvance != nil {
			continue
		}
		if slices.ContainsFunc(d.st.Forms, func(f model.Form) bool { return f.ID == stageSignOffFormID(w.ID) }) {
			continue
		}
		paneID := d.stagePaneLocked(w)
		if paneID == "" {
			continue
		}
		_, prov, ok := d.formTarget(paneID)
		if !ok {
			continue
		}
		a := model.Activity{
			PaneID:      paneID,
			WorkspaceID: w.ID,
			Provider:    prov,
			State:       model.StateAwaitingInput,
			Detail:      fleet.SignOffFormTitle(d.st.Ticket(w)),
			UpdatedAt:   cmp.Or(w.Lane.SignOff.OpenedAt, w.UpdatedAt),
		}
		if i := slices.IndexFunc(acts, func(x model.Activity) bool { return x.PaneID == paneID }); i >= 0 {
			a.SessionID = acts[i].SessionID
			acts[i] = a
		} else {
			acts = append(acts, a)
		}
	}
	return acts
}
