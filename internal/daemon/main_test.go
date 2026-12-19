package daemon

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/testenv"
)

// No test reaches the user's own state, config or daemon. Local time is
// UTC, which the Codex screens the tests feed assume.
func TestMain(m *testing.M) {
	if mode := os.Getenv("PITWALL_FAKE_DOCTOR"); mode != "" {
		os.Exit(fakeDoctor(mode))
	}
	// why: set once, never swapped back; a daemon's pending save timer
	// reads time.Local after its test returns.
	time.Local = time.UTC
	replyDelay.set(0)
	imageWait.set(0)
	answerWait.set(0)
	testenv.Main(m, func() {
		if runtime.GOOS != "windows" {
			// Provider discovery must not run the developer's login profile.
			os.Setenv("SHELL", "/bin/false")
		}
	})
}

// parallel runs t beside the package's other parallel tests, except on
// Windows, where Git-heavy tests side by side overran their deadlines.
func parallel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Parallel()
	}
}
