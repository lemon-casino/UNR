package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/installer"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func portInUse(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	_ = l.Close()
	return false
}

// cloneSSHPort assigns a free loopback SSH port forward to a CoW clone when
// the source VM has SSH forwarding enabled, avoiding collisions with the source.
func cloneSSHPort(sourcePort int, inUse func(int) bool) int {
	if sourcePort <= 0 {
		return 0
	}
	for port := sourcePort + 1; port < 65535; port++ {
		if !inUse(port) {
			return port
		}
	}
	return sourcePort + 1
}

// CloneVMCoW derives a new VM instantaneously from a stopped source VM using a
// qcow2 copy-on-write overlay (`qemu-img create -f qcow2 -b <src> -F qcow2`)
// so the source golden disk is never mutated while the clone gets its own fresh
// OpenCore identity (SMBIOS/serial/MAC) via `reims-ctl create --disk --disk-mode in-place`.
func (a *App) CloneVMCoW(sourceName, cloneName string) (retErr error) {
	defer func() {
		if retErr != nil {
			a.recordActivity("vm", "error", cloneName, "vm.clone", retErr.Error())
		} else {
			a.recordActivity("vm", "ok", cloneName, "vm.clone", sourceName)
		}
	}()
	loc := a.locale()
	cloneName = strings.TrimSpace(cloneName)
	if cloneName == "" {
		return i18n.NewCodedError(loc, "E_VM_CLONE_EMPTY_NAME", "err.clone.missing_name", nil, nil)
	}
	if strings.EqualFold(sourceName, cloneName) {
		return i18n.NewCodedError(loc, "E_VM_CLONE_SAME_NAME", "err.clone.same_name", nil, nil)
	}

	if drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), sourceName); ok {
		ad, ok := drv.(driver.ActionDriver)
		if !ok {
			return fmt.Errorf("driver %s does not support CoW cloning", drv.ID())
		}
		a.emitLog(cloneName, fmt.Sprintf("Creating CoW clone %s from %s...", cloneName, sourceName))
		if _, err := ad.InvokeAction(a.baseCtx(), sourceName, "clone_cow", map[string]any{"target_name": cloneName}); err != nil {
			return err
		}
		a.emitLog(cloneName, fmt.Sprintf("CoW clone %s ready", cloneName))
		a.wakePoll()
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
		return nil
	}

	cfgCopy := a.runtimeConfig()
	cfgCopy.Locale = loc
	active, err := rt.ResolveActive(&cfgCopy)
	if err != nil {
		return err
	}
	c := reims.NewClient(&cfgCopy, *active)
	ctx := a.baseCtx()

	epoch := a.vmDeleteEpoch(sourceName)
	src, release, err := vmstart.LockVM(ctx, c, sourceName)
	if err != nil {
		return err
	}
	defer release()
	a.populateVMDetail(&src, epoch)
	if a.isVMRunning(ctx, c, sourceName, src) {
		return i18n.NewCodedError(loc, "E_VM_CLONE_RUNNING", "err.clone.source_running", i18n.Vars{"name": sourceName}, nil)
	}
	if a.isVMSuspended(src) {
		return i18n.NewCodedError(loc, "E_VM_CLONE_SUSPENDED", "err.suspend.action_blocked", i18n.Vars{"name": sourceName}, nil)
	}
	if src.HasInstaller {
		return i18n.NewCodedError(loc, "E_VM_CLONE_RECOVERY", "err.clone.in_recovery", i18n.Vars{"name": sourceName}, nil)
	}
	srcDisk := src.DiskPath()
	if srcDisk == "" {
		return i18n.NewCodedError(loc, "E_VM_CLONE_NO_DISK", "err.clone.no_disk", i18n.Vars{"name": sourceName}, nil)
	}
	if reims.IsWindowsRawDevicePath(srcDisk) {
		return fmt.Errorf("cannot derive a CoW clone from a raw disk partition")
	}
	if _, err := os.Stat(srcDisk); err != nil {
		return i18n.NewCodedError(loc, "E_VM_CLONE_DISK_MISSING", "err.clone.disk_missing", i18n.Vars{"path": srcDisk}, err)
	}

	// Validate clone name and check for name collisions.
	rep := host.Inspect(cfgCopy.DataRoot)
	nameCheck := reims.ValidateCreateLocalized(reims.CreateOpts{Name: cloneName, CPUs: max(src.CPUs, 1), Memory: src.Memory}, rep, loc)
	for _, iss := range nameCheck {
		if iss.Field == "name" {
			return i18n.NewCodedError(loc, "E_VM_CLONE_INVALID_NAME", "validate."+iss.Code, i18n.Vars{"name": cloneName}, nil)
		}
	}
	overlayPath, err := c.NewCoWImagePath(cloneName)
	if err != nil {
		return err
	}
	releaseDisks, err := c.LockCoWDisks(ctx, srcDisk, overlayPath)
	if err != nil {
		return err
	}
	defer releaseDisks()
	if err := c.CheckCoWCloneSource(ctx, sourceName, srcDisk, cloneName); err != nil {
		return err
	}
	if _, err := os.Lstat(overlayPath); err == nil {
		return i18n.NewCodedError(loc, "E_VM_CLONE_OVERLAY_EXISTS", "err.clone.overlay_exists", i18n.Vars{"path": overlayPath}, nil)
	} else if !os.IsNotExist(err) {
		return err
	}

	w := vmstart.LineWriter(func(line string) { a.emitLog(cloneName, line) })
	env := rt.BuildChildEnv(&cfgCopy, *active)
	a.emitLog(cloneName, fmt.Sprintf("Creating CoW overlay for %s backed by %s...", cloneName, filepath.Base(srcDisk)))
	if err := reims.CreateCoWOverlay(ctx, active.QemuImgPath(), env, srcDisk, overlayPath, w, w); err != nil {
		return err
	}

	audio := src.Audio
	network := src.Network
	logs := src.Logs
	capture := src.Capture
	createOpts := reims.CreateOpts{
		Name:           cloneName,
		SourceMode:     "disk",
		Disk:           overlayPath,
		DiskMode:       "in-place",
		DiskController: src.DiskController,
		CPUs:           src.CPUs,
		Memory:         src.Memory,
		Graphics:       src.Graphics,
		GPU:            src.GPU,
		Resolution:     src.Resolution,
		Displays:       src.Displays,
		Capture:        &capture,
		Audio:          &audio,
		Network:        &network,
		SSHPort:        cloneSSHPort(src.SSHPort, portInUse),
		Logs:           &logs,
		Start:          false,
	}
	if installer.ShouldPrefetchBootAssets(active.Manifest.UtilCommit, active.Manifest.UtilVersion) {
		if err := installer.EnsureCachedAssets(ctx, cfgCopy.XDGCacheDir(), installer.PinnedBootAssets, nil, nil); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if errors.Is(err, context.Canceled) {
				return err
			}
			a.emitLog(cloneName, "Boot asset pre-fetch skipped (reims-ctl will retry): "+err.Error())
		}
	}
	if err := c.RegisterCoWClone(ctx, createOpts, w, w); err != nil {
		return err
	}
	if postSet, ok := reims.PostCreateSetOptsWithCapture(createOpts, c.AllowsSetCapture()); ok {
		if serr := c.Set(ctx, postSet, w, w); serr != nil {
			a.emitLog(cloneName, fmt.Sprintf("Warning: could not apply clone settings: %v", serr))
		}
	}
	srcDisplay := vmstart.ReadVMDisplay(src.Directory)
	if src.GuestLang != "" || vmstart.HasSavedVMAffinity(src.Directory) || srcDisplay.AutoResolution || srcDisplay.LockAspectRatio {
		if cloned, serr := c.Show(ctx, cloneName); serr == nil && cloned.Directory != "" {
			if srcDisplay.AutoResolution || srcDisplay.LockAspectRatio {
				if _, aerr := vmstart.SaveVMDisplay(cloned.Directory, vmstart.VMDisplayConfig{
					AutoResolution:  srcDisplay.AutoResolution,
					LockAspectRatio: srcDisplay.LockAspectRatio,
				}); aerr != nil {
					a.emitLog(cloneName, fmt.Sprintf("Warning: could not copy display settings: %v", aerr))
				}
			}
			if src.GuestLang != "" {
				prep, lerr := a.prep(cloneName)
				if lerr == nil {
					lerr = prep.ApplyGuestLang(ctx, cloned.Directory, src.GuestLang, false)
				}
				if lerr != nil {
					a.emitLog(cloneName, fmt.Sprintf("Warning: could not apply clone language (%s): %v", src.GuestLang, lerr))
				}
			}
			if werr := writeVMMacOS(cloned.Directory, readVMMacOS(src.Directory)); werr != nil {
				a.emitLog(cloneName, fmt.Sprintf("Warning: could not copy macOS release: %v", werr))
			}
			if vmstart.HasSavedVMAffinity(src.Directory) {
				if _, aerr := vmstart.SaveVMAffinity(cloned.Directory, vmstart.ReadVMAffinity(src.Directory), rep.LogicalCPUs); aerr != nil {
					a.emitLog(cloneName, fmt.Sprintf("Warning: could not copy CPU affinity setting: %v", aerr))
				}
			}
		}
	}
	a.emitLog(cloneName, fmt.Sprintf("CoW clone %s ready (backing image %s untouched)", cloneName, srcDisk))
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}
