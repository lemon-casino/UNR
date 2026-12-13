package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/thumb"
	"github.com/lemon-casino/UNR/internal/version"
)

const (
	computerUsePreviewWidth     = 1280
	computerUseMaxPreviewWidth  = 2560
	computerUseMaxTextRunes     = 4000
	computerUseOwnershipFile    = ".lemon-unr-computer-use"
	legacyComputerUseOwnership  = ".reims-go-computer-use"
)

type computerUseOwnership struct {
	Version  int    `json:"version"`
	PluginID string `json:"plugin_id"`
	VMKey    string `json:"vm_key"`
}

// hostRPCCaller allows in-process builtin MCP channels to invoke the exact
// same permission-checked, audited host handlers exposed to external L3 sidecars.
type hostRPCCaller struct {
	handlers map[string]plugin.RPCRequestHandler
}

func (c *hostRPCCaller) Call(ctx context.Context, method string, params any, out any) error {
	if c == nil {
		return errors.New("Lemon-UNR Host API is unavailable")
	}
	h, ok := c.handlers[method]
	if !ok {
		return fmt.Errorf("unknown host API method %q", method)
	}
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	} else {
		raw = json.RawMessage(`{}`)
	}
	res, err := h(ctx, raw)
	if err != nil {
		return err
	}
	if out != nil && res != nil {
		b, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, out)
	}
	return nil
}

func (a *App) newBuiltinHostCaller(mgr *plugin.Manager, pluginID string) *hostRPCCaller {
	return &hostRPCCaller{handlers: a.computerUseHostHandlers(mgr, pluginID)}
}

func (a *App) computerUseHostHandlers(mgr *plugin.Manager, pluginID string) map[string]plugin.RPCRequestHandler {
	if mgr == nil || mgr.Broker() == nil {
		return nil
	}
	handlers := map[string]plugin.RPCRequestHandler{
		// Standard pluginApi 1.1.0 / reims.agent-compatible Host APIs:
		"host/vm.list":             a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/vm.list", a.handleComputerUseVMList),
		"host/vm.get":              a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/vm.get", a.handleComputerUseVMGet),
		"host/vm.start":            a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.start", a.handleComputerUseVMStart),
		"host/vm.shutdown":         a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.shutdown", a.handleComputerUseVMShutdown),
		"host/vm.clone":            a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.clone", a.handleComputerUseVMClone),
		"host/vm.delete":           a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.delete", a.handleComputerUseVMDelete),
		"host/vm.snapshot.list":    a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.snapshot.list", a.handleComputerUseVMSnapshotList),
		"host/vm.snapshot.create":  a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.snapshot.create", a.handleComputerUseVMSnapshotCreate),
		"host/vm.snapshot.restore": a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.snapshot.restore", a.handleComputerUseVMSnapshotRestore),
		"host/console.screenshot":  a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:screen", "host/console.screenshot", a.handleComputerUseScreenshot),
		"host/console.pointer":     a.authorizedComputerUseVMHandler(mgr, pluginID, "qmp:write", "host/console.pointer", a.handleComputerUsePointer),
		"host/console.key":         a.authorizedComputerUseVMHandler(mgr, pluginID, "qmp:write", "host/console.key", a.handleComputerUseKey),
		"host/console.type":        a.authorizedComputerUseVMHandler(mgr, pluginID, "qmp:write", "host/console.type", a.handleComputerUseType),
		"host/console.typeSecret":  a.authorizedComputerUseVMHandler(mgr, pluginID, "qmp:write", "host/console.typeSecret", a.handleComputerUseTypeSecret),

		// Lemon-UNR enhanced Host APIs:
		"host/vm.restart":          a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.restart", a.handleComputerUseVMRestart),
		"host/vm.forceStop":        a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.forceStop", a.handleComputerUseVMForceStop),
		"host/vm.suspend":          a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.suspend", a.handleComputerUseVMSuspend),
		"host/vm.resume":           a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.resume", a.handleComputerUseVMResume),
		"host/vm.pause":            a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.pause", a.handleComputerUseVMPause),
		"host/vm.unpause":          a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.unpause", a.handleComputerUseVMUnpause),
		"host/vm.stats":            a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/vm.stats", a.handleComputerUseVMStats),
		"host/vm.logs":             a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/vm.logs", a.handleComputerUseVMLogs),
		"host/vm.focus":            a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.focus", a.handleComputerUseVMFocus),
		"host/vm.fullscreen":       a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.fullscreen", a.handleComputerUseVMFullscreen),
		"host/vm.attachISO":        a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.attachISO", a.handleComputerUseVMAttachISO),
		"host/vm.ejectISO":         a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.ejectISO", a.handleComputerUseVMEjectISO),
		"host/vm.snapshot.delete":  a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/vm.snapshot.delete", a.handleComputerUseVMSnapshotDelete),
		"host/guest.status":        a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/guest.status", a.handleComputerUseGuestStatus),
		"host/guest.deliverFiles":  a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:control", "host/guest.deliverFiles", a.handleComputerUseGuestDeliverFiles),
		"host/guest.sharedFolders": a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/guest.sharedFolders", a.handleComputerUseGuestSharedFolders),
		"host/adb.status":          a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/adb.status", a.handleComputerUseADBStatus),
		"host/info":                a.authorizedComputerUseVMHandler(mgr, pluginID, "vm:read", "host/info", a.handleComputerUseHostInfo),
	}
	return handlers
}

