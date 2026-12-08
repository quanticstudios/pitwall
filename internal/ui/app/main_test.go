package app

import (
	"context"
	"os"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/testenv"
)

// The switcher is hidden in builds; its tests run with it shown.
func TestMain(m *testing.M) {
	config.SwitcherHidden = false
	aide, conventional = config.Preset("aide"), config.Preset("conventional")
	// The side panel never reads a real session file here.
	watchFeed = func(context.Context, model.Provider, string, func(flow.Feed)) {}
	// why: fakeHome is read at init, before testenv moves HOME.
	testenv.Main(m, func() { fakeHome, _ = os.UserHomeDir() })
}
