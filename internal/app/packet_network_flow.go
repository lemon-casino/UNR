package app

import (
	"context"
	"errors"
	"io"
	"log"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/qemu"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/networkmsg"
	"github.com/lemon-casino/UNR/internal/packetbridge"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

type VMNetworkSettings struct {
	Adapters        []NetworkAdapter `json:"adapters"`
	UplinkGUID      string           `json:"uplink_guid"`
	UplinkName      string           `json:"uplink_name"`
	Ready           bool             `json:"ready"`
	RecoveryPending bool             `json:"recovery_pending"`
	Notes           []string         `json:"notes"`
	Mode            string           `json:"mode"`
	Running         bool             `json:"running"`
}

type NetworkAdapter packetbridge.Adapter

type VMNetworkPlan struct {
	NpcapInstalled bool     `json:"npcap_installed"`
	RunningVMs     []string `json:"running_vms"`
}

type networkControlClient interface {
	List(context.Context) ([]reims.VMListItem, error)
	Show(context.Context, string) (reims.VMDetail, error)
	CommandText(context.Context, string) (string, error)
	Set(context.Context, reims.SetOpts, io.Writer, io.Writer) error
}

type vmNetworkLock struct {
	mu   sync.Mutex
	refs int
}

func (a *App) requireWritableDataRoot() error {
	a.mu.Lock()
	needsSetup := a.needsSetup
	root := ""
	loc := i18n.Auto
	if a.cfg != nil {
		root = strings.TrimSpace(a.cfg.DataRoot)
		loc = a.cfg.Locale
	}
	a.mu.Unlock()
	if needsSetup || root == "" {
		return errors.New(i18n.T(i18n.EffectiveLocale(loc), "setup.err.empty"))
	}
	return nil
}

func (a *App) lockVMNetwork(name string) func() {
	key := strings.ToLower(strings.TrimSpace(name))
	a.vmNetworkLocksMu.Lock()
	entry, _ := a.vmNetworkLocks.LoadOrStore(key, &vmNetworkLock{})
	lock := entry.(*vmNetworkLock)
	// 等待者先取得引用，避免当前持有者退出时把同一 VM 拆成两把锁。
	lock.refs++
	a.vmNetworkLocksMu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		a.vmNetworkLocksMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			a.vmNetworkLocks.Delete(key)
		}
		a.vmNetworkLocksMu.Unlock()
	}
}

func (a *App) tempDir() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg == nil {
		return ""
	}
	return a.cfg.TempDir()
}

func (a *App) activeQemuPath() string {
	return a.activeQemuPathForKind(rt.DefaultKind)
}

func (a *App) activeQemuPathForKind(kind string) string {
	cfg := a.runtimeConfig()
	if cfg.DataRoot == "" {
		return ""
	}
	active, err := rt.ResolveForKind(&cfg, kind)
	if err != nil || active == nil {
		return ""
	}
	return active.QemuPath()
}

func (a *App) activeQemuPathForVMDir(vmDir string) string {
	if owner := driver.ReadOwnerDriver(vmDir); owner != "" && owner != driver.BuiltinReimsMacOSDriverID {
		return a.activeQemuPathForKind(rt.KindQemuVirtio)
	}
	return a.activeQemuPathForKind(rt.DefaultKind)
}

func (a *App) npcapPluginEnabled() bool {
	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr == nil {
		return true
	}
	if mgr.Registry().IsActive(builtin.IDNpcapBridge) {
		return true
	}
	return mgr.DesiredFor(builtin.IDNpcapBridge, true) && mgr.Registry().StateOf(builtin.IDNpcapBridge) != plugin.StateFailed
}

func adapterGUIDKey(guid string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(guid), "{}"))
}

func sameSocketPath(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return a == b
	}
	return strings.EqualFold(filepath.Clean(filepath.FromSlash(a)), filepath.Clean(filepath.FromSlash(b)))
}

func normalizeSocketPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(filepath.FromSlash(p))
}

func clearManagedNetworkLedger(vmDir string) {
	if strings.TrimSpace(vmDir) == "" {
		return
	}
	ledger, err := plugin.LoadArgLedger(vmDir)
	if err != nil || ledger == nil || len(ledger.Owners) == 0 {
		return
	}
	changed := false
	if _, ok := ledger.Owners[builtin.IDNpcapBridge]; ok {
		delete(ledger.Owners, builtin.IDNpcapBridge)
		changed = true
	}
	if frags, ok := ledger.Owners[builtin.IDGuestTools]; ok {
		kept := frags[:0]
		for _, f := range frags {
			if f.Key == "guest-tools-network" {
				changed = true
				continue
			}
			kept = append(kept, f)
		}
		if len(kept) == 0 {
			delete(ledger.Owners, builtin.IDGuestTools)
		} else {
			ledger.Owners[builtin.IDGuestTools] = kept
		}
	}
	if changed {
		if err := plugin.SaveArgLedger(vmDir, ledger); err != nil {
			log.Printf("[app] save plugin arg ledger failed (%s): %v", vmDir, err)
		}
	}
}

func resolveVMNetworkMAC(ctx context.Context, c networkControlClient, d reims.VMDetail) (string, error) {
	if mac, err := reims.ReadVMNetworkMAC(d.Directory); err == nil {
		return mac, nil
	}
	if c == nil {
		return "", networkmsg.Error("args_mac_missing", nil)
	}
	command, err := c.CommandText(ctx, d.Name)
	if err != nil {
		return "", err
	}
	return reims.MainNetworkMAC(command)
}

func networkVMRunning(item reims.VMListItem, detail reims.VMDetail, transition string) bool {
	active := func(state string) bool {
		return slices.Contains([]string{"running", "starting", "stopping", "paused", "suspended", "suspending", "resuming"}, state)
	}
	return transition != "" || active(item.State) || active(detail.State) || (item.PID != nil && *item.PID > 0) || (detail.Directory != "" && reims.HasSuspendState(detail.Directory))
}

