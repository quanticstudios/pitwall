package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image/color"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

type notification struct {
	activity  model.Activity
	title     string
	icon      string           // cached 48px face PNG path for platforms that support it
	face      *model.AgentFace // named agent face, nil for unnamed tabs
	sound     string           // [notifications] sound to play, "" for none
	soundOnly bool             // an in-window notice already supplies the visible notification
	answer    bool             // Allow and Deny answer it
	act       func(string)     // runs a clicked action (see notifySendArgs); nil for none
}

// notificationCommand shows n, with its actions when actions is set
// (notifySendArgs).
func notificationCommand(ctx context.Context, n notification, actions bool) *exec.Cmd {
	urgent := model.Urgent(n.activity)
	body := model.PillLabel(n.activity)
	if detail := []rune(n.activity.Detail); len(detail) > 0 {
		body += ": " + string(detail[:min(120, len(detail))])
		// A terminal notification is its own message; "Input:" adds nothing.
		if n.activity.Provider == model.ProviderTerminal {
			body = string(detail[:min(120, len(detail))])
		}
	}
	if actions {
		return exec.CommandContext(ctx, "notify-send", notifySendArgsWithIcon(urgent, true, n.answer, n.activity.WorkspaceID, n.icon, n.title, body)...)
	}
	return desktopCommand(ctx, urgent, n.activity.WorkspaceID, n.icon, n.title, body)
}

// desktopSender runs only on the notifier goroutine. A missing executable
// disables delivery for this window and logs once. Where notify-send takes
// actions, a notification with act waits for a click in the background.
func desktopSender() func(context.Context, notification) {
	preloadToasts()
	disabled, soundFailed := false, false
	var actions *bool
	return func(ctx context.Context, n notification) {
		if ctx.Err() != nil {
			return
		}
		if n.sound != "" {
			if err := playSound(n.sound); err != nil && !soundFailed {
				soundFailed = true
				log.Printf("sound %q: %q", n.sound, err)
			}
		}
		if n.soundOnly || disabled {
			return
		}
		if actions == nil {
			ok := notifyActions()
			actions = &ok
		}
		if *actions && n.act != nil {
			ctx, cancel := context.WithTimeout(ctx, actionWait)
			waitAction(notificationCommand(ctx, n, true), n.act, cancel)
			return
		}
		ctx, cancel := context.WithTimeout(ctx, notifyTimeout)
		defer cancel()
		cmd := notificationCommand(ctx, n, false)
		if cmd.Err != nil {
			disabled = true
			log.Printf("%q unavailable: %q", cmd.Args[0], cmd.Err)
			return
		}
		if err := runDesktop(cmd); err != nil && ctx.Err() != context.Canceled {
			log.Printf("%q: %q", cmd.Args[0], err)
		}
	}
}

type notifier struct {
	mu       sync.Mutex
	focused  bool
	active   string
	session  string                       // the window's session
	rules    config.NotifySettings        // [notifications]
	jump     func(model.Activity)         // shows a's pane and raises the window; nil for none
	finished func(model.Activity, string) // shows a finished orchestrator tab in the window; nil for none
	faceIcon func(host string, face *model.AgentFace, p model.Provider) string
	wake     chan struct{}
	cancel   context.CancelFunc
	done     chan struct{}
}

func (n *notifier) setFaceIcon(fn func(host string, face *model.AgentFace, p model.Provider) string) {
	n.mu.Lock()
	n.faceIcon = fn
	n.mu.Unlock()
}

func newNotifier(b Backend, rules config.NotifySettings, invalidate func(), send func(context.Context, notification), jump func(model.Activity), finished func(model.Activity, string)) *notifier {
	ctx, cancel := context.WithCancel(context.Background())
	n := &notifier{wake: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{}), jump: jump, finished: finished, rules: rules}
	st := b.State()
	go n.run(ctx, b, st, invalidate, send)
	return n
}

func (n *notifier) close() { n.cancel(); <-n.done }

