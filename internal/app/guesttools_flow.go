package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/networkmsg"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	"github.com/lemon-casino/UNR/internal/vmstart"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) lockGuestToolsVM(name string) func() {
	entry, _ := a.guestToolsConfigLocks.LoadOrStore(strings.ToLower(name), &sync.Mutex{})
	mu := entry.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (a *App) vmDeleteEpoch(name string) uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.vmDeleteEpochs[strings.ToLower(name)]
}

func requireGuestToolsVM(vmDir string) error {
	// reims-ctl can leave the directory and disks behind when deleting a VM.
	if _, err := os.Stat(filepath.Join(vmDir, "vm.toml")); err == nil {
		return nil
	}
	_, err := os.Stat(filepath.Join(vmDir, "vm.json"))
	return err
}

// Call with the VM's config lock held.
func (a *App) registerGuestToolsConfig(srv *guesttools.Server, vmDir string, cfg guesttools.VMConfig) error {
	if err := requireGuestToolsVM(vmDir); err != nil {
		return err
	}
	validated, _ := a.validatedShareConfig(cfg)
	srv.RegisterVM(validated)
	return nil
}

func (a *App) loadAndRegisterGuestTools(srv *guesttools.Server, port int, vmDir, name string, epoch uint64, networkMode ...string) (guesttools.VMConfig, error) {
	unlock := a.lockGuestToolsVM(name)
	defer unlock()
	if a.vmDeleteEpoch(name) != epoch {
		return guesttools.VMConfig{}, os.ErrNotExist
	}
	if err := requireGuestToolsVM(vmDir); err != nil {
		return guesttools.VMConfig{}, err
	}
	cfg, err := guesttools.LoadOrCreateVMConfig(vmDir, name, a.vmSharedDir(name), port)
	if err == nil && len(networkMode) > 0 {
		if networkMode[0] == "bridge" && a.npcapPluginEnabled() {
			previousOut, previousIn := cfg.ManagementOutPort, cfg.ManagementInPort
			previousOutSock, previousInSock := cfg.ManagementOutSock, cfg.ManagementInSock
			if !reims.HasSuspendState(vmDir) {
				cfg.ManagementOutSock = reims.VMUnixSocketPath(vmDir, a.tempDir(), name, "gt-out.sock")
				cfg.ManagementInSock = reims.VMUnixSocketPath(vmDir, a.tempDir(), name, "gt-in.sock")
				cfg.ManagementOutPort = 0
				cfg.ManagementInPort = 0
			}
			cfg.VMDir = vmDir
			cfg.QEMUPath = a.activeQemuPathForVMDir(vmDir)
			cfg, err = srv.EnsureManagementNetwork(cfg)
			if err == nil && (previousOut != cfg.ManagementOutPort || previousIn != cfg.ManagementInPort || previousOutSock != cfg.ManagementOutSock || previousInSock != cfg.ManagementInSock) {
				err = guesttools.SaveVMConfig(vmDir, cfg)
			}
		} else {
			srv.StopManagementNetwork(name)
		}
	}
	if err == nil {
		err = a.registerGuestToolsConfig(srv, vmDir, cfg)
	}
	return cfg, err
}

// 启动钩子仍通过宿主回调登记，管理通道配置与上游共享配置使用同一把锁。
func (a *App) loadAndRegisterNetworkGuestTools(srv *guesttools.Server, port int, vmDir, name string, epoch uint64) (guesttools.VMConfig, error) {
	c, err := a.client()
	if err != nil {
		return guesttools.VMConfig{}, err
	}
	d, err := c.Show(a.baseCtx(), name)
	if err != nil {
		return guesttools.VMConfig{}, err
	}
	if !strings.EqualFold(filepath.Clean(d.Directory), filepath.Clean(vmDir)) {
		return guesttools.VMConfig{}, os.ErrNotExist
	}
	return a.loadAndRegisterGuestTools(srv, port, vmDir, name, epoch, d.NetworkMode)
}

func (a *App) vmSharedDir(name string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil {
		return ""
	}
	return filepath.Join(a.cfg.SharedDir(), name)
}

func (a *App) syncClipboardStagingDir() {
	a.mu.Lock()
	srv := a.guestTools
	var dir string
	if !a.needsSetup && a.cfg != nil && strings.TrimSpace(a.cfg.DataRoot) != "" {
		dir = filepath.Join(a.cfg.TempDir(), "clipboard-files")
	}
	a.mu.Unlock()
	if srv != nil {
		srv.SetClipStagingDir(dir)
	}
}