func (a *App) ListNetworkAdapters() (result []NetworkAdapter, err error) {
	defer a.localizeNetworkError(&err)
	ctx, cancel := context.WithTimeout(a.baseCtx(), 20*time.Second)
	defer cancel()
	adapters, err := packetbridge.ListAdapters(ctx)
	if err != nil {
		return nil, err
	}
	result = make([]NetworkAdapter, 0, len(adapters))
	for _, adapter := range adapters {
		result = append(result, NetworkAdapter(adapter))
	}
	return result, nil
}

func (a *App) GetVMNetworkSettings(name string) (result VMNetworkSettings, err error) {
	defer a.localizeNetworkError(&err)
	if drv, info, ok := a.resolveNonMacOSDriver(a.baseCtx(), name); ok {
		return a.getDriverVMNetworkSettings(drv, info)
	}
	c, err := a.client()
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 30*time.Second)
	defer cancel()
	d, err := c.Show(ctx, name)
	if err != nil {
		return result, err
	}
	record, err := reims.ReadNetworkRecord(d.Directory)
	if err != nil {
		return result, err
	}
	result.Adapters, err = a.ListNetworkAdapters()
	if err != nil {
		return result, err
	}
	result.Mode = d.NetworkMode
	result.UplinkGUID = record.UplinkGUID
	result.RecoveryPending = record.Pending || record.Corrupt
	result.Ready = d.NetworkMode != "custom" && !result.RecoveryPending
	if record.Corrupt {
		result.Notes = append(result.Notes, networkmsg.Text(a.locale(), "err.record_invalid"))
	}
	list, err := c.List(ctx)
	if err != nil {
		return result, err
	}
	a.mu.Lock()
	transition := a.transitions[name]
	a.mu.Unlock()
	result.Running = networkVMRunning(reims.VMListItem{}, d, transition)
	for _, item := range list {
		if item.Name == name {
			result.Running = networkVMRunning(item, d, transition)
		}
	}
	var selected NetworkAdapter
	var connected []NetworkAdapter
	for _, adapter := range result.Adapters {
		if adapterGUIDKey(adapter.GUID) == adapterGUIDKey(record.UplinkGUID) {
			selected = adapter
		}
		if adapter.Status == "Up" {
			connected = append(connected, adapter)
		}
	}
	result.UplinkName = selected.Name
	if result.UplinkGUID == "" && d.NetworkMode != "bridge" && len(connected) == 1 {
		result.UplinkGUID = connected[0].GUID
	}
	if d.NetworkMode == "bridge" {
		transportOK := true
		if result.Running || reims.HasSuspendState(d.Directory) {
			sock := reims.PacketBridgeSocket(d.ExtraArgs)
			transportOK = sock != "" && (record.SocketPath == "" || sameSocketPath(sock, record.SocketPath))
			if err := requireExistingUnixNetwork(d); err != nil {
				transportOK = false
				result.Notes = append(result.Notes, networkmsg.Summary(err, a.locale()))
			}
		}
		result.Ready = result.Ready && transportOK && selected.GUID != "" && selected.Status == "Up"
		if !a.npcapPluginEnabled() {
			result.Ready = false
			result.Notes = append(result.Notes, networkmsg.Text(a.locale(), "err.plugin_disabled"))
		}
		if err := packetbridge.Available(); err != nil {
			result.Ready = false
			result.Notes = append(result.Notes, networkmsg.Summary(err, a.locale()))
		}
	}
	return result, nil
}

func (a *App) GetVMNetworkPlan(name, mode, uplink string) (result VMNetworkPlan, err error) {
	defer a.localizeNetworkError(&err)
	if mode != "bridge" && mode != "nat" && mode != "off" {
		return result, networkmsg.Error("mode_invalid", nil)
	}
	if name == "" {
		return result, networkmsg.Error("vm_name_missing", nil)
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 30*time.Second)
	defer cancel()
	if mode == "bridge" {
		adapters, err := packetbridge.ListAdapters(ctx)
		if err != nil {
			return result, err
		}
		if _, err := selectPacketUplink(adapters, uplink); err != nil {
			return result, err
		}
	}
	result.NpcapInstalled = packetbridge.Available() == nil
	result.RunningVMs = []string{}
	if !result.NpcapInstalled {
		if c, cerr := a.client(); cerr == nil {
			result.RunningVMs, err = a.networkRunningVMs(ctx, c)
		}
		for _, vm := range a.listNonMacOSVMs(ctx) {
			if vm.State == "running" && !slices.Contains(result.RunningVMs, vm.Name) {
				result.RunningVMs = append(result.RunningVMs, vm.Name)
			}
		}
		sort.Strings(result.RunningVMs)
	}
	return result, err
}

// InstallNpcap 供网络设置及新建向导使用，与自动准备共享相同的关机检查。
func (a *App) InstallNpcap() (err error) {
	defer a.localizeNetworkError(&err)
	if err := a.requireWritableDataRoot(); err != nil {
		return err
	}
	c, _ := a.client()
	ctx, cancel := context.WithTimeout(a.baseCtx(), 20*time.Minute)
	defer cancel()
	return a.ensureNpcap(ctx, c)
}

func (a *App) ApplyVMNetwork(name, mode, uplink string) (result VMNetworkSettings, err error) {
	defer a.localizeNetworkError(&err)
	return a.applyVMNetwork(a.baseCtx(), name, mode, uplink)
}