// setView records the window's focus, or else the tab and session it
// shows.
func (n *notifier) setView(focused *bool, active, session string) {
	n.mu.Lock()
	changed := false
	if focused != nil {
		changed = n.focused != *focused
		n.focused = *focused
	} else {
		changed = n.active != active || n.session != session
		n.active, n.session = active, session
	}
	n.mu.Unlock()
	if changed {
		select {
		case n.wake <- struct{}{}:
		default:
		}
	}
}

func (n *notifier) run(ctx context.Context, b Backend, initial model.State, invalidate func(), send func(context.Context, notification)) {
	// Decouple subprocess delivery from the b.Changed() -> invalidate() relay
	// so a slow notify-send/osascript call never stalls window redraws.
	deliver := make(chan notification, 32)
	var wg sync.WaitGroup
	if send != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for nt := range deliver {
				send(ctx, nt)
			}
		}()
	}
	enqueue := func(nt notification) {
		if send == nil {
			return
		}
		select {
		case deliver <- nt:
		default:
		}
	}
	defer func() {
		close(deliver)
		wg.Wait()
		close(n.done)
	}()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var h model.Notifications
	resumed := map[string]time.Time{}
	resumedAt(resumed, initial.Activities) // seen before this window opened
	version := initial.Version
	ready := initial.Version != 0 || len(initial.Projects) > 0 || len(initial.Activities) > 0
	if ready {
		h, _ = model.DecideNotifications(h, initial.TabShared(initial.Activities), false, "", time.Now())
		if due := h.Next(); !due.IsZero() {
			timer.Reset(time.Until(due))
		}
	}
	for {
		viewChanged := false
		select {
		case <-ctx.Done():
			return
		case _, ok := <-b.Changed():
			if !ok {
				return
			}
			invalidate()
			ready = true
		case <-n.wake:
			viewChanged = true
		case <-timer.C:
		}
		if !ready {
			continue
		}
		st := b.State()
		if !viewChanged && h.Idle() && st.Version == version {
			continue
		}
		// A lower version starts a new baseline without notifying its snapshot.
		if st.Version < version {
			h.Rebase()
		}
		version = st.Version
		n.mu.Lock()
		focused, active, session := n.focused, n.active, n.session
		n.mu.Unlock()
		now := time.Now()
		var deliveries []model.Activity
		h, deliveries = model.DecideNotifications(h, st.TabShared(st.Activities), focused, active, now)
		deliveries = append(deliveries, resumedAt(resumed, st.Activities)...)
		for _, a := range deliveries {
			n.mu.Lock()
			focused := n.focused
			viewing := focused && n.active == a.WorkspaceID
			rules := n.rules
			finished := n.finished
			n.mu.Unlock()
			ws := findWorkspace(&st, a.WorkspaceID)
			show, sound := notifyRule(rules, a, now)
			if show && !viewing && ws != nil && !ws.Detached && model.ForUser(*ws, a) && notifies(&st, session, ws.SessionID) {
				h.Sent(a.WorkspaceID, time.Now())
				title := notificationTitleOn(b, &st, *ws)
				// A finished tab the user opened, and any tab waiting on the user,
				// shows a notice in the window.
				if finished != nil && (model.Orchestrator(*ws) && model.TurnDone(a) || model.WaitsOnUser(a)) {
					finished(a, title)
					// A waiting tab still goes to the desktop while the window is in
					// the background, where its notice cannot be seen.
					if !model.WaitsOnUser(a) || focused {
						if sound {
							enqueue(notification{sound: rules.Sound, soundOnly: true})
						}
						continue
					}
				}
				nt := notification{activity: a, title: title, answer: remote.Answerable(a) && linkLevel(b) >= proto.Since(proto.Answer{})}
				if face := sidebar.FaceFor(&st, ws.Lane.Agent, ws.Lane.Face); face != nil {
					nt.face = face
					n.mu.Lock()
					iconFn := n.faceIcon
					n.mu.Unlock()
					if iconFn != nil {
						host := Host
						if h, ok := b.(Hoster); ok {
							host = h.HostOf(ws.ID)
						}
						nt.icon = iconFn(host, face, a.Provider)
					}
				}
				if sound {
					nt.sound = rules.Sound
				}
				nt.act = func(action string) { n.act(b, a, action) }
				enqueue(nt)
			}
		}
		timer.Stop()
		if due := h.Next(); !due.IsZero() {
			timer.Reset(time.Until(due))
		}
	}
}

