package model

import (
	"testing"
	"time"
)

func TestMachineLoadHasData(t *testing.T) {
	var nilLoad *MachineLoad
	if nilLoad.HasData() {
		t.Error("nil MachineLoad reported HasData")
	}
	if (&MachineLoad{CPU: -1, Mem: -1, DiskFree: -1}).HasData() {
		t.Error("all-unknown MachineLoad reported HasData")
	}
	for _, l := range []MachineLoad{
		{CPU: 0, Mem: -1, DiskFree: -1},
		{CPU: -1, Mem: 0, DiskFree: -1},
		{CPU: -1, Mem: -1, DiskFree: 0},
	} {
		if !l.HasData() {
			t.Errorf("%+v: HasData = false, want true", l)
		}
	}
}

func TestMachineLoadAlerts(t *testing.T) {
	for _, tc := range []struct {
		name string
		load *MachineLoad
		want LoadAlert
	}{
		{"nil", nil, 0},
		{"unknown", &MachineLoad{CPU: -1, Mem: -1, DiskFree: -1}, 0},
		{"healthy", &MachineLoad{CPU: 40, Mem: 60, DiskFree: 50}, 0},
		{"at boundary", &MachineLoad{CPU: 95, Mem: 90, DiskFree: 5}, 0},
		{"mem over 90", &MachineLoad{CPU: 20, Mem: 91, DiskFree: 40}, LoadAlertMem},
		{"disk under 5", &MachineLoad{CPU: 20, Mem: 40, DiskFree: 4}, LoadAlertDisk},
		{"disk zero", &MachineLoad{CPU: 20, Mem: 40, DiskFree: 0}, LoadAlertDisk},
		{"cpu pegged", &MachineLoad{CPU: 98, Mem: 40, DiskFree: 40, CPUPegged: true}, LoadAlertCPU},
		{"all three", &MachineLoad{CPU: 99, Mem: 95, DiskFree: 2, CPUPegged: true}, LoadAlertCPU | LoadAlertMem | LoadAlertDisk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.load.Alerts(); got != tc.want {
				t.Errorf("Alerts() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadTrackerCPUPegged(t *testing.T) {
	var tr LoadTracker
	t0 := time.Unix(1_700_000_000, 0)

	// Sustained >= 95% for under a minute does not trip CPUPegged.
	got := tr.Update(95, 50, 40, t0)
	if got.CPUPegged {
		t.Fatal("CPUPegged at 0s")
	}
	got = tr.Update(99, 50, 40, t0.Add(59*time.Second))
	if got.CPUPegged {
		t.Fatal("CPUPegged at 59s")
	}
	// Reaching 1 minute trips CPUPegged.
	got = tr.Update(95, 50, 40, t0.Add(time.Minute))
	if !got.CPUPegged || got.Alerts() != LoadAlertCPU {
		t.Fatalf("at 60s: %+v, alerts %v", got, got.Alerts())
	}
	// Dropping below 95% clears immediately and resets the window.
	got = tr.Update(94, 50, 40, t0.Add(65*time.Second))
	if got.CPUPegged {
		t.Fatal("CPUPegged did not clear at 94%")
	}
	// Spiking again starts a fresh 1-minute window.
	got = tr.Update(100, 50, 40, t0.Add(70*time.Second))
	if got.CPUPegged {
		t.Fatal("CPUPegged immediately after restart")
	}
	got = tr.Update(100, 50, 40, t0.Add(129*time.Second))
	if got.CPUPegged {
		t.Fatal("CPUPegged at 59s of second streak")
	}
	got = tr.Update(100, 50, 40, t0.Add(130*time.Second))
	if !got.CPUPegged {
		t.Fatal("CPUPegged did not trigger at 60s of second streak")
	}
	// Unknown CPU (-1) resets the streak.
	got = tr.Update(-1, 50, 40, t0.Add(135*time.Second))
	if got.CPUPegged {
		t.Fatal("unknown CPU kept CPUPegged")
	}
}
