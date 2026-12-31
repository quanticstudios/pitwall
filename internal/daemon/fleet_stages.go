package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/web"
)

const (
	maxStageReport         = 6000     // bytes of a report the state keeps, and a sign-off form shows
	maxStagePrompt         = 32 << 10 // bytes of it the next stage's prompt has
	stageStatWait          = 15 * time.Second
	defaultSendBack        = "Please revise the design."
	stageSignOffFormPrefix = "stage-signoff-"
)

func stageSignOffFormID(wsID string) string { return stageSignOffFormPrefix + wsID }

func isStageSignOffForm(f model.Form) bool {
	return strings.HasPrefix(f.ID, stageSignOffFormPrefix)
}

func (d *Daemon) hasStageState() bool {
	for _, w := range d.st.Workspaces {
		if len(w.Lane.Stages) > 0 || w.Lane.SignOff != nil || w.Lane.PendingAdvance != nil {
			return true
		}
	}
	for _, plan := range d.st.Fleet {
		for _, task := range plan.Tasks {
			if len(task.Stages) > 0 {
				return true
			}
		}
	}
	return false
}

// stagePaneLocked is the id of the pane pitwall started for w's running stage,
// "" when that left the tab or is not known, and never another pane's: a
// hand-off replaces it. See startedPane for whether its agent still runs there.
// Callers hold d.mu.
func (d *Daemon) stagePaneLocked(w model.Workspace) string {
	i := w.Lane.StageIndex
	if i < 0 || i >= len(w.Lane.Stages) || w.Lane.Stages[i].Pane == "" {
		return ""
	}
	id := w.Lane.Stages[i].Pane
	if !slices.ContainsFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id && p.WorkspaceID == w.ID }) {
		return ""
	}
	return id
}

func (d *Daemon) stageCtx() context.Context {
	if d.served != nil {
		return d.served
	}
	return context.Background()
}

// resolveStageChain resolves the ordered stage chain and current index for
// agentName: explicit stages on a fleet task take precedence when they include
// agentName; otherwise the chain follows hands_off_to.
func resolveStageChain(agents []roster.Agent, agentName string, taskStages []string) ([]string, int) {
	if len(taskStages) > 0 {
		if i := slices.Index(taskStages, agentName); i >= 0 {
			return slices.Clone(taskStages), i
		}
	}
	return fleet.StageChain(agents, agentName), 0
}

// initLaneStages populates lane.Stages and lane.StageIndex for a newly launched
// named-agent workspace. Explicit stages on a fleet task take precedence when
// they include the launched agent; otherwise the chain follows hands_off_to.
func initLaneStages(lane *model.Lane, pa *preparedAgent, paneID, paneModel, driver string, taskStages []string, now time.Time) {
	if pa == nil {
		return
	}
	chain, idx := resolveStageChain(pa.roster, pa.agent.Name, taskStages)
	if len(chain) == 0 {
		return
	}
	steps := make([]model.StageStep, len(chain))
	for i, name := range chain {
		steps[i] = model.StageStep{Agent: name}
	}
	steps[idx].Pane = paneID
	steps[idx].Model = cmp.Or(pa.model, paneModel)
	steps[idx].Driver = driver
	steps[idx].StartedAt = now
	lane.Stages = steps
	lane.StageIndex = idx
}

// noteMergeVerdict lets a reviewer turn's verdict hold or release tab's Merge
// when green, also when holdStage keeps the stage. A FIX counts without DONE,
// and so does the verdict of a reviewer asked again after its chain ended.
// Callers hold d.mu.
func (d *Daemon) noteMergeVerdict(p model.Pane, reply string, status model.ReportStatus) {
	if _, isReview := d.reviews[p.ID]; isReview {
		return
	}
	w := d.workspace(p.WorkspaceID)
	if w == nil || w.Lane.Agent != "reviewer" {
		return
	}
	if status == "" {
		status, _, _ = parseReport(reply)
	}
	// why: p can be an agent split beside the reviewer. Any FIX in the tab
	// holds the merge, but only the pane pitwall started as the reviewer
	// may release it.
	own := runsStarted(p) && slices.ContainsFunc(w.Lane.Stages, func(s model.StageStep) bool { return s.Agent == "reviewer" && s.Pane == p.ID })
	switch fleet.ParseReviewVerdict(reply) {
	case "FIX":
		d.holdMerge(w)
	case "SHIP":
		if own && status == model.ReportDone && w.Lane.PendingAdvance == nil && !d.stageAdvancing[w.ID] {
			d.releaseMerge(w)
		}
	}
}

