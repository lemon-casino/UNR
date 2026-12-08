package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/netproxy"
	"github.com/lemon-casino/UNR/internal/opencore"
	"github.com/lemon-casino/UNR/internal/qmp"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

// PortForwardItem combines a persisted port-forwarding rule with its live QMP
// application and conflict state for the Settings UI.
type PortForwardItem struct {
	ID        string                `json:"id"`
	Name      string                `json:"name"`
	Protocol  string                `json:"protocol"`
	BindAddr  string                `json:"bind_addr"`
	HostPort  int                   `json:"host_port"`
	GuestPort int                   `json:"guest_port"`
	Enabled   bool                  `json:"enabled"`
	Applied   bool                  `json:"applied"`
	Conflict  *vmstart.PortConflict `json:"conflict,omitempty"`
	Error     string                `json:"error,omitempty"`
}

// VMProxyShareStatus describes host proxy detection, per-VM relay state, and
// copyable shell configuration for a VM.
type VMProxyShareStatus struct {
	Enabled              bool                     `json:"enabled"`
	Mode                 string                   `json:"mode"`
	CustomURL            string                   `json:"custom_url,omitempty"`
	ApplyToShell         bool                     `json:"apply_to_shell"`
	RelayActive          bool                     `json:"relay_active"`
	RelayPort            int                      `json:"relay_port,omitempty"`
	GuestProxyURL        string                   `json:"guest_proxy_url,omitempty"`
	ShellExportCmd       string                   `json:"shell_export_cmd,omitempty"`
	HostProxy            netproxy.HostProxyStatus `json:"host_proxy"`
	RequiredAgentVersion int                      `json:"required_agent_version"`
}

// VMNetworkStatus is the structured network snapshot shown in Settings -> Storage & Network.
// MACAddress and OpenCoreROM are returned directly to the UI (masked by default)
// and are never written to app or VM logs.
type VMNetworkStatus struct {
	VMName           string                `json:"vm_name"`
	Running          bool                  `json:"running"`
	NetworkEnabled   bool                  `json:"network_enabled"`
	SSHPort          int                   `json:"ssh_port"`
	SSHUser          string                `json:"ssh_user,omitempty"`
	SuggestedSSHPort int                   `json:"suggested_ssh_port"`
	SSHConflict      *vmstart.PortConflict `json:"ssh_conflict,omitempty"`
	MACAddress       string                `json:"mac_address,omitempty"`
	OpenCoreROM      string                `json:"opencore_rom,omitempty"`
	MACMatchesROM    bool                  `json:"mac_matches_rom"`
	GuestToolsActive bool                  `json:"guest_tools_active"`
	PortForwards     []PortForwardItem     `json:"port_forwards"`
	ProxyShare       VMProxyShareStatus    `json:"proxy_share"`
}

func formatPortConflictMessage(loc i18n.Locale, c *vmstart.PortConflict) string {
	if c == nil {
		return ""
	}
	vars := i18n.Vars{"port": c.Port, "detail": c.Detail}
	switch c.Code {
	case "same_vm_ssh":
		return i18n.M(loc, "validate.port_conflict_same_ssh", vars)
	case "same_vm_rule":
		return i18n.M(loc, "validate.port_conflict_same_rule", vars)
	case "other_vm_ssh":
		return i18n.M(loc, "validate.port_conflict_other_vm_ssh", vars)
	case "other_vm_rule":
		return i18n.M(loc, "validate.port_conflict_other_vm_rule", vars)
	case "reserved_service":
		return i18n.M(loc, "validate.port_conflict_reserved", vars)
	case "host_in_use":
		return i18n.M(loc, "validate.port_conflict_host_in_use", vars)
	default:
		return i18n.M(loc, "validate.port_conflict_host_in_use", vars)
	}
}

