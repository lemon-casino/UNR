//go:build windows

package app

import (
	"strings"

	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/installguide"
	"github.com/lemon-casino/UNR/internal/tray"
)

func (a *App) confirmVMWindowClose(name string) {
	if _, pending := a.vmClosePrompts.LoadOrStore(name, struct{}{}); pending {
		return
	}
	defer a.vmClosePrompts.Delete(name)
	ctx := a.baseCtx()
	pid := a.cachedVMPID(name)
	owner := host.ProcessDisplayWindow(uint32(pid))
	if owner == 0 {
		pid = a.findRunningVMPID(ctx, name)
		owner = host.ProcessDisplayWindow(uint32(pid))
	}
	if owner == 0 {
		a.emitLog(name, "Could not locate the VM display window for close confirmation")
		return
	}
	loc, theme := a.guidePreferences()
	label := strings.TrimSpace(a.GetVMNote(name))
	if label == "" {
		label = name
	}
	prep, err := a.prep(name)
	canSuspend := err == nil && prep.Runtime.Manifest.HasCapability("vm-suspend")
	choice, err := installguide.ConfirmVMClose(ctx, owner, label, loc, theme, canSuspend)
	if err != nil {
		a.emitLog(name, err.Error())
		return
	}
	if choice == installguide.VMCloseCancel {
		return
	}
	vms, err := a.listVMsInternal(ctx)
	if err != nil {
		a.emitLog(name, err.Error())
		return
	}
	if current, running := findRunningVMPID(vms, name); !running || current != uint32(pid) {
		return
	}
	if choice == installguide.VMCloseSuspend {
		a.trayVMAction(name, tray.ActSuspend)
	} else {
		a.trayVMAction(name, tray.ActStop)
	}
}