func (a *App) guestToolsImagePath(name string) string {
	a.mu.Lock()
	cacheDir := a.cfg.XDGCacheDir()
	a.mu.Unlock()
	return filepath.Join(cacheDir, "lemon-unr", "guest-tools", name+"-tools.img")
}

func (a *App) stagedGuestToolsImagePath(name string) string {
	a.mu.Lock()
	cacheDir := a.cfg.XDGCacheDir()
	a.mu.Unlock()
	return filepath.Join(cacheDir, "lemon-unr", "guest-tools", fmt.Sprintf("%s-tools-%d.img", name, time.Now().UnixMilli()))
}

// pruneStagedGuestToolsImages removes older staged `<name>-tools-*.img` files
// left over from rebuilding REIMSTOOLS while QEMU held the canonical disk open.
func (a *App) pruneStagedGuestToolsImages(name, keepPath string) {
	if name == "" {
		return
	}
	dir := filepath.Dir(a.guestToolsImagePath(name))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := strings.ToLower(name + "-tools-")
	keepClean := filepath.Clean(keepPath)
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		low := strings.ToLower(ent.Name())
		if !strings.HasPrefix(low, prefix) || !strings.HasSuffix(low, ".img") {
			continue
		}
		full := filepath.Clean(filepath.Join(dir, ent.Name()))
		if strings.EqualFold(full, keepClean) {
			continue
		}
		_ = os.Remove(full)
	}
}

// coalesceGuestToolsPending updates per-VM pending changes for Guest Tools
// attach/detach while running so opposite toggles cancel cleanly and never
// leave contradictory or duplicate `guest_tools` entries behind.
func coalesceGuestToolsPending(prev []PendingChange, attaching, currentlyAttached, imageChanged bool) []PendingChange {
	liveAttached := currentlyAttached
	var kept []PendingChange
	for _, p := range prev {
		if p.Field != "guest_tools" {
			kept = append(kept, p)
			continue
		}
		switch p.From {
		case "detached":
			liveAttached = false
		case "attached":
			liveAttached = true
		}
	}
	if attaching {
		if !liveAttached {
			kept = append(kept, PendingChange{Field: "guest_tools", From: "detached", To: "attached"})
		} else if imageChanged {
			kept = append(kept, PendingChange{Field: "guest_tools", From: "attached", To: "updated"})
		}
	} else if liveAttached {
		kept = append(kept, PendingChange{Field: "guest_tools", From: "attached", To: "ejected"})
	}
	return kept
}

func (a *App) updateGuestToolsPending(name string, attaching, currentlyAttached, imageChanged bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pendingChanges == nil {
		a.pendingChanges = make(map[string][]PendingChange)
	}
	next := coalesceGuestToolsPending(a.pendingChanges[name], attaching, currentlyAttached, imageChanged)
	if len(next) == 0 {
		delete(a.pendingChanges, name)
	} else {
		a.pendingChanges[name] = next
	}
}

// startGuestToolsServer starts the shared localhost HTTP bridge once. Only the
// Guest Tools plugin and the no-plugin-manager fallback may call it; created
// reports whether this call made a new server.
func (a *App) startGuestToolsServer() (srv *guesttools.Server, port int, created bool, err error) {
	a.mu.Lock()
	srv = a.guestTools
	if srv == nil {
		if a.pluginMgr != nil {
			srv = guesttools.NewTransportServer(nil)
		} else {
			srv = guesttools.NewServer(nil)
		}
		srv.SetHostTextHandler(func(vmName, text string) {
			a.mu.Lock()
			mgr := a.pluginMgr
			a.mu.Unlock()
			if mgr != nil && !mgr.Registry().IsActive(builtin.IDInput) {
				return
			}
			a.injectRemoteText(vmName, "", text)
		})
		a.guestTools = srv
		srv.SetHostDNSConfig(a.hostDNSConfigLocked())
		created = true
	}
	a.mu.Unlock()
	a.syncClipboardStagingDir()

	port, err = srv.Start(guesttools.DefaultPort)
	if err != nil {
		return nil, 0, created, err
	}
	return srv, port, created, nil
}