type computerUseVMHandler func(context.Context, json.RawMessage, *plugin.Manager, string) (any, error)

func (a *App) authorizedComputerUseVMHandler(mgr *plugin.Manager, pluginID, permission, method string, run computerUseVMHandler) plugin.RPCRequestHandler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		broker := mgr.Broker()
		if err := broker.Authorize(pluginID, permission); err != nil {
			return nil, err
		}
		result, err := run(ctx, raw, mgr, pluginID)
		if err != nil {
			broker.Audit(pluginID, "HOST_API_ERROR", method)
			return nil, err
		}
		broker.Audit(pluginID, "HOST_API", method)
		return result, nil
	}
}

func isSecretTypingAllowedPlugin(pluginID string) bool {
	return pluginID == builtinMCPPluginID || pluginID == "reims.agent"
}

func normalizeComputerUseVMRef(ref string) string {
	ref = strings.TrimSpace(ref)
	for _, id := range []string{
		builtin.IDDriverReimsMacOS,
		builtin.IDDriverQemuLinux,
		builtin.IDDriverQemuAndroid,
	} {
		prefix := id + ":"
		if strings.HasPrefix(ref, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(ref, prefix))
		}
	}
	if strings.HasPrefix(ref, "builtin.driver.") {
		if idx := strings.IndexByte(ref, ':'); idx > 0 {
			return strings.TrimSpace(ref[idx+1:])
		}
	}
	return ref
}

func isMacOSDetail(d reims.VMDetail) bool {
	if strings.TrimSpace(d.OSKind) != "" {
		return strings.EqualFold(d.OSKind, "macos")
	}
	return d.DriverID == "" || d.DriverID == driver.BuiltinReimsMacOSDriverID
}

func detailHasCap(d reims.VMDetail, capName string) bool {
	if isMacOSDetail(d) {
		return slices.Contains(driver.ReimsMacOSCapabilities, capName)
	}
	return slices.Contains(d.Capabilities, capName)
}

func (a *App) computerUseVMPhase(d reims.VMDetail) string {
	if !isMacOSDetail(d) {
		// Linux / Android VMs frequently boot Live ISOs or run interactive setup
		// while an ISO is mounted; keep computer-use active and expose iso_attached.
		return "normal"
	}
	if d.HasInstaller {
		return "installer"
	}
	if d.RecoveryMode {
		return "recovery"
	}
	return "normal"
}

func (a *App) computerUseVMAccessEnabled(mgr *plugin.Manager, pluginID, vmName string) bool {
	if a.computerUseOwned(pluginID, vmName) {
		return true
	}
	if mgr == nil || strings.TrimSpace(pluginID) == "" || strings.TrimSpace(vmName) == "" {
		return false
	}
	// Accept either bare VM name (saved by SettingsModal / DriverSettingsModal) or driver:name key.
	if val, _ := mgr.GetSettings(pluginID, vmName, false)["allow_ai_access"].(bool); val {
		return true
	}
	for _, drvID := range []string{
		builtin.IDDriverReimsMacOS,
		builtin.IDDriverQemuLinux,
		builtin.IDDriverQemuAndroid,
	} {
		if val, _ := mgr.GetSettings(pluginID, drvID+":"+vmName, false)["allow_ai_access"].(bool); val {
			return true
		}
	}
	return false
}

func (a *App) resolveAuthorizedVMDetail(mgr *plugin.Manager, pluginID, ref string) (reims.VMDetail, error) {
	name := normalizeComputerUseVMRef(ref)
	if name == "" {
		return reims.VMDetail{}, errors.New("VM reference is required")
	}
	d, err := a.GetVMDetail(name)
	if err != nil {
		return reims.VMDetail{}, err
	}
	if !a.computerUseVMAccessEnabled(mgr, pluginID, d.Name) {
		return reims.VMDetail{}, fmt.Errorf("not_authorized: MCP access is disabled for VM %q in VM Settings → Collaboration", d.Name)
	}
	return d, nil
}

func (a *App) resolveRunningComputerUseVM(mgr *plugin.Manager, pluginID, ref string) (reims.VMDetail, error) {
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, ref)
	if err != nil {
		return reims.VMDetail{}, err
	}
	current, ok := a.polledVM(d.Name)
	if !ok || current.State != "running" || current.PID == nil || *current.PID <= 0 {
		return reims.VMDetail{}, fmt.Errorf("vm_not_running: VM %q is not running", d.Name)
	}
	if phase := a.computerUseVMPhase(d); phase != "normal" {
		return reims.VMDetail{}, fmt.Errorf("confirmation_required: VM %q is in %s phase", d.Name, phase)
	}
	if d.Directory == "" {
		d.Directory = current.Dir
	}
	if d.Directory == "" {
		return reims.VMDetail{}, fmt.Errorf("VM %q has no console directory", d.Name)
	}
	return d, nil
}

