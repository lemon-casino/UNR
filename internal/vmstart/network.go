package vmstart

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/qmp"
)

const (
	PortForwardFileName = ".lemon-unr-portfwd.json"
	ProxyShareFileName  = ".lemon-unr-proxy.json"
	DefaultSSHPort      = 2222
	MaxPortForwardRules = 32
	guestToolsPortMin   = 19847
	guestToolsPortMax   = 19860
	proxyRelayPortMin   = 19870
	proxyRelayPortMax   = 19895
)

// PortForwardRule represents one user-configured host -> guest port forward.
type PortForwardRule struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`  // "tcp" | "udp"
	BindAddr  string `json:"bind_addr"` // "127.0.0.1" | "0.0.0.0"
	HostPort  int    `json:"host_port"`
	GuestPort int    `json:"guest_port"`
	Enabled   bool   `json:"enabled"`
}

type portForwardFile struct {
	Version int               `json:"version"`
	Rules   []PortForwardRule `json:"rules"`
}

// ProxyShareConfig holds per-VM host proxy sharing preferences.
type ProxyShareConfig struct {
	Enabled      bool   `json:"enabled"`
	Mode         string `json:"mode"`                   // "follow_host" | "custom"
	CustomURL    string `json:"custom_url,omitempty"`   // e.g. "http://127.0.0.1:7890" or "socks5://127.0.0.1:10808"
	ApplyToShell bool   `json:"apply_to_shell"`         // Guest Tools v9+ managed shell env sync
}

// OtherVMPorts summarizes the ports claimed by another VM for cross-VM conflict detection.
type OtherVMPorts struct {
	VMName  string
	SSHPort int
	Rules   []PortForwardRule
}

// PortConflict describes why a candidate host port cannot be safely used.
// Code is one of:
//   - "same_vm_ssh"
//   - "same_vm_rule"
//   - "other_vm_ssh"
//   - "other_vm_rule"
//   - "reserved_service"
//   - "host_in_use"
type PortConflict struct {
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"` // conflicting VM name, rule name, or service label
	Port    int    `json:"port"`
	Message string `json:"message,omitempty"`
}

// PortForwardApplyResult reports the live QMP application outcome for one rule.
type PortForwardApplyResult struct {
	RuleID  string
	Applied bool
	Error   string
}

// NormalizePortForwardRule validates and normalizes a single port-forwarding rule.
func NormalizePortForwardRule(r PortForwardRule) (PortForwardRule, error) {
	proto, err := qmp.NormalizeForwardProtocol(r.Protocol)
	if err != nil {
		return PortForwardRule{}, err
	}
	bind, err := qmp.NormalizeForwardBindAddr(r.BindAddr)
	if err != nil {
		return PortForwardRule{}, err
	}
	if r.HostPort < 1 || r.HostPort > 65535 {
		return PortForwardRule{}, fmt.Errorf("host port must be between 1 and 65535")
	}
	if r.GuestPort < 1 || r.GuestPort > 65535 {
		return PortForwardRule{}, fmt.Errorf("guest port must be between 1 and 65535")
	}
	name := strings.TrimSpace(r.Name)
	name = strings.ReplaceAll(name, "\r", " ")
	name = strings.ReplaceAll(name, "\n", " ")
	if runes := []rune(name); len(runes) > 48 {
		name = string(runes[:48])
	}
	if name == "" {
		name = fmt.Sprintf("%s-%d", strings.ToUpper(proto), r.GuestPort)
	}
	id := strings.TrimSpace(r.ID)
	if id == "" {
		id = newShortRuleID()
	}
	return PortForwardRule{
		ID:        id,
		Name:      name,
		Protocol:  proto,
		BindAddr:  bind,
		HostPort:  r.HostPort,
		GuestPort: r.GuestPort,
		Enabled:   r.Enabled,
	}, nil
}

func newShortRuleID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("pf-%d", time.Now().UnixNano())
	}
	return "pf-" + hex.EncodeToString(b[:])
}

