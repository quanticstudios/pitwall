//go:build !android

package mobile

import (
	"net/http/httptest"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/io/input"

	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// TestRemoveMachineUnpairs: removing a machine in Machines also ends the
// phone's pairing there, so the computer no longer lists it.
func TestRemoveMachineUnpairs(t *testing.T) { removeMachine(t, false) }

// TestRemoveRevokedMachine: removing a machine whose pitwall already revoked
// this phone is no failure, so the app does not ask to revoke it there.
func TestRemoveRevokedMachine(t *testing.T) { removeMachine(t, true) }

func removeMachine(t *testing.T, revoked bool) {
	srv := &remote.Server{Dir: t.TempDir(), Items: func() []remote.Item { return nil }}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	code, err := remote.Pair(srv.Dir, "pixel", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	creds, err := phone.Pair(t.Context(), ts.URL+"/", code, "")
	if err != nil {
		t.Fatal(err)
	}
	if revoked {
		devs, _ := remote.Devices(srv.Dir)
		if _, err := remote.Revoke(srv.Dir, devs[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	ms := []phone.Machine{{ID: "d", Name: "desktop", Creds: creds}}
	a := &App{th: Theme(), dir: t.TempDir(), w: new(app.Window), ui: make(chan func(), 16), machines: true,
		fleet: phone.NewFleet(ms), links: map[string]*link{"d": {m: ms[0], online: true, conn: new(phone.Conn)}}}
	now := time.Now()
	var r input.Router
	a.mach.expanded = "d"
	runShellFrame(a, &r, now)
	a.mach.remove["d"].Click()
	runShellFrame(a, &r, now)
	a.mach.remove["d"].Click()
	runShellFrame(a, &r, now)
	if a.fleet != nil { // the last machine gone, the app goes back to pairing
		t.Fatalf("machine not removed: %+v", a.fleet.Machines)
	}
	select {
	case f := <-a.ui:
		f()
	case <-time.After(5 * time.Second):
		t.Fatal("no unpair call came back")
	}
	if devs, _ := remote.Devices(srv.Dir); len(devs) != 0 {
		t.Fatalf("the computer still lists %+v", devs)
	}
	if a.list.note != "" || a.pair.note != "" {
		t.Fatalf("notes %q / %q", a.list.note, a.pair.note)
	}
}
