package daemon

import (
	"cmp"
	"context"
	"errors"
	"log"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// prTick is how often prLoop looks for a branch whose PR is due; tests
// call pollPRs instead.
const prTick = 10 * time.Second

// prTimeout bounds one gh call.
const prTimeout = 30 * time.Second

// prPoll is what the PR poller remembers, guarded by Daemon.mu: gh's last
// answer per branch (prKey), the heads whose failed checks went to its
// agent, and a rate limit pause for all of them.
type prPoll struct {
	seen    map[string]*prSeen
	reviews map[string][]string // branch: review IDs already sent
	busy    map[string]bool     // branch: a send fetch is running
	sent    map[string][]string
	red     map[string]prRed // branch: last PR and pane that got CI failures
	pause   time.Time
	wake    chan struct{} // a poke: run pollPRs now
	// groups are fleet stack group PRs by groupKey, polled by groupPRLoop
	// with its own rate limit pause.
	groups     map[string]*prSeen
	groupPause time.Time                // GraphQL's rate limit, met by a group's read or by Merge when green
	common     map[string]commonDirSeen // repo toplevel: git common dir lookup
	gates      map[string]*mergeGate    // tab: its Merge when green
	merging    int                      // merges it started that still run
}

// prRed remembers the pull request and pane that received failed checks,
// so pitwall sends one green note when every check on it passes.
type prRed struct {
	pr   int
	pane string
}

// prSeen is gh's last answer for one branch.
type prSeen struct {
	at  time.Time // zero: due now
	pr  *model.PR // the last PR gh reported, kept through errors
	ref string    // the head branch or PR ref of the last successful lookup
	// updated is GitHub's updated_at for pr, "" when the reader has none.
	updated string
	err     error
	fails   int // errors in a row, for forge.Next
}

// prKey names a branch checked out at dir; tabs in one folder share it.
func prKey(dir, branch string) string { return dir + "\x00" + branch }

// prLoop keeps State.PRs current while the daemon runs, when o.PR or
// o.PRs is set.
func (d *Daemon) prLoop(ctx context.Context) {
	if d.o.PR == nil && d.o.PRs == nil {
		return
	}
	t := time.NewTicker(cmp.Or(d.o.PRTick, prTick))
	defer t.Stop()
	for {
		d.pollPRs(ctx, time.Now())
		d.mergeGreens(ctx, time.Now())
		d.mu.Lock()
		d.syncStackPulls()
		d.mu.Unlock()
		d.checkFleet(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-d.prs.wake:
		}
	}
}

// pokePR makes the PR of tab id's branch due now, for a gh command that
// ended in one of its panes, such as a merge. Callers hold d.mu.
func (d *Daemon) pokePR(id string) {
	w := d.workspace(id)
	if w == nil || w.Branch == "" || d.o.PR == nil && d.o.PRs == nil {
		return
	}
	if s := d.prs.seen[prKey(d.st.LivePath(*w), w.Branch)]; s != nil {
		s.at = time.Time{}
	}
	if g := d.prs.gates[id]; g != nil {
		g.asked = 0 // gh may have changed what the poll does not show, such as a thread
	}
	if d.o.PRInvalidate != nil {
		d.o.PRInvalidate(d.st.LivePath(*w))
	}
	select {
	case d.prs.wake <- struct{}{}:
	default:
	}
}

// hidden reports whether no GUI window has focus. Callers hold d.mu.
func (d *Daemon) hidden() bool {
	for c := range d.clients {
		if c.focus != "" {
			return false
		}
	}
	return true
}

// pollPRs batches due branches by GitHub remote when o.PRs is set. The
// individual PR reader remains the test and embedding seam. It reads branches
// whose answer forge.Next says is due at now, then sets State.PRs. A tab
// whose PR it sees go from open to merged is archived, as the delete dialog
// does with its branch box ticked, when [git] archive_on_merge is on and
// the tab is a worktree pitwall made. It settles in the sidebar's inbox
// when [sidebar] settle_on_merge is on and it is not pinned. With [git]
// auto_send_failures on, a branch's failed checks go to its tab's agent,
// followed by a short note when checks turn green or the pull request
// merges or closes; see sendAgent.
// send_review_on_request sends reviews through the same path. In
// fleet mode, a lane worker past those sends is escalated; see escalate.
func (d *Daemon) pollPRs(ctx context.Context, now time.Time) {
	type job struct{ key, dir string }
	var jobs []job
	keys := map[string]string{} // tab: its branch's key
	live := map[string]bool{}   // keys some tab has
	d.mu.Lock()
	hidden := d.hidden()
	withFleet := len(d.st.Fleet) > 0
	for _, w := range d.st.Workspaces {
		if w.Branch == "" {
			continue
		}
		dir := d.st.LivePath(w)
		k := prKey(dir, w.Branch)
		keys[w.ID] = k
		if live[k] {
			continue
		}
		live[k] = true
		s := d.prs.seen[k]
		interval := time.Duration(0)
		if s != nil {
			interval = forge.Next(s.pr, s.err, s.fails, hidden)
		}
		if d.o.PRWait != nil {
			if d.o.PRWait(now, 0) > 0 {
				continue
			}
			interval = d.o.PRWait(now, interval)
		}
		if s != nil && now.Before(s.at.Add(interval)) || now.Before(d.prs.pause) {
			continue
		}
		jobs = append(jobs, job{k, dir})
		if s == nil {
			d.prs.seen[k] = &prSeen{at: now} // not due again before it answers
		}
	}
	for k := range d.prs.seen {
		if !live[k] {
			delete(d.prs.seen, k) // no tab is on that branch now
			delete(d.prs.sent, k)
			delete(d.prs.reviews, k)
			delete(d.prs.red, k)
		}
	}
	d.mu.Unlock()

	answers := map[string]forge.Result{}
	if d.o.PRs != nil && len(jobs) > 0 {
		dirs := make([]string, 0, len(jobs))
		for _, j := range jobs {
			dirs = append(dirs, j.dir)
		}
		// Each REST request has its own timeout; a repo can need many pages.
		batch := d.o.PRs(ctx, dirs)
		if ctx.Err() != nil {
			return
		}
		for _, j := range jobs {
			answers[j.key] = batch[j.dir]
		}
	} else {
		for _, j := range jobs {
			cctx, cancel := context.WithTimeout(ctx, prTimeout)
			pr, err := d.o.PR(cctx, j.dir)
			var ref string
			if err == nil && withFleet {
				ref, _ = d.o.Branch(cctx, j.dir)
			}
			cancel()
			if ctx.Err() != nil {
				return
			}
			answers[j.key] = forge.Result{PR: pr, Err: err, Ref: ref}
			if errors.Is(err, forge.ErrRateLimited) {
				break
			}
		}
	}

	ciOn := len(answers) > 0 && d.o.AutoSendFailures != nil && d.o.AutoSendFailures()
	failures := ciOn && d.o.Head != nil && d.o.Failures != nil
	var fleet config.Settings
	fleetOn := false
	reviews := len(answers) > 0 && d.o.SendReviewOnRequest != nil && d.o.Reviews != nil && d.o.SendReviewOnRequest()
	if failures {
		fleet, fleetOn = d.fleetOn()
	}
	settle := len(answers) > 0 && d.o.Settle != nil && d.o.Settle().SettleOnMerge
	d.mu.Lock()
	logged := map[string]bool{}
	for k, a := range answers {
		s := d.prs.seen[k]
		if s == nil {
			continue // its tabs went while gh ran
		}
		previous := s.err
		s.at, s.err = now, a.Err
		switch {
		case a.Err == nil:
			s.pr, s.fails, s.ref, s.updated = a.PR, 0, a.Ref, a.Updated
		case errors.Is(a.Err, forge.ErrNoGH):
			s.pr, s.fails, s.ref = nil, 0, ""
		case errors.Is(a.Err, forge.ErrRateLimited):
			if d.o.PRWait == nil {
				d.prs.pause = now.Add(forge.RateLimitPause)
				log.Printf("pull requests: %q; pausing", a.Err)
			}
		default:
			s.fails++
			if previous == nil || previous.Error() != a.Err.Error() {
				msg := a.Err.Error()
				if !strings.HasPrefix(msg, "gh api: HTTP ") {
					dir, branch, _ := strings.Cut(k, "\x00")
					msg += " (" + dir + ", " + branch + ")"
				}
				if !logged[msg] {
					log.Printf("pull requests: %q", logs.Redact(msg))
					logged[msg] = true
				}
			}
		}
	}
	changed := false
	var archive []string
	var notes []prNote
	polled := map[string]bool{}
	for _, w := range d.st.Workspaces {
		old, had := d.st.PRs[w.ID]
		k := keys[w.ID]
		var pr *model.PR
		s := d.prs.seen[k]
		if s != nil {
			pr = s.pr
			polled[w.ID] = s.err == nil || d.automations.polled[w.ID]
		}
		switch {
		case pr == nil && had:
			delete(d.st.PRs, w.ID)
			delete(d.prs.red, k)
			changed = true
		case pr != nil && (!had || !reflect.DeepEqual(old, *pr)):
			d.prMilestones(w, old, had, *pr, now)
			// PRs start empty after a restart: a PR red at the tab's first answer is not news.
			if pr.State == model.PROpen && pr.CI() == model.CheckFail && (had && (old.Number != pr.Number || old.CI() != model.CheckFail || old.Head != pr.Head) || !had && d.automations.polled[w.ID]) {
				d.automationEvent("pr_failed", w)
			}
			merged := had && old.Number == pr.Number && old.State == model.PROpen && pr.State == model.PRMerged
			closed := had && old.Number == pr.Number && old.State == model.PROpen && pr.State == model.PRClosed
			if merged && w.WorktreeRoot != "" && !w.Pinned {
				archive = append(archive, w.ID)
			}
			if merged && settle && !w.Pinned && !w.AutoSettleOptOut && w.Settled.IsZero() {
				d.workspace(w.ID).Settled = now
			}
			if pr.State != model.PROpen {
				delete(d.prs.red, k)
			}
			if ciOn && (merged || closed) && s != nil && s.err == nil {
				if n, ok := d.prStateNote(w, *pr); ok {
					notes = append(notes, n)
				}
			}
			d.st.PRs[w.ID] = *pr
			changed = true
		}
	}
	d.automations.polled = polled
	if changed {
		d.changed()
	}
	var sends []autoSend
	var escs []escalation
	if ciOn || reviews {
		answered := map[string]bool{}
		for k := range answers {
			answered[k] = true
		}
		if ciOn {
			notes = append(notes, d.greenNotes(answered, keys)...)
		}
		if fleetOn {
			escs = d.escalations(answered, keys, fleet.Fleet.Escalate, now)
		}
		if failures || reviews {
			sends = d.autoSends(answered, keys, failures, reviews, fleetOn && fleet.Fleet.Escalate != "off")
		}
	}
	d.mu.Unlock()

	if len(escs) > 0 {
		d.save()
	}
	for _, a := range sends {
		d.sendAgent(ctx, a)
	}
	for _, e := range escs {
		d.escalate(ctx, fleet, e)
	}

	archiveOnMerge := len(archive) > 0 && d.o.ArchiveOnMerge != nil && d.o.ArchiveOnMerge()
	for _, n := range notes {
		if n.merged && archiveOnMerge && slices.Contains(archive, n.ws) {
			continue
		}
		m := proto.Send{Pane: n.pane, Text: n.text}
		if _, err := d.enqueueFleetSend(m, "", false, 0, nil, false, model.FleetPitwall, model.FleetSend, ""); err != nil {
			log.Printf("pr note: pane %s: %q", n.pane, err)
		}
	}

	if !archiveOnMerge {
		return
	}
	d.worktreeJobs.Go(func() { d.archiveWorktrees(ctx, archive) })
}

func (d *Daemon) archiveWorktrees(ctx context.Context, ids []string) {
	var failures, notices []string
	ctx = context.WithValue(ctx, worktreeNoticeKey{}, func(text string, failed bool) {
		if slices.Contains(failures, text) || slices.Contains(notices, text) {
			return
		}
		if failed {
			failures = append(failures, text)
		} else {
			notices = append(notices, text)
		}
		var lines []string
		for _, failure := range failures {
			summary, _, _ := strings.Cut(failure, "\n")
			lines = append(lines, summary)
		}
		for _, failure := range failures {
			if _, detail, ok := strings.Cut(failure, "\n"); ok {
				lines = append(lines, detail)
			}
		}
		d.setWorktreeNotice(strings.Join(append(lines, notices...), "\n"))
	})
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		log.Printf("tab %s: pull request merged; archiving", id)
		if err := d.deleteWorkspace(ctx, proto.DeleteWorkspace{WorkspaceID: id, RemoveBranch: true}); err != nil {
			if !errors.Is(err, gitstat.ErrBranchKept) {
				d.worktreeNotice(ctx, err.Error(), true)
			}
			log.Printf("archive tab %s: %q", id, err)
		}
	}
}
