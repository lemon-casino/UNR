package app

import (
	"fmt"
	"strings"

	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/installer"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// ProvisionRequest carries user-supplied first-boot macOS provisioning options.
// Password is only used in memory to derive SALTED-SHA512-PBKDF2 ShadowHashData
// and is never written to disk, vm.toml, or logs.
type ProvisionRequest struct {
	FullName          string `json:"full_name"`
	AccountName       string `json:"account_name"`
	Password          string `json:"password"`
	Appearance        string `json:"appearance,omitempty"`
	SLAAccepted       bool   `json:"sla_accepted"`
	InstallGuestTools *bool  `json:"install_guest_tools,omitempty"`
}

// PrepareVMProvision builds the per-VM read-only REIMSPROV image inside the
// macOS VM directory so offline installation creates the local admin account
// (hash-only), skips Setup Assistant & Keyboard Setup Assistant, and optionally
// stages Guest Tools for first login.
func (a *App) PrepareVMProvision(name string, req ProvisionRequest) error {
	password := req.Password
	req.Password = ""
	defer func() { password = "" }()

	c, err := a.client()
	if err != nil {
		return err
	}
	det, err := c.Show(a.baseCtx(), name)
	if err != nil {
		return err
	}
	if strings.TrimSpace(det.Directory) == "" {
		return fmt.Errorf("VM %q directory is unavailable", name)
	}
	req.Password = password
	return a.prepareVMProvisionForDir(det.Name, det.Directory, req)
}

func (a *App) hasVMProvisionDir(vmDir string) bool {
	return installer.HasProvisionImage(vmDir)
}

func (a *App) prepareVMProvisionForDir(vmName, vmDir string, req ProvisionRequest) error {
	password := req.Password
	req.Password = ""
	defer func() { password = "" }()

	cfg := installer.ProvisionConfig{
		FullName:    req.FullName,
		AccountName: req.AccountName,
		Password:    password,
		Appearance:  req.Appearance,
		SLAAccepted: req.SLAAccepted,
	}
	if err := installer.ValidateProvisionConfig(&cfg); err != nil {
		return err
	}

	installTools := req.InstallGuestTools == nil || *req.InstallGuestTools
	if installTools {
		if srv, port, gerr := a.ensureGuestToolsBridge(); gerr == nil && port > 0 {
			unlock := a.lockGuestToolsVM(vmName)
			gtCfg, cfgErr := guesttools.LoadOrCreateVMConfig(vmDir, vmName, a.vmSharedDir(vmName), port)
			if cfgErr == nil && srv != nil {
				validated, _ := a.validatedShareConfig(gtCfg)
				srv.RegisterVM(validated)
			}
			unlock()
			if cfgErr == nil {
				for _, pf := range guesttools.ToolsProvisionFiles(gtCfg) {
					cfg.GuestTools = append(cfg.GuestTools, installer.ProvisionGuestToolFile{
						Name: pf.Name,
						Mode: pf.Mode,
						Data: pf.Data,
					})
				}
			} else {
				a.emitLog(vmName, "Warning: could not stage Guest Tools in REIMSPROV: "+cfgErr.Error())
			}
		} else if gerr != nil {
			a.emitLog(vmName, "Warning: skipped Guest Tools in REIMSPROV because Guest Tools bridge is unavailable: "+gerr.Error())
		} else {
			a.emitLog(vmName, "Warning: skipped Guest Tools in REIMSPROV because Guest Tools bridge port is unavailable.")
		}
	}

	if _, err := installer.BuildProvisionDiskImage(vmDir, cfg); err != nil {
		return err
	}
	a.emitLog(vmName, "Prepared offline macOS provisioning disk (REIMSPROV) for "+vmName+".")
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}
