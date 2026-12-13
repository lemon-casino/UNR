package app

import (
	"fmt"
	"os"
	"time"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/qemu"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	"github.com/lemon-casino/UNR/internal/qmp"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func enrichVMListStates(vms []reims.VMListItem) {
	for i := range vms {
		if vms[i].State == "running" && vms[i].PID != nil && reims.IsPausedForPID(vms[i].Dir, *vms[i].PID) {
			vms[i].State = "paused"
			continue
		}
		if vms[i].State == "stopped" {
			_ = reims.ClearPausedState(vms[i].Dir)
			if reims.HasSuspendState(vms[i].Dir) {
				vms[i].State = "suspended"
			}
		}
	}
}

func (a *App) populateSuspendDetail(d *reims.VMDetail) {
	if d != nil && d.State == "stopped" && reims.HasSuspendState(d.Directory) {
		d.State = "suspended"
		if info, err := reims.ReadSuspendInfo(d.Directory); err == nil {
			d.SuspendInfo = info
		}
	}
}

func (a *App) isVMSuspended(d reims.VMDetail) bool {
	return d.State == "suspended" || (d.State == "stopped" && reims.HasSuspendState(d.Directory))
}

// SuspendVM saves a VM's running state and closes its QEMU process.
func (a *App) SuspendVM(name string) (retErr error) {
	defer func() {
		if retErr != nil {
			a.recordActivity("vm", "error", name, "vm.suspend", retErr.Error())
		} else {
			a.recordActivity("vm", "ok", name, "vm.suspend", "")
		}
	}()
	if drv, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		qdrv, ok := drv.(*qemu.Driver)
		if !ok {
			return fmt.Errorf("driver %s does not support suspend", drv.ID())
		}
		return a.suspendDriverVM(qdrv, info)
	}
	prep, err := a.prep(name)
	if err != nil {
		return err
	}
	ctx := a.baseCtx()
	d, release, err := vmstart.LockVM(ctx, prep.Client, name)
	if err != nil {
		return err
	}
	defer release()
	end, err := a.beginSuspendTransition(name, "suspending")
	if err != nil {
		return err
	}
	defer end()

	a.mu.Lock()
	mgr, gt := a.pluginMgr, a.guestTools
	a.mu.Unlock()
	event := plugin.VMEventPayload{VMName: name, VMDir: d.Directory, DriverID: builtin.IDDriverReimsMacOS}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMBeforeStop, event)
	}
	lastPct := -1
	info, err := prep.SuspendSnapshot(ctx, d, func(p qmp.MigrateProgress) {
		if pct, ok := suspendProgressPercent(p); ok {
			if pct >= lastPct+25 || p.Status == "completed" {
				lastPct = pct
				a.emitLog(name, fmt.Sprintf("Suspend progress: %s (%d%%)", p.Status, pct))
			}
		}
	})
	if err != nil {
		a.emitLog(name, "Suspend error: "+err.Error())
		return err
	}
	a.cancelRebootWatcher(name)
	a.stopPacketBridge(name)
	stopVMMonitor(name)
	if gt != nil {
		gt.UnregisterVM(name)
	}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStop, event)
	}
	a.emitLog(name, fmt.Sprintf("Suspended %s (%.2f GiB saved)", name, float64(info.VMStateSize)/float64(1<<30)))
	return nil
}

// ResumeVM restores a suspended VM with its original media and devices.
func (a *App) ResumeVM(name string) (retErr error) {
	defer func() {
		if retErr != nil {
			a.recordActivity("vm", "error", name, "vm.resume", retErr.Error())
		} else {
			a.recordActivity("vm", "ok", name, "vm.resume", "")
		}
	}()
	if err := a.beginVMStart(); err != nil {
		return err
	}
	defer a.vmStarts.Done()
	if drv, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		qdrv, ok := drv.(*qemu.Driver)
		if !ok {
			return fmt.Errorf("driver %s does not support resume", drv.ID())
		}
		return a.resumeDriverVM(qdrv, info)
	}
	epoch := a.vmDeleteEpoch(name)
	prep, err := a.prep(name)
	if err != nil {
		return err
	}
	d, release, err := vmstart.LockVM(a.baseCtx(), prep.Client, name)
	if err != nil {
		return err
	}
	defer release()
	return a.resumeLocked(prep, d, epoch)
}

