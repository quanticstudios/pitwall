package gitstat

import (
	"runtime"
	"testing"

	"github.com/quanticstudios/pitwall/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

// parallel runs t beside the package's other parallel tests, except on
// Windows, where Git-heavy tests side by side overran their deadlines.
func parallel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Parallel()
	}
}
