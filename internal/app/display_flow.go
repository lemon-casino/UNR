package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

type VMDisplayStatus struct {
	TargetDisplay     string               `json:"target_display"`
	EffectiveDisplay  string               `json:"effective_display"`
	FallbackToPrimary bool                 `json:"fallback_to_primary"`
	Connected         bool                 `json:"connected"`
	Displays          []host.DisplayInfo   `json:"displays"`
	DisplayPresets    []host.DisplayPreset `json:"display_presets"`
	FullscreenHiDPI   bool                 `json:"fullscreen_hidpi"`
	HiDPIAdvice       string               `json:"hidpi_advice"`
	Running           bool                 `json:"running"`
	AppliedLive       bool                 `json:"applied_live"`
	MoveError         string               `json:"move_error,omitempty"`
}

type vmDisplayHost struct {
	displays func() []host.DisplayInfo
	move     func(pid uint32, displayName string, borderless bool) (bool, error)
}

type vmDisplayPlacement struct {
	sync.Mutex
	moveEpoch uint64
}

func (a *App) vmDisplayPlacement(name string) *vmDisplayPlacement {
	placement, _ := a.displayPlacements.LoadOrStore(name, &vmDisplayPlacement{})
	return placement.(*vmDisplayPlacement)
}

func buildVMDisplayStatus(vm reims.VMDetail, cfg vmstart.VMDisplayConfig, displays []host.DisplayInfo) VMDisplayStatus {
	target, fallback := vmstart.ResolveTargetDisplay(cfg, displays)
	if displays == nil {
		displays = []host.DisplayInfo{}
	}
	presets, _ := host.RecommendDisplayPresets(target)
	status := VMDisplayStatus{
		TargetDisplay:     cfg.TargetDisplay,
		FallbackToPrimary: fallback,
		Connected:         target != nil && !fallback,
		Displays:          displays,
		DisplayPresets:    presets,
		FullscreenHiDPI:   host.FullscreenStartsHiDPI(target),
		HiDPIAdvice:       host.HiDPIAdvice(target, presets),
		Running:           vm.State == "running",
	}
	if target != nil {
		status.EffectiveDisplay = target.Name
	}
	return status
}

func (a *App) displayProvider() vmDisplayHost {
	dh := a.displayHost
	if dh.displays == nil {
		dh.displays = host.ConnectedDisplays
	}
	if dh.move == nil {
		dh.move = host.MoveProcessWindowToDisplay
	}
	return dh
}

// GetVMDisplay returns the saved launch monitor and current host display status for a VM.
func (a *App) GetVMDisplay(name string) (VMDisplayStatus, error) {
	vm, err := a.GetVMDetail(name)
	if err != nil {
		return VMDisplayStatus{}, err
	}
	return buildVMDisplayStatus(vm, vmstart.ReadVMDisplay(vm.Directory), a.displayProvider().displays()), nil
}

// SetVMDisplay persists a VM's launch monitor and, when running, moves the window immediately.
func (a *App) SetVMDisplay(name, targetDisplay string) (VMDisplayStatus, error) {
	vm, err := a.GetVMDetail(name)
	if err != nil {
		return VMDisplayStatus{}, err
	}
	placement := a.vmDisplayPlacement(vm.Name)
	placement.Lock()
	defer placement.Unlock()

	dh := a.displayProvider()
	status, err := saveVMTargetDisplay(vm, targetDisplay, dh.displays())
	if err != nil {
		return VMDisplayStatus{}, err
	}
	defer a.emitStateChanged()
	if !status.Running || len(status.Displays) == 0 {
		return status, nil
	}
	if status.FallbackToPrimary {
		a.emitLog(vm.Name, displayFallbackLog(status.TargetDisplay))
	}

	ctx := a.baseCtx()
	pid, err := a.displayVMPID(ctx, vm.Name)
	if err == nil && pid <= 0 {
		pid, err = a.liveDisplayVMPID(ctx, vm.Name)
	}
	if err != nil {
		status.MoveError = "Could not find VM display process: " + err.Error()
		a.emitLog(vm.Name, status.MoveError)
		return status, nil
	}
	if pid <= 0 {
		a.emitLog(vm.Name, "Display window not ready. The display selection will apply on next start.")
		return status, nil
	}
	// Use the window's current mode, which the user may have toggled since startup.
	moved, err := dh.move(uint32(pid), status.EffectiveDisplay, false)
	switch {
	case errors.Is(err, host.ErrDisplayWindowNotFound):
		a.emitLog(vm.Name, "Display window not ready. The display selection will apply on next start.")
		return status, nil
	case err != nil:
		status.MoveError = "Could not move VM display: " + err.Error()
		a.emitLog(vm.Name, status.MoveError)
	case moved:
		status.AppliedLive = true
		placement.moveEpoch++
		a.emitLog(vm.Name, fmt.Sprintf("Moved VM window to display %q.", status.EffectiveDisplay))
	}
	return status, nil
}