// onStageReplyLocked inspects a completed turn's final reply on pane p and
// returns any post-unlock stage transition work: opening the designer sign-off
// form, advancing automatically to the next stage, or ending the chain.
// status is the turn's ReportStatus already recorded on Activity, when set,
// so stage DONE detection agrees with Activity.ReportStatus.
// Callers hold d.mu.
func (d *Daemon) onStageReplyLocked(p model.Pane, reply string, status model.ReportStatus, now time.Time) func() {
	w, lost := d.activeStage(p)
	if w == nil || lost {
		return nil
	}
	parsedStatus, line, _ := parseReport(reply)
	if status == "" {
		status = parsedStatus
	}
	if status != model.ReportDone {
		return nil
	}

	fromIdx := w.Lane.StageIndex
	curAgent := w.Lane.Stages[fromIdx].Agent
	targetIdx := fromIdx + 1
	isFix := false
	if curAgent == "reviewer" && fleet.ParseReviewVerdict(reply) == "FIX" {
		if authorIdx := fleet.StageAuthorIndex(w.Lane, fromIdx-1); authorIdx >= 0 {
			targetIdx = authorIdx
			isFix = true
		}
	}
	held := w.Lane.StageHold() != ""
	stages := slices.Clone(w.Lane.Stages)
	stages[fromIdx].Hold = ""
	w.Lane.Stages = stages
	if !isFix && targetIdx >= len(w.Lane.Stages) {
		stages[fromIdx].FinishedAt = now
		w.Lane.StageIndex = len(stages)
		d.changed()
		return nil
	}

	nextAgent := w.Lane.Stages[targetIdx].Agent
	wsID, paneID := w.ID, p.ID
	workDir := cmp.Or(w.Path, d.st.LivePath(*w))
	ticket := d.st.Ticket(*w)
	summary := logs.Redact(cmp.Or(reportText(reply), line))
	reply = logs.Redact(reply)

	if d.stageAdvancing == nil {
		d.stageAdvancing = map[string]bool{}
	}
	d.stageAdvancing[wsID] = true

	if !isFix && fleet.NeedsSignOff(curAgent, nextAgent) {
		return func() {
			report, file := d.keepReport(paneID, reply, held)
			spec := fleet.ExtractDesignSpec(report, workDir, ticket)
			images, more := fleet.ExtractDesignImages(report, workDir)
			d.mu.Lock()
			defer d.mu.Unlock()
			delete(d.stageAdvancing, wsID)
			w := d.workspace(wsID)
			if w == nil || d.panes[paneID] == nil || w.Lane.StageIndex != fromIdx || w.Lane.SignOff != nil {
				return
			}
			so := &model.StageSignOff{
				NextAgent:  nextAgent,
				Spec:       spec,
				Summary:    boundIn(summary, maxStageReport, file),
				Report:     boundIn(report, maxStageReport, file),
				Images:     images,
				MoreImages: more,
				OpenedAt:   now,
			}
			w.Lane.SignOff = so
			if err := d.openStageSignOffLocked(w, paneID, ticket, so); err != nil {
				log.Printf("fleet: tab %s: open sign-off form: %v", wsID, err)
				w.Lane.SignOff = nil
				return
			}
			d.changed()
		}
	}

	w.Lane.PendingAdvance = &model.StageAdvance{
		FromIndex:   fromIdx,
		TargetIndex: targetIdx,
		Report:      bound(reply, maxStageReport), // the state's short copy: advanceStage reads the file
		Fix:         isFix,
	}
	d.queuesChanged() // why: the file keeps phone messages from here on
	d.changed()
	return func() {
		d.worktreeJobs.Go(func() {
			report, _ := d.keepReport(paneID, reply, held)
			if err := d.advanceStage(d.stageCtx(), wsID, paneID, fromIdx, targetIdx, "", report, false, isFix); err != nil {
				log.Printf("fleet: tab %s: stage hand-off to %s: %v", wsID, nextAgent, err)
			}
		})
	}
}

