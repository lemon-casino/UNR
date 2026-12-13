package reims

import (
	"os"
	"testing"
)

func TestPausedStateLifecycleAndStaleCleanup(t *testing.T) {
	dir := t.TempDir()
	if IsPausedForPID(dir, 1234) {
		t.Fatal("fresh dir reported paused")
	}
	if err := WritePausedState(dir, 1234); err != nil {
		t.Fatalf("WritePausedState: %v", err)
	}
	if !IsPausedForPID(dir, 1234) {
		t.Fatal("IsPausedForPID(1234) = false, want true")
	}
	// A new QEMU PID must automatically purge the stale marker from an older run.
	if IsPausedForPID(dir, 5678) {
		t.Fatal("IsPausedForPID(5678) = true for mismatched PID, want false")
	}
	if _, err := os.Stat(PausedStatePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("stale paused marker still exists after PID mismatch: %v", err)
	}

	if err := WritePausedState(dir, 9999); err != nil {
		t.Fatalf("WritePausedState(9999): %v", err)
	}
	if IsPausedForPID(dir, 0) {
		t.Fatal("IsPausedForPID(0) = true, want false")
	}
	if _, err := os.Stat(PausedStatePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("paused marker still exists after pid=0 cleanup: %v", err)
	}
}