func (a *App) resumeLocked(prep *vmstart.Prep, d reims.VMDetail, epoch uint64) error {
	name := d.Name
	end, err := a.beginSuspendTransition(name, "resuming")
	if err != nil {
		return err
	}
	defer end()

	a.mu.Lock()
	root, tmpDir, mgr := a.cfg.DataRoot, a.cfg.TempDir(), a.pluginMgr
	a.mu.Unlock()
	rep := host.Inspect(root)
	var qmpAddr string
	if d.State == "stopped" && reims.HasSuspendState(d.Directory) && rep.NeedsColdRebootWorkaround {
		sockPath := qmp.RebootSocketPath(d.Directory, tmpDir, name)
		if qmp.HasWin10RebootUnixArgs(d.ExtraArgs, sockPath) {
			a.cancelRebootWatcher(name)
			if err := os.Remove(sockPath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove stale reboot socket: %w", err)
			}
			qmpAddr = "unix:" + sockPath
		}
	}
	if prep.Runtime.Manifest.HasCapability("win32-unicode-input") {
		prep.Client.Env = append(prep.Client.Env, a.inputBridgeEnv(name, d.Directory, epoch)...)
	}
	if prep.Runtime.Manifest.HasCapability("display-fixed-mode") &&
		vmstart.UsesFixedGuestMode(d.Directory, rep.Displays, d.Borderless, d.Resolution) {
		prep.Client.Env = append(prep.Client.Env, "REIMS_VGPU_WINDOW_FIXED_MODE=1")
	}
	nativeAspectLock := vmstart.PrepareWindowAspectLock(prep.Client, d)
	if prep.Runtime.Manifest.HasCapability("client-window-close") {
		prep.Client.Env = append(prep.Client.Env, vmCloseRequestEnv(name)...)
	}

	startAt := time.Now()
	if err := prep.CheckNetworkPorts(d); err != nil {
		a.emitLog(name, "Resume refused: "+err.Error())
		return err
	}
	releaseNet, err := a.prepareManagedVMNetwork(a.baseCtx(), name, true)
	if err != nil {
		a.emitLog(name, "Resume refused: "+err.Error())
		return err
	}
	if releaseNet != nil {
		defer releaseNet()
	}
	a.syncVMProxyRelayOnStart(name, d)
	if d.State == "stopped" {
		_ = vmstart.ClearNativeAspectLockRuntime(d.Directory)
	}
	a.beginAspectLockLaunch(name)
	out := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	if err := prep.ResumeSnapshot(a.baseCtx(), d, rep, out, out); err != nil {
		a.finishAspectLockLaunch(name, false, err)
		a.stopPacketBridge(name)
		a.emitLog(name, "Resume error: "+err.Error())
		return err
	}
	if nativeAspectLock {
		vmstart.RecordNativeAspectLock(d.Directory, out)
	}
	a.finishAspectLockLaunch(name, nativeAspectLock, nil)
	if d.Network && d.Directory != "" {
		go vmstart.ApplySavedPortForwards(a.baseCtx(), d.Directory, d.SSHPort, func(line string) {
			a.emitLog(name, line)
		})
	}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStart, plugin.VMEventPayload{
			VMName: name, VMDir: d.Directory, DriverID: builtin.IDDriverReimsMacOS, QMPAddr: qmpAddr,
		})
	} else if qmpAddr != "" {
		a.watchWin10ColdReboot(name, qmpAddr)
	}
	a.startVMMonitor(name, d, startAt)
	a.emitLog(name, fmt.Sprintf("Resumed %s in %.1fs", name, time.Since(startAt).Seconds()))
	return nil
}

// DiscardSuspend deletes a stopped VM's saved execution state.
func (a *App) DiscardSuspend(name string) error {
	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		qdrv, ok := drv.(*qemu.Driver)
		if !ok {
			return fmt.Errorf("driver %s does not support suspend", drv.ID())
		}
		if err := qdrv.DiscardSuspend(a.baseCtx(), name); err != nil {
			return err
		}
		a.emitLog(name, "Discarded suspend state for "+name)
		a.wakePoll()
		a.emitStateChanged()
		return nil
	}
	c, err := a.client()
	if err != nil {
		return err
	}
	d, release, err := vmstart.LockVM(a.baseCtx(), c, name)
	if err != nil {
		return err
	}
	defer release()
	if err := vmstart.DiscardSnapshot(a.locale(), d); err != nil {
		return err
	}
	a.emitLog(name, "Discarded suspend state for "+name)
	a.wakePoll()
	a.emitStateChanged()
	return nil
}