// ensureGuestToolsBridge returns the bridge for features built on Guest Tools.
// With the plugin system up it only hands out the server the Guest Tools
// plugin provides, so switching that plugin off really stops the localhost
// listener instead of the next caller starting it again.
func (a *App) ensureGuestToolsBridge() (*guesttools.Server, int, error) {
	a.mu.Lock()
	mgr := a.pluginMgr
	loc := a.cfg.Locale
	a.mu.Unlock()
	if mgr != nil {
		raw, _ := mgr.Registry().LookupService(builtin.ServiceGuestToolsTransport)
		srv, _ := raw.(*guesttools.Server)
		if srv == nil || srv.Port() <= 0 {
			return nil, 0, errors.New(i18n.T(loc, "err.guest_tools_disabled"))
		}
		return srv, srv.Port(), nil
	}
	srv, port, _, err := a.startGuestToolsServer()
	return srv, port, err
}

// guestToolsEnabled reports whether Guest Tools features are available right
// now: always without a plugin manager, else only while its plugin is active.
func (a *App) guestToolsEnabled() bool {
	_, _, err := a.ensureGuestToolsBridge()
	return err == nil
}

// inputBridgeEnv returns REIMS_GO_INPUT_URL and REIMS_GO_INPUT_TOKEN env vars
// for the VM's QEMU/reims-vgpu-window child process so direct WM_CHAR / IME
// commits can forward to Lemon-UNR's local text router.
func (a *App) inputBridgeEnv(name, vmDir string, epoch uint64) []string {
	if vmDir == "" {
		return nil
	}
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil || port <= 0 {
		return nil
	}
	cfg, err := a.loadAndRegisterGuestTools(srv, port, vmDir, name, epoch)
	if err != nil || cfg.Token == "" {
		return nil
	}
	return []string{
		fmt.Sprintf("REIMS_GO_INPUT_URL=http://127.0.0.1:%d/v1/host-text", port),
		"REIMS_GO_INPUT_TOKEN=" + cfg.Token,
	}
}

func (a *App) registerExistingGuestTools(ctx context.Context) {
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil {
		return
	}
	a.registerVMsWithBridge(ctx, srv, port)
}

// registerVMsWithBridge registers every configured VM's token with srv, so a
// guest agent that is already running reconnects after Lemon-UNR restarts or
// the Guest Tools plugin is switched back on.
func (a *App) registerVMsWithBridge(ctx context.Context, srv *guesttools.Server, port int) {
	vms, err := a.listVMsInternal(ctx)
	if err != nil {
		return
	}
	c, _ := a.client()
	for _, vm := range vms {
		epoch := a.vmDeleteEpoch(vm.Name)
		if isNonMacOSVM(vm) {
			if vm.Dir != "" {
				a.registerSavedGuestToolsConfig(srv, port, vm.Name, vm.Dir, epoch)
			}
			continue
		}
		if c == nil {
			continue
		}
		det, err := c.Show(ctx, vm.Name)
		if err != nil || det.Directory == "" {
			continue
		}
		mode := ""
		if vm.State == "running" {
			mode = det.NetworkMode
		}
		a.registerSavedGuestToolsConfig(srv, port, vm.Name, det.Directory, epoch, mode)
	}
}

func (a *App) registerSavedGuestToolsConfig(srv *guesttools.Server, port int, name, vmDir string, epoch uint64, networkMode ...string) {
	unlock := a.lockGuestToolsVM(name)
	defer unlock()
	if a.vmDeleteEpoch(name) != epoch {
		return
	}
	if err := requireGuestToolsVM(vmDir); err != nil {
		a.emitLog(name, "Warning: could not register Guest Tools config: "+err.Error())
		return
	}
	cfg, ok, err := guesttools.ReadVMConfigStrict(vmDir)
	if err != nil {
		a.emitLog(name, "Warning: could not load Guest Tools config: "+err.Error())
		return
	}
	if !ok {
		return
	}
	cfg.VMName = name
	hasMgmt := (cfg.ManagementOutSock != "" && cfg.ManagementInSock != "") || (cfg.ManagementOutPort > 0 && cfg.ManagementInPort > 0)
	if len(networkMode) > 0 && networkMode[0] == "bridge" && hasMgmt && a.npcapPluginEnabled() {
		cfg.VMDir = vmDir
		cfg.QEMUPath = a.activeQemuPath()
		if _, err := srv.EnsureManagementNetwork(cfg); err != nil {
			a.emitLog(name, networkmsg.Text(a.locale(), "log.management_restore_failed")+" "+networkmsg.Localize(err, a.locale()).Error())
			return
		}
	} else if len(networkMode) > 0 {
		srv.StopManagementNetwork(name)
	}
	sharedDir := a.vmSharedDir(name)
	sharedDirChanged := sharedDir != "" && cfg.SharedDir != sharedDir
	if sharedDirChanged {
		cfg.SharedDir = sharedDir
	}
	if sharedDirChanged || cfg.Port != port {
		cfg.Port = port
		if err := guesttools.SaveVMConfig(vmDir, cfg); err != nil {
			a.emitLog(name, "Warning: could not save Guest Tools config: "+err.Error())
			return
		}
	}
	if err := a.registerGuestToolsConfig(srv, vmDir, cfg); err != nil {
		a.emitLog(name, "Warning: could not register Guest Tools config: "+err.Error())
	}
}

