package e2e_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/quanticstudios/pitwall/internal/testenv"
)

// binDir holds binaries the tests build, inside the test environment's
// directory, which goes with it.
var binDir string

// No test reaches the user's own state, config or daemon. Run as
// "echoer <name>", the binary is echoer's program instead.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "echoer" {
		runEchoer(os.Args[2])
		os.Exit(0)
	}
	testenv.Main(m, func() {
		binDir = filepath.Dir(os.Getenv("XDG_STATE_HOME"))
	})
}
