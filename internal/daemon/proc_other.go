//go:build !linux && !darwin

package daemon

import (
	"net"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// Windows panes report no foreground group, so detect never reaches these.

func procSession(int) int                       { return 0 }
func procIdentify(int) (model.Provider, string) { return "", "" }
func readComm(int) string                       { return "" }
func procParent(int) (int, int)                 { return 0, 0 }
func procStart(int) time.Time                   { return time.Time{} }
func procBusy(int, string) bool                 { return true }
func peerPID(net.Conn) int                      { return 0 }
func exeOf(int) string                          { return "" }
