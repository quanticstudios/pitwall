//go:build !nogui

package main

import (
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/app"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func setupGUITestEnv(t *testing.T, configTOML string) (cacheDir string) {
	t.Helper()
	cfgBase := t.TempDir()
	stateBase := t.TempDir()
	cacheDir = t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgBase)
	t.Setenv("XDG_STATE_HOME", stateBase)
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("LOCALAPPDATA", cacheDir)
	t.Setenv("PITWALL_ATTACH", "")

	if configTOML != "" {
		dir := filepath.Join(cfgBase, "pitwall")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(configTOML), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	oldOut, oldFlags, oldPrefix := log.Writer(), log.Flags(), log.Prefix()
	oldVersion, oldRelaunch, oldInstallHooks, oldHandOff := app.Version, app.Relaunch, app.InstallHooks, app.HandOff
	t.Cleanup(func() {
		// Release crash.log so t.TempDir cleanup succeeds on Windows.
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		log.SetOutput(oldOut)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
		app.Version, app.Relaunch, app.InstallHooks, app.HandOff = oldVersion, oldRelaunch, oldInstallHooks, oldHandOff
	})
	return cacheDir
}

func assertNoFontIndexCache(t *testing.T, cacheDir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(cacheDir, "font_index_*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) > 0 {
		t.Errorf("unexpected fontscan index cache written: %v", matches)
	}
}

// A raise-only launch must never start the system font scan, whether the user
// uses built-in fonts or custom ui_family, mono_family or mono_fallback.
func TestRunGUIRaiseSkipsSystemFontScan(t *testing.T) {
	cases := []struct {
		name        string
		configTOML  string
		wantPreload bool
	}{
		{"default", "", true},
		{"custom_ui_family", "[font]\nui_family = \"Inter\"\n", false},
		{"custom_mono_family", "[font]\nmono_family = \"Fira Code\"\n", false},
		{"mono_fallback", "[font]\nmono_fallback = [\"Noto Sans\"]\n", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cacheDir := setupGUITestEnv(t, tc.configTOML)

			origDial := guiDial
			origPreload := preloadFonts
			origTheme := preloadTheme
			origWarm := warmSystemFonts
			origApp := runApp

			preloadDone := make(chan struct{})
			var themeCalls, warmCalls, appCalls atomic.Int32

			preloadTheme = func(c config.Theme, f config.Font) {
				themeCalls.Add(1)
				origTheme(c, f)
			}
			preloadFonts = func() {
				defer close(preloadDone)
				origPreload()
			}
			warmSystemFonts = func() {
				warmCalls.Add(1)
			}
			runApp = func(app.Backend) error {
				appCalls.Add(1)
				return nil
			}

			clientPipe, serverPipe := net.Pipe()
			focusCh := make(chan proto.FocusSession, 1)
			recvErr := make(chan error, 1)
			go func() {
				defer serverPipe.Close()
				msg, err := proto.NewConn(serverPipe).Recv()
				if err != nil {
					recvErr <- err
					return
				}
				focus, ok := msg.(proto.FocusSession)
				if !ok {
					recvErr <- os.ErrInvalid
					return
				}
				focusCh <- focus
				recvErr <- nil
			}()

			guiDial = func(session string, restart bool) (*proto.Conn, proto.StateMsg, error) {
				st := model.State{
					Sessions: []model.Session{{ID: "s1", Name: "work", Windows: 1}},
				}
				return proto.NewConn(clientPipe), proto.StateMsg{State: st}, nil
			}

			t.Cleanup(func() {
				select {
				case <-preloadDone:
				case <-time.After(time.Second):
				}
				guiDial = origDial
				preloadFonts = origPreload
				preloadTheme = origTheme
				warmSystemFonts = origWarm
				runApp = origApp
			})

			if err := runGUI("work"); err != nil {
				t.Fatalf("runGUI: %v", err)
			}
			<-preloadDone

			if err := <-recvErr; err != nil {
				t.Fatalf("daemon recv focus: %v", err)
			}
			if got := <-focusCh; got != (proto.FocusSession{SessionID: "s1"}) {
				t.Fatalf("focus = %+v, want SessionID s1", got)
			}
			if got := warmCalls.Load(); got != 0 {
				t.Errorf("warmSystemFonts called %d times on raise, want 0", got)
			}
			if got := appCalls.Load(); got != 0 {
				t.Errorf("runApp called %d times on raise, want 0", got)
			}
			wantThemeCalls := int32(0)
			if tc.wantPreload {
				wantThemeCalls = 1
			}
			if got := themeCalls.Load(); got != wantThemeCalls {
				t.Errorf("preloadTheme called %d times, want %d", got, wantThemeCalls)
			}
			assertNoFontIndexCache(t, cacheDir)
		})
	}
}

