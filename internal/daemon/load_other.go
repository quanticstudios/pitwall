//go:build !linux

package daemon

import (
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

func newLinuxLoadSampler() *loadSampler { return nil }

// defaultLoadSampler returns nil off Linux so peers report unknown load and
// show nothing.
func defaultLoadSampler() func(time.Time) (model.MachineLoad, error) {
	return nil
}