// holdStage keeps a reviewer stage that ended its turn with DONE and reply
// where it is when that says neither SHIP nor FIX, or asks for a fix no
// earlier stage can make: neither counts as a pass. It keeps any stage when
// pitwall cannot tell that the DONE is the stage's own. held is why, "" when the
// stage may go on. tell, for after d.mu, keeps the report and tells the
// worker's parent, once per hold. A held stage that says BLOCKED has its own
// reason as the hold from then on. Callers hold d.mu.
func (d *Daemon) holdStage(p model.Pane, reply string, status model.ReportStatus) (held string, tell func()) {
	w, lost := d.activeStage(p)
	if w == nil || !lost && w.Lane.CurrentStage() != "reviewer" {
		return "", nil
	}
	if status == "" { // as onStageReplyLocked
		status, _, _ = parseReport(reply)
	}
	idx, was := w.Lane.StageIndex, w.Lane.StageHold()
	setHold := func(hold string) {
		stages := slices.Clone(w.Lane.Stages)
		stages[idx].Hold = hold
		w.Lane.Stages = stages
		d.changed()
	}
	if status == model.ReportBlocked && was != "" && !lost {
		_, why, _ := parseReport(reply)
		setHold(model.HoldBlocked + logs.Redact(cmp.Or(why, "it gave no reason")))
	}
	if status != model.ReportDone {
		return "", nil
	}
	hold, ask := "", ""
	switch verdict := fleet.ParseReviewVerdict(reply); {
	case lost:
		hold = model.HoldNoPane
		held = "The pane that pitwall started for this stage is gone or not known, so this DONE does not count."
		ask = askNoPane
	case verdict == "":
		hold = model.HoldNoVerdict
		held = "The review has no readable verdict, so it does not count as SHIP."
		ask = `Ask for one with pitwall send: a line "Verdict: SHIP" or "Verdict: FIX" alone, then DONE.`
	case verdict == "FIX":
		if fleet.StageAuthorIndex(w.Lane, idx-1) < 0 && idx+1 < len(w.Lane.Stages) {
			hold = model.HoldNoAuthor
			held = "The review asks for a fix, and no earlier stage can make it."
			ask = "Have it fixed in another tab, then ask this one to review again with pitwall send."
		}
	}
	if hold == "" {
		return "", nil
	}
	setHold(hold)
	to := "" // a chat parent gets the report card
	if parent := d.workspace(w.Parent); was != hold && parent != nil && !w.RemoteParent {
		to = d.agentPane(*parent)
	}
	text := fmt.Sprintf("pitwall: worker %s stopped at its %s. %s Read it with pitwall read @%s", d.workerName(*w, p.ID), w.Lane.CurrentStage(), held, p.ID)
	reply = logs.Redact(reply)
	return held, func() {
		_, file := d.keepReport(p.ID, reply, was != "")
		if to == "" {
			return
		}
		if file != "" {
			text += " or in " + file
		}
		d.sendNotes([]note{{pane: to, text: text + ". " + ask, kind: model.FleetEscalation}})
	}
}

// openStageSignOffLocked opens the daemon-owned sign-off form over w's tab.
// Callers hold d.mu.
func (d *Daemon) openStageSignOffLocked(w *model.Workspace, paneID, ticket string, so *model.StageSignOff) error {
	spec := fleet.BuildSignOffFormSpecWithError(ticket, so.Summary, so.Spec, so.Images, so.Error)
	wsID := w.ID
	fromIdx := w.Lane.StageIndex
	copySO := *so
	copySO.Images = slices.Clone(so.Images)
	return d.openDaemonFormLocked(stageSignOffFormID(wsID), paneID, spec, func(ctx context.Context, m proto.FormAnswer) error {
		return d.handleSignOffAnswer(ctx, wsID, paneID, fromIdx, copySO, m)
	})
}

// restoreStageSignOffs reopens any sign-off forms that were open when the
// daemon last saved state. Dismissed sign-offs stay pending for Reply.
// Callers hold d.mu.
func (d *Daemon) restoreStageSignOffs() {
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		if w.Lane.SignOff == nil || w.Lane.PendingAdvance != nil || w.Lane.StageIndex < 0 || w.Lane.StageIndex >= len(w.Lane.Stages) {
			continue
		}
		if slices.ContainsFunc(d.st.Forms, func(f model.Form) bool { return f.ID == stageSignOffFormID(w.ID) }) {
			continue
		}
		paneID := d.startedPane(*w).ID
		if paneID == "" {
			notes := d.holdNoPane(w)
			d.worktreeJobs.Go(func() { d.sendNotes(notes) })
			continue
		}
		if w.Lane.SignOff.Dismissed {
			continue
		}
		if err := d.openStageSignOffLocked(w, paneID, d.st.Ticket(*w), w.Lane.SignOff); err != nil {
			log.Printf("fleet: tab %s: restore sign-off form: %v", w.ID, err)
		}
	}
}