func saveVMTargetDisplay(vm reims.VMDetail, targetDisplay string, displays []host.DisplayInfo) (VMDisplayStatus, error) {
	release, err := reims.LockVMOperation(vm.Directory)
	if err != nil {
		return VMDisplayStatus{}, err
	}
	defer release()
	cfg := vmstart.ReadVMDisplay(vm.Directory)
	previousTarget := cfg.TargetDisplay
	cfg.TargetDisplay = vmstart.NormalizeTargetDisplay(targetDisplay)
	status := buildVMDisplayStatus(vm, cfg, displays)
	if status.FallbackToPrimary && !strings.EqualFold(cfg.TargetDisplay, previousTarget) {
		return VMDisplayStatus{}, fmt.Errorf("%w: %q is not connected", host.ErrDisplayNotFound, cfg.TargetDisplay)
	}
	if _, err := vmstart.SaveVMDisplay(vm.Directory, cfg); err != nil {
		return VMDisplayStatus{}, err
	}
	return status, nil
}

func displayFallbackLog(target string) string {
	return fmt.Sprintf("Display %q is disconnected. Using the primary display.", target)
}

func (a *App) displayVMPID(ctx context.Context, name string) (int, error) {
	vms, err := a.polledVMs(ctx)
	if err != nil {
		return 0, err
	}
	return runningDisplayPID(vms, name), nil
}

func runningDisplayPID(vms []reims.VMListItem, name string) int {
	for _, vm := range vms {
		if vm.Name == name && vm.State == "running" && vm.PID != nil {
			return *vm.PID
		}
	}
	return 0
}

func (a *App) liveDisplayVMPID(ctx context.Context, name string) (int, error) {
	c, err := a.client()
	if err != nil {
		return 0, err
	}
	vms, err := c.List(ctx)
	if err != nil {
		return 0, err
	}
	return runningDisplayPID(vms, name), nil
}

func (a *App) positionVMDisplayOnStart(ctx context.Context, vm reims.VMDetail, ticks <-chan time.Time, probePID func(context.Context) (int, error)) {
	placement := a.vmDisplayPlacement(vm.Name)
	placement.Lock()
	epoch := placement.moveEpoch
	placement.Unlock()
	log := func(line string) { a.emitLog(vm.Name, line) }
	cfg := vmstart.ReadVMDisplay(vm.Directory)
	if cfg.TargetDisplay == "" {
		return
	}
	borderless := vm.Borderless
	dh := a.displayProvider()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if ctx.Err() != nil {
				return
			}
		}
		pid, err := probePID(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log("Could not find VM display process: " + err.Error())
			return
		}
		if pid <= 0 {
			continue
		}

		// A settings change may have saved and applied a new target while we waited.
		placement.Lock()
		if placement.moveEpoch != epoch || ctx.Err() != nil {
			placement.Unlock()
			return
		}
		cfg := vmstart.ReadVMDisplay(vm.Directory)
		if cfg.TargetDisplay == "" {
			placement.Unlock()
			return
		}
		target, fallback := vmstart.ResolveTargetDisplay(cfg, dh.displays())
		if target == nil {
			placement.Unlock()
			return
		}
		moved, err := dh.move(uint32(pid), target.Name, borderless)
		placement.Unlock()
		switch {
		case errors.Is(err, host.ErrDisplayWindowNotFound), errors.Is(err, host.ErrDisplayNotFound):
			// The window or monitor may have changed since enumeration.
			continue
		case err != nil:
			log("Could not move VM display: " + err.Error())
		case moved:
			if fallback {
				log(displayFallbackLog(cfg.TargetDisplay))
			}
			log(fmt.Sprintf("Moved VM window to display %q.", target.Name))
		}
		return
	}
}