// ReadPortForwards loads saved port-forwarding rules for a VM directory.
// A missing file returns an empty slice and nil error.
func ReadPortForwards(vmDir string) ([]PortForwardRule, error) {
	if strings.TrimSpace(vmDir) == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Join(vmDir, PortForwardFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f portForwardFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("decode %s: %w", PortForwardFileName, err)
	}
	out := make([]PortForwardRule, 0, len(f.Rules))
	for _, r := range f.Rules {
		norm, err := NormalizePortForwardRule(r)
		if err != nil {
			continue
		}
		out = append(out, norm)
	}
	return out, nil
}

// SavePortForwards atomically persists a VM's port-forwarding rules.
func SavePortForwards(vmDir string, rules []PortForwardRule) error {
	if strings.TrimSpace(vmDir) == "" {
		return fmt.Errorf("VM directory not found")
	}
	if len(rules) > MaxPortForwardRules {
		return fmt.Errorf("too many port-forwarding rules (max %d)", MaxPortForwardRules)
	}
	norm := make([]PortForwardRule, 0, len(rules))
	for _, r := range rules {
		n, err := NormalizePortForwardRule(r)
		if err != nil {
			return err
		}
		norm = append(norm, n)
	}
	path := filepath.Join(vmDir, PortForwardFileName)
	if len(norm) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	payload := portForwardFile{Version: 1, Rules: norm}
	return writeAtomicJSON(vmDir, PortForwardFileName, payload)
}

// DefaultProxyShareConfig returns the safe default (disabled, follow host proxy).
func DefaultProxyShareConfig() ProxyShareConfig {
	return ProxyShareConfig{
		Enabled:      false,
		Mode:         "follow_host",
		CustomURL:    "",
		ApplyToShell: false,
	}
}

// NormalizeProxyShareConfig validates and normalizes per-VM proxy sharing config.
func NormalizeProxyShareConfig(cfg ProxyShareConfig) (ProxyShareConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = "follow_host"
	}
	if mode != "follow_host" && mode != "custom" {
		return ProxyShareConfig{}, fmt.Errorf("invalid proxy share mode %q", cfg.Mode)
	}
	customURL := strings.TrimSpace(cfg.CustomURL)
	if customURL != "" {
		if !strings.Contains(customURL, "://") {
			customURL = "http://" + customURL
		}
		u, err := url.Parse(customURL)
		if err != nil || u.Host == "" {
			return ProxyShareConfig{}, fmt.Errorf("invalid custom proxy URL %q", cfg.CustomURL)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return ProxyShareConfig{}, fmt.Errorf("unsupported proxy scheme %q (use http, https, or socks5)", u.Scheme)
		}
		if u.Port() == "" {
			return ProxyShareConfig{}, fmt.Errorf("custom proxy URL %q must include a port", cfg.CustomURL)
		}
	} else if cfg.Enabled && mode == "custom" {
		return ProxyShareConfig{}, fmt.Errorf("custom proxy URL is required in custom mode")
	}
	return ProxyShareConfig{
		Enabled:      cfg.Enabled,
		Mode:         mode,
		CustomURL:    customURL,
		ApplyToShell: cfg.ApplyToShell,
	}, nil
}

// ReadProxyShareConfig loads per-VM proxy sharing preferences.
func ReadProxyShareConfig(vmDir string) ProxyShareConfig {
	def := DefaultProxyShareConfig()
	if strings.TrimSpace(vmDir) == "" {
		return def
	}
	b, err := os.ReadFile(filepath.Join(vmDir, ProxyShareFileName))
	if err != nil {
		return def
	}
	var cfg ProxyShareConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return def
	}
	if norm, err := NormalizeProxyShareConfig(cfg); err == nil {
		return norm
	}
	// Preserve disabled state cleanly if custom URL was cleared.
	cfg.Enabled = false
	if cfg.Mode != "custom" {
		cfg.Mode = "follow_host"
	}
	return cfg
}

// SaveProxyShareConfig atomically persists per-VM proxy sharing preferences.
func SaveProxyShareConfig(vmDir string, cfg ProxyShareConfig) (ProxyShareConfig, error) {
	if strings.TrimSpace(vmDir) == "" {
		return ProxyShareConfig{}, fmt.Errorf("VM directory not found")
	}
	norm, err := NormalizeProxyShareConfig(cfg)
	if err != nil {
		return ProxyShareConfig{}, err
	}
	if !norm.Enabled && norm.Mode == "follow_host" && norm.CustomURL == "" && !norm.ApplyToShell {
		p := filepath.Join(vmDir, ProxyShareFileName)
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ProxyShareConfig{}, err
		}
		return norm, nil
	}
	if err := writeAtomicJSON(vmDir, ProxyShareFileName, norm); err != nil {
		return ProxyShareConfig{}, err
	}
	return norm, nil
}