func (a *App) applyVMNetwork(parent context.Context, name, mode, uplink string) (VMNetworkSettings, error) {
	if err := a.requireWritableDataRoot(); err != nil {
		return VMNetworkSettings{}, err
	}
	if mode != "off" && mode != "nat" && mode != "bridge" {
		return VMNetworkSettings{}, networkmsg.Error("mode_invalid", nil)
	}
	if mode == "bridge" && !a.npcapPluginEnabled() {
		return VMNetworkSettings{}, networkmsg.Error("plugin_disabled", nil)
	}
	if drv, info, ok := a.resolveNonMacOSDriver(parent, name); ok {
		return a.applyDriverVMNetwork(parent, drv, info, mode, uplink)
	}
	unlock := a.lockVMNetwork(name)
	defer unlock()
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	c, err := a.client()
	if err != nil {
		return VMNetworkSettings{}, err
	}
	d, release, err := vmstart.LockMutableVM(ctx, c, name)
	if err != nil {
		return VMNetworkSettings{}, err
	}
	defer release()
	if d.Directory == "" {
		return VMNetworkSettings{}, networkmsg.Error("directory_missing", nil)
	}
	list, err := c.List(ctx)
	if err != nil {
		return VMNetworkSettings{}, err
	}
	a.mu.Lock()
	transition := a.transitions[name]
	a.mu.Unlock()
	running := networkVMRunning(reims.VMListItem{}, d, transition)
	for _, item := range list {
		if item.Name == name {
			running = networkVMRunning(item, d, transition)
		}
	}
	record, err := reims.ReadNetworkRecord(d.Directory)
	if err != nil {
		return VMNetworkSettings{}, err
	}
	if running && (d.State != "running" || transition != "" || mode != "bridge" || d.NetworkMode != "bridge" || record.Pending || record.Corrupt) {
		return VMNetworkSettings{}, networkmsg.Error("stop_first", nil)
	}
	if record.Corrupt {
		a.stopPacketBridge(d.Name)
		if err := reims.RemoveNetworkRecord(d.Directory); err != nil {
			return VMNetworkSettings{}, err
		}
		cleaned := reims.StripGuestToolsNetworkArgs(reims.StripPacketBridgeArgs(d.ExtraArgs))
		if cleaned != d.ExtraArgs {
			if err := c.Set(ctx, reims.SetOpts{Name: d.Name, ExtraArgs: &cleaned}, io.Discard, io.Discard); err != nil {
				return VMNetworkSettings{}, networkmsg.Error("config_save", err)
			}
		}
		clearManagedNetworkLedger(d.Directory)
		d, err = c.Show(ctx, name)
		if err != nil {
			return VMNetworkSettings{}, err
		}
		record = reims.NetworkRecord{}
	} else if record.Pending {
		if err := a.recoverPacketNetwork(ctx, c, d, record); err != nil {
			return VMNetworkSettings{}, err
		}
		d, err = c.Show(ctx, name)
		if err != nil {
			return VMNetworkSettings{}, err
		}
		record, err = reims.ReadNetworkRecord(d.Directory)
		if err != nil {
			return VMNetworkSettings{}, err
		}
	}
	if d.NetworkMode == "custom" {
		return VMNetworkSettings{}, networkmsg.Error("custom_topology", nil)
	}
	var selected packetbridge.Adapter
	if mode == "bridge" {
		adapters, err := packetbridge.ListAdapters(ctx)
		if err != nil {
			return VMNetworkSettings{}, err
		}
		selected, err = selectPacketUplink(adapters, uplink)
		if err != nil {
			return VMNetworkSettings{}, err
		}
	}
	if running {
		if err := a.switchPacketUplink(ctx, c, d, selected, record); err != nil {
			return VMNetworkSettings{}, err
		}
	} else if err := a.applyPacketNetwork(ctx, c, d, mode, selected, record); err != nil {
		return VMNetworkSettings{}, err
	}
	a.emitStateChanged()
	settings, err := a.GetVMNetworkSettings(name)
	if err != nil {
		a.emitLog(name, networkmsg.Text(a.locale(), "log.refresh_failed"))
		return VMNetworkSettings{Mode: mode, UplinkGUID: selected.GUID, UplinkName: selected.Name, Ready: true}, nil
	}
	return settings, nil
}

// 未完成操作只恢复该虚拟机配置，不改宿主网卡。
func (a *App) recoverPacketNetwork(ctx context.Context, c networkControlClient, d reims.VMDetail, record reims.NetworkRecord) error {
	if reims.NetworkMode(record.PreviousNetwork, record.PreviousExtra) == "custom" {
		return networkmsg.Error("custom_topology", nil)
	}
	prevMode := record.PreviousMode
	if prevMode == "" {
		prevMode = reims.NetworkMode(record.PreviousNetwork, record.PreviousExtra)
		if prevMode == "off" && record.PreviousUplinkGUID != "" && !record.PreviousNetwork {
			prevMode = "bridge"
		}
	}
	return networkRollback(ctx, func(recoveryCtx context.Context) error {
		if err := c.Set(recoveryCtx, reims.SetOpts{Name: d.Name, Network: &record.PreviousNetwork, ExtraArgs: &record.PreviousExtra}, io.Discard, io.Discard); err != nil {
			return err
		}
		a.stopPacketBridge(d.Name)
		if prevMode == "bridge" {
			restored := reims.NetworkRecord{
				Version:    1,
				Mode:       "bridge",
				SocketPath: reims.PacketBridgeSocket(record.PreviousExtra),
				PacketPort: reims.PacketBridgePort(record.PreviousExtra),
				UplinkGUID: record.PreviousUplinkGUID,
			}
			if restored.SocketPath == "" && restored.PacketPort == 0 {
				restored.SocketPath = reims.VMUnixSocketPath(d.Directory, a.tempDir(), d.Name, "bridge.sock")
			}
			return reims.SaveNetworkRecord(d.Directory, restored)
		}
		clearManagedNetworkLedger(d.Directory)
		return reims.RemoveNetworkRecord(d.Directory)
	})()
}