func (a *App) computerUseVMView(d reims.VMDetail, mgr *plugin.Manager, pluginID string) map[string]any {
	accessEnabled := a.computerUseVMAccessEnabled(mgr, pluginID, d.Name)
	state := d.State
	if cur, ok := a.polledVM(d.Name); ok && cur.State != "" {
		state = cur.State
	}
	if state == "stopped" && d.SuspendInfo != nil {
		state = "suspended"
	}
	drvID := strings.TrimSpace(d.DriverID)
	if drvID == "" {
		drvID = builtin.IDDriverReimsMacOS
	}
	osKind := strings.TrimSpace(d.OSKind)
	if osKind == "" {
		if drvID == builtin.IDDriverReimsMacOS {
			osKind = "macos"
		} else if drvID == builtin.IDDriverQemuLinux {
			osKind = "linux"
		} else if drvID == builtin.IDDriverQemuAndroid {
			osKind = "android"
		}
	}
	view := map[string]any{
		"vm":           d.Name,
		"name":         d.Name,
		"driver_id":    drvID,
		"os_kind":      osKind,
		"state":        state,
		"authorized":   accessEnabled,
		"phase":        a.computerUseVMPhase(d),
		"iso_attached": d.HasInstaller,
		"owned":        a.computerUseOwned(pluginID, d.Name),
	}
	if len(d.Capabilities) > 0 {
		view["capabilities"] = d.Capabilities
	}
	if d.CPUs > 0 {
		view["cpus"] = d.CPUs
	}
	if d.Memory != "" {
		view["memory"] = d.Memory
	}
	if d.Resolution != "" {
		view["resolution"] = d.Resolution
	}
	if d.Graphics != "" {
		view["graphics"] = d.Graphics
	}
	view["suspended"] = d.SuspendInfo != nil
	view["paused"] = state == "paused"
	if accessEnabled {
		if d.SSHPort > 0 {
			view["ssh_port"] = d.SSHPort
		}
		if d.ADBPort > 0 {
			view["adb_port"] = d.ADBPort
		}
		if !isMacOSDetail(d) && strings.TrimSpace(d.InstallerPath) != "" {
			view["iso_path"] = d.InstallerPath
		}
		if detailHasCap(d, driver.CapSSH) || d.SSHPort > 0 {
			username := a.GetVMSSHUser(d.Name)
			if mgr != nil {
				settings := mgr.GetSettings(pluginID, d.Name, false)
				if configured, ok := settings["username"].(string); ok && strings.TrimSpace(configured) != "" {
					username = strings.TrimSpace(configured)
				}
			}
			if username != "" {
				view["ssh_username"] = username
			}
		}
		if detailHasCap(d, driver.CapGuestTools) {
			view["guest_tools_attached"] = d.GuestToolsAttached
			view["guest_tools_connected"] = d.GuestToolsConnected
			if d.GuestToolsAgentVersion > 0 {
				view["guest_tools_agent_version"] = d.GuestToolsAgentVersion
			}
			if d.SharedDir != "" {
				view["shared_dir"] = d.SharedDir
			}
		}
	}
	return view
}

func (a *App) handleComputerUseVMList(ctx context.Context, _ json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	items, err := a.listVMsInternal(ctx)
	if err != nil {
		return nil, err
	}
	a.syncComputerUseOwnership(items)
	vms := make([]map[string]any, 0, len(items))
	for _, item := range items {
		d, err := a.GetVMDetail(item.Name)
		if err != nil {
			continue
		}
		vms = append(vms, a.computerUseVMView(d, mgr, pluginID))
	}
	return map[string]any{"vms": vms}, nil
}

func (a *App) handleComputerUseVMGet(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	return a.computerUseVMView(d, mgr, pluginID), nil
}