func (a *App) collectOtherVMPorts(ctx context.Context, excludeVM string) ([]vmstart.OtherVMPorts, map[int]bool) {
	usedTCP := map[int]bool{}
	var others []vmstart.OtherVMPorts
	addVM := func(name, dir string, sshPort, adbPort int) {
		if excludeVM != "" && strings.EqualFold(name, excludeVM) {
			return
		}
		rules, _ := vmstart.ReadPortForwards(dir)
		if sshPort > 0 {
			usedTCP[sshPort] = true
		}
		if adbPort > 0 {
			usedTCP[adbPort] = true
			rules = append(rules, vmstart.PortForwardRule{
				ID:        "adb-" + name,
				Name:      "ADB",
				Protocol:  "tcp",
				BindAddr:  "127.0.0.1",
				HostPort:  adbPort,
				GuestPort: 5555,
				Enabled:   true,
			})
		}
		for _, r := range rules {
			if r.Enabled && r.Protocol == "tcp" {
				usedTCP[r.HostPort] = true
			}
		}
		others = append(others, vmstart.OtherVMPorts{
			VMName:  name,
			SSHPort: sshPort,
			Rules:   rules,
		})
	}
	if c, err := a.client(); err == nil {
		if vms, lerr := c.List(ctx); lerr == nil {
			for _, vm := range vms {
				if excludeVM != "" && strings.EqualFold(vm.Name, excludeVM) {
					continue
				}
				det, err := c.Show(ctx, vm.Name)
				if err != nil {
					continue
				}
				dir := det.Directory
				if dir == "" {
					dir = vm.Dir
				}
				addVM(vm.Name, dir, det.SSHPort, det.ADBPort)
			}
		}
	}
	for _, vm := range a.listNonMacOSVMs(ctx) {
		if excludeVM != "" && strings.EqualFold(vm.Name, excludeVM) {
			continue
		}
		if drv, info, ok := a.resolveNonMacOSDriver(ctx, vm.Name); ok {
			det := vmInfoToDetail(drv, info)
			addVM(det.Name, det.Directory, det.SSHPort, det.ADBPort)
		}
	}
	return others, usedTCP
}

func (a *App) lockPortForwardVM(ctx context.Context, name string) (reims.VMDetail, bool, func(), error) {
	if drv, info, ok := a.resolveNonMacOSDriver(ctx, name); ok {
		unlock := a.lockVMNetwork(name)
		det := vmInfoToDetail(drv, info)
		return det, det.State == "running", unlock, nil
	}
	c, err := a.client()
	if err != nil {
		return reims.VMDetail{}, false, nil, err
	}
	d, release, err := vmstart.LockMutableVM(ctx, c, name)
	if err != nil {
		return reims.VMDetail{}, false, nil, err
	}
	return d, a.isVMRunning(ctx, c, name, d), release, nil
}

func (a *App) reservedServicePorts() map[int]string {
	out := map[int]string{}
	a.mu.Lock()
	if a.guestTools != nil && a.guestTools.Port() > 0 {
		out[a.guestTools.Port()] = "Guest Tools"
	}
	for vmName, relay := range a.proxyRelays {
		if relay != nil && relay.Port() > 0 {
			out[relay.Port()] = "Proxy Relay (" + vmName + ")"
		}
	}
	a.mu.Unlock()
	return out
}

