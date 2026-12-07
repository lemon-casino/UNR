package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/qemu"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/osicons"
	"github.com/lemon-casino/UNR/internal/plugin"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) driverRouterRef() *driver.Router {
	a.mu.Lock()
	dr := a.driverRouter
	a.mu.Unlock()
	return dr
}

func driverOSKind(drv driver.Driver, info driver.VMInfo) string {
	if info.DriverData != nil {
		if s, ok := info.DriverData["os_kind"].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	id := info.DriverID
	if id == "" && drv != nil {
		id = drv.ID()
	}
	switch id {
	case "", driver.BuiltinReimsMacOSDriverID:
		return "macos"
	case driver.BuiltinQemuLinuxDriverID:
		return "linux"
	case driver.BuiltinQemuAndroidDriverID:
		return "android"
	default:
		low := strings.ToLower(id)
		switch {
		case strings.Contains(low, "linux"):
			return "linux"
		case strings.Contains(low, "android"):
			return "android"
		case strings.Contains(low, "windows"):
			return "windows"
		default:
			return "guest"
		}
	}
}

func (a *App) listNonMacOSVMs(ctx context.Context) []reims.VMListItem {
	dr := a.driverRouterRef()
	if dr == nil {
		return nil
	}
	var out []reims.VMListItem
	for _, drv := range dr.Drivers() {
		if drv.ID() == driver.BuiltinReimsMacOSDriverID {
			continue
		}
		items, err := drv.List(ctx)
		if err != nil {
			continue
		}
		for _, it := range items {
			out = append(out, reims.VMListItem{
				Name:         it.Name,
				Dir:          it.Directory,
				PID:          it.PID,
				State:        it.State,
				DriverID:     drv.ID(),
				DriverName:   drv.DisplayName().EnUS,
				OSKind:       driverOSKind(drv, it),
				Capabilities: it.Capabilities,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// resolveNonMacOSDriver finds an active non-macOS driver that owns vmName.
func (a *App) resolveNonMacOSDriver(ctx context.Context, vmName string) (driver.Driver, driver.VMInfo, bool) {
	dr := a.driverRouterRef()
	if dr == nil || strings.TrimSpace(vmName) == "" {
		return nil, driver.VMInfo{}, false
	}
	for _, drv := range dr.Drivers() {
		if drv.ID() == driver.BuiltinReimsMacOSDriverID {
			continue
		}
		if info, err := drv.Show(ctx, vmName); err == nil {
			return drv, info, true
		}
	}
	return nil, driver.VMInfo{}, false
}

func vmInfoToDetail(drv driver.Driver, info driver.VMInfo) reims.VMDetail {
	osKind := driverOSKind(drv, info)
	data := info.DriverData
	strVal := func(key string) string {
		if data == nil {
			return ""
		}
		if v, ok := data[key]; ok && v != nil {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		return ""
	}
	boolVal := func(key string) bool {
		if data == nil {
			return false
		}
		b, _ := data[key].(bool)
		return b
	}
	intVal := func(key string) int {
		if data == nil {
			return 0
		}
		switch v := data[key].(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		case string:
			n, _ := strconv.Atoi(strings.TrimSpace(v))
			return n
		default:
			return 0
		}
	}

	isoPath := strVal("iso_path")
	diskPath := strVal("disk_path")
	if diskPath == "" {
		diskPath = info.DiskSummary
	}
	gfx := strVal("graphics")
	if eff := strVal("effective_graphics"); eff != "" && info.State == "running" {
		gfx = eff
	}
	netOn := boolVal("network")
	netMode := strings.ToLower(strVal("network_mode"))
	if netMode == "" {
		if netOn {
			netMode = "nat"
		} else {
			netMode = "off"
		}
	}
	netOn = netMode != "off"
	sshPort := intVal("ssh_port")
	adbPort := intVal("adb_port")
	netSummary := "disabled"
	if netMode == "bridge" {
		netSummary = "bridge (Npcap)"
	} else if netOn {
		var fwds []string
		if sshPort > 0 {
			fwds = append(fwds, fmt.Sprintf("SSH 127.0.0.1:%d -> 22", sshPort))
		}
		if adbPort > 0 {
			fwds = append(fwds, fmt.Sprintf("ADB 127.0.0.1:%d -> 5555", adbPort))
		}
		if len(fwds) > 0 {
			netSummary = fmt.Sprintf("user NAT (%s)", strings.Join(fwds, ", "))
		} else {
			netSummary = "user NAT"
		}
	}
	drvName := info.DriverName
	if drvName == "" && drv != nil {
		drvName = drv.DisplayName().EnUS
	}
	caps := info.Capabilities
	if len(caps) == 0 && drv != nil {
		caps = drv.Capabilities()
	}
	displays := intVal("displays")
	if displays < 1 {
		displays = 1
	}
	det := reims.VMDetail{
		Name:           info.Name,
		State:          info.State,
		Kind:           osKind,
		Directory:      info.Directory,
		CPUs:           info.CPUs,
		Memory:         info.Memory,
		Disk:           diskPath,
		DiskCache:      strVal("disk_cache"),
		Graphics:       gfx,
		Display:        "sdl",
		Resolution:     strVal("resolution"),
		Displays:       displays,
		Borderless:     boolVal("borderless"),
		HasInstaller:   isoPath != "",
		InstallerPath:  isoPath,
		Audio:          boolVal("audio"),
		Network:        netOn,
		NetworkSummary: netSummary,
		NetworkMode:    netMode,
		SSHPort:        sshPort,
		ADBPort:        adbPort,
		Logs:           true,
		ExtraArgs:      strVal("extra_args"),
		DriverID:       drv.ID(),
		DriverName:     drvName,
		OSKind:         osKind,
		Firmware:       strVal("firmware"),
		Capabilities:   caps,
		DriverData:     data,
	}
	if det.State == "stopped" && reims.HasSuspendState(det.Directory) {
		det.State = "suspended"
		if sinfo, err := reims.ReadSuspendInfo(det.Directory); err == nil {
			det.SuspendInfo = sinfo
		}
	}
	return det
}

func (a *App) checkHostForDriverStart(loc i18n.Locale, rep host.Report, memory string) error {
	switch rep.WHPX {
	case host.WHPXReady:
	case host.WHPXMissing:
		return fmt.Errorf("%s", i18n.T(loc, "err.whpx_missing"))
	case host.WHPXHypervisorOff:
		return fmt.Errorf("%s", i18n.T(loc, "err.whpx_hypervisor_off"))
	case host.WHPXNoHypervisor:
		return fmt.Errorf("%s", i18n.T(loc, "err.whpx_no_hypervisor"))
	default:
		return fmt.Errorf("%s", i18n.T(loc, "err.whpx_unsupported"))
	}
	if avail, ok := host.CommitAvailGB(); ok {
		if memGB, ok := reims.ParseSizeGB(memory); ok && memGB+host.StartMarginGB > avail {
			return fmt.Errorf("%s", i18n.T(loc, "err.commit_memory", memGB+host.StartMarginGB, memGB, avail, host.RecommendedMemoryGB(rep)))
		}
	}
	return nil
}

func (a *App) startDriverVM(drv driver.Driver, info driver.VMInfo) error {
	name := info.Name
	if info.State == "stopped" && reims.HasSuspendState(info.Directory) {
		if qdrv, ok := drv.(*qemu.Driver); ok {
			return a.resumeDriverVM(qdrv, info)
		}
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	loc := i18n.EffectiveLocale(a.cfg.Locale)
	mgr := a.pluginMgr
	a.mu.Unlock()

	rep := host.Inspect(root)
	if err := a.checkHostForDriverStart(loc, rep, info.Memory); err != nil {
		a.emitLog(name, "Start refused: "+err.Error())
		return err
	}

	a.cancelRebootWatcher(name)
	releaseNet, err := a.prepareDriverVMNetwork(a.baseCtx(), drv, info)
	if err != nil {
		a.emitLog(name, "Start refused: "+err.Error())
		return err
	}
	if releaseNet != nil {
		defer releaseNet()
	}
	a.syncVMProxyRelayOnStart(name, vmInfoToDetail(drv, info))

	a.mu.Lock()
	a.transitions[name] = "starting"
	delete(a.pendingChanges, name)
	a.mu.Unlock()
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}

	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	a.syncDriverGuestTools(drv, info)
	a.emitLog(name, fmt.Sprintf("Starting %s (%s)...", name, drv.ID()))
	if err := drv.Start(a.baseCtx(), name, w, w); err != nil {
		a.stopPacketBridge(name)
		a.mu.Lock()
		delete(a.transitions, name)
		a.mu.Unlock()
		a.emitLog(name, "Start error: "+err.Error())
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
		return err
	}
	var rebootQMPAddr string
	if live, showErr := drv.Show(a.baseCtx(), name); showErr == nil {
		if live.PID != nil && *live.PID > 0 {
			a.applySavedVMAffinity(name, live.Directory, rep, *live.PID, live.CPUs)
			if osKind := driverOSKind(drv, live); osicons.Has(osKind) {
				go a.watchVMWindowIcon(a.baseCtx(), osKind, *live.PID)
			}
		}
		liveDet := vmInfoToDetail(drv, live)
		if liveDet.NetworkMode == "nat" && liveDet.Directory != "" {
			go vmstart.ApplySavedPortForwards(a.baseCtx(), liveDet.Directory, liveDet.SSHPort, func(line string) {
				a.emitLog(name, line)
			})
		}
		if live.DriverData != nil {
			if rs, ok := live.DriverData["reboot_qmp_socket"].(string); ok && strings.TrimSpace(rs) != "" {
				rebootQMPAddr = "unix:" + strings.TrimSpace(rs)
			}
		}
	}
	if rebootQMPAddr != "" {
		a.watchWin10ColdReboot(name, rebootQMPAddr)
	}
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStart, plugin.VMEventPayload{
			VMName:   name,
			VMDir:    info.Directory,
			DriverID: drv.ID(),
			QMPAddr:  rebootQMPAddr,
		})
	}
	a.wakePoll()
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

func (a *App) stopDriverVM(drv driver.Driver, name string, force bool) error {
	a.cancelRebootWatcher(name)
	a.mu.Lock()
	mgr := a.pluginMgr
	a.transitions[name] = "stopping"
	a.mu.Unlock()
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMBeforeStop, plugin.VMEventPayload{
			VMName:   name,
			DriverID: drv.ID(),
		})
	}
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	a.emitLog(name, fmt.Sprintf("Stopping %s (force=%v)...", name, force))
	if err := drv.Stop(a.baseCtx(), name, force, w, w); err != nil {
		a.mu.Lock()
		delete(a.transitions, name)
		a.mu.Unlock()
		a.emitLog(name, "Stop error: "+err.Error())
		return err
	}
	a.stopPacketBridge(name)
	a.stopVMProxyRelay(name)
	a.mu.Lock()
	delete(a.pendingChanges, name)
	a.mu.Unlock()
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMAfterStop, plugin.VMEventPayload{
			VMName:   name,
			DriverID: drv.ID(),
		})
	}
	a.wakePoll()
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

func (a *App) deleteDriverVM(drv driver.Driver, name string, keepFiles bool) error {
	a.cancelRebootWatcher(name)
	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	a.emitLog(name, fmt.Sprintf("Deleting %s (keepFiles=%v)...", name, keepFiles))
	if err := drv.Delete(a.baseCtx(), name, keepFiles, w, w); err != nil {
		a.emitLog(name, "Delete error: "+err.Error())
		return err
	}
	a.mu.Lock()
	delete(a.pendingChanges, name)
	delete(a.transitions, name)
	delete(a.diskPaths, name)
	delete(a.procSamples, name)
	mgr := a.pluginMgr
	a.mu.Unlock()
	a.stopPacketBridge(name)
	a.stopVMProxyRelay(name)
	releaseVMTyping(name)
	a.removeVMThumbnail(name)
	if mgr != nil {
		mgr.Registry().Hooks().DispatchObserve(plugin.EventVMDeleted, plugin.VMEventPayload{
			VMName:   name,
			DriverID: drv.ID(),
		})
	}
	a.wakePoll()
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

// ValidateDriverCreate validates a VM creation request against a non-macOS driver.
func (a *App) ValidateDriverCreate(req driver.CreateRequest) ([]driver.ValidationIssue, error) {
	dr := a.driverRouterRef()
	if dr == nil {
		return nil, errors.New("driver router not initialized")
	}
	drv, err := dr.DriverByID(req.DriverID)
	if err != nil {
		return nil, err
	}
	return drv.ValidateCreate(a.baseCtx(), req), nil
}

// ValidateDriverSettings validates settings changes for any non-macOS driver VM.
func (a *App) ValidateDriverSettings(name string, changes map[string]any) ([]driver.ValidationIssue, error) {
	drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name)
	if !ok {
		return nil, fmt.Errorf("VM %q is not owned by a generic driver", name)
	}
	return drv.ValidateSet(a.baseCtx(), driver.SetRequest{Name: name, Changes: changes}), nil
}

// ApplyDriverSettings persists settings changes for any non-macOS driver VM.
func (a *App) ApplyDriverSettings(name string, changes map[string]any) error {
	drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name)
	if !ok {
		return fmt.Errorf("VM %q is not owned by a generic driver", name)
	}
	req := driver.SetRequest{Name: name, Changes: changes}
	if issues := drv.ValidateSet(a.baseCtx(), req); len(issues) > 0 {
		return errors.New(issues[0].Message)
	}
	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	if err := drv.Set(a.baseCtx(), req, w, w); err != nil {
		return err
	}
	a.wakePoll()
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

// InvokeDriverAction dispatches a driver-specific action (attach_iso, eject_iso, etc.).
func (a *App) InvokeDriverAction(name, action string, params map[string]any) (any, error) {
	drv, _, ok := a.resolveNonMacOSDriver(a.baseCtx(), name)
	if !ok {
		return nil, fmt.Errorf("VM %q is not owned by a generic driver", name)
	}
	ad, ok := drv.(driver.ActionDriver)
	if !ok {
		return nil, fmt.Errorf("driver %s does not support custom actions", drv.ID())
	}
	res, err := ad.InvokeAction(a.baseCtx(), name, action, params)
	if err == nil {
		a.wakePoll()
		if a.ctx != nil {
			wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
		}
	}
	return res, err
}

func decodeDriverSnapshots(raw any) []reims.DiskSnapshot {
	if raw == nil {
		return nil
	}
	if entries, ok := raw.([]qemu.SnapshotEntry); ok {
		out := make([]reims.DiskSnapshot, 0, len(entries))
		for _, e := range entries {
			out = append(out, reims.DiskSnapshot{
				ID:           e.ID,
				Name:         e.Name,
				CreatedAt:    e.DateSec,
				VMStateBytes: e.VMSize,
			})
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
		return out
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var entries []qemu.SnapshotEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil
	}
	return decodeDriverSnapshots(entries)
}

func (a *App) activeRuntimesMap(cfg *config.Config) map[string]*rt.Installed {
	out := make(map[string]*rt.Installed)
	kinds := []string{rt.DefaultKind, rt.KindQemuVirtio}
	a.mu.Lock()
	kr := a.runtimeKinds
	a.mu.Unlock()
	if kr != nil {
		for _, spec := range kr.List() {
			found := false
			for _, k := range kinds {
				if strings.EqualFold(k, spec.Kind) {
					found = true
					break
				}
			}
			if !found {
				kinds = append(kinds, spec.Kind)
			}
		}
	}
	for _, kind := range kinds {
		if inst, err := rt.ResolveForKind(cfg, kind); err == nil && inst != nil {
			cp := *inst
			out[kind] = &cp
		}
	}
	return out
}
