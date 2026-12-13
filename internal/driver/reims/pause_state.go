package reims

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PausedStateFileName records the live QEMU PID of an in-RAM QMP-paused VM so
// list/detail polls can distinguish "paused" from "running" in O(1) disk stat
// time without contending for QEMU's single-client QMP socket.
const PausedStateFileName = ".lemon-unr-paused"

// PausedState is persisted inside <vmDir>/.lemon-unr-paused while a VM is paused via QMP.
type PausedState struct {
	PID      int    `json:"pid"`
	PausedAt string `json:"paused_at"`
}

// PausedStatePath returns the sidecar path for a VM's in-RAM pause record.
func PausedStatePath(vmDir string) string {
	return filepath.Join(vmDir, PausedStateFileName)
}

// WritePausedState atomically records that pid is paused in RAM inside vmDir.
func WritePausedState(vmDir string, pid int) error {
	vmDir = strings.TrimSpace(vmDir)
	if vmDir == "" || pid <= 0 {
		return nil
	}
	rec := PausedState{
		PID:      pid,
		PausedAt: time.Now().UTC().Format(time.RFC3339),
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	target := PausedStatePath(vmDir)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ClearPausedState removes any in-RAM pause record in vmDir.
func ClearPausedState(vmDir string) error {
	vmDir = strings.TrimSpace(vmDir)
	if vmDir == "" {
		return nil
	}
	target := PausedStatePath(vmDir)
	_ = os.Remove(target + ".tmp")
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ReadPausedState reads the current in-RAM pause record in vmDir, if present.
func ReadPausedState(vmDir string) (PausedState, bool) {
	vmDir = strings.TrimSpace(vmDir)
	if vmDir == "" {
		return PausedState{}, false
	}
	b, err := os.ReadFile(PausedStatePath(vmDir))
	if err != nil {
		return PausedState{}, false
	}
	var st PausedState
	if err := json.Unmarshal(b, &st); err != nil || st.PID <= 0 {
		return PausedState{}, false
	}
	return st, true
}

// IsPausedForPID reports whether vmDir has an active in-RAM pause marker
// matching pid. Stale markers for exited or replaced PIDs are cleaned up
// automatically so a crashed or restarted VM never sticks in "paused".
func IsPausedForPID(vmDir string, pid int) bool {
	vmDir = strings.TrimSpace(vmDir)
	if vmDir == "" {
		return false
	}
	if pid <= 0 {
		_ = ClearPausedState(vmDir)
		return false
	}
	st, ok := ReadPausedState(vmDir)
	if !ok {
		return false
	}
	if st.PID != pid {
		_ = ClearPausedState(vmDir)
		return false
	}
	return true
}