// resumeStageAdvances restarts any stage hand-off that was in flight when the
// daemon last saved state. Callers hold d.mu.
func (d *Daemon) resumeStageAdvances() {
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		pa := w.Lane.PendingAdvance
		if pa == nil {
			continue
		}
		if w.Lane.StageIndex != pa.FromIndex || pa.TargetIndex < 0 || pa.TargetIndex >= len(w.Lane.Stages) || pa.TargetIndex == pa.FromIndex {
			w.Lane.PendingAdvance = nil
			continue
		}
		paneID := d.startedPane(*w).ID
		if d.panes[paneID] == nil {
			w.Lane.PendingAdvance = nil
			notes := d.holdNoPane(w)
			d.worktreeJobs.Go(func() { d.sendNotes(notes) })
			continue
		}
		if d.stageAdvancing == nil {
			d.stageAdvancing = map[string]bool{}
		}
		if d.stageAdvancing[w.ID] {
			continue
		}
		d.stageAdvancing[w.ID] = true
		wsID := w.ID
		adv := *pa
		nextAgent := w.Lane.Stages[adv.TargetIndex].Agent
		d.worktreeJobs.Go(func() {
			if err := d.advanceStage(d.stageCtx(), wsID, paneID, adv.FromIndex, adv.TargetIndex, adv.Spec, adv.Report, adv.SignedOff, adv.Fix); err != nil {
				log.Printf("fleet: tab %s: resume stage hand-off to %s: %v", wsID, nextAgent, err)
			}
		})
	}
}

// reopenStageSignOff reopens a dismissed pending sign-off form for wsID when
// the user clicks Reply on its tab.
func (d *Daemon) reopenStageSignOff(wsID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reopenStageSignOffLocked(wsID)
}

