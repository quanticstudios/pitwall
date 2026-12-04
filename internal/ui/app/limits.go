package app

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

const (
	// limitsEvery is how often a window reads the agents' plan limits.
	limitsEvery = time.Minute
	// limitsDays is how many days of Codex rollouts it reads them from.
	limitsDays = 8
	// limitNoticeAt is the percent of a window that shows the notice.
	limitNoticeAt = 90
)

// limitWatch keeps the plan limits that Codex's rollouts, pitwall
// statusline and `agy usage --json` report, for Settings, Usage, the
// sidebar's meter and the notice a window at limitNoticeAt shows once.
type limitWatch struct {
	scan flow.ProfileScanner // Codex's latest days, per account
	agy  flow.AntigravityLimits

	mu     sync.Mutex
	poke   chan struct{}
	limits []flow.Limit
	fired  map[string]bool // the windows a notice was shown for, by limitKey
	notice string          // "" for none
	key    string          // the window notice is for
}

func (lw *limitWatch) pokeChan() chan struct{} {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.poke == nil {
		lw.poke = make(chan struct{}, 1)
	}
	return lw.poke
}

// refresh asks watch to refresh limits now, forcing an `agy usage --json`
// read when Settings > Usage opens. Never blocks.
func (lw *limitWatch) refresh() {
	select {
	case lw.pokeChan() <- struct{}{}:
	default:
	}
}

// watch reads the limits now and every limitsEvery until stop closes.
func (lw *limitWatch) watch(stop <-chan struct{}, invalidate func()) {
	home, _ := os.UserHomeDir()
	t := time.NewTicker(limitsEvery)
	defer t.Stop()
	poke := lw.pokeChan()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-stop
		cancel()
	}()
	force := false
	for {
		now := time.Now()
		cfg, _ := config.Load()
		local := lw.scan.Read(home, config.StateDir(), cfg.Profiles, now, limitsDays)
		due := lw.agy.Due(now, force)
		if due {
			// Publish local limits right away so Claude and Codex do not wait
			// on `agy usage --json`.
			lw.set(append(slices.Clone(local), lw.agy.Cached()...), now)
			invalidate()
		}
		agy := lw.agy.Read(ctx, force)
		lw.set(append(local, agy...), time.Now())
		invalidate()
		// Only a fresh result satisfies a refresh queued during the read.
		if due && len(agy) > 0 && agy[0].Seen.After(now) {
			select {
			case <-poke:
			default:
			}
		}
		force = false
		select {
		case <-stop:
			return
		case <-t.C:
		case <-poke:
			force = true
		}
	}
}

// get returns the latest limits; nil before the first read.
func (lw *limitWatch) get() []flow.Limit {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return lw.limits
}

// shown is the notice to draw, "" for none.
func (lw *limitWatch) shown() string {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	return lw.notice
}

// dismiss drops notice when it is the one shown, so a later notice, such
// as a refusal, is not hidden behind it. Its window does not notify again.
func (lw *limitWatch) dismiss(notice string) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if lw.notice == notice {
		lw.notice = ""
	}
}

// set takes a read's limits: a window at limitNoticeAt or more that had
// no notice gets one, and the notice goes once its window resets.
func (lw *limitWatch) set(limits []flow.Limit, now time.Time) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.limits = limits
	if lw.fired == nil {
		lw.fired = map[string]bool{}
	}
	still := false
	for _, l := range limits {
		for _, w := range l.Windows {
			k := limitKey(l, w)
			if w.Now(now).Used < limitNoticeAt {
				continue
			}
			still = still || k == lw.key
			if !lw.fired[k] {
				lw.fired[k] = true
				lw.notice, lw.key, still = limitNotice(l, w, now), k, true
			}
		}
	}
	if !still {
		lw.notice, lw.key = "", ""
	}
}

// limitKey names one cycle of a window. Its reset time can drift by
// seconds between reports, so it counts in ten minutes.
func limitKey(l flow.Limit, w flow.Window) string {
	return fmt.Sprint(l.Provider, "/", l.Profile, "/", l.Name, "/", w.Minutes, "/", w.Resets.Round(10*time.Minute).Unix())
}

// limitNotice is "Claude 5-hour window at 92%, resets 16:40".
func limitNotice(l flow.Limit, w flow.Window, now time.Time) string {
	s := fmt.Sprintf("%s %s window at %.0f%%", sidebar.LimitName(l), sidebar.WindowName(w.Minutes), w.Used)
	if !w.Resets.IsZero() {
		s += ", resets " + sidebar.Clock(w.Resets, now)
	}
	return s
}
