package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

func TestNotifyRule(t *testing.T) {
	all := config.DefaultNotifySettings()
	all.Sound = "bell"
	day := time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)
	night := time.Date(2026, 1, 1, 23, 30, 0, 0, time.Local)
	early := time.Date(2026, 1, 2, 7, 0, 0, 0, time.Local)
	act := func(s model.AgentState, p model.Provider) model.Activity {
		return model.Activity{State: s, Provider: p}
	}
	quiet := all
	quiet.QuietFrom, quiet.QuietTo = 22*60, 8*60
	noDone := all
	noDone.Done, noDone.Approval = false, false
	muted := all
	muted.MutedAgents = []string{"codex", "terminal"}
	for i, tc := range []struct {
		r           config.NotifySettings
		a           model.Activity
		at          time.Time
		show, sound bool
	}{
		{all, act(model.StateCompleted, model.ProviderClaude), day, true, true},
		{config.DefaultNotifySettings(), act(model.StateCompleted, model.ProviderClaude), day, true, false}, // no sound set
		{noDone, act(model.StateCompleted, model.ProviderClaude), day, false, false},
		{noDone, act(model.StatePendingApproval, model.ProviderClaude), day, false, false},
		{noDone, act(model.StatePlanReady, model.ProviderClaude), day, false, false},
		{noDone, act(model.StateError, model.ProviderClaude), day, true, true},
		{muted, act(model.StatePendingApproval, model.ProviderCodex), day, false, false},
		{muted, act(model.StateAwaitingInput, model.ProviderTerminal), day, false, false},
		{muted, act(model.StatePendingApproval, model.ProviderClaude), day, true, true},
		// Quiet hours, 22:00-08:00 across midnight: urgent ones only, silent.
		{quiet, act(model.StateCompleted, model.ProviderClaude), night, false, false},
		{quiet, act(model.StateAwaitingInput, model.ProviderClaude), early, false, false},
		{quiet, act(model.StatePendingApproval, model.ProviderClaude), night, true, false},
		{quiet, act(model.StateError, model.ProviderClaude), early, true, false},
		{quiet, act(model.StateCompleted, model.ProviderClaude), day, true, true},
	} {
		if show, sound := notifyRule(tc.r, tc.a, tc.at); show != tc.show || sound != tc.sound {
			t.Errorf("case %d (%s at %s): show %v sound %v, want %v %v", i, tc.a.State, tc.at.Format("15:04"), show, sound, tc.show, tc.sound)
		}
	}
}

func TestNotifySendArgs(t *testing.T) {
	head := []string{"--app-name=pitwall", "--urgency=critical", "--hint=string:x-canonical-private-synchronous:pitwall-ws"}
	tail := []string{"--", "-t", "Approval: rm"}
	for _, tc := range []struct {
		actions, answer bool
		want            []string
	}{
		{false, false, nil},
		{false, true, nil}, // no actions, no answers
		{true, false, []string{"--wait", "--action=default=Open"}},
		{true, true, []string{"--wait", "--action=default=Open", "--action=allow=Allow", "--action=deny=Deny"}},
	} {
		want := append(append(append([]string{}, head...), tc.want...), tail...)
		if got := notifySendArgs(true, tc.actions, tc.answer, "ws", "-t", "Approval: rm"); !reflect.DeepEqual(got, want) {
			t.Errorf("actions %v answer %v: %q", tc.actions, tc.answer, got)
		}
	}
	if got := notifySendArgs(false, false, false, "ws", "t", "b"); got[1] != "--urgency=normal" {
		t.Errorf("not urgent: %q", got)
	}
}

