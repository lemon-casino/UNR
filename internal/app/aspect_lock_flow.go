package app

import (
	"context"
	"log"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

type nativeAspectLock struct {
	pid       int
	createdAt int64
	startedAt time.Time
}

type cachedAspectLockResolution struct {
	pid        int
	ratioW     int
	ratioH     int
	ok         bool
	errMessage string
}

func vmRunningPID(vm reims.VMListItem) int {
	if vm.State == "running" && vm.PID != nil && *vm.PID > 0 {
		return *vm.PID
	}
	return 0
}

func isBuiltinMacOSVM(vm reims.VMListItem) bool {
	return vm.DriverID == "" || vm.DriverID == driver.BuiltinReimsMacOSDriverID
}

func newPendingAspectLock(enabled bool) PendingChange {
	return PendingChange{Field: "lock_aspect_ratio", From: "true", To: strconv.FormatBool(enabled)}
}

func (a *App) beginAspectLockLaunch(name string) {
	a.mu.Lock()
	if a.aspectLockStarting == nil {
		a.aspectLockStarting = make(map[string]*bool)
	}
	a.aspectLockStarting[name] = nil
	a.mu.Unlock()
	a.syncAspectLockTargets()
}

func (a *App) finishAspectLockLaunch(name string, nativeWindowAspectLock bool, err error) {
	a.mu.Lock()
	changedDuringLaunch := a.aspectLockStarting[name]
	delete(a.aspectLockStarting, name)
	if err == nil {
		delete(a.nativeAspectLocks, name)
		delete(a.aspectLockResolutions, name)
		if nativeWindowAspectLock {
			if a.nativeAspectLocks == nil {
				a.nativeAspectLocks = make(map[string]nativeAspectLock)
			}
			a.nativeAspectLocks[name] = nativeAspectLock{startedAt: time.Now()}
		}
		a.setPendingAspectLockLocked(name, !nativeWindowAspectLock || changedDuringLaunch == nil || *changedDuringLaunch)
	}
	a.mu.Unlock()
	a.syncAspectLockTargets()
}

// observeNativeAspectLocks reconciles the polled VM list with any recent launch
// that enabled native runtime window-aspect-lock.
func (a *App) observeNativeAspectLocks(vms []reims.VMListItem, sampledAt time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	seen := make(map[string]struct{}, len(vms))
	for _, vm := range vms {
		if !isBuiltinMacOSVM(vm) {
			continue
		}
		seen[vm.Name] = struct{}{}
		pid := 0
		if vm.PID != nil {
			pid = *vm.PID
		}
		a.nativeAspectLockedLocked(vm.Name, vm.Dir, vm.State, pid, sampledAt)
	}
	for name, native := range a.nativeAspectLocks {
		if _, listed := seen[name]; listed {
			continue
		}
		if _, starting := a.aspectLockStarting[name]; !starting && !sampledAt.Before(native.startedAt) {
			a.clearNativeAspectLockLocked(name, "")
		}
	}
}

func (a *App) nativeAspectLockedLocked(name, dir, state string, pid int, sampledAt time.Time) bool {
	native, tracked := a.nativeAspectLocks[name]
	if _, starting := a.aspectLockStarting[name]; starting || sampledAt.Before(native.startedAt) || dir == "" {
		return false
	}
	if state != "running" && state != "paused" {
		a.clearNativeAspectLockLocked(name, dir)
		return false
	}
	record, err := vmstart.ReadNativeAspectLockRuntime(dir)
	missingRecord := os.IsNotExist(err)
	if missingRecord {
		if !tracked {
			return false
		}
		record = vmstart.NativeAspectLockRuntime{PID: native.pid, CreatedAt: native.createdAt}
	} else if err != nil {
		log.Printf("[app] read native aspect lock record for %s: %v", name, err)
		a.clearNativeAspectLockLocked(name, dir)
		return false
	}
	if pid == 0 {
		filePID, pidErr := vmstart.ReadQEMUPID(dir)
		switch {
		case pidErr == nil:
			pid = filePID
		case os.IsNotExist(pidErr):
			if native.pid > 0 {
				pid = native.pid
			} else if !missingRecord && record.PID > 0 {
				pid = record.PID
			} else {
				return tracked && missingRecord
			}
		default:
			log.Printf("[app] read QEMU PID for %s: %v", name, pidErr)
			a.clearNativeAspectLockLocked(name, dir)
			return false
		}
	}
	binding := missingRecord && native.pid == 0
	if pid <= 0 || uint64(pid) > 1<<32-1 || (!binding && record.PID != pid) {
		a.clearNativeAspectLockLocked(name, dir)
		return false
	}
	lookup := host.ProcessCreateTime
	if a.aspectLockProcessCreateTime != nil {
		lookup = a.aspectLockProcessCreateTime
	}
	createdAt, ok := lookup(uint32(pid))
	if (runtime.GOOS == "windows" || a.aspectLockProcessCreateTime != nil) && (!ok || createdAt == 0 || (!binding && record.CreatedAt != createdAt)) {
		a.clearNativeAspectLockLocked(name, dir)
		return false
	}
	if binding {
		record = vmstart.NativeAspectLockRuntime{PID: pid, CreatedAt: createdAt}
		if err := vmstart.SaveNativeAspectLockRuntime(dir, record); err != nil {
			log.Printf("[app] save native aspect lock record for %s: %v", name, err)
		}
	}
	if a.nativeAspectLocks == nil {
		a.nativeAspectLocks = make(map[string]nativeAspectLock)
	}
	a.nativeAspectLocks[name] = nativeAspectLock{pid: record.PID, createdAt: record.CreatedAt, startedAt: native.startedAt}
	return true
}

func (a *App) clearNativeAspectLockLocked(name, dir string) {
	if dir != "" {
		if err := vmstart.ClearNativeAspectLockRuntime(dir); err != nil {
			log.Printf("[app] clear native aspect lock record for %s: %v", name, err)
		}
	}
	if _, tracked := a.nativeAspectLocks[name]; tracked {
		delete(a.nativeAspectLocks, name)
		a.setPendingAspectLockLocked(name, true)
	}
}

func (a *App) setPendingAspectLockLocked(name string, enabled bool) {
	if enabled && len(a.pendingChanges[name]) == 0 {
		return
	}
	pending := mergePendingChanges(a.pendingChanges[name], []PendingChange{newPendingAspectLock(enabled)})
	if len(pending) == 0 {
		delete(a.pendingChanges, name)
	} else {
		a.pendingChanges[name] = pending
	}
}

func (a *App) syncAspectLockTargets() map[string]bool {
	if runtime.GOOS != "windows" {
		return nil
	}
	a.aspectLockSyncMu.Lock()
	defer a.aspectLockSyncMu.Unlock()
	a.mu.Lock()
	vms := append([]reims.VMListItem(nil), a.lastVMs...)
	root := a.cfg.DataRoot
	a.mu.Unlock()
	targets := make(map[string]host.AspectLockTarget)
	livePIDs := make(map[string]int, len(vms))
	for _, vm := range vms {
		if pid := vmRunningPID(vm); pid > 0 {
			livePIDs[vm.Name] = pid
		}
		if target, ok := a.aspectLockTarget(vm); ok {
			targets[vm.Name] = target
		}
	}
	a.mu.Lock()
	if root != a.cfg.DataRoot {
		a.mu.Unlock()
		return nil
	}
	for name, cached := range a.aspectLockResolutions {
		if livePIDs[name] != cached.pid {
			delete(a.aspectLockResolutions, name)
		}
	}
	var active []host.AspectLockTarget
	activeKeys := make(map[string]bool, len(targets))
	for _, vm := range a.lastVMs {
		if target, ok := targets[vm.Name]; ok && vmRunningPID(vm) == int(target.PID) && !a.aspectLockSuppressedLocked(vm.Name, int(target.PID)) {
			active = append(active, target)
			activeKeys[vm.Name] = true
			a.clearPendingAspectLockEnableLocked(vm.Name)
		}
	}
	a.mu.Unlock()
	a.aspectLock.Sync(active)
	return activeKeys
}

func (a *App) clearPendingAspectLockEnableLocked(name string) {
	existing := a.pendingChanges[name]
	if len(existing) == 0 {
		return
	}
	for _, change := range existing {
		if change.Field == "lock_aspect_ratio" && change.From == "false" && change.To == "true" {
			pending := mergePendingChanges(existing, []PendingChange{{Field: "lock_aspect_ratio", From: "false", To: "false"}})
			if len(pending) == 0 {
				delete(a.pendingChanges, name)
			} else {
				a.pendingChanges[name] = pending
			}
			return
		}
	}
}

func (a *App) aspectLockTarget(vm reims.VMListItem) (host.AspectLockTarget, bool) {
	pid := vmRunningPID(vm)
	if !isBuiltinMacOSVM(vm) || pid == 0 {
		return host.AspectLockTarget{}, false
	}
	a.mu.Lock()
	suppressed := a.aspectLockSuppressedLocked(vm.Name, pid)
	cached, hasCached := a.aspectLockResolutions[vm.Name]
	a.mu.Unlock()
	if suppressed || !vmstart.ReadVMDisplay(vm.Dir).LockAspectRatio {
		return host.AspectLockTarget{}, false
	}
	if hasCached && cached.pid == pid && cached.errMessage == "" {
		if !cached.ok {
			return host.AspectLockTarget{}, false
		}
		return host.AspectLockTarget{PID: uint32(pid), RatioW: cached.ratioW, RatioH: cached.ratioH}, true
	}
	resolution, err := a.macOSAspectLockResolution(vm.Name)
	if err != nil {
		msg := err.Error()
		a.mu.Lock()
		prev := a.aspectLockResolutions[vm.Name]
		if a.aspectLockResolutions == nil {
			a.aspectLockResolutions = make(map[string]cachedAspectLockResolution)
		}
		a.aspectLockResolutions[vm.Name] = cachedAspectLockResolution{pid: pid, errMessage: msg}
		a.mu.Unlock()
		if prev.pid != pid || prev.errMessage != msg {
			log.Printf("[app] read %s display settings for aspect lock: %v", vm.Name, err)
		}
		return host.AspectLockTarget{}, false
	}
	w, h, ok := host.ParseResolution(resolution)
	a.mu.Lock()
	if a.aspectLockResolutions == nil {
		a.aspectLockResolutions = make(map[string]cachedAspectLockResolution)
	}
	a.aspectLockResolutions[vm.Name] = cachedAspectLockResolution{pid: pid, ratioW: w, ratioH: h, ok: ok}
	a.mu.Unlock()
	return host.AspectLockTarget{PID: uint32(pid), RatioW: w, RatioH: h}, ok
}

func (a *App) aspectLockSuppressedLocked(name string, pid int) bool {
	if _, starting := a.aspectLockStarting[name]; starting || a.transitions[name] == "stopping" || a.transitions[name] == "suspending" || a.stoppingVMs[name] > 0 {
		return true
	}
	for vmName, native := range a.nativeAspectLocks {
		if vmName == name || (pid > 0 && native.pid == pid) {
			return true
		}
	}
	return false
}

func (a *App) populateMacOSDisplaySettings(detail *reims.VMDetail, pid int, sampledAt time.Time) {
	display := vmstart.ReadVMDisplay(detail.Directory)
	detail.AutoResolution = vmstart.SupportsAutoResolution(detail.Graphics) && display.AutoResolution
	detail.LockAspectRatio = vmstart.SupportsAspectLock(detail.Graphics) && display.LockAspectRatio
	a.mu.Lock()
	if pid == 0 {
		for _, vm := range a.lastVMs {
			if vm.Name == detail.Name && vm.PID != nil && *vm.PID > 0 {
				pid = *vm.PID
				break
			}
		}
	}
	detail.NativeWindowAspectLock = a.nativeAspectLockedLocked(detail.Name, detail.Directory, detail.State, pid, sampledAt)
	a.mu.Unlock()
}

func (a *App) macOSAspectLockResolution(name string) (string, error) {
	c, err := a.client()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
	defer cancel()
	detail, err := c.Show(ctx, name)
	if err != nil {
		return "", err
	}
	if detail.State != "running" || !vmstart.SupportsAspectLock(detail.Graphics) {
		return "", nil
	}
	return detail.Resolution, nil
}
