package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

func TestEnrichVMListStatesAndPopulateSuspendDetail(t *testing.T) {
	suspendedDir := t.TempDir()
	stoppedDir := t.TempDir()

	if err := os.WriteFile(reims.SuspendStatePath(suspendedDir)+".tmp", []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(suspendedDir, "disk.qcow2")
	for _, path := range []string{media, filepath.Join(suspendedDir, "vm.toml")} {
		if err := os.WriteFile(path, []byte("state"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reims.SealSuspend(
		reims.VMDetail{Name: "mac-a", Directory: suspendedDir, CPUs: 8, Memory: "8G", Graphics: "reims-vgpu"},
		rt.Installed{Commit: "3731afd"},
		[]string{media},
	); err != nil {
		t.Fatal(err)
	}

	vms := []reims.VMListItem{
		{Name: "mac-a", Dir: suspendedDir, State: "stopped"},
		{Name: "mac-b", Dir: stoppedDir, State: "stopped"},
		{Name: "mac-c", Dir: suspendedDir, State: "running"},
	}
	enrichVMListStates(vms)
	if vms[0].State != "suspended" {
		t.Fatalf("mac-a state = %q, want suspended", vms[0].State)
	}
	if vms[1].State != "stopped" {
		t.Fatalf("mac-b state = %q, want stopped", vms[1].State)
	}
	if vms[2].State != "running" {
		t.Fatalf("running VM must stay running, got %q", vms[2].State)
	}

	a := &App{}
	det := reims.VMDetail{Name: "mac-a", Directory: suspendedDir, State: "stopped"}
	a.populateSuspendDetail(&det)
	if det.State != "suspended" || det.SuspendInfo == nil || det.SuspendInfo.VMStateSize != 10 {
		t.Fatalf("populateSuspendDetail failed: %+v", det)
	}
	if !a.isVMSuspended(det) {
		t.Fatal("expected isVMSuspended=true")
	}
}

func TestStripLegacyManagedExtraArgsStripsIncomingDefer(t *testing.T) {
	got := stripLegacyManagedExtraArgs("-machine kernel-irqchip=on -incoming defer")
	if got != "-machine kernel-irqchip=on" {
		t.Fatalf("stripLegacyManagedExtraArgs = %q", got)
	}
}

func TestSuspendProgressPercentTracksRemainingAcrossSparseRAM(t *testing.T) {
	cases := []struct {
		name string
		prog qmp.MigrateProgress
		pct  int
		ok   bool
	}{
		{"setup", qmp.MigrateProgress{Status: "setup"}, 0, false},
		{"active sparse", qmp.MigrateProgress{Status: "active", Transferred: 400, Remaining: 1000, Total: 2000}, 50, true},
		{"device stage caps below 100", qmp.MigrateProgress{Status: "device", Transferred: 1080, Remaining: 0, Total: 2000}, 99, true},
		{"completed always 100", qmp.MigrateProgress{Status: "completed", Transferred: 1080, Remaining: 0, Total: 2000}, 100, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pct, ok := suspendProgressPercent(tc.prog)
			if pct != tc.pct || ok != tc.ok {
				t.Fatalf("suspendProgressPercent(%+v) = (%d, %t), want (%d, %t)", tc.prog, pct, ok, tc.pct, tc.ok)
			}
		})
	}
}
