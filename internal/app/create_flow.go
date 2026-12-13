package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/installer"
	"github.com/lemon-casino/UNR/internal/networkmsg"
	"github.com/lemon-casino/UNR/internal/opencore"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) createVMFlow(opts reims.CreateOpts, connectedDisplays func() []host.DisplayInfo) (err error) {
	defer a.localizeNetworkError(&err)
	if connectedDisplays == nil {
		connectedDisplays = host.ConnectedDisplays
	}
	if issues := a.ValidateCreate(opts); len(issues) > 0 {
		return fmt.Errorf("%s", issues[0].Message)
	}
	if opts.NetworkMode != "" {
		enabled := opts.NetworkMode != "off"
		opts.Network = &enabled
	}
	if opts.NetworkMode == "bridge" {
		opts.SSHPort = 0
	}
	cfgCopy := a.runtimeConfig()
	active, err := rt.ResolveActive(&cfgCopy)
	if err != nil {
		return err
	}
	if !active.Manifest.HasCapability("win32-native-aio") {
		loc := i18n.EffectiveLocale(cfgCopy.Locale)
		if dcache := strings.TrimSpace(opts.DiskCache); dcache != "" && !strings.EqualFold(dcache, "default") {
			return errors.New(i18n.T(loc, "validate.disk_cache_requires_runtime"))
		}
		if reims.IsWindowsRawDevicePath(opts.Disk) {
			return errors.New(i18n.T(loc, "validate.raw_disk_requires_runtime"))
		}
	}
	c := reims.NewClient(&cfgCopy, *active)
	autoResolution := opts.AutoResolution != nil && *opts.AutoResolution && vmstart.SupportsAutoResolution(opts.Graphics)

	// Always defer starting to StartVM so commit-memory checks, Win10 cold-reboot
	// QMP wiring, and Win11 WHPX nested-virt fallback apply uniformly.
	startAfterCreate := opts.Start
	opts.Start = false

	ctx, cancel := context.WithCancel(a.baseCtx())
	defer cancel()
	taskID, w, finishTask := a.ctlTaskWriterWithCancel("vm-create", opts.Name, cancel)
	if opts.NetworkMode == "bridge" {
		tasks.update(taskID, installer.Update{Kind: installer.KindStep, Message: networkmsg.Text(a.locale(), "log.create_network_prepare"), Percent: -1})
	}
	if err := a.prepareCreateNetwork(ctx, c, opts); err != nil {
		finishTask(err)
		return err
	}
	a.emitLog(opts.Name, "Creating VM "+opts.Name+"...")

	existingVMs, _ := c.List(ctx)
	if removed, rerr := reims.CleanAbortedCreateDir(cfgCopy.XDGDataDir(), opts, existingVMs); rerr != nil {
		a.emitLog(opts.Name, "Warning: could not clean unfinished VM directory: "+rerr.Error())
	} else if removed != "" {
		a.emitLog(opts.Name, "Removed unfinished directory from an earlier interrupted create: "+removed)
	}

	// Ensure any requested macOS installer is downloaded via installer.Client
	// before invoking reims-ctl create, so the Installers page, sidebar, and
	// concurrent downloads share live byte progress, queueing and deduplication.
	// reims-ctl create checks the same shared installers directory and reuses
	// the completed image without downloading again.
	if dlKind, dlVersion := createInstallerTarget(opts); dlKind != "" {
		ic := installer.NewClient(&cfgCopy, *active)
		cached, _ := ic.ListCached()
		var resolvedInstallerPath string
		if found := findCompleteCachedInstaller(cached, dlKind, dlVersion); found != nil && !installerDownloads.hasActive(dlKind, dlVersion) {
			resolvedInstallerPath = found.Path
		} else {
			res, derr := a.ensureInstallerForTask(ctx, taskID, "vm-create", opts.Name, dlKind, dlVersion, func(dlCtx context.Context, onUpdate func(installer.Update)) (*installer.Result, error) {
				if dlKind == "offline" {
					return ic.DownloadOffline(dlCtx, dlVersion, onUpdate)
				}
				return ic.DownloadOnline(dlCtx, dlVersion, onUpdate)
			})
			if derr != nil {
				if errors.Is(derr, context.Canceled) || ctx.Err() != nil {
					finishTask(context.Canceled)
					a.emitLog(opts.Name, "Create canceled.")
					return context.Canceled
				}
				finishTask(derr)
				a.emitLog(opts.Name, "Create error: "+derr.Error())
				return derr
			}
			if res != nil && res.Image != "" {
				resolvedInstallerPath = res.Image
				a.emitLog(opts.Name, "Installer ready: "+res.Image)
			}
		}
		// When the image lives in the layered ImageRoot (<ImageRoot>/macos) rather
		// than reims-ctl's legacy XDG installers folder, pass --installer directly
		// so reims-ctl attaches it in place instead of re-downloading.
		if resolvedInstallerPath != "" && filepath.Clean(filepath.Dir(resolvedInstallerPath)) != filepath.Clean(installer.LegacyDir(&cfgCopy)) {
			if opts.Offline && opts.Network == nil {
				netOff := false
				opts.Network = &netOff
			}
			opts.Installer = resolvedInstallerPath
			opts.MacOS = ""
		}
	}

	// Pre-fetch reims-util's SHA-256 pinned boot assets (OpenCore, OcBinaryData,
	// and OVMF) via Go's netproxy client so downloads honor Windows system root
	// certificates, OS proxy settings, GitHub China mirror acceleration, and an
	// idle-read timeout instead of falling back to reims-util's webpki-roots.
	if installer.ShouldPrefetchBootAssets(active.Manifest.UtilCommit, active.Manifest.UtilVersion) {
		lastStep := ""
		perr := installer.EnsureCachedAssets(ctx, cfgCopy.XDGCacheDir(), installer.PinnedBootAssets, nil, func(u installer.Update) {
			if u.Kind == installer.KindStep && u.Message != "" && u.Message != lastStep {
				lastStep = u.Message
				a.emitLog(opts.Name, opts.Name+": "+u.Message)
			}
			tasks.update(taskID, u)
		})
		if perr != nil {
			if errors.Is(perr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				finishTask(context.Canceled)
				a.emitLog(opts.Name, "Create canceled.")
				return context.Canceled
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				finishTask(ctxErr)
				a.emitLog(opts.Name, "Create error: "+ctxErr.Error())
				return ctxErr
			}
			a.emitLog(opts.Name, "Pre-fetch boot assets skipped (reims-ctl will retry): "+perr.Error())
		}
	}

	// Convert VMDK / RAW disks into qcow2 before invoking reims-ctl create.
	var convertedTmp string
	if opts.Disk != "" && reims.NeedsDiskConversion(opts.Disk) {
		convertedTmp = filepath.Join(cfgCopy.TempDir(), fmt.Sprintf("import-%s-%d.qcow2", opts.Name, time.Now().Unix()))
		defer os.Remove(convertedTmp)
		a.emitLog(opts.Name, fmt.Sprintf("Converting %s to qcow2 via qemu-img...", filepath.Base(opts.Disk)))
		env := rt.BuildChildEnv(&cfgCopy, *active)
		if cerr := reims.ConvertDiskToQCOW2(ctx, active.QemuImgPath(), env, opts.Disk, convertedTmp, w, w); cerr != nil {
			if ctx.Err() != nil {
				cerr = context.Canceled
			}
			finishTask(cerr)
			if errors.Is(cerr, context.Canceled) {
				a.emitLog(opts.Name, "Create canceled.")
			} else {
				a.emitLog(opts.Name, "Disk conversion error: "+cerr.Error())
			}
			return cerr
		}
		opts.Disk = convertedTmp
		opts.DiskMode = "copy"
	}

	if autoResolution {
		opts.Resolution, _ = host.RecommendAutoResolution(host.PrimaryDisplayOf(connectedDisplays()), opts.Borderless != nil && *opts.Borderless, c.DisplayFixedMode)
	}
	err = c.Create(ctx, opts, w, w)
	if err != nil {
		if ctx.Err() != nil {
			err = context.Canceled
		}
		finishTask(err)
		if errors.Is(err, context.Canceled) {
			a.emitLog(opts.Name, "Create canceled.")
		} else {
			a.emitLog(opts.Name, "Create error: "+err.Error())
		}
		return err
	}
	if postSet, ok := reims.PostCreateSetOptsWithCapture(opts, c.AllowsSetCapture()); ok {
		var parts []string
		if postSet.DiskController != "" {
			parts = append(parts, "disk="+strings.ToUpper(postSet.DiskController))
		}
		if postSet.Capture != nil && !*postSet.Capture {
			parts = append(parts, "capture=off")
		}
		a.emitLog(opts.Name, fmt.Sprintf("Applying VM defaults for %s (%s)...", opts.Name, strings.Join(parts, ", ")))
		if serr := c.Set(ctx, postSet, w, w); serr != nil {
			a.emitLog(opts.Name, fmt.Sprintf("Warning: could not apply post-create defaults (%s): %v", strings.Join(parts, ", "), serr))
		}
	}
	guestLang := strings.TrimSpace(opts.GuestLang)
	if guestLang == "" && opts.SourceMode != "disk" {
		guestLang = opencore.DefaultGuestLang(cfgCopy.Locale)
	}
	release := ""
	if opts.SourceMode != "disk" {
		release = strings.TrimSpace(opts.MacOS)
	}
	vmDir := ""
	if autoResolution || guestLang != "" || release != "" {
		vmDir = strings.TrimSpace(opts.Dir)
		if d, serr := c.Show(ctx, opts.Name); serr == nil && d.Directory != "" {
			vmDir = d.Directory
		} else if vmDir == "" {
			vmDir = filepath.Join(cfgCopy.XDGDataDir(), "reims-ctl", "vms", opts.Name)
		}
	}
	if autoResolution {
		if _, aerr := vmstart.SaveVMAutoResolution(vmDir, true); aerr != nil {
			finishTask(aerr)
			return aerr
		}
	}
	if werr := writeVMMacOS(vmDir, release); werr != nil {
		a.emitLog(opts.Name, fmt.Sprintf("Warning: could not record macOS release (%s): %v", release, werr))
	}
	if guestLang != "" {
		prep, lerr := a.prep(opts.Name)
		if lerr == nil {
			lerr = prep.ApplyGuestLang(ctx, vmDir, guestLang, false)
		}
		if lerr != nil {
			a.emitLog(opts.Name, fmt.Sprintf("Warning: could not apply macOS language (%s): %v", guestLang, lerr))
		}
	}
	if opts.NetworkMode == "bridge" {
		if _, networkErr := a.applyVMNetwork(ctx, opts.Name, "bridge", opts.UplinkGUID); networkErr != nil {
			err = networkmsg.Error("create_bridge_pending", networkErr, "name", opts.Name)
			finishTask(err)
			a.emitLog(opts.Name, networkmsg.Text(a.locale(), "log.create_bridge_failed")+" "+networkmsg.Localize(networkErr, a.locale()).Error())
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
			return err
		}
	}
	finishTask(nil)
	a.emitLog(opts.Name, "VM "+opts.Name+" ready.")
	wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	if startAfterCreate {
		return a.StartVM(opts.Name)
	}
	return nil
}

func createInstallerTarget(opts reims.CreateOpts) (kind, version string) {
	if strings.TrimSpace(opts.Disk) != "" || strings.TrimSpace(opts.Installer) != "" {
		return "", ""
	}
	if opts.SourceMode == "disk" || opts.SourceMode == "installer" {
		return "", ""
	}
	v := strings.TrimSpace(opts.MacOS)
	if v == "" {
		return "", ""
	}
	if opts.Offline || opts.SourceMode == "offline" {
		return "offline", v
	}
	return "online", v
}