func writeAtomicJSON(dir, fileName string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, fileName+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, filepath.Join(dir, fileName)); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// ProbeHostPortAvailable reports whether the host can currently bind proto/bindAddr:port.
func ProbeHostPortAvailable(proto, bindAddr string, port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	p, err := qmp.NormalizeForwardProtocol(proto)
	if err != nil {
		return false
	}
	b, err := qmp.NormalizeForwardBindAddr(bindAddr)
	if err != nil {
		return false
	}
	addr := fmt.Sprintf("%s:%d", b, port)
	if p == "udp" {
		pc, err := net.ListenPacket("udp4", addr)
		if err != nil {
			return false
		}
		_ = pc.Close()
		return true
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// IsReservedLocalPort reports whether port falls in Lemon-UNR's own loopback
// bridge ranges (Guest Tools or Proxy Relay) or explicit reservedPorts map.
func IsReservedLocalPort(port int, reservedPorts map[int]string) (string, bool) {
	if label, ok := reservedPorts[port]; ok {
		return label, true
	}
	if port >= guestToolsPortMin && port <= guestToolsPortMax {
		return "Guest Tools", true
	}
	if port >= proxyRelayPortMin && port <= proxyRelayPortMax {
		return "Proxy Relay", true
	}
	return "", false
}

// SuggestFreeSSHPort picks an unused host TCP port starting at startPort
// (default 2222), skipping usedTCP, Lemon-UNR reserved service ranges, and
// optionally probing live host TCP bind availability on 127.0.0.1.
func SuggestFreeSSHPort(usedTCP map[int]bool, startPort int, probeHost bool) int {
	if startPort < 1024 || startPort > 65000 {
		startPort = DefaultSSHPort
	}
	for p := startPort; p <= 65535; p++ {
		if usedTCP[p] {
			continue
		}
		if _, reserved := IsReservedLocalPort(p, nil); reserved {
			continue
		}
		if probeHost && !ProbeHostPortAvailable("tcp", "127.0.0.1", p) {
			continue
		}
		return p
	}
	return DefaultSSHPort
}

// CheckPortConflict checks whether (proto, bindAddr, hostPort) collides with
// this VM's SSH port, another rule on this VM, another VM's SSH/port-forward
// config, Lemon-UNR's reserved loopback ports, or a live host process.
// Set activeSelf=true when the current VM itself is already forwarding this exact port.
func CheckPortConflict(
	proto, bindAddr string,
	hostPort int,
	excludeRuleID string,
	checkSelfSSH bool,
	selfSSHPort int,
	selfRules []PortForwardRule,
	otherVMs []OtherVMPorts,
	reservedPorts map[int]string,
	probeHost bool,
	activeSelf bool,
) *PortConflict {
	p, err := qmp.NormalizeForwardProtocol(proto)
	if err != nil {
		return nil
	}
	b, err := qmp.NormalizeForwardBindAddr(bindAddr)
	if err != nil {
		return nil
	}
	if hostPort < 1 || hostPort > 65535 {
		return nil
	}
	if p == "tcp" && checkSelfSSH && selfSSHPort > 0 && selfSSHPort == hostPort {
		return &PortConflict{Code: "same_vm_ssh", Detail: "SSH", Port: hostPort}
	}
	for _, r := range selfRules {
		if !r.Enabled || (excludeRuleID != "" && r.ID == excludeRuleID) {
			continue
		}
		if strings.EqualFold(r.Protocol, p) && r.HostPort == hostPort {
			return &PortConflict{Code: "same_vm_rule", Detail: r.Name, Port: hostPort}
		}
	}
	for _, other := range otherVMs {
		if p == "tcp" && other.SSHPort > 0 && other.SSHPort == hostPort {
			return &PortConflict{Code: "other_vm_ssh", Detail: other.VMName, Port: hostPort}
		}
		for _, r := range other.Rules {
			if !r.Enabled {
				continue
			}
			if strings.EqualFold(r.Protocol, p) && r.HostPort == hostPort {
				return &PortConflict{Code: "other_vm_rule", Detail: other.VMName, Port: hostPort}
			}
		}
	}
	if p == "tcp" {
		if svc, ok := IsReservedLocalPort(hostPort, reservedPorts); ok {
			return &PortConflict{Code: "reserved_service", Detail: svc, Port: hostPort}
		}
	}
	if probeHost && !activeSelf && !ProbeHostPortAvailable(p, b, hostPort) {
		return &PortConflict{Code: "host_in_use", Port: hostPort}
	}
	return nil
}

// CheckNetworkPorts verifies before starting a VM that its configured SSH host
// port is not already bound on 127.0.0.1.
func (p *Prep) CheckNetworkPorts(cur reims.VMDetail) error {
	if !cur.Network || cur.SSHPort <= 0 {
		return nil
	}
	if !ProbeHostPortAvailable("tcp", "127.0.0.1", cur.SSHPort) {
		return fmt.Errorf("%s", i18n.M(p.cfg.Locale, "err.network_ssh_port_in_use", i18n.Vars{
			"name": cur.Name,
			"port": cur.SSHPort,
		}))
	}
	return nil
}

// ApplySavedPortForwards replays enabled custom port-forwarding rules onto a
// running VM via QMP `hostfwd_add`. Safe to call right after VM start, resume,
// or cold-reboot restart.
func ApplySavedPortForwards(ctx context.Context, vmDir string, sshPort int, log func(string)) []PortForwardApplyResult {
	if log == nil {
		log = func(string) {}
	}
	rules, err := ReadPortForwards(vmDir)
	if err != nil {
		log("Warning: could not read port-forwarding rules: " + err.Error())
		return nil
	}
	var enabled []PortForwardRule
	for _, r := range rules {
		if r.Enabled {
			enabled = append(enabled, r)
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	c, err := qmp.DialSocketWithRetry(ctx, vmDir, 4*time.Second)
	if err != nil {
		log("Warning: could not connect to QMP to apply port forwards: " + err.Error())
		results := make([]PortForwardApplyResult, 0, len(enabled))
		for _, r := range enabled {
			results = append(results, PortForwardApplyResult{RuleID: r.ID, Error: err.Error()})
		}
		return results
	}
	defer c.Close()

	activeList, _ := c.InfoUsernet()
	isActive := func(r PortForwardRule) bool {
		for _, a := range activeList {
			if strings.EqualFold(a.Protocol, r.Protocol) && a.HostPort == r.HostPort && a.GuestPort == r.GuestPort {
				return true
			}
		}
		return false
	}

	results := make([]PortForwardApplyResult, 0, len(enabled))
	for _, r := range enabled {
		if r.Protocol == "tcp" && sshPort > 0 && r.HostPort == sshPort {
			msg := fmt.Sprintf("skipped port forward %q (%d -> %d): conflicts with SSH port %d", r.Name, r.HostPort, r.GuestPort, sshPort)
			log("Warning: " + msg)
			results = append(results, PortForwardApplyResult{RuleID: r.ID, Error: msg})
			continue
		}
		if isActive(r) {
			results = append(results, PortForwardApplyResult{RuleID: r.ID, Applied: true})
			continue
		}
		if err := c.HostfwdAdd(qmp.DefaultNetdevID, r.Protocol, r.BindAddr, r.HostPort, r.GuestPort); err != nil {
			log(fmt.Sprintf("Warning: port forward %q (%s %s:%d -> %d) failed: %v", r.Name, r.Protocol, r.BindAddr, r.HostPort, r.GuestPort, err))
			results = append(results, PortForwardApplyResult{RuleID: r.ID, Error: err.Error()})
			continue
		}
		log(fmt.Sprintf("Port forward active: %s (%s %s:%d -> :%d)", r.Name, r.Protocol, r.BindAddr, r.HostPort, r.GuestPort))
		results = append(results, PortForwardApplyResult{RuleID: r.ID, Applied: true})
	}
	return results
}