func normalizeHexIdentity(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func formatColonHex(raw string) string {
	h := normalizeHexIdentity(raw)
	if len(h) != 12 {
		return strings.TrimSpace(raw)
	}
	return fmt.Sprintf("%s:%s:%s:%s:%s:%s", h[0:2], h[2:4], h[4:6], h[6:8], h[8:10], h[10:12])
}

func isActiveUsernetForward(active []qmp.UsernetForward, proto string, hostPort, guestPort int) bool {
	for _, f := range active {
		if strings.EqualFold(f.Protocol, proto) && f.HostPort == hostPort && (guestPort <= 0 || f.GuestPort == guestPort) {
			return true
		}
	}
	return false
}

// SuggestSSHPort returns the next unused TCP port >= 2222 that does not collide
// with any other VM's SSH/port-forward rules or live host TCP listeners.
func (a *App) SuggestSSHPort(excludeVM string) int {
	ctx := a.baseCtx()
	_, usedTCP := a.collectOtherVMPorts(ctx, excludeVM)
	for p := range a.reservedServicePorts() {
		usedTCP[p] = true
	}
	return vmstart.SuggestFreeSSHPort(usedTCP, vmstart.DefaultSSHPort, true)
}

// CheckVMPortConflict checks whether a candidate host port collides with this
// VM, other VMs, Lemon-UNR local services, or a live host process.
func (a *App) CheckVMPortConflict(vmName, protocol, bindAddr string, hostPort int, excludeRuleID string, checkSelfSSH bool) *vmstart.PortConflict {
	if hostPort < 1 || hostPort > 65535 {
		return nil
	}
	ctx := a.baseCtx()
	loc := a.locale()
	var selfSSH int
	var selfRules []vmstart.PortForwardRule
	var activeSelf bool
	if strings.TrimSpace(vmName) != "" {
		if d, err := a.GetVMDetail(vmName); err == nil {
			selfSSH = d.SSHPort
			selfRules, _ = vmstart.ReadPortForwards(d.Directory)
			if d.State == "running" && d.Network {
				if active, err := qmp.InfoUsernet(ctx, d.Directory); err == nil {
					activeSelf = isActiveUsernetForward(active, protocol, hostPort, 0)
				}
			}
		}
	}
	others, _ := a.collectOtherVMPorts(ctx, vmName)
	conflict := vmstart.CheckPortConflict(
		protocol, bindAddr, hostPort, excludeRuleID,
		checkSelfSSH, selfSSH, selfRules, others,
		a.reservedServicePorts(), true, activeSelf,
	)
	if conflict != nil {
		conflict.Message = formatPortConflictMessage(loc, conflict)
	}
	return conflict
}

func (a *App) validateSSHPortConflict(ctx context.Context, loc i18n.Locale, vmName string, cur reims.VMDetail, port int) *reims.ValidationIssue {
	if port <= 0 || port > 65535 {
		return nil
	}
	selfRules, _ := vmstart.ReadPortForwards(cur.Directory)
	others, _ := a.collectOtherVMPorts(ctx, vmName)
	activeSelf := cur.State == "running" && cur.Network && cur.SSHPort == port
	conflict := vmstart.CheckPortConflict(
		"tcp", "127.0.0.1", port, "",
		false, 0, selfRules, others,
		a.reservedServicePorts(), true, activeSelf,
	)
	if conflict == nil {
		return nil
	}
	return &reims.ValidationIssue{
		Field:   "ssh_port",
		Code:    "ssh_port_" + conflict.Code,
		Params:  map[string]any{"port": conflict.Port, "detail": conflict.Detail},
		Message: formatPortConflictMessage(loc, conflict),
	}
}

// GetVMNetworkStatus returns the full network panel state for Settings -> Storage & Network.
func (a *App) GetVMNetworkStatus(name string) (VMNetworkStatus, error) {
	ctx := a.baseCtx()
	loc := a.locale()
	d, err := a.GetVMDetail(name)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	return a.buildVMNetworkStatus(ctx, loc, d), nil
}

func (a *App) buildVMNetworkStatus(ctx context.Context, loc i18n.Locale, d reims.VMDetail) VMNetworkStatus {
	running := d.State == "running"
	rules, _ := vmstart.ReadPortForwards(d.Directory)
	others, usedTCP := a.collectOtherVMPorts(ctx, d.Name)
	reserved := a.reservedServicePorts()
	for p := range reserved {
		usedTCP[p] = true
	}
	for _, r := range rules {
		if r.Enabled && r.Protocol == "tcp" {
			usedTCP[r.HostPort] = true
		}
	}
	if d.ADBPort > 0 {
		usedTCP[d.ADBPort] = true
	}

	var activeUsernet []qmp.UsernetForward
	if running && d.Network && d.NetworkMode != "bridge" && d.Directory != "" {
		activeUsernet, _ = qmp.InfoUsernet(ctx, d.Directory)
	}

	suggestedSSH := d.SSHPort
	if suggestedSSH <= 0 {
		suggestedSSH = vmstart.SuggestFreeSSHPort(usedTCP, vmstart.DefaultSSHPort, true)
	}

	var sshConflict *vmstart.PortConflict
	if d.Network && d.SSHPort > 0 {
		sshActiveSelf := running && (isActiveUsernetForward(activeUsernet, "tcp", d.SSHPort, 22) || len(activeUsernet) == 0)
		sshConflict = vmstart.CheckPortConflict(
			"tcp", "127.0.0.1", d.SSHPort, "",
			false, 0, rules, others, reserved, true, sshActiveSelf,
		)
		if sshConflict != nil {
			sshConflict.Message = formatPortConflictMessage(loc, sshConflict)
		}
	}

	items := make([]PortForwardItem, 0, len(rules))
	for _, r := range rules {
		applied := running && d.Network && r.Enabled && isActiveUsernetForward(activeUsernet, r.Protocol, r.HostPort, r.GuestPort)
		var c *vmstart.PortConflict
		if r.Enabled {
			c = vmstart.CheckPortConflict(
				r.Protocol, r.BindAddr, r.HostPort, r.ID,
				true, d.SSHPort, rules, others, reserved, true, applied,
			)
			if c != nil {
				c.Message = formatPortConflictMessage(loc, c)
			}
		}
		items = append(items, PortForwardItem{
			ID:        r.ID,
			Name:      r.Name,
			Protocol:  r.Protocol,
			BindAddr:  r.BindAddr,
			HostPort:  r.HostPort,
			GuestPort: r.GuestPort,
			Enabled:   r.Enabled,
			Applied:   applied,
			Conflict:  c,
		})
	}

	mac := reims.ReadVMMACFromConfig(d.Directory)
	if mac == "" && d.DriverData != nil {
		if m, ok := d.DriverData["mac_address"].(string); ok {
			mac = strings.TrimSpace(m)
		}
	}
	var rom string
	if d.HasOpenCore && d.Directory != "" {
		if ocPath := opencore.ResolveOpenCorePath(d.Directory); ocPath != "" {
			if id, err := opencore.ReadImageSMBIOS(ocPath); err == nil && id.ROM != "" {
				rom = formatColonHex(id.ROM)
			}
		}
	}
	macMatchesROM := mac != "" && rom != "" && normalizeHexIdentity(mac) == normalizeHexIdentity(rom)

	proxyCfg := vmstart.ReadProxyShareConfig(d.Directory)
	proxyStatus := a.syncAndDescribeProxyShare(d.Name, d.Network, proxyCfg)

	return VMNetworkStatus{
		VMName:           d.Name,
		Running:          running,
		NetworkEnabled:   d.Network,
		SSHPort:          d.SSHPort,
		SSHUser:          a.GetVMSSHUser(d.Name),
		SuggestedSSHPort: suggestedSSH,
		SSHConflict:      sshConflict,
		MACAddress:       mac,
		OpenCoreROM:      rom,
		MACMatchesROM:    macMatchesROM,
		GuestToolsActive: d.GuestToolsConnected || d.GuestToolsConfigured || d.GuestToolsAttached,
		PortForwards:     items,
		ProxyShare:       proxyStatus,
	}
}

// AddVMPortForward validates, persists, and (when running) live-applies a new port-forwarding rule.
func (a *App) AddVMPortForward(name string, rule vmstart.PortForwardRule) (VMNetworkStatus, error) {
	ctx := a.baseCtx()
	loc := a.locale()
	norm, err := vmstart.NormalizePortForwardRule(rule)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	d, running, release, err := a.lockPortForwardVM(ctx, name)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	defer release()

	rules, err := vmstart.ReadPortForwards(d.Directory)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	if len(rules) >= vmstart.MaxPortForwardRules {
		return VMNetworkStatus{}, fmt.Errorf("too many port-forwarding rules (max %d)", vmstart.MaxPortForwardRules)
	}
	if norm.Enabled {
		others, _ := a.collectOtherVMPorts(ctx, name)
		if conflict := vmstart.CheckPortConflict(
			norm.Protocol, norm.BindAddr, norm.HostPort, "",
			true, d.SSHPort, rules, others, a.reservedServicePorts(), true, false,
		); conflict != nil {
			return VMNetworkStatus{}, fmt.Errorf("%s", formatPortConflictMessage(loc, conflict))
		}
	}

	if running && d.Network && d.NetworkMode != "bridge" && norm.Enabled {
		if err := qmp.HostfwdAdd(ctx, d.Directory, norm.Protocol, norm.BindAddr, norm.HostPort, norm.GuestPort); err != nil {
			return VMNetworkStatus{}, fmt.Errorf("%s (%w)", i18n.M(loc, "err.network_hostfwd_live_failed", i18n.Vars{"port": norm.HostPort}), err)
		}
	}

	rules = append(rules, norm)
	if err := vmstart.SavePortForwards(d.Directory, rules); err != nil {
		if running && d.Network && d.NetworkMode != "bridge" && norm.Enabled {
			_ = qmp.HostfwdRemove(ctx, d.Directory, norm.Protocol, norm.BindAddr, norm.HostPort)
		}
		return VMNetworkStatus{}, err
	}

	a.emitLog(name, fmt.Sprintf("Added port forward %s (%s %s:%d -> :%d, enabled=%v)", norm.Name, norm.Protocol, norm.BindAddr, norm.HostPort, norm.GuestPort, norm.Enabled))
	a.emitStateChanged()
	return a.buildVMNetworkStatus(ctx, loc, d), nil
}

// UpdateVMPortForward updates an existing rule (including live toggle or port change).
func (a *App) UpdateVMPortForward(name string, rule vmstart.PortForwardRule) (VMNetworkStatus, error) {
	ctx := a.baseCtx()
	loc := a.locale()
	if strings.TrimSpace(rule.ID) == "" {
		return VMNetworkStatus{}, fmt.Errorf("port-forward rule ID is required")
	}
	norm, err := vmstart.NormalizePortForwardRule(rule)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	d, running, release, err := a.lockPortForwardVM(ctx, name)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	defer release()

	rules, err := vmstart.ReadPortForwards(d.Directory)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	idx := -1
	for i := range rules {
		if rules[i].ID == norm.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return VMNetworkStatus{}, fmt.Errorf("port-forward rule not found")
	}
	prev := rules[idx]

	sameEndpoint := prev.Protocol == norm.Protocol && prev.BindAddr == norm.BindAddr && prev.HostPort == norm.HostPort && prev.GuestPort == norm.GuestPort

	if norm.Enabled {
		others, _ := a.collectOtherVMPorts(ctx, name)
		activeSelf := running && d.Network && prev.Enabled && prev.Protocol == norm.Protocol && prev.HostPort == norm.HostPort
		if conflict := vmstart.CheckPortConflict(
			norm.Protocol, norm.BindAddr, norm.HostPort, norm.ID,
			true, d.SSHPort, rules, others, a.reservedServicePorts(), true, activeSelf,
		); conflict != nil {
			return VMNetworkStatus{}, fmt.Errorf("%s", formatPortConflictMessage(loc, conflict))
		}
	}

	if running && d.Network && d.NetworkMode != "bridge" {
		removedPrev := false
		if prev.Enabled && (!norm.Enabled || !sameEndpoint) {
			if err := qmp.HostfwdRemove(ctx, d.Directory, prev.Protocol, prev.BindAddr, prev.HostPort); err == nil {
				removedPrev = true
			}
		}
		if norm.Enabled && (!prev.Enabled || !sameEndpoint) {
			if err := qmp.HostfwdAdd(ctx, d.Directory, norm.Protocol, norm.BindAddr, norm.HostPort, norm.GuestPort); err != nil {
				if removedPrev {
					_ = qmp.HostfwdAdd(ctx, d.Directory, prev.Protocol, prev.BindAddr, prev.HostPort, prev.GuestPort)
				}
				return VMNetworkStatus{}, fmt.Errorf("%s (%w)", i18n.M(loc, "err.network_hostfwd_live_failed", i18n.Vars{"port": norm.HostPort}), err)
			}
		}
	}

	rules[idx] = norm
	if err := vmstart.SavePortForwards(d.Directory, rules); err != nil {
		return VMNetworkStatus{}, err
	}
	a.emitLog(name, fmt.Sprintf("Updated port forward %s (%s %s:%d -> :%d, enabled=%v)", norm.Name, norm.Protocol, norm.BindAddr, norm.HostPort, norm.GuestPort, norm.Enabled))
	a.emitStateChanged()
	return a.buildVMNetworkStatus(ctx, loc, d), nil
}

// RemoveVMPortForward removes a port-forwarding rule from both a running VM (via QMP) and disk.
func (a *App) RemoveVMPortForward(name, ruleID string) (VMNetworkStatus, error) {
	ctx := a.baseCtx()
	loc := a.locale()
	d, running, release, err := a.lockPortForwardVM(ctx, name)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	defer release()

	rules, err := vmstart.ReadPortForwards(d.Directory)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	idx := -1
	for i := range rules {
		if rules[i].ID == ruleID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return a.buildVMNetworkStatus(ctx, loc, d), nil
	}
	target := rules[idx]

	if running && d.Network && d.NetworkMode != "bridge" && target.Enabled {
		_ = qmp.HostfwdRemove(ctx, d.Directory, target.Protocol, target.BindAddr, target.HostPort)
	}

	rules = append(rules[:idx], rules[idx+1:]...)
	if err := vmstart.SavePortForwards(d.Directory, rules); err != nil {
		return VMNetworkStatus{}, err
	}
	a.emitLog(name, fmt.Sprintf("Removed port forward %s (%s %s:%d -> :%d)", target.Name, target.Protocol, target.BindAddr, target.HostPort, target.GuestPort))
	a.emitStateChanged()
	return a.buildVMNetworkStatus(ctx, loc, d), nil
}

// SetVMProxyShare updates per-VM host proxy sharing settings, immediately
// starting/reconfiguring/stopping the loopback proxy relay and updating Guest Tools.
func (a *App) SetVMProxyShare(name string, cfg vmstart.ProxyShareConfig) (VMNetworkStatus, error) {
	ctx := a.baseCtx()
	loc := a.locale()
	d, err := a.GetVMDetail(name)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	if d.Directory == "" {
		return VMNetworkStatus{}, fmt.Errorf("VM directory not found")
	}
	saved, err := vmstart.SaveProxyShareConfig(d.Directory, cfg)
	if err != nil {
		return VMNetworkStatus{}, err
	}
	status := a.syncAndDescribeProxyShare(d.Name, d.Network, saved)
	if saved.Enabled {
		if status.RelayActive {
			a.emitLog(name, fmt.Sprintf("Host proxy sharing enabled via %s (mode=%s, shell_sync=%v)", status.GuestProxyURL, saved.Mode, saved.ApplyToShell))
		}
	} else {
		a.emitLog(name, "Host proxy sharing disabled (cleared guest shell proxy if synced)")
	}
	if strings.EqualFold(d.OSKind, "android") && d.State == "running" && d.Network && d.NetworkMode != "bridge" && d.ADBPort > 0 {
		target := ""
		if saved.Enabled && status.RelayActive && status.RelayPort > 0 {
			target = formatAndroidProxyHostPort(status.RelayPort)
		}
		go a.applyAndroidProxyBestEffort(d.Name, d.ADBPort, target)
	}
	a.emitStateChanged()
	return a.buildVMNetworkStatus(ctx, loc, d), nil
}

func (a *App) syncAndDescribeProxyShare(vmName string, networkEnabled bool, cfg vmstart.ProxyShareConfig) VMProxyShareStatus {
	hostProxy := netproxy.DetectHostProxy()
	st := VMProxyShareStatus{
		Enabled:              cfg.Enabled,
		Mode:                 cfg.Mode,
		CustomURL:            netproxy.SanitizeProxyString(cfg.CustomURL),
		ApplyToShell:         cfg.ApplyToShell,
		HostProxy:            hostProxy,
		RequiredAgentVersion: guesttools.ProxyShareAgentVersion,
	}

	key := strings.ToLower(vmName)
	if !cfg.Enabled || !networkEnabled {
		a.stopVMProxyRelay(vmName)
		a.setGuestToolsProxyURL(vmName, "")
		return st
	}

	a.mu.Lock()
	if a.proxyRelays == nil {
		a.proxyRelays = make(map[string]*netproxy.Relay)
	}
	relay := a.proxyRelays[key]
	if relay == nil {
		relay = netproxy.NewRelay()
		a.proxyRelays[key] = relay
	}
	a.mu.Unlock()

	if err := relay.Configure(cfg.Mode, cfg.CustomURL); err != nil {
		a.stopVMProxyRelay(vmName)
		a.setGuestToolsProxyURL(vmName, "")
		return st
	}
	port, err := relay.Start(netproxy.DefaultRelayPortStart)
	if err != nil || port <= 0 {
		a.stopVMProxyRelay(vmName)
		a.setGuestToolsProxyURL(vmName, "")
		return st
	}

	guestURL := "http://10.0.2.2:" + strconv.Itoa(port)
	st.RelayActive = true
	st.RelayPort = port
	st.GuestProxyURL = guestURL
	st.ShellExportCmd = fmt.Sprintf("export http_proxy=%s https_proxy=%s no_proxy=localhost,127.0.0.1,10.0.2.2,.local", guestURL, guestURL)

	if cfg.ApplyToShell {
		a.setGuestToolsProxyURL(vmName, guestURL)
	} else {
		a.setGuestToolsProxyURL(vmName, "")
	}
	return st
}

func (a *App) syncVMProxyRelayOnStart(name string, d reims.VMDetail) {
	if d.Directory == "" {
		return
	}
	cfg := vmstart.ReadProxyShareConfig(d.Directory)
	if !cfg.Enabled {
		a.setGuestToolsProxyURL(name, "")
		return
	}
	st := a.syncAndDescribeProxyShare(name, d.Network, cfg)
	if st.RelayActive {
		a.emitLog(name, fmt.Sprintf("Host proxy relay ready at %s (127.0.0.1:%d)", st.GuestProxyURL, st.RelayPort))
	}
}

func (a *App) initSavedProxyRelays(ctx context.Context) {
	if c, err := a.client(); err == nil {
		if vms, lerr := c.List(ctx); lerr == nil {
			for _, vm := range vms {
				det, err := c.Show(ctx, vm.Name)
				if err != nil || det.Directory == "" {
					continue
				}
				cfg := vmstart.ReadProxyShareConfig(det.Directory)
				if cfg.Enabled && det.Network {
					a.syncAndDescribeProxyShare(vm.Name, det.Network, cfg)
				}
			}
		}
	}
	for _, vm := range a.listNonMacOSVMs(ctx) {
		if drv, info, ok := a.resolveNonMacOSDriver(ctx, vm.Name); ok {
			det := vmInfoToDetail(drv, info)
			if det.Directory == "" {
				continue
			}
			cfg := vmstart.ReadProxyShareConfig(det.Directory)
			if cfg.Enabled && det.Network {
				a.syncAndDescribeProxyShare(det.Name, det.Network, cfg)
			}
		}
	}
}

func (a *App) setGuestToolsProxyURL(vmName, proxyURL string) {
	a.mu.Lock()
	srv := a.guestTools
	a.mu.Unlock()
	if srv != nil {
		srv.SetVMProxyURL(vmName, proxyURL)
	}
}

func (a *App) stopVMProxyRelay(vmName string) {
	key := strings.ToLower(vmName)
	a.mu.Lock()
	relay := a.proxyRelays[key]
	delete(a.proxyRelays, key)
	a.mu.Unlock()
	if relay != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = relay.Close(ctx)
		cancel()
	}
}

func (a *App) stopAllProxyRelays() {
	a.mu.Lock()
	relays := a.proxyRelays
	a.proxyRelays = make(map[string]*netproxy.Relay)
	a.mu.Unlock()
	for _, relay := range relays {
		if relay != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = relay.Close(ctx)
			cancel()
		}
	}
}