// Default fonts still preload during guiDial so the first frame finds them in
// theme's cache; custom fonts wait until after the raise check.
func TestRunGUIFontPreloadTiming(t *testing.T) {
	t.Run("default_preloads_during_dial", func(t *testing.T) {
		setupGUITestEnv(t, "")

		origDial := guiDial
		origPreload := preloadFonts
		origTheme := preloadTheme
		origWarm := warmSystemFonts
		origApp := runApp

		preloadDone := make(chan struct{})
		themeDuringDial := make(chan struct{}, 1)
		warmDone := make(chan struct{})
		var themeCalls, warmCalls atomic.Int32

		preloadTheme = func(c config.Theme, f config.Font) {
			themeCalls.Add(1)
			origTheme(c, f)
			select {
			case themeDuringDial <- struct{}{}:
			default:
			}
		}
		preloadFonts = func() {
			defer close(preloadDone)
			origPreload()
		}
		warmSystemFonts = func() {
			defer close(warmDone)
			warmCalls.Add(1)
		}

		clientPipe, serverPipe := net.Pipe()
		var dialCalls atomic.Int32
		guiDial = func(session string, restart bool) (*proto.Conn, proto.StateMsg, error) {
			if dialCalls.Add(1) > 1 {
				return nil, proto.StateMsg{}, incompatible{proto.Version - 1}
			}
			select {
			case <-themeDuringDial:
			case <-time.After(5 * time.Second):
				t.Error("default fonts did not preload during guiDial")
			}
			if warmCalls.Load() != 0 {
				t.Error("warmSystemFonts ran before the raise check")
			}
			st := model.State{
				Sessions: []model.Session{{ID: "s1", Name: "work", Windows: 0}},
			}
			return proto.NewConn(clientPipe), proto.StateMsg{State: st}, nil
		}
		runApp = func(ab app.Backend) error {
			if b, ok := ab.(*backend); ok {
				b.redial = nil
				serverPipe.Close()
				<-b.done
			}
			return nil
		}

		t.Cleanup(func() {
			for _, ch := range []chan struct{}{preloadDone, warmDone} {
				select {
				case <-ch:
				case <-time.After(time.Second):
				}
			}
			serverPipe.Close()
			guiDial = origDial
			preloadFonts = origPreload
			preloadTheme = origTheme
			warmSystemFonts = origWarm
			runApp = origApp
		})

		if err := runGUI("work"); err != nil {
			t.Fatalf("runGUI: %v", err)
		}
		<-preloadDone
		<-warmDone

		if got := themeCalls.Load(); got != 1 {
			t.Errorf("preloadTheme calls = %d, want 1", got)
		}
		if got := warmCalls.Load(); got != 1 {
			t.Errorf("warmSystemFonts calls = %d, want 1", got)
		}
	})

	t.Run("custom_preloads_after_raise_check", func(t *testing.T) {
		setupGUITestEnv(t, "[font]\nui_family = \"Inter\"\n")

		origDial := guiDial
		origPreload := preloadFonts
		origTheme := preloadTheme
		origWarm := warmSystemFonts
		origApp := runApp

		preloadDone := make(chan struct{})
		postPreloadDone := make(chan struct{})
		warmDone := make(chan struct{})
		var themeCalls, warmCalls atomic.Int32
		var sawCustom atomic.Bool

		preloadTheme = func(c config.Theme, f config.Font) {
			themeCalls.Add(1)
			if theme.UsesSystemFonts(f) {
				sawCustom.Store(true)
			}
			close(postPreloadDone)
		}
		preloadFonts = func() {
			defer close(preloadDone)
			origPreload()
		}
		warmSystemFonts = func() {
			defer close(warmDone)
			warmCalls.Add(1)
		}

		clientPipe, serverPipe := net.Pipe()
		var dialCalls atomic.Int32
		guiDial = func(session string, restart bool) (*proto.Conn, proto.StateMsg, error) {
			if dialCalls.Add(1) > 1 {
				return nil, proto.StateMsg{}, incompatible{proto.Version - 1}
			}
			select {
			case <-preloadDone:
			case <-time.After(5 * time.Second):
				t.Error("preloadFonts did not finish during guiDial")
			}
			if got := themeCalls.Load(); got != 0 {
				t.Errorf("custom fonts preloaded %d times before raise check, want 0", got)
			}
			if got := warmCalls.Load(); got != 0 {
				t.Errorf("warmSystemFonts ran %d times before raise check, want 0", got)
			}
			st := model.State{
				Sessions: []model.Session{{ID: "s1", Name: "work", Windows: 0}},
			}
			return proto.NewConn(clientPipe), proto.StateMsg{State: st}, nil
		}
		runApp = func(ab app.Backend) error {
			if b, ok := ab.(*backend); ok {
				b.redial = nil
				serverPipe.Close()
				<-b.done
			}
			return nil
		}

		t.Cleanup(func() {
			for _, ch := range []chan struct{}{preloadDone, warmDone, postPreloadDone} {
				select {
				case <-ch:
				case <-time.After(time.Second):
				}
			}
			serverPipe.Close()
			guiDial = origDial
			preloadFonts = origPreload
			preloadTheme = origTheme
			warmSystemFonts = origWarm
			runApp = origApp
		})

		if err := runGUI("work"); err != nil {
			t.Fatalf("runGUI: %v", err)
		}
		<-warmDone
		<-postPreloadDone

		if got := themeCalls.Load(); got != 1 || !sawCustom.Load() {
			t.Errorf("post-raise preloadTheme calls = %d (sawCustom=%v), want 1 (true)", got, sawCustom.Load())
		}
		if got := warmCalls.Load(); got != 1 {
			t.Errorf("warmSystemFonts calls = %d, want 1", got)
		}
	})
}
