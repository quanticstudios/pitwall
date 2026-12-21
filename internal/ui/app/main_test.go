package app

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/skillshare"
	"github.com/quanticstudios/pitwall/internal/testenv"
)

var errSkillshareMocked = errors.New("skillshare is mocked in tests")

// The switcher is hidden in builds; its tests run with it shown.
func TestMain(m *testing.M) {
	config.SwitcherHidden = false
	aide, conventional = config.Preset("aide"), config.Preset("conventional")
	// The side panel never reads a real session file here.
	watchFeed = func(context.Context, model.Provider, string, func(flow.Feed)) {}
	// The New task dialog never asks the real Linear, whatever key the shell has.
	listLinear = func(context.Context) ([]forge.Issue, error) { return nil, forge.ErrNoLinear }
	// UI tests never look up or execute the real skillshare CLI on PATH.
	skillshare.Default = skillshare.Client{
		Run: func(context.Context, string, ...string) skillshare.Result {
			return skillshare.Result{Stderr: errSkillshareMocked.Error(), Code: -1}
		},
		Clone:     func(context.Context, string, string, string) error { return errSkillshareMocked },
		FS:        func(string) ([]byte, error) { return nil, os.ErrNotExist },
		Dir:       func(string) ([]string, error) { return nil, os.ErrNotExist },
		Installed: func() bool { return false },
		Git:       func(context.Context, string, ...string) (string, error) { return "", errSkillshareMocked },
	}
	// why: fakeHome is read at init, before testenv moves HOME.
	testenv.Main(m, func() { fakeHome, _ = os.UserHomeDir() })
}

func TestMainMocksSkillshare(t *testing.T) {
	if skillshare.Default.Installed() {
		t.Fatal("skillshare.Default reports installed in UI tests")
	}
	r := skillshare.Default.Serve(context.Background(), skillshare.Call{Op: skillshare.OpRead, Name: "list", Scope: skillshare.Global}, nil)
	if r.Result.Code == 0 || r.Result.Stderr != errSkillshareMocked.Error() {
		t.Fatalf("skillshare.Default.Serve ran unmocked: %+v", r.Result)
	}
}
