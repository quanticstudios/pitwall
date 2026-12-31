package daemon

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
)

// autoSendDaemon keeps queued deliveries from outliving a test's timing
// overrides and gives stats refreshes the same branch as the PR fixture.
func autoSendDaemon(t *testing.T) (*Daemon, *fakes) {
	t.Helper()
	d, f := talkDaemon(t)
	d.o.Branch = func(context.Context, string) (string, bool) { return "feature", true }
	t.Cleanup(func() {
		d.mu.Lock()
		for _, timer := range d.mail.wake {
			timer.Stop()
		}
		d.mail.queue = map[string][]letter{}
		d.mu.Unlock()
		d.sendMu.Lock()
		d.sendMu.Unlock()
	})
	return d, f
}

// TestAutoSendFailures: with [git] auto_send_failures on, a failed check
// goes to the tab's agent once per head, not while GitHub reports another
// head than the one checked out, and queues only one message while the
// agent works. Ordinary tabs can receive more than two failing commits.
func TestAutoSendFailures(t *testing.T) {
	oldSettle := sendSettle.set(10 * time.Millisecond)
	t.Cleanup(func() { sendSettle.set(oldSettle) })
	d, f := autoSendDaemon(t)
	enableFleetHistory(t, d)
	failing := []model.Check{{Name: "test", State: model.CheckFail}}
	answer := model.PR{Number: 7, State: model.PROpen, Checks: failing, Head: "h1"}
	on, local, fetches := false, "h1", 0
	d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
	d.o.AutoSendFailures = func() bool { return on }
	d.o.Head = func(context.Context, string) (string, error) { return local, nil }
	d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
		fetches++
		return []forge.FailedCheck{{Name: "test", URL: "https://ci/1", Log: "boom"}}, nil
	}
	d.mu.Lock()
	d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path = "feature", "/r"
	d.mu.Unlock()

	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	step := 0
	poll := func(want int) {
		t.Helper()
		step++
		d.pollPRs(context.Background(), t0.Add(time.Duration(step)*time.Hour)) // every answer due
		if fetches != want {
			t.Fatalf("step %d: %d sends, want %d", step, fetches, want)
		}
	}
	poll(0) // off
	on = true
	poll(0) // no agent
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
	answer.Checks = []model.Check{{Name: "test", State: model.CheckPending}}
	poll(0)
	answer.Checks = failing
	poll(1)
	want := "[pitwall: message from a script] These checks failed on pull request #7:"
	if got := gotAfter(t, f.pane(0), 0, len(want)); !strings.HasPrefix(got, want) {
		t.Fatalf("typed %q, want %q", got, want)
	}
	poll(1) // that head went
	if l := laneOf(d, "w"); l.CISent != 1 || l.CISentAt.IsZero() {
		t.Fatalf("after one send: sent %d at %v", l.CISent, l.CISentAt)
	}
	waitUntil(t, "first CI message journaled", func() bool {
		history := d.RecentFleetMessages("w")
		return len(history) == 1 && history[0].State == model.FleetDelivered
	})
	expectFleetMessage(t, d.RecentFleetMessages("w")[0], model.FleetCI, model.FleetDelivered, model.FleetPitwall, "a")
	waitUntil(t, "first failure Enter", func() bool { return strings.HasSuffix(f.pane(0).got(), "\r") })
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	n := len(f.pane(0).got())
	answer.Checks = []model.Check{{Name: "test", State: model.CheckPass}}
	poll(1)
	if got := gotAfter(t, f.pane(0), n, len("CI is green")); !strings.Contains(got, "CI is green") {
		t.Fatalf("green typed %q", got)
	}
	waitUntil(t, "green Enter", func() bool { return strings.HasSuffix(f.pane(0).got(), "\r") })
	answer.Checks = failing
	poll(1) // a rerun on the same head cannot send twice
	answer.Head = "h2"
	poll(1) // GitHub's head is not the one checked out
	local = "h2"
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"fix"}`)
	poll(2) // working: one message queued
	if l := laneOf(d, "w"); l.CISent != 2 {
		t.Fatalf("after two sends: sent %d", l.CISent)
	}
	poll(2) // repeated failure does not add another
	d.mu.Lock()
	queued := len(d.mail.queue["a"])
	d.mu.Unlock()
	if queued != 1 {
		t.Fatalf("%d queued messages, want 1", queued)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	n = len(f.pane(0).got())
	poll(2)
	if got := gotAfter(t, f.pane(0), n, len(want)); !strings.HasPrefix(got, want) {
		t.Fatalf("typed %q, want %q", got, want)
	}
	waitNotice(t, d, "Sent CI failures to claude")
	n = len(f.pane(0).got())
	answer.Head, local = "h3", "h3"
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	poll(3) // no per-branch cap outside fleet escalation
	gotAfter(t, f.pane(0), n, len(want))
	answer.Head, local = "h1", "h1"
	poll(3) // even an older head is remembered
	waitNotice(t, d, "Sent CI failures to claude")
}

func laneOf(d *Daemon, ws string) model.Lane {
	st := snapshot(d)
	return st.Workspace(ws).Lane
}

// waitNotice waits for a queued delivery's success, which follows its Enter.
func waitNotice(t *testing.T, d *Daemon, want string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		d.mu.Lock()
		got := d.st.Notice
		d.mu.Unlock()
		if got == want {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("notice %q, want %q", got, want)
		}
	}
}

// Reviews on one head are independent sends; one review is never resent
// when the head changes or GitHub temporarily reports an approval.
func TestAutoSendReviews(t *testing.T) {
	parallel(t)
	d, f := autoSendDaemon(t)
	enableFleetHistory(t, d)
	answer := model.PR{Number: 7, State: model.PROpen, Head: "h1", Review: model.ReviewChanges, ChangeRequests: []string{"r1"}}
	on, fetches := false, 0
	d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
	d.o.SendReviewOnRequest = func() bool { return on }
	d.o.Reviews = func(context.Context, string, int) ([]forge.Thread, []forge.Comment, error) {
		fetches++
		return nil, []forge.Comment{{Author: "reviewer", Body: "Fix the test"}}, nil
	}
	d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path = "feature", "/r"
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	step := 0
	poll := func(want int) {
		t.Helper()
		step++
		d.pollPRs(context.Background(), t0.Add(time.Duration(step)*time.Hour))
		if fetches != want {
			t.Fatalf("step %d: fetched %d, want %d", step, fetches, want)
		}
	}
	poll(0) // off
	on = true
	poll(0) // no agent
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"fix"}`)
	poll(1) // busy: queued, never typed
	poll(1)
	if got := f.pane(0).got(); got != "" {
		t.Fatalf("typed while busy: %q", got)
	}
	d.mu.Lock()
	queued := len(d.mail.queue["a"])
	d.mu.Unlock()
	if queued != 1 {
		t.Fatalf("%d queued messages, want 1", queued)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	waitNotice(t, d, "Sent review comments to claude")
	history := d.RecentFleetMessages("w")
	if len(history) != 1 {
		t.Fatalf("review history = %+v", history)
	}
	if n := laneOf(d, "w").CISent; n != 0 {
		t.Fatalf("review comments counted as %d CI send-backs", n)
	}
	expectFleetMessage(t, history[0], model.FleetSend, model.FleetDelivered, model.FleetPitwall, "a")
	// The notice follows queuing input; the pane's writer runs separately.
	if got := gotAfter(t, f.pane(0), 0, len("Fix the test")); !strings.Contains(got, "Fix the test") {
		t.Fatalf("review prompt %q", got)
	}
	answer.Head = "h2"
	poll(1)
	answer.Review = model.ReviewApproved
	poll(1)
	answer.Review = model.ReviewChanges
	poll(1)
	answer.ChangeRequests = []string{"r1", "r2"}
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"fix"}`)
	poll(2) // another review on the same head
	poll(2)
	d.mu.Lock()
	queued = len(d.mail.queue["a"])
	d.mu.Unlock()
	if queued != 1 {
		t.Fatalf("%d queued messages, want 1", queued)
	}
}

// TestAutoSendLocal: failures on a pull request someone else opened reach a
// local-only worker without leaving it told to push.
func TestAutoSendLocal(t *testing.T) {
	parallel(t)
	d, _ := autoSendDaemon(t)
	d.o.PR = func(context.Context, string) (*model.PR, error) {
		return &model.PR{Number: 7, State: model.PROpen, Head: "h1", Checks: []model.Check{{Name: "test", State: model.CheckFail}}}, nil
	}
	d.o.AutoSendFailures = func() bool { return true }
	d.o.Head = func(context.Context, string) (string, error) { return "h1", nil }
	d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
		return []forge.FailedCheck{{Name: "test"}}, nil
	}
	d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path, d.st.Workspaces[0].Lane.Local = "feature", "/r", true
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"fix"}`) // busy: the message stays queued
	d.pollPRs(context.Background(), time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC))
	d.mu.Lock()
	queue := d.mail.queue["a"]
	d.mu.Unlock()
	if len(queue) != 1 || !strings.Contains(queue[0].text, "Don't push") || strings.Contains(queue[0].text, "and push") {
		t.Fatalf("queued %+v, want the failures without an order to push", queue)
	}
}

