package app

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
)

func TestApplyRunningVMWindowIcons(t *testing.T) {
	root := t.TempDir()
	a := &App{
		cfg: &config.Config{DataRoot: root},
	}

	orig := setProcessWindowIconFn
	defer func() { setProcessWindowIconFn = orig }()

	var calledPID atomic.Uint32
	var calledPath atomic.Value
	setProcessWindowIconFn = func(pid uint32, icoPath string) bool {
		calledPID.Store(pid)
		calledPath.Store(icoPath)
		return true
	}

	macPID := 1001
	linuxPID := 2002
	stoppedPID := 3003
	a.applyRunningVMWindowIcons(context.Background(), []reims.VMListItem{
		{Name: "mac-vm", State: "running", OSKind: "macos", PID: &macPID},
		{Name: "linux-vm", State: "running", OSKind: "linux", PID: &linuxPID},
		{Name: "linux-off", State: "stopped", OSKind: "linux", PID: &stoppedPID},
	})

	if got := calledPID.Load(); got != uint32(linuxPID) {
		t.Fatalf("calledPID = %d, want %d (only running Linux VM)", got, linuxPID)
	}
	wantPath := filepath.Join(root, "cache", "os-icons", "linux.ico")
	if got, _ := calledPath.Load().(string); got != wantPath {
		t.Fatalf("calledPath = %q, want %q", got, wantPath)
	}
}

func TestWatchVMWindowIconRetriesUntilWindowAppears(t *testing.T) {
	root := t.TempDir()
	a := &App{
		cfg: &config.Config{DataRoot: root},
	}

	orig := setProcessWindowIconFn
	defer func() { setProcessWindowIconFn = orig }()

	var attempts atomic.Int32
	setProcessWindowIconFn = func(pid uint32, icoPath string) bool {
		return attempts.Add(1) >= 3
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a.watchVMWindowIcon(ctx, "linux", 4242)

	// 2 misses + 1 hit + 1 confirmation pass = 4 calls.
	if got := attempts.Load(); got != 4 {
		t.Fatalf("attempts = %d, want 4", got)
	}
}