func (a *App) populateGuestToolsDetail(d *reims.VMDetail, epoch uint64) {
	if d == nil || d.Name == "" {
		return
	}
	if d.DriverID != "" && d.DriverID != driver.BuiltinReimsMacOSDriverID {
		iso, _ := d.DriverData["guest_tools_iso"].(string)
		d.GuestToolsAttached = strings.TrimSpace(iso) != ""
	} else {
		d.GuestToolsAttached = reims.HasGuestToolsArgs(d.ExtraArgs)
	}
	d.GuestToolsDisabled = !a.guestToolsEnabled()
	sharedDir := a.vmSharedDir(d.Name)
	d.SharedDir = sharedDir
	unlock := a.lockGuestToolsVM(d.Name)
	defer unlock()
	if a.vmDeleteEpoch(d.Name) != epoch {
		return
	}
	cfg, ok, err := guesttools.ReadVMConfigStrict(d.Directory)
	if err != nil {
		a.emitLog(d.Name, "Warning: could not load Guest Tools config: "+err.Error())
		return
	}
	if ok {
		cfg.VMName = d.Name
		d.GuestToolsConfigured = true
		d.GuestToolsPreventSleep = cfg.PreventSleep
		if sharedDir != "" && cfg.SharedDir != sharedDir {
			cfg.SharedDir = sharedDir
			if err := guesttools.SaveVMConfig(d.Directory, cfg); err != nil {
				a.emitLog(d.Name, "Warning: could not save Guest Tools config: "+err.Error())
			}
		}
		if srv, _, err := a.ensureGuestToolsBridge(); err == nil {
			if err := a.registerGuestToolsConfig(srv, d.Directory, cfg); err != nil {
				a.emitLog(d.Name, "Warning: could not register Guest Tools config: "+err.Error())
				return
			}
			st := srv.Status(d.Name, 15*time.Second)
			d.GuestToolsConnected = st.Connected
			d.GuestToolsMountMode = st.MountMode
			d.GuestToolsSleepActive = st.SleepActive
			d.GuestToolsAgentVersion = st.AgentVersion
		}
	}
}

// syncGuestTools ensures the host HTTP bridge is running and refreshes the
// REIMSTOOLS HFS+ image before VM start when Guest Tools is configured or attached.
func (a *App) syncGuestTools(c *reims.Client, name string, cur *reims.VMDetail, epoch uint64) {
	if cur.Directory == "" {
		return
	}
	attached := reims.HasGuestToolsArgs(cur.ExtraArgs)
	unlock := a.lockGuestToolsVM(name)
	_, configured, err := guesttools.ReadVMConfigStrict(cur.Directory)
	unlock()
	if err != nil {
		a.emitLog(name, "Warning: could not load Guest Tools config: "+err.Error())
		return
	}
	if !attached && !configured {
		return
	}
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil {
		a.emitLog(name, "Warning: could not start Guest Tools bridge: "+err.Error())
		return
	}
	cfg, err := a.loadAndRegisterGuestTools(srv, port, cur.Directory, name, epoch)
	if err != nil {
		a.emitLog(name, "Warning: could not load Guest Tools config: "+err.Error())
		return
	}
	if !attached {
		return
	}
	imgPath := a.guestToolsImagePath(name)
	if err := guesttools.BuildToolsDiskImage(imgPath, cfg); err != nil {
		a.emitLog(name, "Warning: could not refresh REIMSTOOLS disk: "+err.Error())
		return
	}
	merged := reims.MergeGuestToolsArgs(cur.ExtraArgs, imgPath)
	if merged != cur.ExtraArgs {
		if err := c.Set(context.Background(), reims.SetOpts{Name: name, ExtraArgs: &merged}, io.Discard, io.Discard); err == nil {
			cur.ExtraArgs = merged
		}
	}
	a.pruneStagedGuestToolsImages(name, imgPath)
}