func (a *App) beginSuspendTransition(name, state string) (func(), error) {
	a.mu.Lock()
	loc := a.cfg.Locale
	if a.transitions[name] != "" {
		a.mu.Unlock()
		return nil, i18n.NewCodedError(loc, "E_SUSPEND_BUSY", "err.suspend.busy", i18n.Vars{"name": name}, nil)
	}
	a.transitions[name] = state
	a.mu.Unlock()
	a.emitStateChanged()
	return func() {
		a.mu.Lock()
		delete(a.transitions, name)
		a.mu.Unlock()
		a.wakePoll()
		a.emitStateChanged()
	}, nil
}

func suspendProgressPercent(p qmp.MigrateProgress) (int, bool) {
	if p.Status == "completed" {
		return 100, true
	}
	if p.Total <= 0 {
		return 0, false
	}
	// With mapped-ram, zero pages are skipped so Transferred stays below Total;
	// Total - Remaining tracks actual scan/save completion across all RAM.
	done := p.Total - p.Remaining
	if done < 0 {
		done = 0
	}
	if done > p.Total {
		done = p.Total
	}
	pct := int(done * 100 / p.Total)
	if pct >= 100 {
		pct = 99
	}
	return pct, true
}

func (a *App) emitStateChanged() {
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
}

func (a *App) suspendDriverVM(qdrv *qemu.Driver, info driver.VMInfo) error {
	name := info.Name
	end, err := a.beginSuspendTransition(name, "suspending")
	if err != nil {
		return err
	}
	defer end()

	a.mu.Lock()
	mgr, gt := a.pluginMgr, a.guestTools
	a.mu.Unlock()
	event := plugin.VMEventPayload{VMName: name, VMDir: info.Directory, DriverID: qdrv.ID()}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMBeforeStop, event)
	}
	lastPct := -1
	sinfo, err := qdrv.Suspend(a.baseCtx(), name, func(p qmp.MigrateProgress) {
		if pct, ok := suspendProgressPercent(p); ok {
			if pct >= lastPct+25 || p.Status == "completed" {
				lastPct = pct
				a.emitLog(name, fmt.Sprintf("Suspend progress: %s (%d%%)", p.Status, pct))
			}
		}
	})
	if err != nil {
		a.emitLog(name, "Suspend error: "+err.Error())
		return err
	}
	a.cancelRebootWatcher(name)
	a.stopPacketBridge(name)
	a.stopVMProxyRelay(name)
	stopVMMonitor(name)
	if gt != nil {
		gt.UnregisterVM(name)
	}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStop, event)
	}
	a.emitLog(name, fmt.Sprintf("Suspended %s (%.2f GiB saved)", name, float64(sinfo.VMStateSize)/float64(1<<30)))
	return nil
}

func (a *App) resumeDriverVM(qdrv *qemu.Driver, info driver.VMInfo) error {
	name := info.Name
	a.mu.Lock()
	root := a.cfg.DataRoot
	loc := i18n.EffectiveLocale(a.cfg.Locale)
	mgr := a.pluginMgr
	a.mu.Unlock()
	rep := host.Inspect(root)
	if err := a.checkHostForDriverStart(loc, rep, info.Memory); err != nil {
		a.emitLog(name, "Resume refused: "+err.Error())
		return err
	}
	end, err := a.beginSuspendTransition(name, "resuming")
	if err != nil {
		return err
	}
	defer end()
	a.cancelRebootWatcher(name)
	a.syncDriverGuestTools(qdrv, info)
	startAt := time.Now()
	if err := qdrv.Resume(a.baseCtx(), name, nil); err != nil {
		a.emitLog(name, "Resume error: "+err.Error())
		return err
	}
	if live, showErr := qdrv.Show(a.baseCtx(), name); showErr == nil {
		if live.PID != nil && *live.PID > 0 {
			a.applySavedVMAffinity(name, live.Directory, rep, *live.PID, live.CPUs)
		}
		if live.DriverData != nil {
			if rs, ok := live.DriverData["reboot_qmp_socket"].(string); ok && rs != "" {
				a.watchWin10ColdReboot(name, "unix:"+rs)
			}
		}
	}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStart, plugin.VMEventPayload{
			VMName: name, VMDir: info.Directory, DriverID: qdrv.ID(),
		})
	}
	a.emitLog(name, fmt.Sprintf("Resumed %s in %.1fs", name, time.Since(startAt).Seconds()))
	return nil
}