func selectPacketUplink(adapters []packetbridge.Adapter, guid string) (packetbridge.Adapter, error) {
	for _, adapter := range adapters {
		if guid != "" && adapterGUIDKey(adapter.GUID) == adapterGUIDKey(guid) && adapter.Status == "Up" {
			return adapter, nil
		}
	}
	return packetbridge.Adapter{}, networkmsg.Error("physical_uplink_select", nil)
}

func (a *App) ensurePacketBridge(d reims.VMDetail, adapter packetbridge.Adapter, mac, socketPath string, port int) (*packetbridge.Bridge, error) {
	cfgCopy := a.runtimeConfig()
	rtKind := rt.DefaultKind
	if d.DriverID != "" && d.DriverID != driver.BuiltinReimsMacOSDriverID {
		rtKind = rt.KindQemuVirtio
	}
	active, err := rt.ResolveForKind(&cfgCopy, rtKind)
	if err != nil {
		return nil, err
	}
	name := d.Name
	a.packetMu.Lock()
	defer a.packetMu.Unlock()
	if a.packetBridgesStopped {
		return nil, networkmsg.Error("plugin_disabled", nil)
	}
	if a.packetBridges == nil {
		a.packetBridges = map[string]*packetbridge.Bridge{}
	}
	socketPath = normalizeSocketPath(socketPath)
	if existing := a.packetBridges[name]; existing != nil {
		cfg := existing.Config()
		sameWireless := cfg.Wireless != nil && *cfg.Wireless == adapter.Wireless
		if adapterGUIDKey(cfg.AdapterGUID) == adapterGUIDKey(adapter.GUID) &&
			sameWireless &&
			cfg.GuestMAC == mac &&
			sameSocketPath(cfg.SocketPath, socketPath) &&
			cfg.Port == port &&
			cfg.VMDir == d.Directory &&
			cfg.QEMUPath == active.QemuPath() {
			return existing, nil
		}
		existing.Close()
		delete(a.packetBridges, name)
	}
	wireless := adapter.Wireless
	bridge, err := packetbridge.Open(packetbridge.Config{
		AdapterGUID:  adapter.GUID,
		AdapterIndex: adapter.Index,
		GuestMAC:     mac,
		Port:         port,
		SocketPath:   socketPath,
		VMDir:        d.Directory,
		QEMUPath:     active.QemuPath(),
		Wireless:     &wireless,
	})
	if err != nil {
		return nil, err
	}
	a.packetBridges[name] = bridge
	return bridge, nil
}

func (a *App) stopPacketBridge(name string) {
	a.packetMu.Lock()
	defer a.packetMu.Unlock()
	bridge := a.packetBridges[name]
	delete(a.packetBridges, name)
	if bridge != nil {
		bridge.Close()
	}
}

func (a *App) closePacketBridges() {
	a.packetMu.Lock()
	defer a.packetMu.Unlock()
	a.packetBridgesStopped = true
	bridges := a.packetBridges
	a.packetBridges = nil
	for _, bridge := range bridges {
		bridge.Close()
	}
}