func (a *App) linuxGuestToolsISOPath(name string) string {
	a.mu.Lock()
	cacheDir := a.cfg.XDGCacheDir()
	a.mu.Unlock()
	return filepath.Join(cacheDir, "guest-tools-"+name+".iso")
}

func (a *App) stagedLinuxGuestToolsISOPath(name string) string {
	a.mu.Lock()
	cacheDir := a.cfg.XDGCacheDir()
	a.mu.Unlock()
	return filepath.Join(cacheDir, fmt.Sprintf("guest-tools-%s.%d.iso", name, time.Now().UnixNano()))
}

func (a *App) syncDriverGuestTools(drv driver.Driver, info driver.VMInfo) {
	caps := info.Capabilities
	if len(caps) == 0 && drv != nil {
		caps = drv.Capabilities()
	}
	if !slices.Contains(caps, driver.CapGuestTools) {
		return
	}
	if info.Directory == "" || !a.guestToolsEnabled() {
		return
	}
	epoch := a.vmDeleteEpoch(info.Name)
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil {
		a.emitLog(info.Name, "Warning: could not start Guest Tools bridge: "+err.Error())
		return
	}
	sharedDir := a.vmSharedDir(info.Name)
	_ = os.MkdirAll(sharedDir, 0o755)
	netMode, _ := info.DriverData["network_mode"].(string)
	cfg, err := a.loadAndRegisterGuestTools(srv, port, info.Directory, info.Name, epoch, netMode)
	if err != nil {
		a.emitLog(info.Name, "Warning: could not register Guest Tools config: "+err.Error())
		return
	}
	attachedISO, _ := info.DriverData["guest_tools_iso"].(string)
	if strings.TrimSpace(attachedISO) == "" {
		return
	}
	canonical := a.linuxGuestToolsISOPath(info.Name)
	if err := guesttools.BuildLinuxToolsISO(canonical, cfg); err != nil {
		a.emitLog(info.Name, "Warning: could not refresh LEMONTOOLS ISO: "+err.Error())
		return
	}
	if canonical != attachedISO {
		if ad, ok := drv.(driver.ActionDriver); ok {
			_, _ = ad.InvokeAction(context.Background(), info.Name, "attach_guest_tools", map[string]any{"iso_path": canonical})
		}
	}
}