// answerSignOff gives a web client's answer to the design it saw, through the
// form the window shows.
func (d *Daemon) answerSignOff(ctx context.Context, m web.FleetSignOff) error {
	button := "send-back"
	if m.Build {
		button = "build"
	}
	answers, _ := json.Marshal(map[string]string{"button": button, "note": m.Note})
	a := proto.FormAnswer{ID: stageSignOffFormID(m.Tab), Answers: string(answers)}
	var cb func(context.Context, proto.FormAnswer) error
	var err error
	d.mu.Lock()
	w := d.workspace(m.Tab)
	switch {
	case w == nil || w.Lane.SignOff == nil || w.Lane.PendingAdvance != nil || d.stageAdvancing[m.Tab] || d.signOffTaken[m.Tab]:
		err = errors.New("no design waits for a sign-off in this tab: it was answered, or there was none")
	case !w.Lane.SignOff.OpenedAt.Equal(m.OpenedAt):
		err = errors.New("the design changed after the one this answers: look at the new one")
	default:
		// why: the user may have closed the form in the window.
		if err = d.reopenStageSignOffLocked(m.Tab); err == nil {
			cb, err = d.takeFormLocked(a)
		}
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if cb == nil { // a pitwall form command took the sign-off's id
		return errors.New("this sign-off's form is not pitwall's own: answer it in the window")
	}
	return cb(ctx, a)
}

// reopenStageSignOffLocked is reopenStageSignOff for callers that hold d.mu.
func (d *Daemon) reopenStageSignOffLocked(wsID string) error {
	w := d.workspace(wsID)
	if w == nil || w.Lane.SignOff == nil {
		return nil
	}
	if w.Lane.PendingAdvance != nil || d.stageAdvancing[wsID] || d.signOffTaken[wsID] {
		return nil
	}
	if slices.ContainsFunc(d.st.Forms, func(f model.Form) bool { return f.ID == stageSignOffFormID(wsID) }) {
		return nil
	}
	paneID := d.stagePaneLocked(*w)
	if paneID == "" {
		return fmt.Errorf("tab %s has no pane for sign-off", wsID)
	}
	so := *w.Lane.SignOff
	so.Dismissed = false
	w.Lane.SignOff = &so
	if err := d.openStageSignOffLocked(w, paneID, d.st.Ticket(*w), w.Lane.SignOff); err != nil {
		return err
	}
	d.changed()
	return nil
}

// handleSignOffAnswer carries out answer m to wsID's design. Each way out of an
// answer that is no cancel ends its signOffTaken, under the same lock as what it
// changes in the state.
func (d *Daemon) handleSignOffAnswer(ctx context.Context, wsID, paneID string, fromIdx int, signOff model.StageSignOff, m proto.FormAnswer) error {
	if m.Closed || m.Cancel {
		// Close the form (already removed by answerForm) but keep SignOff
		// pending so the tab's Reply button can reopen it.
		d.mu.Lock()
		if w := d.workspace(wsID); w != nil && w.Lane.SignOff != nil {
			so := *w.Lane.SignOff
			so.Dismissed = true
			w.Lane.SignOff = &so
			d.changed()
		}
		d.mu.Unlock()
		return nil
	}
	var ans struct {
		Button string `json:"button"`
		Note   string `json:"note"`
	}
	if err := json.Unmarshal([]byte(m.Answers), &ans); err != nil {
		d.reopenSignOffWithError(wsID, paneID, fromIdx, fmt.Sprintf("invalid sign-off answer: %v", err))
		return fmt.Errorf("invalid sign-off answer: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(ans.Button)) {
	case "send-back", "send back":
		note := cmp.Or(strings.TrimSpace(ans.Note), defaultSendBack)
		if _, err := d.enqueueFleetSend(proto.Send{Pane: paneID, Text: note}, "", false, 0, nil, false, model.FleetYou, model.FleetSend, ""); err != nil {
			d.reopenSignOffWithError(wsID, paneID, fromIdx, err.Error())
			return err
		}
		d.mu.Lock()
		delete(d.signOffTaken, wsID)
		if w := d.workspace(wsID); w != nil {
			w.Lane.SignOff = nil
			if w.Lane.StageIndex >= 0 && w.Lane.StageIndex < len(w.Lane.Stages) {
				stages := slices.Clone(w.Lane.Stages)
				stages[w.Lane.StageIndex].FinishedAt = time.Time{}
				w.Lane.Stages = stages
			}
			d.changed()
		}
		d.mu.Unlock()
		return nil
	case "build", "build it":
		d.mu.Lock()
		delete(d.signOffTaken, wsID)
		if d.stageAdvancing[wsID] {
			d.mu.Unlock()
			return fmt.Errorf("stage hand-off is already in progress for tab %s", wsID)
		}
		w := d.workspace(wsID)
		if w == nil || w.Lane.StageIndex != fromIdx || fromIdx+1 >= len(w.Lane.Stages) {
			d.mu.Unlock()
			return fmt.Errorf("tab %s is no longer on stage %d", wsID, fromIdx)
		}
		if d.stageAdvancing == nil {
			d.stageAdvancing = map[string]bool{}
		}
		d.stageAdvancing[wsID] = true
		if w.Lane.SignOff != nil {
			so := *w.Lane.SignOff
			so.Error = ""
			so.Dismissed = false
			w.Lane.SignOff = &so
		}
		w.Lane.PendingAdvance = &model.StageAdvance{
			FromIndex:   fromIdx,
			TargetIndex: fromIdx + 1,
			Spec:        signOff.Spec,
			Report:      signOff.Report,
			SignedOff:   true,
			Note:        strings.TrimSpace(remote.Clean(ans.Note)),
		}
		d.queuesChanged() // why: as in onStageReplyLocked
		d.changed()
		d.mu.Unlock()
		d.worktreeJobs.Go(func() {
			if err := d.advanceStage(d.stageCtx(), wsID, paneID, fromIdx, fromIdx+1, signOff.Spec, signOff.Report, true, false); err != nil {
				log.Printf("fleet: tab %s: stage hand-off to %s: %v", wsID, signOff.NextAgent, err)
			}
		})
		return nil
	default:
		err := fmt.Errorf("unknown sign-off button %q", ans.Button)
		d.reopenSignOffWithError(wsID, paneID, fromIdx, err.Error())
		return err
	}
}

func (d *Daemon) reopenSignOffWithError(wsID, paneID string, fromIdx int, errMsg string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.signOffTaken, wsID)
	w := d.workspace(wsID)
	if w == nil || w.Lane.SignOff == nil || w.Lane.StageIndex != fromIdx || d.panes[paneID] == nil {
		return
	}
	so := *w.Lane.SignOff
	so.Error = errMsg
	so.Dismissed = false
	w.Lane.SignOff = &so
	d.st.Notice = fmt.Sprintf("Sign-off failed: %s", errMsg)
	if !slices.ContainsFunc(d.st.Forms, func(f model.Form) bool { return f.ID == stageSignOffFormID(wsID) }) {
		if err := d.openStageSignOffLocked(w, paneID, d.st.Ticket(*w), w.Lane.SignOff); err != nil {
			log.Printf("fleet: tab %s: reopen sign-off form: %v", wsID, err)
		}
	}
	d.changed()
}

// advanceStage casts the target agent in wsID's stage chain, replaces oldPane
// in the same worktree and branch, carries forward the spec path and previous
// stage report, and records the stage transition on the lane.
func (d *Daemon) advanceStage(ctx context.Context, wsID, oldPane string, fromIdx, targetIdx int, specPath, lastReport string, signedOff, isFix bool) error {
	defer func() {
		d.mu.Lock()
		delete(d.stageAdvancing, wsID)
		d.mu.Unlock()
	}()

	var fromAgent, nextAgent, parentID string
	fail := func(err error) error {
		var notes []note
		d.mu.Lock()
		targetLabel := cmp.Or(nextAgent, "next stage")
		d.st.Notice = fmt.Sprintf("Stage hand-off to %s failed: %v", targetLabel, err)
		if cur := d.workspace(wsID); cur != nil {
			cur.Lane.PendingAdvance = nil
			if signedOff && cur.Lane.SignOff != nil && cur.Lane.StageIndex == fromIdx && d.panes[oldPane] != nil {
				so := *cur.Lane.SignOff
				so.Error = err.Error()
				so.Dismissed = false
				cur.Lane.SignOff = &so
				if !slices.ContainsFunc(d.st.Forms, func(f model.Form) bool { return f.ID == stageSignOffFormID(wsID) }) {
					if reopenErr := d.openStageSignOffLocked(cur, oldPane, d.st.Ticket(*cur), cur.Lane.SignOff); reopenErr != nil {
						log.Printf("fleet: tab %s: reopen sign-off form: %v", wsID, reopenErr)
					}
				}
			}
			if !signedOff && parentID != "" {
				if p := d.workspace(parentID); p != nil {
					if to := d.agentPane(*p); to != "" {
						notes = append(notes, note{
							pane: to,
							text: fmt.Sprintf("pitwall: worker %s: stage hand-off from %s to %s failed: %v", d.workerName(*cur, oldPane), cmp.Or(fromAgent, "current stage"), targetLabel, err),
							kind: model.FleetEscalation,
						})
					}
				}
			}
		}
		d.changed()
		d.mu.Unlock()
		d.sendNotes(notes)
		return err
	}

	var s config.Settings
	if d.o.Fleet != nil {
		s = d.o.Fleet()
	}
	if d.o.Limits != nil {
		d.refreshFleetLimits(ctx, s)
	}

	d.mu.Lock()
	w := d.workspace(wsID)
	old := d.panes[oldPane]
	if w != nil {
		parentID = w.Parent
		if fromIdx >= 0 && fromIdx < len(w.Lane.Stages) {
			fromAgent = w.Lane.Stages[fromIdx].Agent
		}
		if targetIdx >= 0 && targetIdx < len(w.Lane.Stages) {
			nextAgent = w.Lane.Stages[targetIdx].Agent
		}
	}
	if w == nil || old == nil {
		d.mu.Unlock()
		return fail(fmt.Errorf("tab %s or pane %s closed", wsID, oldPane))
	}
	if w.Lane.StageIndex != fromIdx || targetIdx < 0 || targetIdx >= len(w.Lane.Stages) || targetIdx == fromIdx {
		d.mu.Unlock()
		return fail(fmt.Errorf("tab %s is no longer on stage %d", wsID, fromIdx))
	}
	var guarded, secrets bool
	var was model.Pane
	if i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == oldPane }); i >= 0 {
		was = d.st.Panes[i]
		guarded = slices.ContainsFunc(d.st.Panes[i].Env, guard.EnvOn)
		secrets = slices.ContainsFunc(d.st.Panes[i].Env, guard.SecretsOn)
	}
	lane, tab := w.Lane, *w
	workDir := cmp.Or(w.Path, d.st.LivePath(*w))
	repoRoot := cmp.Or(w.WorktreeRoot, w.RepoRoot)
	profEnv := d.profileEnv(w)
	owner, task, hasTask := d.st.FleetTaskOf(w.ID)
	owner = cmp.Or(owner, w.Parent)
	sessionID := w.SessionID
	branch := w.Branch
	ticket := d.st.Ticket(*w)
	prNum := d.st.PRs[w.ID].Number
	taskID := ""
	if hasTask {
		taskID = task.ID
	}
	existingSpec := lane.SpecPath()
	cycle := fleet.CycleCastFromState(d.st, owner, sessionID)
	limits := slices.Clone(d.routing.limits)
	cooldowns := cloneCooldowns(d.routing.cooldowns)
	stSnap := d.snapshot()
	key := prKey(workDir, w.Branch)
	mailRoom := 0 // what the waiting messages need of a Windows command line
	if argvLimit > 0 {
		block, _, _ := d.withMail(oldPane, fromAgent, []string{""})
		mailRoom = min(windowsArgv(block), argvLimit/4)
	}
	d.mu.Unlock()

	if len(limits) == 0 && d.o.Limits != nil {
		limits = d.o.Limits()
	}

	agents, loadErrs := fleet.LoadRoster(s, repoRoot)
	for _, err := range loadErrs {
		log.Printf("fleet: roster load: %v", err)
	}
	nextAg, ok := fleet.FindAgent(agents, nextAgent)
	if !ok {
		return fail(fmt.Errorf("unknown agent %q (see pitwall agents ls)", nextAgent))
	}

	var author string
	if nextAg.OtherFamily {
		author = fleet.StageAuthorModel(lane, s, targetIdx)
		if author == "" {
			author = fleet.AuthorModelFromState(stSnap, s, owner, taskID, ticket, branch, prNum)
		}
	}
	preset, args, modelID, reason, err := d.castNamedAgent(s, nextAg, cycle, limits, cooldowns, author, profEnv, nil)
	if err != nil {
		return fail(err)
	}
	contract, err := s.Fleet.ReadContract()
	if err != nil {
		return fail(err)
	}
	d.mu.Lock()
	origTask := d.originalTask(tab, was, contract)
	d.mu.Unlock()
	var stat string
	if d.o.DiffStat != nil {
		sctx, cancel := context.WithTimeout(ctx, stageStatWait)
		stat, _ = d.o.DiffStat(sctx, workDir)
		cancel()
		stat = bound(fixText(stat), maxFixStat)
	}
	effectiveSpec := cmp.Or(specPath, existingSpec)
	saved, reportFile := d.savedReport(oldPane)
	short, _, _ := strings.Cut(lastReport, "\n[pitwall cut the last ")
	switch {
	case saved == "":
		reportFile = ""
	case strings.Contains(saved, strings.TrimSpace(short)):
		lastReport = saved
	default: // why: pitwall stopped before it saved this turn's report, and now resumes the hand-off
		lastReport, reportFile = d.keepReport(oldPane, lastReport, true)
	}

	laneName := lane.Name
	if slices.Contains(config.LaneNames, nextAg.Lane) {
		laneName = nextAg.Lane
	}
	brief := func(limit int) string {
		report := boundIn(lastReport, limit, reportFile)
		task := origTask
		if limit < maxFixTask { // originalTask already cut it to the whole size
			task = bound(task, limit)
		}
		if isFix {
			return fleet.StageFixBrief(fromAgent, nextAgent, task, effectiveSpec, report, stat)
		}
		text := fleet.StageHandoffBrief(fromAgent, nextAgent, task, effectiveSpec, report, stat, signedOff)
		if lane.PendingAdvance != nil && lane.PendingAdvance.Note != "" {
			text += "\n\nThe user's comment with the sign-off:\n" + lane.PendingAdvance.Note
		}
		return text
	}
	pa := &preparedAgent{
		agent:        nextAg,
		roster:       agents,
		settings:     s,
		preset:       preset,
		model:        modelID,
		args:         args,
		cli:          agent.Identify("", preset.Agent),
		lane:         laneName,
		contract:     contract,
		reason:       reason,
		hasNextStage: targetIdx >= 0 && targetIdx+1 < len(lane.Stages),
	}
	text := brief(maxStagePrompt)
	nw := proto.NewWorkspace{
		LaneBrief: text,
		Guard:     guarded || s.GuardWorkers && parentID != "",
		Env:       profEnv,
		Local:     lane.Local,
	}
	if secrets || s.GuardSecrets && parentID != "" {
		nw.Env = guard.WithSecrets(nw.Env)
	}
	if err := d.finalizeNamedAgent(pa, workDir, &nw); err != nil {
		return fail(err)
	}
	if over := windowsArgv(nw.Cmd) - argvLimit; argvLimit > 0 && over+mailRoom > 0 {
		fit := func(units int) string {
			for limit := maxStagePrompt; limit > 0; limit /= 2 {
				if s := brief(limit); windowsArgv([]string{s}) <= units {
					return s
				}
			}
			return ""
		}
		units := windowsArgv([]string{text}) - over
		shorter := cmp.Or(fit(units-mailRoom), fit(units))
		if shorter == "" {
			return fail(fmt.Errorf("the prompt is too long for a Windows command line by %d characters, even with the report cut: shorten the fleet contract or the role's brief and skills", over))
		}
		last := len(nw.Cmd) - 1
		nw.Cmd[last] = strings.Replace(nw.Cmd[last], text, shorter, 1)
	}

	d.mu.Lock()
	w = d.workspace(wsID)
	if w == nil || d.panes[oldPane] != old || w.Lane.StageIndex != fromIdx {
		d.mu.Unlock()
		return fail(fmt.Errorf("the worker's tab or stage changed before hand-off"))
	}
	ti := paneTab(w, oldPane)
	if ti < 0 {
		d.mu.Unlock()
		return fail(fmt.Errorf("pane %s is in no tab", oldPane))
	}
	id := newID()
	cmd, in, out := d.withMail(oldPane, fromAgent, nw.Cmd)
	if err := d.start(id, cmd, w.Path, w.Ports, nw.Env); err != nil {
		d.mu.Unlock()
		return fail(err)
	}
	p := paneRecord(id, w.ID, w.Path, cmd, nw.Env)
	d.st.Panes = append(d.st.Panes, p)

	handoffNote := fmt.Sprintf("Hand-off: %s → %s (%s)", fromAgent, nextAg.Name, preset.Name)
	if isFix {
		handoffNote = fmt.Sprintf("Review FIX hand-back: %s → %s (%s)", fromAgent, nextAg.Name, preset.Name)
	}
	if effectiveSpec != "" {
		handoffNote += " with " + effectiveSpec
	}
	fm := d.newFleetMessage(model.FleetActor{Kind: model.FleetPitwall}, id, model.FleetSend, handoffNote)
	d.fleetJournal.add(fm, model.FleetDelivered)

	prevModel := d.settingsOf(oldPane).model
	if i := slices.IndexFunc(d.st.Panes, func(sp model.Pane) bool { return sp.ID == oldPane }); i >= 0 {
		prevModel = cmp.Or(prevModel, d.st.Panes[i].Model)
		// A later fix round quotes the first agent's task.
		if out := d.fleetOutcome(*w); out.Task == "" {
			if out.Task = origTask; out.Task != "" {
				d.storeFleetOutcome(w, out)
			}
		}
	}
	l := w.Lane
	w.Tabs[ti].Layout = d.o.Split(w.Tabs[ti].Layout, oldPane, id, layout.Horizontal)
	d.keepStageReply(wsID, oldPane, lastReport)
	closing, done := d.replacePane(oldPane, id, in, out)
	if w = d.workspace(wsID); w != nil {
		now := time.Now()
		stages := slices.Clone(l.Stages)
		if targetIdx > fromIdx {
			stages[fromIdx].Pane = cmp.Or(stages[fromIdx].Pane, oldPane)
			if stages[fromIdx].FinishedAt.IsZero() {
				stages[fromIdx].FinishedAt = now
			}
			if signedOff {
				stages[fromIdx].SignedOff = now
			}
			if specPath != "" { // why: a held sign-off left its spec, and this one is newer
				stages[fromIdx].Spec = specPath
			}
		} else {
			stages[targetIdx].FinishedAt = time.Time{}
			for i := targetIdx + 1; i < len(stages); i++ {
				stages[i] = model.StageStep{Agent: stages[i].Agent}
			}
		}
		stages[fromIdx].Hold, stages[targetIdx].Hold = "", ""
		stages[targetIdx].Pane = id
		stages[targetIdx].Model = cmp.Or(pa.model, p.Model)
		stages[targetIdx].Driver = preset.Name
		stages[targetIdx].StartedAt = now

		tb := s.Fleet.Timebox(pa.lane)
		if tb == 0 {
			tb = l.Timebox
		}
		w.Lane = model.Lane{
			Name:           pa.lane,
			Agent:          nextAg.Name,
			Skills:         pa.skills,
			SkillWarnings:  pa.warnings,
			Driver:         preset.Name,
			Model:          cmp.Or(p.Model, pa.model),
			Effort:         cmp.Or(p.Effort, nextAg.Effort),
			PrevDriver:     l.Driver,
			PrevModel:      cmp.Or(prevModel, l.Model),
			RouteReason:    pa.reason,
			Outcome:        l.Outcome,
			Start:          now,
			OrigStart:      cmp.Or(l.OrigStart, l.Start),
			AttemptStart:   now,
			Timebox:        tb,
			Nudge:          l.Nudge,
			Stages:         stages,
			StageIndex:     targetIdx,
			SignOff:        nil,
			PendingAdvance: nil,
			Local:          l.Local,
			CISent:         l.CISent,
			CISentAt:       l.CISentAt,
		}
		// Record a fresh attempt without incrementing CI respawn count.
		d.fleetAttempt(w, nil, now)
	}
	delete(d.prs.sent, key)
	delete(d.prs.red, key)
	d.changed()
	d.mu.Unlock()
	done()
	closeAll(closing)
	log.Printf("fleet: tab %s: stage %s -> %s (%s) in place of pane %s", wsID, fromAgent, nextAg.Name, preset.Name, oldPane)
	return nil
}