func (a *App) handleComputerUseVMStart(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.StartVM(d.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMShutdown(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.StopVM(d.Name, false); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMRestart(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.RestartVM(d.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMForceStop(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.StopVM(d.Name, true); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMSuspend(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.SuspendVM(d.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMResume(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.ResumeVM(d.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMPause(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.PauseVM(d.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "state": "paused"}, nil
}

func (a *App) handleComputerUseVMUnpause(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.UnpauseVM(d.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "state": "running"}, nil
}

func (a *App) handleComputerUseVMStats(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	return a.GetVMStats(d.Name)
}

func (a *App) handleComputerUseVMLogs(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM     string `json:"vm"`
		Serial bool   `json:"serial"`
		Tail   int    `json:"tail_bytes"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	text, err := a.ReadVMLogs(d.Name, req.Serial)
	if err != nil {
		return nil, err
	}
	tail := req.Tail
	if tail <= 0 {
		tail = 16384
	}
	if tail > 65536 {
		tail = 65536
	}
	truncated := false
	totalBytes := len(text)
	if len(text) > tail {
		text = text[len(text)-tail:]
		truncated = true
	}
	return map[string]any{
		"vm":          d.Name,
		"serial":      req.Serial,
		"total_bytes": totalBytes,
		"truncated":   truncated,
		"text":        text,
	}, nil
}

func (a *App) handleComputerUseVMFocus(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.FocusVMWindow(d.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMFullscreen(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	fs, err := a.ToggleVMFullscreen(d.Name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "fullscreen": fs}, nil
}

func validateComputerUseISOTarget(d reims.VMDetail, attach bool) error {
	if isMacOSDetail(d) {
		if attach {
			return errors.New("confirmation_required: attaching a macOS installer requires confirmation in Lemon-UNR")
		}
		return errors.New("confirmation_required: ejecting a macOS installer or exiting recovery requires confirmation in Lemon-UNR")
	}
	if !detailHasCap(d, driver.CapUEFIISO) {
		return fmt.Errorf("unsupported: VM %q (%s) does not support ISO media control", d.Name, d.OSKind)
	}
	return nil
}

func (a *App) handleComputerUseVMAttachISO(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM      string `json:"vm"`
		ISOPath string `json:"iso_path"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := validateComputerUseISOTarget(d, true); err != nil {
		return nil, err
	}
	isoPath := strings.TrimSpace(req.ISOPath)
	if isoPath == "" {
		return nil, errors.New("iso_path is required")
	}
	if abs, absErr := filepath.Abs(isoPath); absErr == nil {
		isoPath = abs
	}
	isoPath = filepath.Clean(isoPath)
	if !strings.EqualFold(filepath.Ext(isoPath), ".iso") {
		return nil, fmt.Errorf("invalid_iso: %q must be a .iso file", filepath.Base(isoPath))
	}
	st, err := os.Stat(isoPath)
	if err != nil || st.IsDir() {
		return nil, fmt.Errorf("iso_not_found: ISO file not found: %s", isoPath)
	}
	res, err := a.InvokeDriverAction(d.Name, "attach_iso", map[string]any{"iso_path": isoPath})
	if err != nil {
		return nil, err
	}
	hotplugged := false
	if m, ok := res.(map[string]any); ok {
		hotplugged, _ = m["hotplugged"].(bool)
	}
	a.emitLog(d.Name, fmt.Sprintf("[mcp] attached ISO %s (hotplugged=%t)", filepath.Base(isoPath), hotplugged))
	return map[string]any{
		"ok":         true,
		"vm":         d.Name,
		"iso_path":   isoPath,
		"hotplugged": hotplugged,
	}, nil
}

func (a *App) handleComputerUseVMEjectISO(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := validateComputerUseISOTarget(d, false); err != nil {
		return nil, err
	}
	res, err := a.InvokeDriverAction(d.Name, "eject_iso", nil)
	if err != nil {
		return nil, err
	}
	hotEjected := false
	if m, ok := res.(map[string]any); ok {
		hotEjected, _ = m["hot_ejected"].(bool)
	}
	a.emitLog(d.Name, fmt.Sprintf("[mcp] ejected ISO (hot_ejected=%t)", hotEjected))
	return map[string]any{
		"ok":          true,
		"vm":          d.Name,
		"ejected":     true,
		"hot_ejected": hotEjected,
	}, nil
}

func (a *App) handleComputerUseVMClone(ctx context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM        string `json:"vm"`
		CloneName string `json:"clone_name"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	cloneName := strings.TrimSpace(req.CloneName)
	if cloneName == "" {
		return nil, errors.New("clone_name is required")
	}
	if !strings.HasPrefix(cloneName, "__agent-") {
		return nil, errors.New("temporary MCP clones must use the __agent- prefix")
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	a.computerUseCloneMu.Lock()
	defer a.computerUseCloneMu.Unlock()
	if existing, listErr := a.listVMsInternal(ctx); listErr != nil {
		return nil, listErr
	} else if slices.ContainsFunc(existing, func(item reims.VMListItem) bool {
		return strings.EqualFold(item.Name, cloneName)
	}) {
		return nil, fmt.Errorf("VM name %q is already taken", cloneName)
	}
	if err := a.CloneVMCoW(d.Name, cloneName); err != nil {
		if existing, listErr := a.listVMsInternal(ctx); listErr == nil && slices.ContainsFunc(existing, func(item reims.VMListItem) bool {
			return strings.EqualFold(item.Name, cloneName)
		}) {
			if cleanupErr := a.DeleteVM(cloneName, false); cleanupErr != nil {
				return nil, errors.Join(err, fmt.Errorf("clean up failed clone %q: %w", cloneName, cleanupErr))
			}
		}
		return nil, err
	}
	if _, err := a.persistComputerUseOwnership(pluginID, cloneName); err != nil {
		if cleanupErr := a.DeleteVM(cloneName, false); cleanupErr != nil {
			return nil, errors.Join(err, fmt.Errorf("clean up unregistered clone %q: %w", cloneName, cleanupErr))
		}
		return nil, err
	}
	a.markComputerUseOwnedVM(pluginID, cloneName, true)
	drvID := strings.TrimSpace(d.DriverID)
	if drvID == "" {
		drvID = builtin.IDDriverReimsMacOS
	}
	osKind := strings.TrimSpace(d.OSKind)
	if osKind == "" {
		osKind = "macos"
	}
	res := map[string]any{
		"vm":        cloneName,
		"name":      cloneName,
		"driver_id": drvID,
		"os_kind":   osKind,
		"state":     "stopped",
		"owned":     true,
	}
	if clonedDet, gerr := a.GetVMDetail(cloneName); gerr == nil {
		if clonedDet.SSHPort > 0 {
			res["ssh_port"] = clonedDet.SSHPort
		}
		if clonedDet.ADBPort > 0 {
			res["adb_port"] = clonedDet.ADBPort
		}
	}
	return res, nil
}

func (a *App) handleComputerUseVMDelete(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if !a.computerUseOwned(pluginID, d.Name) {
		return nil, errors.New("confirmation_required: deleting a user VM requires confirmation in Lemon-UNR")
	}
	if err := a.DeleteVM(d.Name, false); err != nil {
		return nil, err
	}
	a.markComputerUseOwnedVM(pluginID, d.Name, false)
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseVMSnapshotList(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	snaps, err := a.ListSnapshots(d.Name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"snapshots": snaps}, nil
}

func (a *App) handleComputerUseVMSnapshotCreate(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM   string `json:"vm"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if err := a.CreateSnapshot(d.Name, req.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "name": strings.TrimSpace(req.Name)}, nil
}

func (a *App) handleComputerUseVMSnapshotRestore(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM   string `json:"vm"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if !a.computerUseOwned(pluginID, d.Name) {
		return nil, errors.New("confirmation_required: restoring a user VM requires confirmation in Lemon-UNR")
	}
	if err := a.RestoreSnapshot(d.Name, req.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "name": strings.TrimSpace(req.Name)}, nil
}

func (a *App) handleComputerUseVMSnapshotDelete(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM   string `json:"vm"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if !a.computerUseOwned(pluginID, d.Name) {
		return nil, errors.New("confirmation_required: deleting a snapshot on a user VM requires confirmation in Lemon-UNR")
	}
	if err := a.DeleteSnapshot(d.Name, req.Name); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "name": strings.TrimSpace(req.Name)}, nil
}

func (a *App) handleComputerUseGuestStatus(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	drvID := strings.TrimSpace(d.DriverID)
	if drvID == "" {
		drvID = builtin.IDDriverReimsMacOS
	}
	osKind := strings.TrimSpace(d.OSKind)
	if osKind == "" {
		osKind = "macos"
	}
	out := map[string]any{
		"vm":                        d.Name,
		"driver_id":                 drvID,
		"os_kind":                   osKind,
		"state":                     d.State,
		"capabilities":              d.Capabilities,
		"guest_tools_supported":     detailHasCap(d, driver.CapGuestTools),
		"guest_tools_attached":      d.GuestToolsAttached,
		"guest_tools_configured":    d.GuestToolsConfigured,
		"guest_tools_connected":     d.GuestToolsConnected,
		"guest_tools_mount_mode":    d.GuestToolsMountMode,
		"guest_tools_agent_version": d.GuestToolsAgentVersion,
		"guest_tools_prevent_sleep": d.GuestToolsPreventSleep,
		"shared_dir":                d.SharedDir,
		"ssh_port":                  d.SSHPort,
		"ssh_username":              a.GetVMSSHUser(d.Name),
	}
	if d.SSHPort > 0 && d.State == "running" {
		if probe, err := a.ProbeVMSSH(d.Name); err == nil {
			out["ssh_probe"] = probe
		}
	}
	if detailHasCap(d, driver.CapADB) || d.ADBPort > 0 {
		out["adb_port"] = d.ADBPort
		out["adb_available"] = isHostADBInstalled()
		if d.ADBPort > 0 {
			out["adb_endpoint"] = fmt.Sprintf("127.0.0.1:%d", d.ADBPort)
		}
		if probe, err := a.ProbeVMADB(d.Name); err == nil {
			out["adb_probe"] = probe
		}
	}
	return out, nil
}

func (a *App) handleComputerUseADBStatus(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if !detailHasCap(d, driver.CapADB) && d.ADBPort <= 0 {
		return nil, fmt.Errorf("adb_unavailable: VM %q (%s) does not have ADB port forwarding enabled", d.Name, d.OSKind)
	}
	probe, err := a.ProbeVMADB(d.Name)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"vm":            d.Name,
		"os_kind":       d.OSKind,
		"state":         d.State,
		"adb_port":      d.ADBPort,
		"adb_available": probe.ADBAvailable,
		"probe":         probe,
	}
	if d.ADBPort > 0 {
		out["adb_endpoint"] = fmt.Sprintf("127.0.0.1:%d", d.ADBPort)
	}
	return out, nil
}

func (a *App) handleComputerUseGuestDeliverFiles(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM    string   `json:"vm"`
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if len(req.Paths) == 0 {
		return nil, errors.New("paths must contain at least one host file path")
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if !detailHasCap(d, driver.CapGuestTools) {
		return nil, fmt.Errorf("unsupported: Guest Tools are not available for %s VM %q; use adb_push for Android VMs", d.OSKind, d.Name)
	}
	delivered, err := a.DeliverPathsToGuest(d.Name, req.Paths)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"vm":         d.Name,
		"delivered":  delivered,
		"shared_dir": d.SharedDir,
	}, nil
}

func (a *App) handleComputerUseGuestSharedFolders(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM string `json:"vm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveAuthorizedVMDetail(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if !detailHasCap(d, driver.CapGuestTools) {
		return nil, fmt.Errorf("unsupported: Guest Tools shared folders are not available for %s VM %q", d.OSKind, d.Name)
	}
	sf, err := a.GetVMSharedFolderSettings(d.Name)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"vm":             d.Name,
		"shared_dir":     d.SharedDir,
		"shared_folders": sf,
	}, nil
}

func (a *App) handleComputerUseHostInfo(_ context.Context, _ json.RawMessage, _ *plugin.Manager, _ string) (any, error) {
	a.mu.Lock()
	var cfgCopy config.Config
	hasCfg := a.cfg != nil
	if hasCfg {
		cfgCopy = *a.cfg
	}
	a.mu.Unlock()

	dataRoot := ""
	if hasCfg {
		dataRoot = cfgCopy.DataRoot
	}
	rep := host.Inspect(dataRoot)
	out := map[string]any{
		"app":           "Lemon-UNR",
		"app_version":   version.Version,
		"os":            runtime.GOOS,
		"arch":          runtime.GOARCH,
		"logical_cpus":  rep.LogicalCPUs,
		"total_ram_gb":  rep.TotalRAMGB,
		"whpx_state":    rep.WHPX,
		"can_suspend":   false,
		"adb_available": isHostADBInstalled(),
	}
	if dr := a.driverRouterRef(); dr != nil {
		var drvList []string
		for _, drv := range dr.Drivers() {
			drvList = append(drvList, drv.ID())
		}
		if len(drvList) > 0 {
			out["drivers"] = drvList
		}
	}
	if rep.RecommendedGPU != nil {
		out["recommended_gpu"] = map[string]any{
			"name":   rep.RecommendedGPU.Name,
			"kind":   rep.RecommendedGPU.Kind,
			"compat": rep.RecommendedGPU.Compat,
		}
	}
	if hasCfg {
		if active, err := rt.ResolveActive(&cfgCopy); err == nil && active != nil {
			out["active_runtime"] = map[string]any{
				"commit":       active.Commit,
				"channel":      active.Manifest.Channel,
				"capabilities": active.Manifest.EffectiveCapabilities(),
			}
			out["can_suspend"] = active.Manifest.HasCapability("vm-suspend")
		}
		if byKind := a.activeRuntimesMap(&cfgCopy); len(byKind) > 0 {
			rtMap := make(map[string]any, len(byKind))
			for kind, inst := range byKind {
				if inst == nil {
					continue
				}
				rtMap[kind] = map[string]any{
					"commit":       inst.Commit,
					"channel":      inst.Manifest.Channel,
					"capabilities": inst.Manifest.EffectiveCapabilities(),
				}
			}
			out["active_runtimes"] = rtMap
		}
	}
	return out, nil
}

func (a *App) handleComputerUseScreenshot(ctx context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM       string `json:"vm"`
		Format   string `json:"format"`    // "jpeg" (default) | "png"
		MaxWidth int    `json:"max_width"` // optional cap up to computerUseMaxPreviewWidth
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveRunningComputerUseVM(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	previewW := computerUsePreviewWidth
	if req.MaxWidth > 0 {
		previewW = min(max(req.MaxWidth, 320), computerUseMaxPreviewWidth)
	}
	// Non-macOS VirtIO-GPU 3D (Venus/VirGL) renders into an OpenGL scanout on
	// the SDL2 window; QMP screendump reads only the stale 2D VGA framebuffer.
	// Prefer live DPI-aware DWM window capture, falling back to QMP screendump.
	if !isMacOSDetail(d) && !strings.EqualFold(d.Graphics, "safe2d") {
		pid := 0
		if cur, ok := a.polledVM(d.Name); ok && cur.PID != nil && *cur.PID > 0 {
			pid = *cur.PID
		}
		if pid <= 0 {
			if livePID, perr := a.liveDisplayVMPID(ctx, d.Name); perr == nil && livePID > 0 {
				pid = livePID
			}
		}
		if pid > 0 {
			if captured, capErr := host.CaptureProcessWindow(uint32(pid)); capErr == nil && captured != nil {
				sourceSize := captured.Bounds().Size()
				blank := thumb.Blank(captured)
				preview := thumb.Scale(captured, previewW)
				mime := "image/jpeg"
				var encoded []byte
				var encErr error
				if strings.EqualFold(strings.TrimSpace(req.Format), "png") {
					mime = "image/png"
					encoded, encErr = thumb.PNG(preview)
				} else {
					encoded, encErr = thumb.JPEG(preview, 84)
				}
				if encErr == nil {
					bounds := preview.Bounds()
					return map[string]any{
						"mime_type":     mime,
						"width":         bounds.Dx(),
						"height":        bounds.Dy(),
						"source_width":  sourceSize.X,
						"source_height": sourceSize.Y,
						"blank":         blank,
						"data":          base64.StdEncoding.EncodeToString(encoded),
					}, nil
				}
			}
		}
	}
	service, err := a.computerUseService()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.cfg == nil {
		a.mu.Unlock()
		return nil, errors.New("application configuration is unavailable")
	}
	tempDir := a.cfg.TempDir()
	a.mu.Unlock()
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(tempDir, "computer-use-*.ppm")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	defer os.Remove(path)
	format, err := service.Screendump(ctx, d.Directory, path)
	if err != nil {
		return nil, err
	}
	sourceSize, err := thumb.Size(path, format)
	if err != nil {
		return nil, err
	}
	preview, blank, err := thumb.LoadPreviewFrame(path, format, previewW)
	if err != nil {
		return nil, err
	}
	mime := "image/jpeg"
	var encoded []byte
	if strings.EqualFold(strings.TrimSpace(req.Format), "png") {
		mime = "image/png"
		encoded, err = thumb.PNG(preview)
	} else {
		encoded, err = thumb.JPEG(preview, 84)
	}
	if err != nil {
		return nil, err
	}
	bounds := preview.Bounds()
	return map[string]any{
		"mime_type":     mime,
		"width":         bounds.Dx(),
		"height":        bounds.Dy(),
		"source_width":  sourceSize.X,
		"source_height": sourceSize.Y,
		"blank":         blank,
		"data":          base64.StdEncoding.EncodeToString(encoded),
	}, nil
}

func (a *App) handleComputerUsePointer(ctx context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM         string `json:"vm"`
		Action     string `json:"action"`
		X          int    `json:"x"`
		Y          int    `json:"y"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		Button     string `json:"button"`
		Down       *bool  `json:"down"`
		Delta      int    `json:"delta"`
		Horizontal bool   `json:"horizontal"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	d, err := a.resolveRunningComputerUseVM(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	service, err := a.computerUseService()
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "move":
		available, err := service.PointerAvailable(ctx, d.Directory)
		if err != nil {
			return nil, err
		}
		if !available {
			return nil, errors.New("VM has no active absolute pointer")
		}
		err = service.MouseMove(ctx, d.Directory, req.X, req.Y, req.Width, req.Height)
	case "button":
		if req.Down == nil {
			return nil, errors.New("button action requires down")
		}
		err = service.MouseButton(ctx, d.Directory, req.Button, *req.Down)
	case "click":
		err = service.MouseClick(ctx, d.Directory, req.Button)
	case "scroll":
		err = service.MouseScroll(ctx, d.Directory, req.Delta, req.Horizontal)
	default:
		return nil, fmt.Errorf("unsupported pointer action %q", req.Action)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseKey(ctx context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM        string   `json:"vm"`
		Key       string   `json:"key"`
		Modifiers []string `json:"modifiers"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Key) == "" {
		return nil, errors.New("key is required")
	}
	d, err := a.resolveRunningComputerUseVM(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	service, err := a.computerUseService()
	if err != nil {
		return nil, err
	}
	if err := service.PressKey(ctx, d.Directory, req.Key, req.Modifiers...); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (a *App) handleComputerUseType(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	var req struct {
		VM   string `json:"vm"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if len(req.Text) == 0 || !utf8.ValidString(req.Text) {
		return nil, errors.New("text must be non-empty valid UTF-8")
	}
	if utf8.RuneCountInString(req.Text) > computerUseMaxTextRunes {
		return nil, fmt.Errorf("text exceeds %d characters", computerUseMaxTextRunes)
	}
	d, err := a.resolveRunningComputerUseVM(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	n, err := a.injectTextIntoVMWithOptions(d.Name, d.Directory, req.Text, false, false, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"characters": n}, nil
}

func (a *App) handleComputerUseTypeSecret(_ context.Context, raw json.RawMessage, mgr *plugin.Manager, pluginID string) (any, error) {
	if !isSecretTypingAllowedPlugin(pluginID) {
		return nil, errors.New("secret typing is reserved for Lemon-UNR MCP service")
	}
	var req struct {
		VM      string `json:"vm"`
		Setting string `json:"setting"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Setting) == "" {
		return nil, errors.New("secret setting name is required")
	}
	d, err := a.resolveRunningComputerUseVM(mgr, pluginID, req.VM)
	if err != nil {
		return nil, err
	}
	if mgr == nil {
		return nil, errors.New("plugin manager is unavailable")
	}
	secret, err := mgr.SecretSetting(pluginID, d.Name, req.Setting)
	if err != nil {
		// Backward-compatible lookup under canonical driver:name keys.
		for _, drvID := range []string{
			d.DriverID,
			builtin.IDDriverReimsMacOS,
			builtin.IDDriverQemuLinux,
			builtin.IDDriverQemuAndroid,
		} {
			if strings.TrimSpace(drvID) == "" {
				continue
			}
			if s, serr := mgr.SecretSetting(pluginID, drvID+":"+d.Name, req.Setting); serr == nil {
				secret = s
				err = nil
				break
			}
		}
		if err != nil {
			return nil, err
		}
	}
	defer func() { secret = "" }()
	if len(secret) == 0 || utf8.RuneCountInString(secret) > computerUseMaxTextRunes {
		return nil, errors.New("secret must contain between 1 and 4000 characters")
	}
	// Login passwords ALWAYS use direct QMP strokes (never Guest Tools clipboard or logs).
	count, err := a.injectTextIntoVMWithOptions(d.Name, d.Directory, secret, false, true, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"characters": count}, nil
}

// --- Temporary MCP VM ownership tracking ---

func (a *App) computerUseOwned(pluginID, vmName string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.computerUseOwnedVMs != nil && a.computerUseOwnedVMs[pluginID] != nil && a.computerUseOwnedVMs[pluginID][vmName]
}

func (a *App) markComputerUseOwnedVM(pluginID, vmName string, owned bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.computerUseOwnedVMs == nil {
		a.computerUseOwnedVMs = make(map[string]map[string]bool)
	}
	if a.computerUseOwnedVMs[pluginID] == nil {
		a.computerUseOwnedVMs[pluginID] = make(map[string]bool)
	}
	if owned {
		a.computerUseOwnedVMs[pluginID][vmName] = true
	} else {
		delete(a.computerUseOwnedVMs[pluginID], vmName)
	}
}

func (a *App) forgetComputerUseOwnedVM(vmName string) {
	vmName = strings.TrimSpace(vmName)
	if vmName == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for pluginID, owned := range a.computerUseOwnedVMs {
		delete(owned, vmName)
		if len(owned) == 0 {
			delete(a.computerUseOwnedVMs, pluginID)
		}
	}
}

func writeComputerUseOwnership(vmDir, pluginID, vmName string) error {
	vmDir = strings.TrimSpace(vmDir)
	pluginID = strings.TrimSpace(pluginID)
	vmName = strings.TrimSpace(vmName)
	if vmDir == "" || pluginID == "" || vmName == "" {
		return errors.New("temporary VM ownership metadata is incomplete")
	}
	data, err := json.Marshal(computerUseOwnership{Version: 1, PluginID: pluginID, VMKey: vmName})
	if err != nil {
		return err
	}
	path := filepath.Join(vmDir, computerUseOwnershipFile)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create temporary VM ownership marker: %w", err)
	}
	if _, writeErr := file.Write(append(data, '\n')); writeErr != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("write temporary VM ownership marker: %w", writeErr)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close temporary VM ownership marker: %w", err)
	}
	return nil
}

func readComputerUseOwnership(vmDir, vmName string) (computerUseOwnership, bool) {
	if vmDir == "" || !strings.HasPrefix(vmName, "__agent-") {
		return computerUseOwnership{}, false
	}
	for _, filename := range []string{computerUseOwnershipFile, legacyComputerUseOwnership} {
		raw, err := os.ReadFile(filepath.Join(vmDir, filename))
		if err != nil {
			continue
		}
		var marker computerUseOwnership
		if json.Unmarshal(raw, &marker) != nil || marker.Version != 1 || marker.PluginID == "" {
			continue
		}
		if normalizeComputerUseVMRef(marker.VMKey) != vmName {
			continue
		}
		return marker, true
	}
	return computerUseOwnership{}, false
}

func (a *App) persistComputerUseOwnership(pluginID, vmName string) (bool, error) {
	d, err := a.GetVMDetail(vmName)
	if err != nil || d.Directory == "" {
		return false, nil
	}
	if err := writeComputerUseOwnership(d.Directory, pluginID, vmName); err != nil {
		return false, err
	}
	return true, nil
}

func (a *App) syncComputerUseOwnership(vms []reims.VMListItem) {
	for _, item := range vms {
		if item.Dir == "" || !strings.HasPrefix(item.Name, "__agent-") {
			continue
		}
		if marker, ok := readComputerUseOwnership(item.Dir, item.Name); ok {
			a.markComputerUseOwnedVM(marker.PluginID, item.Name, true)
			continue
		}
		a.mu.Lock()
		var pluginIDs []string
		for pluginID, owned := range a.computerUseOwnedVMs {
			if owned[item.Name] {
				pluginIDs = append(pluginIDs, pluginID)
			}
		}
		a.mu.Unlock()
		for _, pluginID := range pluginIDs {
			if err := writeComputerUseOwnership(item.Dir, pluginID, item.Name); err == nil {
				break
			}
		}
	}
}
