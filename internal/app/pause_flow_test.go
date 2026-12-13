package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
)

func TestEnrichVMListStatesAndPopulatePauseDetail(t *testing.T) {
	runDir := t.TempDir()
	stopDir := t.TempDir()

	pid := 4242
	if err := reims.WritePausedState(runDir, pid); err != nil {
		t.Fatalf("WritePausedState(runDir): %v", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "qemu.pid"), []byte("4242\n"), 0o644); err != nil {
		t.Fatalf("write qemu.pid: %v", err)
	}
	if err := reims.WritePausedState(stopDir, 9999); err != nil {
		t.Fatalf("WritePausedState(stopDir): %v", err)
	}

	vms := []reims.VMListItem{
		{Name: "mac-paused", Dir: runDir, PID: &pid, State: "running"},
		{Name: "mac-stopped", Dir: stopDir, State: "stopped"},
	}
	enrichVMListStates(vms)

	if vms[0].State != "paused" {
		t.Fatalf("vms[0].State = %q, want paused", vms[0].State)
	}
	if vms[1].State != "stopped" {
		t.Fatalf("vms[1].State = %q, want stopped", vms[1].State)
	}
	if _, ok := reims.ReadPausedState(stopDir); ok {
		t.Fatal("stale paused marker in stopDir was not cleared")
	}

	a := &App{cfg: &config.Config{DataRoot: t.TempDir()}}
	det := reims.VMDetail{Name: "mac-paused", State: "running", Directory: runDir}
	a.populatePauseDetail(&det)
	if det.State != "paused" {
		t.Fatalf("populatePauseDetail State = %q, want paused", det.State)
	}
}
