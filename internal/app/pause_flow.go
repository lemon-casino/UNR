package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/qemu"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/qmp"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

// isLiveVMState reports whether state corresponds to an active QEMU process on
// the host ("running" or in-RAM QMP "paused").
func isLiveVMState(state string) bool {
	return state == "running" || state == "paused"
}

func readReimsQemuPID(vmDir string) int {
	if strings.TrimSpace(vmDir) == "" {
		return 0
	}
	b, err := os.ReadFile(filepath.Join(vmDir, "qemu.pid"))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func (a *App) populatePauseDetail(d *reims.VMDetail) {
	if d == nil || strings.TrimSpace(d.Directory) == "" {
		return
	}
	if d.State == "stopped" {
		_ = reims.ClearPausedState(d.Directory)
		return
	}
	if d.State != "running" {
		return
	}
	pid := 0
	if vm, ok := a.polledVM(d.Name); ok && vm.PID != nil && *vm.PID > 0 {
		pid = *vm.PID
	}
	if pid <= 0 {
		pid = readReimsQemuPID(d.Directory)
	}
	if pid > 0 && reims.IsPausedForPID(d.Directory, pid) {
		d.State = "paused"
	}
}

func liveReimsPID(ctx context.Context, c *reims.Client, name string) (int, error) {
	vms, err := c.List(ctx)
	if err != nil {
		return 0, err
	}
	for _, vm := range vms {
		if vm.Name == name && vm.State == "running" && vm.PID != nil && *vm.PID > 0 {
			return *vm.PID, nil
		}
	}
	return 0, nil
}

// PauseVM halts a running VM's vCPUs in RAM via QMP `stop` (~50 ms, 0% host CPU,
// zero disk I/O) across macOS, Linux, and Android guests.
func (a *App) PauseVM(name string) (retErr error) {
	defer func() {
		if retErr != nil {
			a.recordActivity("vm", "error", name, "vm.pause", retErr.Error())
		} else {
			a.recordActivity("vm", "ok", name, "vm.pause", "")
		}
	}()
	t0 := time.Now()
	ctx := a.baseCtx()
	if drv, info, ok := a.resolveNonMacOSDriver(ctx, name); ok {
		qdrv, ok := drv.(*qemu.Driver)
		if !ok {
			return fmt.Errorf("driver %s does not support in-RAM pause", drv.ID())
		}
		qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := qdrv.Pause(qctx, info.Name); err != nil {
			a.emitLog(name, "Pause error: "+err.Error())
			return err
		}
		a.emitLog(name, fmt.Sprintf("Paused %s in RAM (0%% CPU, %dms)", name, time.Since(t0).Milliseconds()))
		a.wakePoll()
		a.emitStateChanged()
		return nil
	}

	prep, err := a.prep(name)
	if err != nil {
		return err
	}
	d, release, err := vmstart.LockVM(ctx, prep.Client, name)
	if err != nil {
		return err
	}
	defer release()

	pid, err := liveReimsPID(ctx, prep.Client, name)
	if err != nil {
		return err
	}
	if pid <= 0 {
		_ = reims.ClearPausedState(d.Directory)
		return i18n.NewCodedError(a.locale(), "E_VM_NOT_RUNNING", "err.vm_not_running", i18n.Vars{"name": name}, nil)
	}

	a.mu.Lock()
	tmpDir := a.cfg.TempDir()
	a.mu.Unlock()
	sockets := qmp.SocketPathCandidates(d.Directory, name, tmpDir)
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := qmp.PauseCandidates(qctx, sockets); err != nil {
		a.emitLog(name, "Pause error: "+err.Error())
		return err
	}
	if err := reims.WritePausedState(d.Directory, pid); err != nil {
		return err
	}
	a.emitLog(name, fmt.Sprintf("Paused %s in RAM (0%% CPU, %dms)", name, time.Since(t0).Milliseconds()))
	a.wakePoll()
	a.emitStateChanged()
	return nil
}

// UnpauseVM instantly wakes a QMP-paused VM in RAM via QMP `cont` (~200 ms) and
// re-applies any saved host CPU/thread affinity policy.
func (a *App) UnpauseVM(name string) (retErr error) {
	defer func() {
		if retErr != nil {
			a.recordActivity("vm", "error", name, "vm.unpause", retErr.Error())
		} else {
			a.recordActivity("vm", "ok", name, "vm.unpause", "")
		}
	}()
	t0 := time.Now()
	ctx := a.baseCtx()
	a.mu.Lock()
	root := a.cfg.DataRoot
	tmpDir := a.cfg.TempDir()
	a.mu.Unlock()

	if drv, info, ok := a.resolveNonMacOSDriver(ctx, name); ok {
		qdrv, ok := drv.(*qemu.Driver)
		if !ok {
			return fmt.Errorf("driver %s does not support in-RAM unpause", drv.ID())
		}
		qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := qdrv.Unpause(qctx, info.Name); err != nil {
			a.emitLog(name, "Wake error: "+err.Error())
			return err
		}
		if live, showErr := qdrv.Show(ctx, info.Name); showErr == nil && live.PID != nil && *live.PID > 0 {
			a.applySavedVMAffinity(name, live.Directory, host.Inspect(root), *live.PID, live.CPUs)
		}
		a.emitLog(name, fmt.Sprintf("Woke %s from RAM pause in %dms", name, time.Since(t0).Milliseconds()))
		a.wakePoll()
		a.emitStateChanged()
		return nil
	}

	prep, err := a.prep(name)
	if err != nil {
		return err
	}
	d, release, err := vmstart.LockVM(ctx, prep.Client, name)
	if err != nil {
		return err
	}
	defer release()

	pid, err := liveReimsPID(ctx, prep.Client, name)
	if err != nil {
		return err
	}
	if pid <= 0 {
		_ = reims.ClearPausedState(d.Directory)
		return i18n.NewCodedError(a.locale(), "E_VM_NOT_RUNNING", "err.vm_not_running", i18n.Vars{"name": name}, nil)
	}

	sockets := qmp.SocketPathCandidates(d.Directory, name, tmpDir)
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := qmp.ContCandidates(qctx, sockets); err != nil {
		a.emitLog(name, "Wake error: "+err.Error())
		return err
	}
	_ = reims.ClearPausedState(d.Directory)
	a.applySavedVMAffinity(name, d.Directory, host.Inspect(root), pid, d.CPUs)
	a.emitLog(name, fmt.Sprintf("Woke %s from RAM pause in %dms", name, time.Since(t0).Milliseconds()))
	a.wakePoll()
	a.emitStateChanged()
	return nil
}

// unpauseBeforeGracefulStop wakes a QMP-paused macOS VM before `reims-ctl stop`
// sends an ACPI powerdown interrupt so the guest kernel can shut down cleanly.
func (a *App) unpauseBeforeGracefulStop(ctx context.Context, c *reims.Client, name string) {
	vmDir := a.vmDirectory(name)
	if vmDir == "" && c != nil {
		if d, err := c.Show(ctx, name); err == nil {
			vmDir = d.Directory
		}
	}
	if vmDir == "" {
		return
	}
	if _, paused := reims.ReadPausedState(vmDir); !paused {
		return
	}
	a.mu.Lock()
	tmpDir := ""
	if a.cfg != nil {
		tmpDir = a.cfg.TempDir()
	}
	a.mu.Unlock()
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := qmp.ContCandidates(qctx, qmp.SocketPathCandidates(vmDir, name, tmpDir)); err == nil {
		_ = reims.ClearPausedState(vmDir)
		a.emitLog(name, "Woke paused VM before graceful ACPI shutdown")
	}
}