func TestNotifySendArgsWithIconAndPNG(t *testing.T) {
	args := notifySendArgsWithIcon(false, true, false, "ws", "/tmp/face.png", "Designer", "Done")
	idxIcon := slices.Index(args, "--icon=/tmp/face.png")
	idxSep := slices.Index(args, "--")
	if idxIcon < 0 || idxIcon >= idxSep {
		t.Fatalf("expected --icon before -- in %q", args)
	}

	cacheRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	wantBase, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("UserCacheDir: %v", err)
	}
	wantDir := filepath.Join(wantBase, "pitwall", "faces")

	// Pre-create a symlink at the predictable .tmp name and at the target path
	// pointing at victim files; notifyFaceIcon must never follow either.
	face := &model.AgentFace{Name: "designer", Title: "Designer", Color: "#CF8A28", Glyph: "pen"}
	sum := sha256.Sum256([]byte("glyph\x00\x00designer\x00#CF8A28\x00pen\x00\x00claude"))
	target := filepath.Join(wantDir, hex.EncodeToString(sum[:12])+".png")
	victimTmp := filepath.Join(t.TempDir(), "victim-tmp.txt")
	victimTarget := filepath.Join(t.TempDir(), "victim-target.txt")
	if err := os.WriteFile(victimTmp, []byte("keep-tmp"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victimTarget, []byte("keep-target"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wantDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(victimTmp, target+".tmp"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victimTarget, target); err != nil {
			t.Fatal(err)
		}
	}

	var cache sidebar.FaceCache
	path := notifyFaceIcon(&cache, "", face, model.ProviderClaude)
	if path == "" {
		t.Fatal("notifyFaceIcon returned empty path")
	}
	if !strings.HasPrefix(path, wantDir+string(os.PathSeparator)) {
		t.Fatalf("icon path %q not under %q", path, wantDir)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(wantDir); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("faces cache dir mode = %o (err=%v), want 0700", info.Mode().Perm(), err)
		}
		if got, _ := os.ReadFile(victimTmp); string(got) != "keep-tmp" {
			t.Fatalf("symlinked .tmp victim modified: %q", got)
		}
		if got, _ := os.ReadFile(victimTarget); string(got) != "keep-target" {
			t.Fatalf("symlinked target victim modified: %q", got)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read icon PNG: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode icon PNG: %v", err)
	}
	if img.Bounds().Dx() != 48 || img.Bounds().Dy() != 48 {
		t.Fatalf("icon bounds = %v, want 48x48", img.Bounds())
	}

	// Portrait not decoded yet must NOT be cached under the portrait key.
	pendingFace := &model.AgentFace{
		Name: "designer", Title: "Designer", Color: "#CF8A28", Glyph: "pen",
		Avatar: "abcdef0123456789abcdef01",
	}
	cache.Fetch = func(host, hash string) (string, []byte, bool) {
		return "", nil, false // still in flight
	}
	glyphPath := notifyFaceIcon(&cache, "", pendingFace, model.ProviderClaude)
	if glyphPath == "" {
		t.Fatal("notifyFaceIcon returned empty path while portrait pending")
	}
	// Now seed a solid blue portrait and call again: must return a distinct
	// portrait path containing blue portrait pixels, not the cached glyph.
	blue := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			blue.SetNRGBA(x, y, color.NRGBA{R: 20, G: 80, B: 230, A: 255})
		}
	}
	var pbuf bytes.Buffer
	if err := png.Encode(&pbuf, blue); err != nil {
		t.Fatal(err)
	}
	cache.PutBytes("", pendingFace.Avatar, "designer.png", pbuf.Bytes())

	portraitPath := notifyFaceIcon(&cache, "", pendingFace, model.ProviderClaude)
	if portraitPath == "" || portraitPath == glyphPath {
		t.Fatalf("portraitPath = %q, glyphPath = %q; glyph was cached under portrait key", portraitPath, glyphPath)
	}
	pb, err := os.ReadFile(portraitPath)
	if err != nil {
		t.Fatalf("read portrait PNG: %v", err)
	}
	pimg, err := png.Decode(bytes.NewReader(pb))
	if err != nil {
		t.Fatalf("decode portrait PNG: %v", err)
	}
	r, g, bl, a := pimg.At(20, 20).RGBA()
	if a == 0 || bl>>8 < 200 || r>>8 > 50 || g>>8 > 110 {
		t.Fatalf("portrait icon pixel = (%d,%d,%d,%d), want blue portrait", r>>8, g>>8, bl>>8, a>>8)
	}
}

// A click on a notification shows its pane; Allow and Deny on it send
// the answer for the prompt it was about.
func TestNotificationActions(t *testing.T) {
	b := NewFakeBackend()
	var jumped []model.Activity
	n := &notifier{jump: func(a model.Activity) { jumped = append(jumped, a) }}
	a := model.Activity{PaneID: "p", WorkspaceID: "w", UpdatedAt: time.Unix(5, 6)}
	n.act(b, a, "default")
	if len(jumped) != 1 || jumped[0].PaneID != "p" {
		t.Fatalf("default: jumped %v", jumped)
	}
	n.act(b, a, "allow")
	n.act(b, a, "deny")
	n.act(b, a, "2") // an unknown action does nothing
	var answers []proto.Answer
	for _, m := range b.Sent() {
		if ans, ok := m.(proto.Answer); ok {
			answers = append(answers, ans)
		}
	}
	want := []proto.Answer{{Pane: "p", At: a.UpdatedAt.UnixNano(), Allow: true}, {Pane: "p", At: a.UpdatedAt.UnixNano()}}
	if !reflect.DeepEqual(answers, want) || len(jumped) != 1 {
		t.Fatalf("answers %+v, jumped %d", answers, len(jumped))
	}
}

// allow_prompt and deny_prompt answer the focused pane's prompt, else the
// one the shown tab's row shows, and nothing that is not a known prompt.
func TestAnswerKey(t *testing.T) {
	at := time.Unix(10, 0)
	st := model.State{Activities: []model.Activity{
		{PaneID: "a", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StatePendingApproval, UpdatedAt: at},
		{PaneID: "b", WorkspaceID: "w", Provider: model.ProviderCodex, State: model.StatePendingApproval, UpdatedAt: at.Add(time.Second)},
		{PaneID: "c", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: at},
		{PaneID: "d", WorkspaceID: "v", Provider: model.ProviderPi, State: model.StatePendingApproval, UpdatedAt: at},
	}}
	n := &nav{workspace: "w", tab: "t", focus: map[string]string{}}
	focus := func(p string) { n.focus[focusKey("w", "t")] = p }
	for _, tc := range []struct {
		ws, focused string
		allow       bool
		want        any
	}{
		{"w", "a", true, proto.Answer{Pane: "a", At: at.UnixNano(), Allow: true}},
		{"w", "c", false, proto.Answer{Pane: "b", At: at.Add(time.Second).UnixNano()}}, // the row's: the newest approval
		{"v", "d", true, nil}, // pi's prompts are not known
		{"x", "", true, nil},
	} {
		n.workspace = tc.ws
		focus(tc.focused)
		if got := n.answer(&st, tc.allow); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s/%s: %+v, want %+v", tc.ws, tc.focused, got, tc.want)
		}
	}
}
