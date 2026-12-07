package qemu

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	vmConfigFile = "vm.json"
	vmStateFile  = "state.json"
	vmLogFile    = "qemu.log"
	defaultDisk  = "disk.qcow2"
	cloudInitFile = "cidata.iso"
	efiVarsFile   = "efivars.fd"
)

var reSafeVMName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// VMConfig is the persisted per-VM configuration stored at <vmDir>/vm.json.
type VMConfig struct {
	SchemaVersion int    `json:"schema_version"`
	Name          string `json:"name"`
	OSKind        string `json:"os_kind"`
	DriverID      string `json:"driver_id"`
	CPUs          int    `json:"cpus"`
	Memory        string `json:"memory"`
	DiskFile      string `json:"disk_file"`
	DiskSize      string `json:"disk_size"`
	DiskCache     string `json:"disk_cache,omitempty"` // "" | "default" | "writeback" | "none" | "unsafe"
	Firmware      string `json:"firmware"`             // "uefi" | "bios"
	Graphics      string `json:"graphics"`             // "venus" | "virgl" | "safe2d"
	HostMem       string `json:"hostmem,omitempty"`
	Resolution    string `json:"resolution,omitempty"` // "" (default 1280x800) | "WxH"
	Displays      int    `json:"displays,omitempty"`   // 0/1..4
	Borderless    bool   `json:"borderless,omitempty"` // fullscreen launch
	ISOPath       string `json:"iso_path,omitempty"`
	CloudInitISO  string `json:"cloud_init_iso,omitempty"`
	GuestToolsISO string `json:"guest_tools_iso,omitempty"`
	Network       bool   `json:"network"`
	NetworkMode   string `json:"network_mode,omitempty"` // "" | "off" | "nat" | "bridge"
	UplinkGUID    string `json:"uplink_guid,omitempty"`
	MACAddress    string `json:"mac_address,omitempty"`
	SSHPort       int    `json:"ssh_port,omitempty"`
	ADBPort       int    `json:"adb_port,omitempty"`
	Audio         bool   `json:"audio"`
	Clipboard     bool   `json:"clipboard"`
	ExtraArgs     string `json:"extra_args,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
}

// EffectiveNetworkMode resolves "off", "nat", or "bridge" from NetworkMode and legacy Network.
func (c VMConfig) EffectiveNetworkMode() string {
	switch strings.ToLower(strings.TrimSpace(c.NetworkMode)) {
	case "bridge":
		return "bridge"
	case "nat":
		return "nat"
	case "off":
		return "off"
	default:
		if c.Network {
			return "nat"
		}
		return "off"
	}
}

// GenerateRandomMAC returns a locally-administered unicast MAC address
// (52:54:00:xx:xx:xx) suitable for a QEMU VirtIO NIC.
func GenerateRandomMAC() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("52:54:00:%02x:%02x:%02x", b[0], b[1], b[2])
}

// NormalizeMAC validates a unicast 6-byte MAC address.
func NormalizeMAC(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 || hw[0]&1 != 0 {
		return "", fmt.Errorf("invalid unicast MAC address %q", raw)
	}
	return strings.ToLower(hw.String()), nil
}

// RuntimeState records the live QEMU subprocess metadata at <vmDir>/state.json.
type RuntimeState struct {
	PID               int    `json:"pid"`
	StartedAt         string `json:"started_at"`
	RuntimeCommit     string `json:"runtime_commit,omitempty"`
	QMPSocket         string `json:"qmp_socket,omitempty"`
	RebootQMPSocket   string `json:"reboot_qmp_socket,omitempty"`
	EffectiveGraphics string `json:"effective_graphics,omitempty"`
}

// ValidateName checks that a VM name is safe for directory creation and QMP naming.
func ValidateName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("VM name is required")
	}
	if strings.Contains(name, "..") || !reSafeVMName.MatchString(name) {
		return fmt.Errorf("invalid VM name %q: use letters, digits, '.', '_' or '-'", name)
	}
	return nil
}

// ParseSizeMiB parses memory/disk strings like "4G", "4096M", "512m", "40GiB" into MiB.
func ParseSizeMiB(raw string) (int64, error) {
	s := strings.TrimSpace(strings.ToUpper(raw))
	if s == "" {
		return 0, errors.New("size is empty")
	}
	s = strings.TrimSuffix(s, "IB")
	s = strings.TrimSuffix(s, "B")
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "T"):
		mult = 1024 * 1024
		s = strings.TrimSuffix(s, "T")
	case strings.HasSuffix(s, "G"):
		mult = 1024
		s = strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "M"):
		mult = 1
		s = strings.TrimSuffix(s, "M")
	default:
		// Plain number treated as MiB.
		mult = 1
	}
	val, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("invalid size %q (expected e.g. 4G or 4096M)", raw)
	}
	return val * mult, nil
}

// NormalizeResizeSpec normalizes either an absolute size ("25G") or a relative
// growth delta ("+5G") for qemu-img resize.
func NormalizeResizeSpec(raw string) (arg string, deltaMiB int64, isRelative bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, false, errors.New("size is empty")
	}
	if strings.HasPrefix(s, "-") {
		return "", 0, false, fmt.Errorf("shrinking disk %q is not supported", raw)
	}
	if strings.HasPrefix(s, "+") {
		inner := strings.TrimSpace(strings.TrimPrefix(s, "+"))
		mib, perr := ParseSizeMiB(inner)
		if perr != nil {
			return "", 0, false, perr
		}
		norm, _ := NormalizeQemuSize(inner)
		return "+" + norm, mib, true, nil
	}
	mib, perr := ParseSizeMiB(s)
	if perr != nil {
		return "", 0, false, perr
	}
	norm, _ := NormalizeQemuSize(s)
	return norm, mib, false, nil
}

// FormatMiB formats MiB into compact QEMU size notation ("25G" or "25600M").
func FormatMiB(mib int64) string {
	if mib > 0 && mib%1024 == 0 {
		return fmt.Sprintf("%dG", mib/1024)
	}
	return fmt.Sprintf("%dM", mib)
}

// NormalizeQemuSize normalizes strings like "4g", "40GB", "4096m" into QEMU-friendly "4G" / "4096M".
func NormalizeQemuSize(raw string) (string, error) {
	mib, err := ParseSizeMiB(raw)
	if err != nil {
		return "", err
	}
	return FormatMiB(mib), nil
}

// NormalizeDiskCache validates and normalizes a QEMU disk cache policy.
func NormalizeDiskCache(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default":
		return "default", nil
	case "writeback":
		return "writeback", nil
	case "none":
		return "none", nil
	case "unsafe":
		return "unsafe", nil
	default:
		return "", fmt.Errorf("invalid disk_cache %q (expected default, writeback, none, or unsafe)", raw)
	}
}

// ParseResolution validates an optional display resolution ("WxH" or empty for default).
func ParseResolution(raw string) (w, h int, norm string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "auto") || strings.EqualFold(s, "default") {
		return 0, 0, "", nil
	}
	s = strings.ReplaceAll(strings.ToLower(s), "×", "x")
	parts := strings.Split(s, "x")
	if len(parts) != 2 {
		return 0, 0, "", fmt.Errorf("invalid resolution %q (expected WxH, e.g. 1920x1080)", raw)
	}
	w, err = strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || w < 360 || w > 5120 {
		return 0, 0, "", fmt.Errorf("resolution width must be between 360 and 5120 (got %q)", raw)
	}
	h, err = strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || h < 360 || h > 4320 {
		return 0, 0, "", fmt.Errorf("resolution height must be between 360 and 4320 (got %q)", raw)
	}
	return w, h, fmt.Sprintf("%dx%d", w, h), nil
}

func ReadVMConfig(vmDir string) (VMConfig, error) {
	var cfg VMConfig
	raw, err := os.ReadFile(filepath.Join(vmDir, vmConfigFile))
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", vmConfigFile, err)
	}
	if cfg.DiskFile == "" {
		cfg.DiskFile = defaultDisk
	}
	if cfg.Firmware == "" {
		cfg.Firmware = "uefi"
	}
	if cfg.Graphics == "" {
		if strings.EqualFold(cfg.OSKind, "android") || strings.HasSuffix(cfg.DriverID, "qemu-android") {
			cfg.Graphics = "virgl"
		} else {
			cfg.Graphics = "venus"
		}
	}
	if cfg.HostMem == "" {
		cfg.HostMem = "4G"
	}
	return cfg, nil
}

func WriteVMConfig(vmDir string, cfg VMConfig) error {
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		return err
	}
	if cfg.SchemaVersion == 0 {
		cfg.SchemaVersion = 1
	}
	if cfg.DiskFile == "" {
		cfg.DiskFile = defaultDisk
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(vmDir, vmConfigFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func ReadRuntimeState(vmDir string) (RuntimeState, error) {
	var st RuntimeState
	raw, err := os.ReadFile(filepath.Join(vmDir, vmStateFile))
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, err
	}
	return st, nil
}

func WriteRuntimeState(vmDir string, st RuntimeState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(vmDir, vmStateFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func ClearRuntimeState(vmDir string) {
	_ = os.Remove(filepath.Join(vmDir, vmStateFile))
}

func QemuLogPath(vmDir string) string {
	return filepath.Join(vmDir, vmLogFile)
}

// QMPSocketPath returns an AF_UNIX socket path that fits within Windows'
// 108-byte sockaddr_un.sun_path limit and avoids non-ASCII paths.
func QMPSocketPath(vmDir, tmpDir, vmName string) string {
	cand := filepath.Join(vmDir, "qmp.sock")
	if len(cand) <= 95 && isASCII(cand) {
		return cand
	}
	sum := sha256.Sum256([]byte(vmDir + "|" + vmName))
	short := hex.EncodeToString(sum[:8])
	base := tmpDir
	if base == "" {
		base = vmDir
	}
	return filepath.Join(base, "qmp-qemu-"+short+".sock")
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func (c VMConfig) DiskPath(vmDir string) string {
	if filepath.IsAbs(c.DiskFile) {
		return c.DiskFile
	}
	name := c.DiskFile
	if name == "" {
		name = defaultDisk
	}
	return filepath.Join(vmDir, name)
}

func (c VMConfig) CloudInitPath(vmDir string) string {
	if strings.TrimSpace(c.CloudInitISO) == "" {
		return ""
	}
	if filepath.IsAbs(c.CloudInitISO) {
		return c.CloudInitISO
	}
	return filepath.Join(vmDir, c.CloudInitISO)
}