// notificationTitleOn names the tab's machine, including when its session
// is shared with this machine and SessionHost therefore returns "".
func notificationTitleOn(b Backend, st *model.State, w model.Workspace) string {
	if h, ok := b.(Hoster); ok {
		if host := h.HostOf(w.ID); host != "" {
			return host + " · " + notificationTitle(st, w)
		}
	}
	return hostPrefix(b, w.SessionID) + notificationTitle(st, w)
}

// resumedAt is each activity in as that the daemon resumed after a usage
// limit (model.ResumedDetail) and seen does not hold yet, by pane and
// UpdatedAt, which it then holds.
func resumedAt(seen map[string]time.Time, as []model.Activity) []model.Activity {
	var out []model.Activity
	for _, a := range as {
		if a.State == model.StateWorking && a.Detail == model.ResumedDetail && !seen[a.PaneID].Equal(a.UpdatedAt) {
			seen[a.PaneID] = a.UpdatedAt
			out = append(out, a)
		}
	}
	return out
}

// notifies reports whether the window showing session mine notifies about
// session s: its own, and one no window shows when mine sorts first among
// the sessions windows show, so each notification comes once.
func notifies(st *model.State, mine, s string) bool {
	if s == mine {
		return true
	}
	if ss := st.Session(s); ss != nil && ss.Windows > 0 {
		return false
	}
	return !slices.ContainsFunc(st.Sessions, func(x model.Session) bool { return x.Windows > 0 && x.ID < mine })
}

// notificationTitle is "<session> · <group> / <tab>", without the group
// for an ungrouped tab.
func notificationTitle(st *model.State, w model.Workspace) string {
	t := tabTitle(w)
	if w.ProjectID != "" {
		t = groupName(st, w) + " / " + t
	}
	if s := st.Session(w.SessionID); s != nil {
		t = s.Name + " · " + t
	}
	return t
}

// notifyFaceIcon renders face at 48px with its family badge into a cached PNG
// file under os.UserCacheDir()/pitwall/faces so Linux notify-send can attach
// it with --icon=. Portraits and glyphs use distinct cache keys so a glyph
// drawn while a portrait is still loading is never cached under the portrait
// key.
func notifyFaceIcon(cache *sidebar.FaceCache, host string, face *model.AgentFace, p model.Provider) string {
	if face == nil {
		return ""
	}
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	dir := filepath.Join(base, "pitwall", "faces")
	keyPath := func(kind string) string {
		sum := sha256.Sum256([]byte(kind + "\x00" + host + "\x00" + face.Name + "\x00" + face.Color + "\x00" + face.Glyph + "\x00" + face.Avatar + "\x00" + string(p)))
		return filepath.Join(dir, hex.EncodeToString(sum[:12])+".png")
	}
	isRegular := func(path string) bool {
		info, err := os.Lstat(path)
		return err == nil && info.Mode().IsRegular()
	}

	if face.Avatar != "" {
		if pp := keyPath("portrait"); isRegular(pp) {
			return pp
		}
	} else {
		if gp := keyPath("glyph"); isRegular(gp) {
			return gp
		}
	}

	pngBytes, usedPortrait, err := sidebar.RenderFacePNG(cache, host, *face, p, int(sidebar.Face48), color.NRGBA{R: 0x16, G: 0x16, B: 0x18, A: 0xff})
	if err != nil || len(pngBytes) == 0 {
		return ""
	}
	kind := "glyph"
	if usedPortrait {
		kind = "portrait"
	}
	path := keyPath(kind)
	if isRegular(path) {
		return path
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	_ = os.Chmod(dir, 0o700)
	tmp, err := os.CreateTemp(dir, ".face-*.tmp")
	if err != nil {
		return ""
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(pngBytes); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return ""
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return ""
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return ""
	}
	return path
}