// startPacketBridgeRestore 同步开放本次激活的桥接入口，返回取消并等待恢复任务的清理函数。
// 停用先等待任务退出，再由 closePacketBridges 在同一把锁下关闭入口并释放所有通道。
func (a *App) startPacketBridgeRestore(parent context.Context, restore func(context.Context)) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	a.packetMu.Lock()
	a.packetBridgesStopped = false
	a.packetMu.Unlock()
	go func() {
		defer close(done)
		restore(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (a *App) preparePacketNetwork(ctx context.Context, c networkControlClient, d reims.VMDetail, record reims.NetworkRecord, preserveExisting bool) error {
	if record.Corrupt {
		return networkmsg.Error("record_invalid", nil)
	}
	if record.Pending {
		return networkmsg.Error("packet_pending", nil)
	}
	var (
		sockPath string
		port     int
	)
	if preserveExisting {
		if err := requireExistingUnixNetwork(d); err != nil {
			return err
		}
		sockPath = normalizeSocketPath(reims.PacketBridgeSocket(d.ExtraArgs))
		port = reims.PacketBridgePort(d.ExtraArgs)
		if sockPath == "" && port == 0 {
			return networkmsg.Error("packet_pending", nil)
		}
	} else {
		sockPath = normalizeSocketPath(record.SocketPath)
		if sockPath == "" {
			sockPath = reims.VMUnixSocketPath(d.Directory, a.tempDir(), d.Name, "bridge.sock")
		}
		if !sameSocketPath(record.SocketPath, sockPath) || record.Mode != "bridge" || record.PacketPort != 0 {
			updated := reims.NetworkRecord{
				Version:    1,
				Mode:       "bridge",
				SocketPath: sockPath,
				UplinkGUID: record.UplinkGUID,
			}
			if err := reims.SaveNetworkRecord(d.Directory, updated); err != nil {
				return err
			}
		}
	}
	adapters, err := packetbridge.ListAdapters(ctx)
	if err != nil {
		return err
	}
	adapter, err := selectPacketUplink(adapters, record.UplinkGUID)
	if err != nil {
		return err
	}
	mac, err := resolveVMNetworkMAC(ctx, c, d)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = a.ensurePacketBridge(d, adapter, mac, sockPath, port)
	return err
}

func (a *App) registerExistingPacketBridges(ctx context.Context) {
	if ctx.Err() != nil || !a.npcapPluginEnabled() {
		return
	}
	if c, err := a.client(); err == nil {
		if vms, lerr := c.List(ctx); lerr == nil {
			for _, vm := range vms {
				if ctx.Err() != nil {
					return
				}
				if vm.State != "running" {
					continue
				}
				d, err := c.Show(ctx, vm.Name)
				if err != nil || (reims.PacketBridgeSocket(d.ExtraArgs) == "" && reims.PacketBridgePort(d.ExtraArgs) == 0) {
					continue
				}
				record, err := reims.ReadNetworkRecord(d.Directory)
				if err == nil {
					err = a.preparePacketNetwork(ctx, c, d, record, true)
				}
				if err != nil {
					a.emitLog(vm.Name, networkmsg.Text(a.locale(), "log.packet_restore_failed")+" "+networkmsg.Localize(err, a.locale()).Error())
				}
			}
		}
	}
	for _, vm := range a.listNonMacOSVMs(ctx) {
		if ctx.Err() != nil || vm.State != "running" {
			continue
		}
		if drv, info, ok := a.resolveNonMacOSDriver(ctx, vm.Name); ok {
			if _, err := a.prepareDriverVMNetwork(ctx, drv, info); err != nil {
				a.emitLog(vm.Name, networkmsg.Text(a.locale(), "log.packet_restore_failed")+" "+networkmsg.Localize(err, a.locale()).Error())
			}
		}
	}
}

func (a *App) getDriverVMNetworkSettings(drv driver.Driver, info driver.VMInfo) (VMNetworkSettings, error) {
	var result VMNetworkSettings
	d := vmInfoToDetail(drv, info)
	adapters, err := a.ListNetworkAdapters()
	if err != nil {
		return result, err
	}
	result.Adapters = adapters
	result.Mode = d.NetworkMode
	if info.DriverData != nil {
		result.UplinkGUID, _ = info.DriverData["uplink_guid"].(string)
	}
	result.Ready = true
	a.mu.Lock()
	transition := a.transitions[d.Name]
	a.mu.Unlock()
	result.Running = d.State == "running" || transition != ""
	var selected NetworkAdapter
	var connected []NetworkAdapter
	for _, adapter := range result.Adapters {
		if adapterGUIDKey(adapter.GUID) == adapterGUIDKey(result.UplinkGUID) {
			selected = adapter
		}
		if adapter.Status == "Up" {
			connected = append(connected, adapter)
		}
	}
	result.UplinkName = selected.Name
	if result.UplinkGUID == "" && d.NetworkMode != "bridge" && len(connected) == 1 {
		result.UplinkGUID = connected[0].GUID
	}
	if d.NetworkMode == "bridge" {
		result.Ready = selected.GUID != "" && selected.Status == "Up"
		if !a.npcapPluginEnabled() {
			result.Ready = false
			result.Notes = append(result.Notes, networkmsg.Text(a.locale(), "err.plugin_disabled"))
		}
		if err := packetbridge.Available(); err != nil {
			result.Ready = false
			result.Notes = append(result.Notes, networkmsg.Summary(err, a.locale()))
		}
	}
	return result, nil
}

func (a *App) applyDriverVMNetwork(parent context.Context, drv driver.Driver, info driver.VMInfo, mode, uplink string) (VMNetworkSettings, error) {
	name := info.Name
	unlock := a.lockVMNetwork(name)
	defer unlock()
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()

	d := vmInfoToDetail(drv, info)
	a.mu.Lock()
	transition := a.transitions[name]
	a.mu.Unlock()
	running := d.State == "running" || transition != ""
	if running && (d.State != "running" || transition != "" || mode != "bridge" || d.NetworkMode != "bridge") {
		return VMNetworkSettings{}, networkmsg.Error("stop_first", nil)
	}
	var selected packetbridge.Adapter
	if mode == "bridge" {
		if err := packetbridge.Available(); err != nil {
			return VMNetworkSettings{}, err
		}
		adapters, err := packetbridge.ListAdapters(ctx)
		if err != nil {
			return VMNetworkSettings{}, err
		}
		selected, err = selectPacketUplink(adapters, uplink)
		if err != nil {
			return VMNetworkSettings{}, err
		}
		if err := packetbridge.CheckAdapter(selected.GUID, selected.Index); err != nil {
			return VMNetworkSettings{}, err
		}
	}

	changes := map[string]any{
		"network_mode": mode,
		"network":      mode != "off",
	}
	if mode == "bridge" {
		changes["uplink_guid"] = selected.GUID
		curMAC, _ := info.DriverData["mac_address"].(string)
		if strings.TrimSpace(curMAC) == "" {
			changes["mac_address"] = qemu.GenerateRandomMAC()
		}
	}
	if err := drv.Set(ctx, driver.SetRequest{Name: name, Changes: changes}, io.Discard, io.Discard); err != nil {
		return VMNetworkSettings{}, networkmsg.Error("config_save", err)
	}
	fresh, err := drv.Show(ctx, name)
	if err != nil {
		return VMNetworkSettings{}, err
	}
	if mode == "bridge" && running {
		freshDet := vmInfoToDetail(drv, fresh)
		freshMAC, _ := fresh.DriverData["mac_address"].(string)
		sockPath := reims.VMUnixSocketPath(freshDet.Directory, a.tempDir(), name, "bridge.sock")
		if _, err := a.ensurePacketBridge(freshDet, selected, freshMAC, sockPath, 0); err != nil {
			return VMNetworkSettings{}, err
		}
		a.emitLog(name, networkmsg.Text(a.locale(), "log.uplink_switched"))
	} else {
		if mode != "bridge" {
			a.stopPacketBridge(name)
			a.mu.Lock()
			srv := a.guestTools
			a.mu.Unlock()
			if srv != nil {
				srv.StopManagementNetwork(name)
			}
		}
		if mode == "off" {
			a.stopVMProxyRelay(name)
			a.setGuestToolsProxyURL(name, "")
		}
		a.emitLog(name, networkmsg.Text(a.locale(), "log.mode_applied", "mode", networkmsg.Text(a.locale(), "mode."+strings.ToLower(mode))))
	}
	a.wakePoll()
	a.emitStateChanged()
	return a.getDriverVMNetworkSettings(drv, fresh)
}

func (a *App) prepareDriverVMNetwork(ctx context.Context, drv driver.Driver, info driver.VMInfo) (func(), error) {
	d := vmInfoToDetail(drv, info)
	if d.NetworkMode != "bridge" {
		a.stopPacketBridge(d.Name)
		return nil, nil
	}
	if !a.npcapPluginEnabled() {
		return nil, networkmsg.Error("plugin_disabled", nil)
	}
	if err := packetbridge.Available(); err != nil {
		return nil, err
	}
	uplinkGUID := ""
	if info.DriverData != nil {
		uplinkGUID, _ = info.DriverData["uplink_guid"].(string)
	}
	releaseGuard, err := packetbridge.AcquireBridgeStart()
	if err != nil {
		return nil, err
	}
	adapters, err := packetbridge.ListAdapters(ctx)
	if err != nil {
		releaseGuard()
		return nil, err
	}
	adapter, err := selectPacketUplink(adapters, uplinkGUID)
	if err != nil {
		releaseGuard()
		return nil, err
	}
	macRaw, _ := info.DriverData["mac_address"].(string)
	mac := strings.TrimSpace(macRaw)
	if mac == "" {
		mac = qemu.GenerateRandomMAC()
		_ = drv.Set(ctx, driver.SetRequest{Name: d.Name, Changes: map[string]any{"mac_address": mac}}, io.Discard, io.Discard)
	}
	sockPath := reims.VMUnixSocketPath(d.Directory, a.tempDir(), d.Name, "bridge.sock")
	if _, err := a.ensurePacketBridge(d, adapter, mac, sockPath, 0); err != nil {
		releaseGuard()
		return nil, err
	}
	return releaseGuard, nil
}

// 运行中只重开转发通道，QEMU 按 reconnect-ms 重连，设备参数保持不变。
func (a *App) switchPacketUplink(ctx context.Context, c networkControlClient, d reims.VMDetail, selected packetbridge.Adapter, previous reims.NetworkRecord) error {
	if previous.Corrupt {
		return networkmsg.Error("record_invalid", nil)
	}
	if previous.Pending {
		return networkmsg.Error("packet_pending", nil)
	}
	if err := requireExistingUnixNetwork(d); err != nil {
		return err
	}
	sockPath := normalizeSocketPath(reims.PacketBridgeSocket(d.ExtraArgs))
	port := reims.PacketBridgePort(d.ExtraArgs)
	if sockPath == "" && port == 0 {
		sockPath = normalizeSocketPath(previous.SocketPath)
		port = previous.PacketPort
	}
	if sockPath == "" && port == 0 {
		return networkmsg.Error("packet_pending", nil)
	}
	if err := packetbridge.CheckAdapter(selected.GUID, selected.Index); err != nil {
		return err
	}
	mac, err := resolveVMNetworkMAC(ctx, c, d)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	q, err := qmp.Dial(ctx, "unix", qmp.SocketPath(d.Directory))
	if err != nil {
		return networkmsg.Error("link_refresh", err)
	}
	defer q.Close()
	record := reims.NetworkRecord{
		Version:            1,
		Mode:               "bridge",
		SocketPath:         sockPath,
		PacketPort:         port,
		UplinkGUID:         selected.GUID,
		Pending:            true,
		PreviousMode:       "bridge",
		PreviousNetwork:    d.Network,
		PreviousExtra:      d.ExtraArgs,
		PreviousUplinkGUID: previous.UplinkGUID,
	}
	if err := reims.SaveNetworkRecord(d.Directory, record); err != nil {
		return err
	}
	linkTouched := false
	restored, err := runNetworkTransaction(networkTransaction{
		prepareHost: func() error {
			bridge, err := a.ensurePacketBridge(d, selected, mac, sockPath, port)
			if err != nil {
				return err
			}
			readyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := bridge.WaitConnected(readyCtx); err != nil {
				return networkmsg.Error("packet_reconnect", err)
			}
			linkTouched = true
			if err := qmp.CycleLink(ctx, q, reims.PacketBridgeID, 2*time.Second); err != nil {
				return networkmsg.Error("link_refresh", err)
			}
			return nil
		},
		commitConfig: func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return reims.SaveNetworkRecord(d.Directory, reims.NetworkRecord{
				Version:    1,
				Mode:       "bridge",
				SocketPath: sockPath,
				PacketPort: port,
				UplinkGUID: selected.GUID,
			})
		},
		rollbackConfig: func() error { return nil },
		rollbackHost: networkRollback(ctx, func(recoveryCtx context.Context) error {
			restoreErr := a.preparePacketNetwork(recoveryCtx, c, d, previous, true)
			if linkTouched {
				_ = q.Close()
				restoreErr = errors.Join(restoreErr, qmp.RestoreLink(recoveryCtx, d.Directory, reims.PacketBridgeID))
			}
			return restoreErr
		}),
	})
	if err != nil {
		if restored {
			return errors.Join(err, reims.SaveNetworkRecord(d.Directory, previous))
		}
		return err
	}
	a.emitLog(d.Name, networkmsg.Text(a.locale(), "log.uplink_switched"))
	return nil
}

// 单台网络事务只记录声明式意图并保持用户 extra_args 纯净；桥接 QEMU 参数在启动时通过参数账本注入。
func (a *App) applyPacketNetwork(ctx context.Context, c networkControlClient, d reims.VMDetail, mode string, selected packetbridge.Adapter, previous reims.NetworkRecord) error {
	record := reims.NetworkRecord{
		Version:            1,
		Mode:               mode,
		UplinkGUID:         previous.UplinkGUID,
		Pending:            true,
		PreviousMode:       d.NetworkMode,
		PreviousNetwork:    d.Network,
		PreviousExtra:      d.ExtraArgs,
		PreviousUplinkGUID: previous.UplinkGUID,
	}
	if mode == "bridge" {
		if err := a.ensureNpcap(ctx, c, d.Directory); err != nil {
			return err
		}
		if err := packetbridge.CheckAdapter(selected.GUID, selected.Index); err != nil {
			return err
		}
		if _, err := resolveVMNetworkMAC(ctx, c, d); err != nil {
			return err
		}
		record.UplinkGUID = selected.GUID
		record.SocketPath = reims.VMUnixSocketPath(d.Directory, a.tempDir(), d.Name, "bridge.sock")
	}
	if err := reims.SaveNetworkRecord(d.Directory, record); err != nil {
		return err
	}
	restoreRecord := func() error {
		if previous.Version == 0 {
			return reims.RemoveNetworkRecord(d.Directory)
		}
		return reims.SaveNetworkRecord(d.Directory, previous)
	}
	rollbackConfig := networkRollback(ctx, func(recoveryCtx context.Context) error {
		return c.Set(recoveryCtx, reims.SetOpts{Name: d.Name, Network: &d.Network, ExtraArgs: &d.ExtraArgs}, io.Discard, io.Discard)
	})
	extra, err := reims.BuildNetworkExtra(d.ExtraArgs, "off")
	if err != nil {
		return errors.Join(err, restoreRecord())
	}
	network := mode == "nat"
	verifyMode := mode
	if mode == "bridge" {
		verifyMode = "off"
	}
	restored, err := runNetworkTransaction(networkTransaction{
		prepareHost: func() error {
			a.stopPacketBridge(d.Name)
			return nil
		},
		commitConfig: func() error {
			if d.Network != network || extra != d.ExtraArgs {
				if err := c.Set(ctx, reims.SetOpts{Name: d.Name, Network: &network, ExtraArgs: &extra}, io.Discard, io.Discard); err != nil {
					return networkmsg.Error("config_save", err)
				}
			}
			generated, err := c.CommandText(ctx, d.Name)
			if err != nil {
				return err
			}
			if err := reims.VerifyNetworkCommand(generated, verifyMode); err != nil {
				return err
			}
			clearManagedNetworkLedger(d.Directory)
			if mode == "bridge" {
				return reims.SaveNetworkRecord(d.Directory, reims.NetworkRecord{
					Version:    1,
					Mode:       "bridge",
					SocketPath: record.SocketPath,
					UplinkGUID: selected.GUID,
				})
			}
			return reims.RemoveNetworkRecord(d.Directory)
		},
		rollbackConfig: rollbackConfig,
		rollbackHost:   func() error { return nil },
	})
	if err != nil {
		if restored {
			return errors.Join(err, restoreRecord())
		}
		return err
	}
	if mode != "bridge" {
		a.mu.Lock()
		srv := a.guestTools
		a.mu.Unlock()
		if srv != nil {
			srv.StopManagementNetwork(d.Name)
		}
	}
	if mode == "off" {
		a.stopVMProxyRelay(d.Name)
		a.setGuestToolsProxyURL(d.Name, "")
	}
	a.emitLog(d.Name, networkmsg.Text(a.locale(), "log.mode_applied", "mode", networkmsg.Text(a.locale(), "mode."+strings.ToLower(mode))))
	return nil
}

// prepareManagedVMNetwork 在持有虚拟机操作锁时调用。
// 仅对桥接 VM 获取共享启动锁并准备 Npcap/管理通道；NAT 与无网络 VM 零锁直通。
func (a *App) prepareManagedVMNetwork(ctx context.Context, name string, resume bool) (release func(), err error) {
	defer a.localizeNetworkError(&err)
	c, err := a.client()
	if err != nil {
		return nil, err
	}
	d, err := c.Show(ctx, name)
	if err != nil {
		return nil, err
	}
	record, err := reims.ReadNetworkRecord(d.Directory)
	if err != nil {
		return nil, err
	}
	if record.Corrupt {
		return nil, networkmsg.Error("record_invalid", nil)
	}
	if record.Pending {
		return nil, networkmsg.Error("packet_pending", nil)
	}
	if d.NetworkMode != "bridge" {
		if !resume {
			a.stopPacketBridge(d.Name)
		}
		return nil, nil
	}
	if !a.npcapPluginEnabled() {
		return nil, networkmsg.Error("plugin_disabled", nil)
	}
	releaseGuard, err := packetbridge.AcquireBridgeStart()
	if err != nil {
		return nil, err
	}
	if resume {
		err = a.restoreVMNetworkChannels(ctx, c, d, record)
	} else {
		err = a.preparePacketNetwork(ctx, c, d, record, false)
	}
	if err != nil {
		releaseGuard()
		return nil, err
	}
	return releaseGuard, nil
}

func (a *App) ensureNpcap(ctx context.Context, c networkControlClient, heldDirs ...string) error {
	if packetbridge.Available() == nil {
		return nil
	}
	if c != nil {
		release, _, err := lockNetworkVMs(ctx, c, heldDirs...)
		if err != nil {
			return err
		}
		defer release()
	}
	checkIdle := func() error {
		running, err := a.networkRunningVMs(ctx, c)
		if err != nil {
			return err
		}
		if len(running) > 0 {
			return networkmsg.Error("all_stop_first", nil, "names", strings.Join(running, ", "))
		}
		return nil
	}
	if err := checkIdle(); err != nil {
		return err
	}
	a.mu.Lock()
	root := a.cfg.DataRoot
	a.mu.Unlock()
	return packetbridge.EnsureInstalled(ctx, filepath.Join(root, "cache"), checkIdle, func(key string) { a.emitLog("network", networkmsg.Text(a.locale(), key)) })
}

// 恢复挂起虚拟机仅重开已保存的宿主通道，不修改封存的设备参数。
func (a *App) restoreVMNetworkChannels(ctx context.Context, c *reims.Client, d reims.VMDetail, record reims.NetworkRecord) error {
	if err := requireExistingUnixNetwork(d); err != nil {
		return err
	}
	if err := a.preparePacketNetwork(ctx, c, d, record, true); err != nil {
		return err
	}
	cfg, ok := guesttools.ReadVMConfig(d.Directory)
	hasMgmt := (cfg.ManagementOutSock != "" && cfg.ManagementInSock != "") || (cfg.ManagementOutPort > 0 && cfg.ManagementInPort > 0)
	if ok && hasMgmt && a.guestToolsEnabled() {
		srv, _, err := a.ensureGuestToolsBridge()
		if err != nil {
			return err
		}
		cfg.VMDir = d.Directory
		cfg.QEMUPath = a.activeQemuPath()
		if _, err := srv.EnsureManagementNetwork(cfg); err != nil {
			return err
		}
		validated, _ := a.validatedShareConfig(cfg)
		srv.RegisterVM(validated)
	}
	return nil
}

// 旧挂起参数不能原地改写；先拒绝全部旧端点，避免只恢复了一半通道。
func requireExistingUnixNetwork(d reims.VMDetail) error {
	if err := reims.RequireUnixNetworkTransports(d.ExtraArgs); err != nil {
		return err
	}
	if err := packetbridge.RequireUnixEndpoint(reims.PacketBridgeSocket(d.ExtraArgs), reims.PacketBridgePort(d.ExtraArgs)); err != nil {
		return err
	}
	cfg, ok, err := guesttools.ReadVMConfigStrict(d.Directory)
	if err != nil {
		return networkmsg.Error("management_channel", err)
	}
	if ok && (cfg.ManagementOutSock != "" || cfg.ManagementInSock != "" || cfg.ManagementOutPort != 0 || cfg.ManagementInPort != 0) {
		if err := packetbridge.RequireUnixEndpoint(cfg.ManagementOutSock, cfg.ManagementOutPort); err != nil {
			return err
		}
		return packetbridge.RequireUnixEndpoint(cfg.ManagementInSock, cfg.ManagementInPort)
	}
	return nil
}

// 整组网络操作与 GUI、CLI 共用虚拟机锁；调用方已持有的锁由调用方释放。
func lockNetworkVMs(ctx context.Context, c networkControlClient, heldDirs ...string) (func(), []string, error) {
	key := func(dir string) string { return strings.ToLower(filepath.Clean(dir)) }
	held := make(map[string]bool, len(heldDirs))
	for _, dir := range heldDirs {
		held[key(dir)] = true
	}
	var releases []func()
	release := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}
	list, err := c.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	dirs := make(map[string]string, len(list))
	lockedDirs := append([]string(nil), heldDirs...)
	for _, item := range list {
		d, err := c.Show(ctx, item.Name)
		if err == nil && strings.TrimSpace(d.Directory) == "" {
			err = networkmsg.Error("directory_missing", nil)
		}
		if err == nil && !held[key(d.Directory)] {
			var unlock func()
			unlock, err = reims.LockVMOperation(d.Directory)
			if err == nil {
				releases = append(releases, unlock)
				held[key(d.Directory)] = true
				lockedDirs = append(lockedDirs, d.Directory)
			}
		}
		if err != nil {
			release()
			return nil, nil, networkmsg.Error("vm_lock", err, "name", item.Name)
		}
		dirs[item.Name] = key(d.Directory)
	}
	// 加锁后重新核对身份，避免外部操作在初次读取与取得锁之间移动虚拟机。
	current, err := c.List(ctx)
	if err == nil && len(current) != len(list) {
		err = networkmsg.Error("vm_list_changed", nil)
	}
	if err == nil {
		for _, item := range current {
			d, readErr := c.Show(ctx, item.Name)
			if readErr != nil {
				err = readErr
				break
			}
			if dirs[item.Name] != key(d.Directory) {
				err = networkmsg.Error("vm_directory_changed", nil, "name", item.Name)
				break
			}
		}
	}
	if err != nil {
		release()
		return nil, nil, err
	}
	return release, lockedDirs, nil
}

