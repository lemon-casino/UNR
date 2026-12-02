package app

import (
	"fmt"
	"os"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/host"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type VMTimezoneStatus struct {
	Mode                 string `json:"mode"`
	Timezone             string `json:"timezone"`
	HostTimezone         string `json:"host_timezone"`
	EffectiveTimezone    string `json:"effective_timezone"`
	GuestApplied         string `json:"guest_applied"`
	TimezoneError        string `json:"timezone_error"`
	HelperReady          bool   `json:"helper_ready"`
	GuestConnected       bool   `json:"guest_connected"`
	GuestAgentVersion    int    `json:"guest_agent_version"`
	RequiredAgentVersion int    `json:"required_agent_version"`
	Running              bool   `json:"running"`
}

func (a *App) GetVMTimezone(name string) (VMTimezoneStatus, error) {
	epoch := a.vmDeleteEpoch(name)
	vm, err := a.getVMDetail(name, epoch)
	if err != nil {
		return VMTimezoneStatus{}, err
	}
	return a.getVMTimezone(vm)
}

func (a *App) getVMTimezone(vm reims.VMDetail) (VMTimezoneStatus, error) {
	unlock := a.lockGuestToolsVM(vm.Name)
	defer unlock()
	cfg, _, err := guesttools.ReadVMConfigStrict(vm.Directory)
	if err != nil {
		return VMTimezoneStatus{}, err
	}
	return a.timezoneStatus(vm, cfg.GuestTimezone), nil
}

func (a *App) SetVMTimezone(name, setting string) (VMTimezoneStatus, error) {
	epoch := a.vmDeleteEpoch(name)
	vm, err := a.getVMDetail(name, epoch)
	if err != nil {
		return VMTimezoneStatus{}, err
	}
	return a.setVMTimezone(vm, setting, epoch)
}

func (a *App) setVMTimezone(vm reims.VMDetail, setting string, epoch uint64) (VMTimezoneStatus, error) {
	switch setting {
	case "", "host", "off":
	default:
		if !host.ValidateIANATimezone(setting) {
			return VMTimezoneStatus{}, fmt.Errorf("invalid IANA timezone: %q", setting)
		}
	}
	if vm.Directory == "" {
		return VMTimezoneStatus{}, fmt.Errorf("VM %s has no directory", vm.Name)
	}
	unlock := a.lockGuestToolsVM(vm.Name)
	defer unlock()
	if a.vmDeleteEpoch(vm.Name) != epoch {
		return VMTimezoneStatus{}, os.ErrNotExist
	}
	if err := requireGuestToolsVM(vm.Directory); err != nil {
		return VMTimezoneStatus{}, err
	}
	a.mu.Lock()
	srv := a.guestTools
	a.mu.Unlock()
	cfg, err := guesttools.LoadOrCreateVMConfig(vm.Directory, vm.Name, "", 0)
	if err != nil {
		return VMTimezoneStatus{}, err
	}
	cfg.GuestTimezone = setting
	if err := guesttools.SaveVMConfig(vm.Directory, cfg); err != nil {
		return VMTimezoneStatus{}, err
	}
	if srv != nil {
		srv.SetTimezone(vm.Name, cfg.Token, setting)
	}
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return a.timezoneStatus(vm, setting), nil
}

func (a *App) timezoneStatus(vm reims.VMDetail, setting string) VMTimezoneStatus {
	hostTZ := host.DetectHostTimezone()
	status := VMTimezoneStatus{
		HostTimezone:         hostTZ,
		EffectiveTimezone:    guesttools.ResolveEffectiveTimezone(setting, hostTZ),
		RequiredAgentVersion: guesttools.TimezoneAgentVersion,
		Running:              vm.State == "running",
	}
	switch setting {
	case "", "host":
		status.Mode = "host"
	case "off":
		status.Mode = "off"
	default:
		status.Mode = "custom"
		status.Timezone = setting
	}
	a.mu.Lock()
	srv := a.guestTools
	a.mu.Unlock()
	if srv != nil && status.Running {
		guest := srv.Status(vm.Name, 30*time.Second)
		status.GuestApplied = guest.TimezoneApplied
		status.TimezoneError = guest.TimezoneError
		status.HelperReady = guest.TimezoneHelperReady
		status.GuestConnected = guest.Connected
		status.GuestAgentVersion = guest.AgentVersion
	}
	return status
}
