//go:build linux

package config

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestParsePortalColorScheme(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  any
		want ColorScheme
	}{
		{"dark uint32", uint32(1), SchemeDark},
		{"light uint32", uint32(2), SchemeLight},
		{"no preference", uint32(0), SchemeUnknown},
		{"variant dark", dbus.MakeVariant(uint32(1)), SchemeDark},
		{"nested variant light", dbus.MakeVariant(dbus.MakeVariant(uint32(2))), SchemeLight},
		{"int32 light", int32(2), SchemeLight},
		{"wrong type", "dark", SchemeUnknown},
		{"out of range", uint32(9), SchemeUnknown},
	} {
		if got := parsePortalColorScheme(tc.val); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWatchPortalSignals(t *testing.T) {
	stop := make(chan struct{})
	signals := make(chan *dbus.Signal, 4)
	fired := make(chan struct{}, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPortalSignals(stop, signals, func() { fired <- struct{}{} })
	}()

	// Unrelated namespace/key should not trigger.
	signals <- &dbus.Signal{Body: []any{"org.freedesktop.appearance", "accent-color", dbus.MakeVariant(uint32(1))}}
	signals <- &dbus.Signal{Body: []any{"org.other.ns", "color-scheme", dbus.MakeVariant(uint32(2))}}
	select {
	case <-fired:
		t.Fatal("unrelated signal fired changed callback")
	case <-time.After(120 * time.Millisecond):
	}

	// Matching color-scheme signal triggers once after debounce.
	signals <- &dbus.Signal{Body: []any{portalNamespace, portalKey, dbus.MakeVariant(uint32(2))}}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for portal color-scheme callback")
	}

	close(stop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchPortalSignals did not exit on stop")
	}
}

// fakePortal answers portal Settings calls without a bus. A nil reply stalls
// the call until its context ends, the way a hung portal does.
type fakePortal struct {
	dbus.BusObject
	replies map[string]*dbus.Call
	expired []bool // per call: was the context already done on entry
}

func (f *fakePortal) CallWithContext(ctx context.Context, method string, _ dbus.Flags, _ ...any) *dbus.Call {
	f.expired = append(f.expired, ctx.Err() != nil)
	if c := f.replies[method]; c != nil {
		return c
	}
	<-ctx.Done()
	return &dbus.Call{Err: ctx.Err()}
}

func TestReadPortalColorScheme(t *testing.T) {
	dark := &dbus.Call{Body: []any{dbus.MakeVariant(uint32(1))}}
	light := &dbus.Call{Body: []any{dbus.MakeVariant(dbus.MakeVariant(uint32(2)))}}
	noMethod := &dbus.Call{Err: errors.New("no such method")}
	for _, tc := range []struct {
		name    string
		replies map[string]*dbus.Call
		want    ColorScheme
	}{
		{"ReadOne", map[string]*dbus.Call{portalSettings + ".ReadOne": dark}, SchemeDark},
		{"Read fallback", map[string]*dbus.Call{portalSettings + ".ReadOne": noMethod, portalSettings + ".Read": light}, SchemeLight},
		{"no answer", map[string]*dbus.Call{portalSettings + ".ReadOne": noMethod, portalSettings + ".Read": noMethod}, SchemeUnknown},
	} {
		f := &fakePortal{replies: tc.replies}
		if got := readPortalColorScheme(context.Background(), f); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestReadPortalColorSchemeStalledPortal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	f := &fakePortal{}
	done := make(chan ColorScheme, 1)
	go func() { done <- readPortalColorScheme(ctx, f) }()
	select {
	case got := <-done:
		if got != SchemeUnknown {
			t.Fatalf("stalled portal: got %v, want unknown", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readPortalColorScheme did not give up on a stalled portal")
	}
	// One deadline covers both reads: Read must not get a fresh wait.
	if len(f.expired) != 2 || f.expired[0] || !f.expired[1] {
		t.Fatalf("calls saw expired contexts %v, want [false true]", f.expired)
	}
}