// 安装驱动前核对所有虚拟机；切换单台网络无需中断其他虚拟机。
func (a *App) networkRunningVMs(ctx context.Context, c networkControlClient) ([]string, error) {
	a.mu.Lock()
	transitions := make(map[string]string, len(a.transitions))
	for name, value := range a.transitions {
		transitions[name] = value
	}
	a.mu.Unlock()
	running := make([]string, 0)
	if c != nil {
		list, err := c.List(ctx)
		if err != nil {
			return nil, networkmsg.Error("vm_list_check", err)
		}
		for _, item := range list {
			detail := reims.VMDetail{Directory: item.Dir}
			if detail.Directory == "" {
				var showErr error
				detail, showErr = c.Show(ctx, item.Name)
				if showErr != nil {
					return nil, networkmsg.Error("vm_network_check", showErr, "name", item.Name)
				}
			}
			if networkVMRunning(item, detail, transitions[item.Name]) {
				running = append(running, item.Name)
			}
		}
	}
	for _, item := range a.listNonMacOSVMs(ctx) {
		detail := reims.VMDetail{Directory: item.Dir, State: item.State}
		if networkVMRunning(item, detail, transitions[item.Name]) && !slices.Contains(running, item.Name) {
			running = append(running, item.Name)
		}
	}
	sort.Strings(running)
	return running, nil
}

// 在分配磁盘前准备依赖，真正应用时仍重新检查出口。
func (a *App) prepareCreateNetwork(ctx context.Context, c networkControlClient, opts reims.CreateOpts) error {
	if opts.NetworkMode != "bridge" {
		return nil
	}
	if !a.npcapPluginEnabled() {
		return networkmsg.Error("plugin_disabled", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	adapters, err := packetbridge.ListAdapters(ctx)
	if err != nil {
		return err
	}
	selected, err := selectPacketUplink(adapters, opts.UplinkGUID)
	if err != nil {
		return err
	}
	if err := a.ensureNpcap(ctx, c); err != nil {
		return err
	}
	return packetbridge.CheckAdapter(selected.GUID, selected.Index)
}