// A failed/empty fetch and a stale GitHub answer do not consume a send.
// An overlapping request cannot start a second fetch.
func TestAutoSendRetryAndBusy(t *testing.T) {
	for _, mode := range []string{"error", "empty", "head moved", "poll error", "busy"} {
		t.Run(mode, func(t *testing.T) {
			d, _ := autoSendDaemon(t)
			answer := model.PR{Number: 7, State: model.PROpen, Head: "h1", Checks: []model.Check{{Name: "test", State: model.CheckFail}}}
			d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
			d.o.AutoSendFailures = func() bool { return true }
			local := "h1"
			d.o.Head = func(context.Context, string) (string, error) { return local, nil }
			var fetches atomic.Int32
			started, finish := make(chan struct{}), make(chan struct{})
			d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
				n := fetches.Add(1)
				if n == 1 {
					switch mode {
					case "error":
						return nil, errors.New("network")
					case "empty":
						return nil, nil
					case "head moved":
						local = "h2"
					case "busy":
						close(started)
						<-finish
					}
				}
				return []forge.FailedCheck{{Name: "test", Log: "boom"}}, nil
			}
			d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path = "feature", "/r"
			claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"fix"}`)
			now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
			if mode == "poll error" {
				d.o.AutoSendFailures = func() bool { return false }
				d.pollPRs(context.Background(), now) // keep a cached failing PR
				d.o.AutoSendFailures = func() bool { return true }
				d.o.PR = func(context.Context, string) (*model.PR, error) { return nil, errors.New("network") }
				d.pollPRs(context.Background(), now.Add(time.Hour))
				if fetches.Load() != 0 {
					t.Fatal("fetched after a failed poll")
				}
				d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
			} else if mode == "busy" {
				done := make(chan struct{})
				go func() { d.pollPRs(context.Background(), now); close(done) }()
				<-started
				d.pollPRs(context.Background(), now.Add(time.Hour))
				if n := fetches.Load(); n != 1 {
					t.Fatalf("%d overlapping fetches", n)
				}
				close(finish)
				<-done
			} else {
				d.pollPRs(context.Background(), now)
				d.mu.Lock()
				n := len(d.prs.sent[prKey("/r", "feature")])
				d.mu.Unlock()
				if n != 0 {
					t.Fatalf("consumed %d sends", n)
				}
			}
			local = "h1"
			d.pollPRs(context.Background(), now.Add(2*time.Hour))
			d.mu.Lock()
			n := len(d.mail.queue["a"])
			d.mu.Unlock()
			if n != 1 {
				t.Fatalf("%d queued messages, want 1", n)
			}
		})
	}
}

// CI and review automation share the one queued slot, even when the tab
// contains a second agent. The review waits for the CI delivery.
func TestAutoSendOneSlot(t *testing.T) {
	parallel(t)
	d, f := autoSendDaemon(t)
	answer := model.PR{Number: 7, State: model.PROpen, Head: "h1", Review: model.ReviewChanges, ChangeRequests: []string{"r1"}, Checks: []model.Check{{Name: "test", State: model.CheckPending}}}
	d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
	d.o.AutoSendFailures = func() bool { return true }
	d.o.SendReviewOnRequest = func() bool { return true }
	d.o.Head = func(context.Context, string) (string, error) { return "h1", nil }
	failures, reviews := 0, 0
	d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
		failures++
		return []forge.FailedCheck{{Name: "test", Log: "boom"}}, nil
	}
	d.o.Reviews = func(context.Context, string, int) ([]forge.Thread, []forge.Comment, error) {
		reviews++
		return nil, []forge.Comment{{Body: "Fix this"}}, nil
	}
	d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path = "feature", "/r"
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"fix"}`)
	claudeHook(t, d, "b", `{"hook_event_name":"SessionStart","source":"startup"}`)
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	answer.State = model.PRClosed
	answer.Checks[0].State = model.CheckFail
	answer.Review = model.ReviewChanges
	d.pollPRs(context.Background(), now)
	if failures != 0 || reviews != 0 {
		t.Fatal("sent for a closed PR")
	}
	answer.State = model.PROpen
	answer.Checks[0].State = model.CheckPending
	answer.Review = model.ReviewRequired
	d.pollPRs(context.Background(), now.Add(time.Hour))
	if failures != 0 || reviews != 0 {
		t.Fatal("sent while pending without changes requested")
	}
	answer.Checks[0].State = model.CheckFail
	answer.Review = model.ReviewChanges
	d.pollPRs(context.Background(), now.Add(2*time.Hour))
	d.pollPRs(context.Background(), now.Add(3*time.Hour))
	if failures != 1 || reviews != 0 {
		t.Fatalf("fetches %d/%d, want 1/0", failures, reviews)
	}
	d.mu.Lock()
	queued := len(d.mail.queue["a"]) + len(d.mail.queue["b"])
	d.mu.Unlock()
	if queued != 1 || f.pane(0).got() != "" || f.pane(1).got() != "" {
		t.Fatalf("%d queued messages, want one without typing", queued)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"PermissionRequest","tool_name":"Bash"}`)
	d.pollPRs(context.Background(), now.Add(4*time.Hour))
	if f.pane(0).got() != "" {
		t.Fatal("sent over approval")
	}
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	waitNotice(t, d, "Sent CI failures to claude")
	d.pollPRs(context.Background(), now.Add(5*time.Hour))
	if failures != 1 || reviews != 1 {
		t.Fatalf("fetches %d/%d, want 1/1", failures, reviews)
	}
}

// TestAutoSendGreenAfterRed: with [git] auto_send_failures on, a green check
// run after no earlier failure sends nothing. Once pitwall has sent a failure
// to a pane, every check passing sends that pane one short note that CI is
// green, never repeating on later polls, and respecting the setting.
func TestAutoSendGreenAfterRed(t *testing.T) {
	oldSettle := sendSettle.set(10 * time.Millisecond)
	t.Cleanup(func() { sendSettle.set(oldSettle) })
	d, f := autoSendDaemon(t)
	enableFleetHistory(t, d)
	passing := []model.Check{{Name: "test", State: model.CheckPass}, {Name: "lint", State: model.CheckSkip}}
	pending := []model.Check{{Name: "test", State: model.CheckPass}, {Name: "build", State: model.CheckPending}}
	failing := []model.Check{{Name: "test", State: model.CheckFail}}
	answer := model.PR{Number: 7, State: model.PROpen, Checks: passing, Head: "h1"}
	on, local := true, "h1"
	d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
	d.o.AutoSendFailures = func() bool { return on }
	d.o.Head = func(context.Context, string) (string, error) { return local, nil }
	d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
		return []forge.FailedCheck{{Name: "test", URL: "https://ci/1", Log: "boom"}}, nil
	}
	d.mu.Lock()
	d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path = "feature", "/r"
	d.mu.Unlock()
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)

	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	step := 0
	poll := func() {
		step++
		d.pollPRs(context.Background(), t0.Add(time.Duration(step)*time.Hour))
	}
	noSend := func(why string) {
		t.Helper()
		d.sendMu.Lock()
		defer d.sendMu.Unlock()
		before := len(f.pane(0).got())
		poll()
		d.mu.Lock()
		queued := len(d.mail.queue["a"])
		d.mu.Unlock()
		if len(f.pane(0).got()) != before || queued != 0 {
			t.Fatalf("%s: input %q, queued %d", why, f.pane(0).got()[before:], queued)
		}
	}

	// Green with no earlier failure sends nothing.
	noSend("green without earlier failure")

	// Send a failure on h2; pending checks do not send green.
	answer.Head, local, answer.Checks = "h2", "h2", failing
	poll()
	failWant := "These checks failed on pull request #7:"
	if got := gotAfter(t, f.pane(0), 0, len(failWant)); !strings.Contains(got, failWant) {
		t.Fatalf("failure typed %q, want %q", got, failWant)
	}
	waitUntil(t, "failure Enter", func() bool { return strings.HasSuffix(f.pane(0).got(), "\r") })
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)

	answer.Head, local, answer.Checks = "h3", "h3", pending
	noSend("still pending after failure")

	// Turning the setting off suppresses the green note.
	on, answer.Checks = false, passing
	noSend("setting off when turning green")

	// Re-enabling sends one green note, then never repeats on later polls or another green head.
	on = true
	n := len(f.pane(0).got())
	poll()
	greenWant := "All checks passed on pull request #7; CI is green."
	if got := gotAfter(t, f.pane(0), n, len(greenWant)); !strings.Contains(got, greenWant) {
		t.Fatalf("green typed %q, want %q", got, greenWant)
	}
	waitUntil(t, "green Enter", func() bool { return strings.HasSuffix(f.pane(0).got(), "\r") })
	waitUntil(t, "green notice journaled", func() bool {
		history := d.RecentFleetMessages("w")
		return len(history) == 2 && history[1].State == model.FleetDelivered
	})
	green := d.RecentFleetMessages("w")[1]
	expectFleetMessage(t, green, model.FleetSend, model.FleetDelivered, model.FleetPitwall, "a")
	if green.Excerpt != greenWant {
		t.Fatalf("green notice = %+v", green)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	noSend("repeat poll while green")

	answer.Head, local = "h4", "h4"
	noSend("subsequent green head without new failure")

	// A new failure followed by green sends one more green note.
	n = len(f.pane(0).got())
	answer.Head, local, answer.Checks = "h5", "h5", failing
	poll()
	if got := gotAfter(t, f.pane(0), n, len(failWant)); !strings.Contains(got, failWant) {
		t.Fatalf("second failure typed %q", got)
	}
	waitUntil(t, "second failure Enter", func() bool { return strings.HasSuffix(f.pane(0).got(), "\r") })
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)

	n = len(f.pane(0).got())
	answer.Head, local, answer.Checks = "h6", "h6", passing
	poll()
	if got := gotAfter(t, f.pane(0), n, len(greenWant)); !strings.Contains(got, greenWant) {
		t.Fatalf("second green typed %q, want %q", got, greenWant)
	}
	waitUntil(t, "second green Enter", func() bool { return strings.HasSuffix(f.pane(0).got(), "\r") })
	noSend("repeat poll after second green")
}

// TestAutoSendPRMergedClosed: with [git] auto_send_failures on, a pull request
// transitioning from open to merged or closed sends the tab's agent one short
// note saying which, never repeats on later polls, skips PRs already terminal
// on the first poll, skips archiving worktrees, and respects the setting.
func TestAutoSendPRMergedClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state model.PRState
		want  string
	}{
		{"merged", model.PRMerged, "Pull request #7 merged."},
		{"closed", model.PRClosed, "Pull request #7 closed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldSettle := sendSettle.set(10 * time.Millisecond)
			t.Cleanup(func() { sendSettle.set(oldSettle) })
			d, f := autoSendDaemon(t)
			answer := model.PR{Number: 7, State: tc.state, Head: "h1"}
			on := true
			d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
			d.o.AutoSendFailures = func() bool { return on }
			d.mu.Lock()
			d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path = "feature", "/r"
			d.mu.Unlock()
			claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)

			t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
			step := 0
			poll := func() {
				step++
				d.pollPRs(context.Background(), t0.Add(time.Duration(step)*25*time.Hour))
			}
			noSend := func(why string) {
				t.Helper()
				d.sendMu.Lock()
				defer d.sendMu.Unlock()
				before := len(f.pane(0).got())
				poll()
				d.mu.Lock()
				queued := len(d.mail.queue["a"])
				d.mu.Unlock()
				if len(f.pane(0).got()) != before || queued != 0 {
					t.Fatalf("%s: input %q, queued %d", why, f.pane(0).got()[before:], queued)
				}
			}

			// Already merged/closed on first poll sends nothing.
			noSend("already " + tc.name + " on first poll")

			// With setting off, open -> terminal sends nothing.
			on, answer.State = false, model.PROpen
			noSend("open with setting off")
			answer.State = tc.state
			noSend(tc.name + " with setting off")

			// With setting on, open -> terminal sends one note and never repeats.
			on, answer.State = true, model.PROpen
			noSend("open with setting on")
			answer.State = tc.state
			poll()
			if got := gotAfter(t, f.pane(0), 0, len(tc.want)); !strings.Contains(got, tc.want) {
				t.Fatalf("typed %q, want %q", got, tc.want)
			}
			waitUntil(t, tc.name+" Enter", func() bool { return strings.HasSuffix(f.pane(0).got(), "\r") })
			noSend("repeat poll while " + tc.name)
		})
	}

	t.Run("archive_on_merge_skips_note", func(t *testing.T) {
		d, f := autoSendDaemon(t)
		answer := model.PR{Number: 7, State: model.PROpen, Head: "h1"}
		d.o.PR = func(context.Context, string) (*model.PR, error) { pr := answer; return &pr, nil }
		d.o.AutoSendFailures = func() bool { return true }
		d.o.ArchiveOnMerge = func() bool { return true }
		d.o.RemoveWorktree = func(context.Context, string, string, bool, bool) error { return nil }
		d.mu.Lock()
		d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path, d.st.Workspaces[0].WorktreeRoot = "feature", "/r/.worktrees/feature", "/r"
		d.mu.Unlock()
		claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
		t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
		d.pollPRs(context.Background(), t0)
		answer.State = model.PRMerged
		d.sendMu.Lock()
		d.pollPRs(context.Background(), t0.Add(time.Hour))
		d.worktreeJobs.Wait()
		d.mu.Lock()
		queued := len(d.mail.queue["a"])
		d.mu.Unlock()
		d.sendMu.Unlock()
		if f.pane(0).got() != "" || queued != 0 {
			t.Fatalf("archiving worktree got note: input %q, queued %d", f.pane(0).got(), queued)
		}
	})
}
