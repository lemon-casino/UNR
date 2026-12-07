package app

import (
	"context"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/osicons"
)

const (
	windowIconPollInterval  = 120 * time.Millisecond
	windowIconWatchTimeout  = 12 * time.Second
	windowIconConfirmDelay  = 600 * time.Millisecond
)

// setProcessWindowIconFn allows tests to stub Win32 WM_SETICON delivery.
var setProcessWindowIconFn = host.SetProcessWindowIcon

func (a *App) osIconCacheDir() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil || strings.TrimSpace(a.cfg.DataRoot) == "" {
		return ""
	}
	return a.cfg.XDGCacheDir()
}

// applyVMWindowIcon applies the bundled per-OS Windows icon (for example,
// Linux's multi-DPI .ico) to pid's QEMU display window(s). Returns true when
// no override is needed or when at least one window was updated/already synced.
func (a *App) applyVMWindowIcon(pid int, osKind string) bool {
	if pid <= 0 || !osicons.Has(osKind) {
		return false
	}
	cacheDir := a.osIconCacheDir()
	if cacheDir == "" {
		return false
	}
	icoPath, ok, err := osicons.Materialize(cacheDir, osKind)
	if err != nil || !ok {
		return false
	}
	return setProcessWindowIconFn(uint32(pid), icoPath)
}

// watchVMWindowIcon polls briefly right after a VM starts so the OS-specific
// icon is applied as soon as QEMU creates its SDL window, then re-applies once
// after a short settle delay in case SDL finishes late initialization.
func (a *App) watchVMWindowIcon(ctx context.Context, osKind string, pid int) {
	if pid <= 0 || !osicons.Has(osKind) {
		return
	}
	if _, loaded := a.windowIconWatchers.LoadOrStore(pid, struct{}{}); loaded {
		return
	}
	defer a.windowIconWatchers.Delete(pid)

	if ctx == nil {
		ctx = context.Background()
	}
	watchCtx, cancel := context.WithTimeout(ctx, windowIconWatchTimeout)
	defer cancel()

	if a.applyVMWindowIcon(pid, osKind) {
		select {
		case <-watchCtx.Done():
			return
		case <-time.After(windowIconConfirmDelay):
			a.applyVMWindowIcon(pid, osKind)
			return
		}
	}

	ticker := time.NewTicker(windowIconPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-watchCtx.Done():
			return
		case <-ticker.C:
			if a.applyVMWindowIcon(pid, osKind) {
				select {
				case <-watchCtx.Done():
				case <-time.After(windowIconConfirmDelay):
					a.applyVMWindowIcon(pid, osKind)
				}
				return
			}
		}
	}
}

// applyRunningVMWindowIcons ensures every running VM with a bundled custom OS
// icon displays it in its title bar and Windows taskbar. Already-synced windows
// short-circuit via WM_GETICON; newly booting VMs whose SDL window has not
// appeared yet are handed off to a short background watcher.
func (a *App) applyRunningVMWindowIcons(ctx context.Context, vms []reims.VMListItem) {
	for _, vm := range vms {
		if vm.State != "running" || vm.PID == nil || *vm.PID <= 0 {
			continue
		}
		if !osicons.Has(vm.OSKind) {
			continue
		}
		pid := *vm.PID
		if !a.applyVMWindowIcon(pid, vm.OSKind) {
			go a.watchVMWindowIcon(ctx, vm.OSKind, pid)
		}
	}
}