func (a *App) attachDriverGuestTools(drv driver.Driver, info driver.VMInfo, epoch uint64) error {
	ad, ok := drv.(driver.ActionDriver)
	if !ok {
		return fmt.Errorf("driver %s does not support Guest Tools attachment", drv.ID())
	}
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil {
		return err
	}
	sharedDir := a.vmSharedDir(info.Name)
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		return err
	}
	netMode, _ := info.DriverData["network_mode"].(string)
	cfg, err := a.loadAndRegisterGuestTools(srv, port, info.Directory, info.Name, epoch, netMode)
	if err != nil {
		return err
	}
	running := info.State == "running"
	existingISO, _ := info.DriverData["guest_tools_iso"].(string)
	alreadyAttached := strings.TrimSpace(existingISO) != ""
	canonicalPath := a.linuxGuestToolsISOPath(info.Name)
	isoPath := canonicalPath
	if running && alreadyAttached {
		isoPath = a.stagedLinuxGuestToolsISOPath(info.Name)
	}
	if err := guesttools.BuildLinuxToolsISO(isoPath, cfg); err != nil {
		if isoPath == canonicalPath {
			staged := a.stagedLinuxGuestToolsISOPath(info.Name)
			if sErr := guesttools.BuildLinuxToolsISO(staged, cfg); sErr == nil {
				isoPath = staged
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("build LEMONTOOLS ISO: %w", err)
		}
	}
	res, err := ad.InvokeAction(a.baseCtx(), info.Name, "attach_guest_tools", map[string]any{"iso_path": isoPath})
	if err != nil {
		return err
	}
	hotplugged := false
	if m, ok := res.(map[string]any); ok {
		hotplugged, _ = m["hotplugged"].(bool)
	}
	if running && !hotplugged {
		a.updateGuestToolsPending(info.Name, true, alreadyAttached, true)
	} else {
		a.mu.Lock()
		if cur := a.pendingChanges[info.Name]; len(cur) > 0 {
			filtered := cur[:0]
			for _, p := range cur {
				if p.Field != "guest_tools" {
					filtered = append(filtered, p)
				}
			}
			if len(filtered) == 0 {
				delete(a.pendingChanges, info.Name)
			} else {
				a.pendingChanges[info.Name] = filtered
			}
		}
		a.mu.Unlock()
	}
	modeNote := "next start"
	if hotplugged {
		modeNote = "hot-plugged live via USB"
	}
	a.emitLog(info.Name, fmt.Sprintf("Guest Tools ISO (LEMONTOOLS) attached (%s) on 127.0.0.1:%d; shared folder: %s", modeNote, port, sharedDir))
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

func (a *App) detachDriverGuestTools(drv driver.Driver, info driver.VMInfo) error {
	ad, ok := drv.(driver.ActionDriver)
	if !ok {
		return fmt.Errorf("driver %s does not support Guest Tools detachment", drv.ID())
	}
	existingISO, _ := info.DriverData["guest_tools_iso"].(string)
	alreadyAttached := strings.TrimSpace(existingISO) != ""
	res, err := ad.InvokeAction(a.baseCtx(), info.Name, "detach_guest_tools", nil)
	if err != nil {
		return err
	}
	hotUnplugged := false
	if m, ok := res.(map[string]any); ok {
		hotUnplugged, _ = m["hot_unplugged"].(bool)
	}
	if info.State == "running" && alreadyAttached && !hotUnplugged {
		a.updateGuestToolsPending(info.Name, false, alreadyAttached, false)
	}
	a.emitLog(info.Name, "Guest Tools ISO (LEMONTOOLS) ejected; clipboard & shared folder bridge remains active")
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

// AttachGuestTools prepares the per-VM Bearer token, ensures the shared folder
// and localhost bridge are active, builds the read-only REIMSTOOLS HFS+ disk,
// and attaches it to the VM via `reims-ctl set --extra-args`.
func (a *App) AttachGuestTools(name string) error {
	epoch := a.vmDeleteEpoch(name)
	if drv, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		return a.attachDriverGuestTools(drv, info, epoch)
	}
	c, err := a.client()
	if err != nil {
		return err
	}
	d, release, err := vmstart.LockMutableVM(a.baseCtx(), c, name)
	if err != nil {
		return err
	}
	defer release()
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil {
		return err
	}
	sharedDir := a.vmSharedDir(name)
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		return err
	}
	cfg, err := a.loadAndRegisterGuestTools(srv, port, d.Directory, name, epoch)
	if err != nil {
		return err
	}

	ctx := context.Background()
	running := a.isVMRunning(ctx, c, name, d)
	alreadyAttached := reims.HasGuestToolsArgs(d.ExtraArgs)

	// Avoid mutating or overwriting an image currently mounted by a running QEMU
	// (which also hits Windows file-sharing locks). Write a sibling staged image
	// while running; the next VM start switches back to the canonical path and
	// cleans up staged images once QEMU has released the old handle.
	canonicalPath := a.guestToolsImagePath(name)
	imgPath := canonicalPath
	if running && alreadyAttached {
		imgPath = a.stagedGuestToolsImagePath(name)
	}
	if err := guesttools.BuildToolsDiskImage(imgPath, cfg); err != nil {
		if imgPath == canonicalPath {
			staged := a.stagedGuestToolsImagePath(name)
			if sErr := guesttools.BuildToolsDiskImage(staged, cfg); sErr == nil {
				imgPath = staged
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("build REIMSTOOLS disk: %w", err)
		}
	}
	merged := reims.MergeGuestToolsArgs(d.ExtraArgs, imgPath)
	imageChanged := merged != d.ExtraArgs || imgPath != canonicalPath
	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	if merged != d.ExtraArgs {
		if err := c.Set(ctx, reims.SetOpts{Name: name, ExtraArgs: &merged}, w, w); err != nil {
			return err
		}
	}
	if !running {
		a.pruneStagedGuestToolsImages(name, imgPath)
	} else {
		a.updateGuestToolsPending(name, true, alreadyAttached, imageChanged)
	}
	a.emitLog(name, fmt.Sprintf("Guest Tools disk (REIMSTOOLS) attached on 127.0.0.1:%d; shared folder: %s", port, sharedDir))
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

// DetachGuestTools removes the REIMSTOOLS installer USB disk from QEMU
// extra-args while keeping the background clipboard/shared-folder bridge active.
func (a *App) DetachGuestTools(name string) error {
	if drv, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		return a.detachDriverGuestTools(drv, info)
	}
	c, err := a.client()
	if err != nil {
		return err
	}
	d, release, err := vmstart.LockMutableVM(a.baseCtx(), c, name)
	if err != nil {
		return err
	}
	defer release()
	alreadyAttached := reims.HasGuestToolsArgs(d.ExtraArgs)
	stripped := reims.StripGuestToolsArgs(d.ExtraArgs)
	ctx := context.Background()
	w := vmstart.LineWriter(func(line string) { a.emitLog(name, line) })
	if stripped != d.ExtraArgs {
		if err := c.Set(ctx, reims.SetOpts{Name: name, ExtraArgs: &stripped}, w, w); err != nil {
			return err
		}
		if a.isVMRunning(ctx, c, name, d) {
			a.updateGuestToolsPending(name, false, alreadyAttached, false)
		}
	}
	a.emitLog(name, "Guest Tools disk (REIMSTOOLS) ejected; clipboard & shared folder bridge remains active")
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

// OpenSharedFolder opens `<DataRoot>/shared/<vmName>` in Windows File Explorer.
func (a *App) OpenSharedFolder(name string) error {
	dir := a.vmSharedDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return host.OpenFolder(dir)
}

// SetGuestPreventSleep toggles the live macOS prevent-sleep guard (`caffeinate -dims`)
// for a VM and persists the preference in `.lemon-unr-tools.json`.
func (a *App) SetGuestPreventSleep(name string, enabled bool) error {
	epoch := a.vmDeleteEpoch(name)
	d, err := a.getVMDetail(name, epoch)
	if err != nil {
		return err
	}
	if d.Directory == "" {
		return fmt.Errorf("VM %s has no directory", name)
	}
	srv, port, err := a.ensureGuestToolsBridge()
	if err != nil {
		return err
	}
	sharedDir := a.vmSharedDir(name)
	unlock := a.lockGuestToolsVM(name)
	defer unlock()
	if a.vmDeleteEpoch(name) != epoch {
		return os.ErrNotExist
	}
	if err := requireGuestToolsVM(d.Directory); err != nil {
		return err
	}
	cfg, err := guesttools.LoadOrCreateVMConfig(d.Directory, name, sharedDir, port)
	if err != nil {
		return err
	}
	cfg.PreventSleep = enabled
	if err := guesttools.SaveVMConfig(d.Directory, cfg); err != nil {
		return err
	}
	if err := a.registerGuestToolsConfig(srv, d.Directory, cfg); err != nil {
		return err
	}
	a.emitLog(name, fmt.Sprintf("Guest Tools prevent-sleep guard set to %v", enabled))
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return nil
}

// DeliverFileToGuest opens a file picker and copies the selected host file into
// `<DataRoot>/shared/<vmName>` so it immediately appears inside macOS ReimsShare.
func (a *App) DeliverFileToGuest(name string) (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("window not ready")
	}
	picked, err := wailsRuntime.OpenFileDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title: "Select file to send to " + name,
	})
	if err != nil || picked == "" {
		return "", err
	}
	return a.deliverHostFile(name, picked)
}

// DeliverPathsToGuest delivers one or more dropped host files or directories
// into the VM. When Guest Tools v10+ is active it streams directly onto macOS
// ~/Desktop; otherwise it copies recursively into `<DataRoot>/shared/<vmName>`.
func (a *App) DeliverPathsToGuest(name string, paths []string) ([]string, error) {
	delivered, _, err := a.deliverHostPathsToVM(name, paths)
	return delivered, err
}

func (a *App) deliverHostFile(name, picked string) (string, error) {
	sharedDir := a.vmSharedDir(name)
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		return "", err
	}
	src, err := os.Open(picked)
	if err != nil {
		return "", err
	}
	defer src.Close()

	base := filepath.Base(picked)
	dstPath := filepath.Join(sharedDir, base)
	tmp, err := os.CreateTemp(sharedDir, ".reims-deliver-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	a.emitLog(name, fmt.Sprintf("Delivered %s to shared folder (%s)", base, sharedDir))
	return base, nil
}
