package qemu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/osicons"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

// Driver implements driver.Driver and driver.ActionDriver for a QEMU OSProfile.
type Driver struct {
	profile     OSProfile
	getConfig   func() config.Config
	inspectHost func(dataRoot string) host.Report
}

// NewDriver constructs a QEMU guest driver parameterized by profile.
func NewDriver(profile OSProfile, getConfig func() config.Config) *Driver {
	return &Driver{
		profile:     profile,
		getConfig:   getConfig,
		inspectHost: host.Inspect,
	}
}

// NewLinuxDriver constructs the built-in Linux VirtIO-GPU driver.
func NewLinuxDriver(getConfig func() config.Config) *Driver {
	return NewDriver(LinuxProfile(), getConfig)
}

// NewAndroidDriver constructs the built-in Android (x86-64) VirtIO-GPU driver.
func NewAndroidDriver(getConfig func() config.Config) *Driver {
	return NewDriver(AndroidProfile(), getConfig)
}

func (d *Driver) ID() string                        { return d.profile.DriverID }
func (d *Driver) DisplayName() plugin.LocalizedText { return d.profile.DisplayName }
func (d *Driver) RuntimeKind() string               { return d.profile.RuntimeKind }
func (d *Driver) RuntimeAPIRange() string           { return d.profile.RuntimeAPIRange }
func (d *Driver) Capabilities() []string            { return append([]string(nil), d.profile.Capabilities...) }

func (d *Driver) CreateSchema() *plugin.SettingsSchema {
	if d.profile.CreateSchemaFn != nil {
		return d.profile.CreateSchemaFn()
	}
	return nil
}

func (d *Driver) SettingsSchema() *plugin.SettingsSchema {
	if d.profile.SettingsSchemaFn != nil {
		return d.profile.SettingsSchemaFn()
	}
	return nil
}

func (d *Driver) config() config.Config {
	if d.getConfig != nil {
		return d.getConfig()
	}
	return *config.Default()
}

func (d *Driver) resolveRuntime() (config.Config, rt.Installed, error) {
	cfg := d.config()
	inst, err := rt.ResolveForKind(&cfg, d.profile.RuntimeKind)
	if err != nil {
		return cfg, rt.Installed{}, err
	}
	if err := rt.CheckCompatibility(d.profile.RuntimeKind, d.profile.RuntimeAPIRange, *inst); err != nil {
		return cfg, rt.Installed{}, err
	}
	return cfg, *inst, nil
}

func (d *Driver) vmsRoot() string {
	cfg := d.config()
	return cfg.QemuVMsDir()
}

func (d *Driver) vmDir(name string) string {
	root := d.vmsRoot()
	if ext, ok := LookupExternalVMDir(root, name); ok {
		return ext
	}
	return filepath.Join(root, name)
}

func qemuImageSuffix() string {
	if runtime.GOOS == "windows" {
		return "qemu-system-x86_64.exe"
	}
	return ""
}

func (d *Driver) liveState(vmDir string) (state string, pid *int, rtState RuntimeState) {
	st, err := ReadRuntimeState(vmDir)
	if err != nil || st.PID <= 0 {
		return "stopped", nil, RuntimeState{}
	}
	if isProcessAlive(st.PID, qemuImageSuffix()) {
		p := st.PID
		return "running", &p, st
	}
	ClearRuntimeState(vmDir)
	return "stopped", nil, RuntimeState{}
}

func (d *Driver) buildVMInfo(vmDir string, vmCfg VMConfig, probeDisk bool) driver.VMInfo {
	state, pid, rtState := d.liveState(vmDir)
	if state == "running" && pid != nil && reims.IsPausedForPID(vmDir, *pid) {
		state = "paused"
	} else if state == "stopped" {
		_ = reims.ClearPausedState(vmDir)
	}
	diskPath := vmCfg.DiskPath(vmDir)
	diskSummary := vmCfg.DiskSize
	if probeDisk {
		if info := d.describeDisk(diskPath, vmCfg.DiskSize); info != "" {
			diskSummary = info
		}
	}
	effectiveGfx := vmCfg.Graphics
	if rtState.EffectiveGraphics != "" {
		effectiveGfx = rtState.EffectiveGraphics
	}
	qmpSock := rtState.QMPSocket
	if qmpSock == "" {
		cfg := d.config()
		qmpSock = QMPSocketPath(vmDir, cfg.TempDir(), vmCfg.Name)
	}
	data := map[string]any{
		"os_kind":            vmCfg.OSKind,
		"firmware":           vmCfg.Firmware,
		"graphics":           vmCfg.Graphics,
		"effective_graphics": effectiveGfx,
		"hostmem":            vmCfg.HostMem,
		"resolution":         vmCfg.Resolution,
		"displays":           max(vmCfg.Displays, 1),
		"borderless":         vmCfg.Borderless,
		"disk_cache":         vmCfg.DiskCache,
		"iso_path":           vmCfg.ISOPath,
		"cloud_init_iso":     vmCfg.CloudInitISO,
		"guest_tools_iso":    vmCfg.GuestToolsISO,
		"network":            vmCfg.EffectiveNetworkMode() != "off",
		"network_mode":       vmCfg.EffectiveNetworkMode(),
		"uplink_guid":        vmCfg.UplinkGUID,
		"mac_address":        vmCfg.MACAddress,
		"ssh_port":           vmCfg.SSHPort,
		"adb_port":           vmCfg.ADBPort,
		"audio":              vmCfg.Audio,
		"clipboard":          vmCfg.Clipboard,
		"extra_args":         vmCfg.ExtraArgs,
		"disk_path":          diskPath,
		"disk_size":          vmCfg.DiskSize,
		"qmp_socket":         qmpSock,
		"reboot_qmp_socket":  rtState.RebootQMPSocket,
		"runtime_commit":     rtState.RuntimeCommit,
		"created_at":         vmCfg.CreatedAt,
	}
	caps := d.Capabilities()
	if strings.EqualFold(effectiveGfx, "safe2d") || reims.HasSuspendState(vmDir) {
		caps = append(caps, driver.CapSuspend)
	}
	return driver.VMInfo{
		Name:         vmCfg.Name,
		DriverID:     d.ID(),
		DriverName:   d.profile.DisplayName.EnUS,
		State:        state,
		PID:          pid,
		CPUs:         vmCfg.CPUs,
		Memory:       vmCfg.Memory,
		DiskSummary:  diskSummary,
		Directory:    vmDir,
		Capabilities: caps,
		DriverData:   data,
	}
}

func (d *Driver) List(_ context.Context) ([]driver.VMInfo, error) {
	root := d.vmsRoot()
	var dirs []struct {
		name string
		dir  string
	}
	seenDirs := map[string]bool{}
	seenNames := map[string]bool{}
	addCandidate := func(name, dir string) {
		keyDir := strings.ToLower(filepath.Clean(dir))
		if seenDirs[keyDir] {
			return
		}
		seenDirs[keyDir] = true
		dirs = append(dirs, struct {
			name string
			dir  string
		}{name: name, dir: dir})
	}
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				addCandidate(e.Name(), filepath.Join(root, e.Name()))
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for regName, regDir := range ReadExternalRegistry(root) {
		addCandidate(regName, regDir)
	}
	var out []driver.VMInfo
	for _, cand := range dirs {
		vmCfg, err := ReadVMConfig(cand.dir)
		if err != nil {
			continue
		}
		owner := vmCfg.DriverID
		if owner == "" {
			owner = driver.ReadOwnerDriver(cand.dir)
		}
		if owner != d.ID() {
			continue
		}
		if vmCfg.Name == "" {
			vmCfg.Name = cand.name
		}
		keyName := strings.ToLower(strings.TrimSpace(vmCfg.Name))
		if seenNames[keyName] {
			continue
		}
		seenNames[keyName] = true
		out = append(out, d.buildVMInfo(cand.dir, vmCfg, false))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (d *Driver) Show(_ context.Context, name string) (driver.VMInfo, error) {
	if err := ValidateName(name); err != nil {
		return driver.VMInfo{}, err
	}
	dir := d.vmDir(name)
	vmCfg, err := ReadVMConfig(dir)
	if err != nil {
		return driver.VMInfo{}, fmt.Errorf("VM %q not found: %w", name, err)
	}
	if vmCfg.DriverID != "" && vmCfg.DriverID != d.ID() {
		return driver.VMInfo{}, fmt.Errorf("VM %q belongs to driver %q, not %q", name, vmCfg.DriverID, d.ID())
	}
	if vmCfg.Name == "" {
		vmCfg.Name = name
	}
	return d.buildVMInfo(dir, vmCfg, true), nil
}

func (d *Driver) ValidateCreate(_ context.Context, req driver.CreateRequest) []driver.ValidationIssue {
	var issues []driver.ValidationIssue
	name := strings.TrimSpace(req.Name)
	if err := ValidateName(name); err != nil {
		issues = append(issues, driver.ValidationIssue{Field: "name", Message: err.Error()})
	} else {
		dir := strings.TrimSpace(req.Dir)
		if dir == "" {
			dir = d.vmDir(name)
		}
		if _, err := os.Stat(filepath.Join(dir, vmConfigFile)); err == nil {
			issues = append(issues, driver.ValidationIssue{Field: "name", Message: fmt.Sprintf("VM %q already exists", name)})
		}
	}

	opts := req.Options
	cpus := optInt(opts, "cpus", d.profile.DefaultCPUs)
	if cpus < 1 || cpus > 64 {
		issues = append(issues, driver.ValidationIssue{Field: "cpus", Message: "CPUs must be between 1 and 64"})
	}
	memRaw := optString(opts, "memory", d.profile.DefaultMemory)
	if mib, err := ParseSizeMiB(memRaw); err != nil || mib < 512 {
		issues = append(issues, driver.ValidationIssue{Field: "memory", Message: "Memory must be at least 512M (e.g. 4G)"})
	}
	diskRaw := optString(opts, "disk_size", d.profile.DefaultDiskSize)
	if mib, err := ParseSizeMiB(diskRaw); err != nil || mib < 4096 {
		issues = append(issues, driver.ValidationIssue{Field: "disk_size", Message: "Disk size must be at least 4G (e.g. 40G)"})
	}
	fw := strings.ToLower(optString(opts, "firmware", d.profile.DefaultFirmware))
	if fw != "uefi" && fw != "bios" {
		issues = append(issues, driver.ValidationIssue{Field: "firmware", Message: "Firmware must be uefi or bios"})
	}
	gfx := strings.ToLower(optString(opts, "graphics", d.profile.DefaultGraphics))
	if gfx != "venus" && gfx != "virgl" && gfx != "safe2d" {
		issues = append(issues, driver.ValidationIssue{Field: "graphics", Message: "Graphics must be venus, virgl, or safe2d"})
	}
	if dc := strings.TrimSpace(optString(opts, "disk_cache", "")); dc != "" {
		if _, err := NormalizeDiskCache(dc); err != nil {
			issues = append(issues, driver.ValidationIssue{Field: "disk_cache", Message: err.Error()})
		}
	}
	if res := strings.TrimSpace(optString(opts, "resolution", "")); res != "" {
		if _, _, _, err := ParseResolution(res); err != nil {
			issues = append(issues, driver.ValidationIssue{Field: "resolution", Message: err.Error()})
		}
	}
	if _, ok := opts["displays"]; ok {
		disp := optInt(opts, "displays", 1)
		if disp < 1 || disp > 4 {
			issues = append(issues, driver.ValidationIssue{Field: "displays", Message: "Displays must be between 1 and 4"})
		}
	}
	if iso := strings.TrimSpace(optString(opts, "iso_path", "")); iso != "" {
		if st, err := os.Stat(iso); err != nil || st.IsDir() {
			issues = append(issues, driver.ValidationIssue{Field: "iso_path", Message: fmt.Sprintf("ISO file not found: %s", iso)})
		}
	}
	if img := strings.TrimSpace(optString(opts, "cloud_image", "")); img != "" {
		if st, err := os.Stat(img); err != nil || st.IsDir() {
			issues = append(issues, driver.ValidationIssue{Field: "cloud_image", Message: fmt.Sprintf("Cloud image file not found: %s", img)})
		}
	}
	if dp := strings.TrimSpace(optString(opts, "disk_path", "")); dp != "" {
		if st, err := os.Stat(dp); err != nil || st.IsDir() {
			issues = append(issues, driver.ValidationIssue{Field: "disk_path", Message: fmt.Sprintf("Disk image file not found: %s", dp)})
		}
	}
	if dm := strings.ToLower(strings.TrimSpace(optString(opts, "disk_mode", ""))); dm != "" && dm != "copy" && dm != "in-place" {
		issues = append(issues, driver.ValidationIssue{Field: "disk_mode", Message: "Disk mode must be copy or in-place"})
	}
	sshPortDef := 0
	if d.profile.SupportsSSH {
		sshPortDef = 2222
	}
	sshPort := optInt(opts, "ssh_port", sshPortDef)
	if sshPort < 0 || sshPort > 65535 || (sshPort > 0 && sshPort < 1024) {
		issues = append(issues, driver.ValidationIssue{Field: "ssh_port", Message: "SSH port must be 0 (off) or 1024-65535"})
	}
	if _, ok := opts["adb_port"]; ok {
		adbPort := optInt(opts, "adb_port", -1)
		if adbPort < 0 || adbPort > 65535 || (adbPort > 0 && adbPort < 1024) {
			issues = append(issues, driver.ValidationIssue{Field: "adb_port", Message: "ADB port must be 0 (off) or 1024-65535"})
		}
	}
	return issues
}

func (d *Driver) Create(ctx context.Context, req driver.CreateRequest, stdout, stderr io.Writer) error {
	if issues := d.ValidateCreate(ctx, req); len(issues) > 0 {
		return errors.New(issues[0].Message)
	}
	cfg, inst, err := d.resolveRuntime()
	if err != nil {
		return fmt.Errorf("resolve %s runtime: %w", d.profile.RuntimeKind, err)
	}

	name := strings.TrimSpace(req.Name)
	vmDir := strings.TrimSpace(req.Dir)
	if vmDir == "" {
		vmDir = d.vmDir(name)
	}
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		return err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(vmDir)
		}
	}()

	opts := req.Options
	cpus := optInt(opts, "cpus", d.profile.DefaultCPUs)
	memNorm, err := NormalizeQemuSize(optString(opts, "memory", d.profile.DefaultMemory))
	if err != nil {
		return err
	}
	diskNorm, err := NormalizeQemuSize(optString(opts, "disk_size", d.profile.DefaultDiskSize))
	if err != nil {
		return err
	}
	fw := strings.ToLower(optString(opts, "firmware", d.profile.DefaultFirmware))
	gfx := strings.ToLower(optString(opts, "graphics", d.profile.DefaultGraphics))
	hostmem := strings.ToUpper(optString(opts, "hostmem", d.profile.DefaultHostMem))
	if hostmem == "" {
		hostmem = d.profile.DefaultHostMem
	}
	diskCache, err := NormalizeDiskCache(optString(opts, "disk_cache", "default"))
	if err != nil {
		return err
	}
	_, _, resolution, err := ParseResolution(optString(opts, "resolution", ""))
	if err != nil {
		return err
	}
	displays := optInt(opts, "displays", 1)
	if displays < 1 {
		displays = 1
	}
	if displays > 4 {
		displays = 4
	}
	borderless := optBool(opts, "borderless", false)
	isoPath := strings.TrimSpace(optString(opts, "iso_path", ""))
	cloudImage := strings.TrimSpace(optString(opts, "cloud_image", ""))
	existingDisk := strings.TrimSpace(optString(opts, "disk_path", ""))
	diskMode := strings.ToLower(strings.TrimSpace(optString(opts, "disk_mode", "copy")))
	sshPortDef := 0
	if d.profile.SupportsSSH {
		sshPortDef = 2222
	}
	sshPort := optInt(opts, "ssh_port", sshPortDef)
	network := optBool(opts, "network", d.profile.DefaultNetwork)
	netMode := strings.ToLower(strings.TrimSpace(optString(opts, "network_mode", "")))
	if netMode == "" {
		if network {
			netMode = "nat"
		} else {
			netMode = "off"
		}
	}
	network = netMode != "off"
	adbPort := 0
	if _, hasADB := opts["adb_port"]; hasADB {
		adbPort = optInt(opts, "adb_port", 0)
	} else if d.profile.SupportsADB && netMode == "nat" {
		adbPort = d.nextAvailableADBPort("")
	}
	uplinkGUID := strings.TrimSpace(optString(opts, "uplink_guid", ""))
	macAddr, _ := NormalizeMAC(optString(opts, "mac_address", ""))
	if macAddr == "" {
		macAddr = GenerateRandomMAC()
	}
	audio := optBool(opts, "audio", d.profile.DefaultAudio)
	clipboard := optBool(opts, "clipboard", d.profile.DefaultClipboard)
	extraArgs := strings.TrimSpace(optString(opts, "extra_args", ""))

	diskFile := defaultDisk
	diskPath := filepath.Join(vmDir, defaultDisk)
	switch {
	case existingDisk != "" && diskMode == "in-place":
		diskFile = existingDisk
		diskPath = existingDisk
		if curBytes, ok := d.probeVirtualSize(ctx, &cfg, inst, diskPath); ok && curBytes > 0 {
			diskNorm = FormatMiB(curBytes / (1024 * 1024))
		}
		writeLine(stdout, fmt.Sprintf("Attaching existing disk in-place: %s", diskPath))
	case existingDisk != "":
		writeLine(stdout, fmt.Sprintf("Copying existing disk %s -> %s ...", existingDisk, diskPath))
		if err := d.runQemuImg(ctx, &cfg, inst, stdout, stderr, "convert", "-O", "qcow2", existingDisk, diskPath); err != nil {
			return fmt.Errorf("copy existing disk: %w", err)
		}
		if curBytes, ok := d.probeVirtualSize(ctx, &cfg, inst, diskPath); ok && curBytes > 0 {
			diskNorm = FormatMiB(curBytes / (1024 * 1024))
		}
	case cloudImage != "":
		writeLine(stdout, fmt.Sprintf("Importing cloud image %s -> %s ...", cloudImage, diskPath))
		if err := d.runQemuImg(ctx, &cfg, inst, stdout, stderr, "convert", "-O", "qcow2", cloudImage, diskPath); err != nil {
			return fmt.Errorf("convert cloud image: %w", err)
		}
		if curBytes, ok := d.probeVirtualSize(ctx, &cfg, inst, diskPath); ok {
			wantMiB, _ := ParseSizeMiB(diskNorm)
			if wantMiB*1024*1024 > curBytes {
				writeLine(stdout, fmt.Sprintf("Resizing cloud disk to %s ...", diskNorm))
				if err := d.runQemuImg(ctx, &cfg, inst, stdout, stderr, "resize", diskPath, diskNorm); err != nil {
					return fmt.Errorf("resize cloud image: %w", err)
				}
			}
		}
	default:
		writeLine(stdout, fmt.Sprintf("Creating qcow2 disk (%s) at %s ...", diskNorm, diskPath))
		if err := d.runQemuImg(ctx, &cfg, inst, stdout, stderr, "create", "-f", "qcow2", diskPath, diskNorm); err != nil {
			return fmt.Errorf("create qcow2 disk: %w", err)
		}
	}

	ciUser := strings.TrimSpace(optString(opts, "cloud_init_user", ""))
	ciPass := optString(opts, "cloud_init_password", "")
	ciKey := strings.TrimSpace(optString(opts, "cloud_init_ssh_key", ""))
	ciFile := ""
	if d.profile.SupportsCloudInit && (cloudImage != "" || ciUser != "" || ciPass != "" || ciKey != "") {
		if ciUser == "" {
			ciUser = "linux"
		}
		ciPath := filepath.Join(vmDir, cloudInitFile)
		if err := WriteNoCloudISO(ciPath, CloudInitOpts{
			Hostname:  name,
			Username:  ciUser,
			Password:  ciPass,
			SSHPubKey: ciKey,
		}); err != nil {
			return fmt.Errorf("generate cloud-init ISO: %w", err)
		}
		ciFile = cloudInitFile
		writeLine(stdout, "Generated cloud-init NoCloud seed: "+ciPath)
	}

	if err := driver.WriteOwnerDriver(vmDir, d.ID()); err != nil {
		return err
	}
	vmCfg := VMConfig{
		SchemaVersion: 1,
		Name:          name,
		OSKind:        d.profile.OSKind,
		DriverID:      d.ID(),
		CPUs:          cpus,
		Memory:        memNorm,
		DiskFile:      diskFile,
		DiskSize:      diskNorm,
		DiskCache:     diskCache,
		Firmware:      fw,
		Graphics:      gfx,
		HostMem:       hostmem,
		Resolution:    resolution,
		Displays:      displays,
		Borderless:    borderless,
		ISOPath:       isoPath,
		CloudInitISO:  ciFile,
		Network:       network,
		NetworkMode:   netMode,
		UplinkGUID:    uplinkGUID,
		MACAddress:    macAddr,
		SSHPort:       sshPort,
		ADBPort:       adbPort,
		Audio:         audio,
		Clipboard:     clipboard,
		ExtraArgs:     extraArgs,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	if err := WriteVMConfig(vmDir, vmCfg); err != nil {
		return err
	}
	if err := EnsureExternalRegistered(d.vmsRoot(), name, vmDir); err != nil {
		return err
	}
	cleanupOnErr = false
	writeLine(stdout, fmt.Sprintf("Created %s VM %q in %s", d.profile.OSKind, name, vmDir))
	return nil
}

func (d *Driver) ValidateSet(_ context.Context, req driver.SetRequest) []driver.ValidationIssue {
	var issues []driver.ValidationIssue
	if err := ValidateName(req.Name); err != nil {
		return []driver.ValidationIssue{{Field: "name", Message: err.Error()}}
	}
	if _, err := ReadVMConfig(d.vmDir(req.Name)); err != nil {
		return []driver.ValidationIssue{{Field: "name", Message: fmt.Sprintf("VM %q not found", req.Name)}}
	}
	ch := req.Changes
	if _, ok := ch["cpus"]; ok {
		cpus := optInt(ch, "cpus", 0)
		if cpus < 1 || cpus > 64 {
			issues = append(issues, driver.ValidationIssue{Field: "cpus", Message: "CPUs must be between 1 and 64"})
		}
	}
	if v, ok := ch["memory"]; ok {
		if mib, err := ParseSizeMiB(fmt.Sprint(v)); err != nil || mib < 512 {
			issues = append(issues, driver.ValidationIssue{Field: "memory", Message: "Memory must be at least 512M"})
		}
	}
	if v, ok := ch["firmware"]; ok {
		fw := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
		if fw != "uefi" && fw != "bios" {
			issues = append(issues, driver.ValidationIssue{Field: "firmware", Message: "Firmware must be uefi or bios"})
		}
	}
	if v, ok := ch["graphics"]; ok {
		gfx := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
		if gfx != "venus" && gfx != "virgl" && gfx != "safe2d" {
			issues = append(issues, driver.ValidationIssue{Field: "graphics", Message: "Graphics must be venus, virgl, or safe2d"})
		}
	}
	if v, ok := ch["disk_cache"]; ok {
		if _, err := NormalizeDiskCache(fmt.Sprint(v)); err != nil {
			issues = append(issues, driver.ValidationIssue{Field: "disk_cache", Message: err.Error()})
		}
	}
	if v, ok := ch["resolution"]; ok {
		if _, _, _, err := ParseResolution(fmt.Sprint(v)); err != nil {
			issues = append(issues, driver.ValidationIssue{Field: "resolution", Message: err.Error()})
		}
	}
	if _, ok := ch["displays"]; ok {
		disp := optInt(ch, "displays", 0)
		if disp < 1 || disp > 4 {
			issues = append(issues, driver.ValidationIssue{Field: "displays", Message: "Displays must be between 1 and 4"})
		}
	}
	if v, ok := ch["iso_path"]; ok {
		iso := strings.TrimSpace(fmt.Sprint(v))
		if iso != "" {
			if st, err := os.Stat(iso); err != nil || st.IsDir() {
				issues = append(issues, driver.ValidationIssue{Field: "iso_path", Message: fmt.Sprintf("ISO file not found: %s", iso)})
			}
		}
	}
	if _, ok := ch["ssh_port"]; ok {
		p := optInt(ch, "ssh_port", -1)
		if p < 0 || p > 65535 || (p > 0 && p < 1024) {
			issues = append(issues, driver.ValidationIssue{Field: "ssh_port", Message: "SSH port must be 0 (off) or 1024-65535"})
		}
	}
	if _, ok := ch["adb_port"]; ok {
		p := optInt(ch, "adb_port", -1)
		if p < 0 || p > 65535 || (p > 0 && p < 1024) {
			issues = append(issues, driver.ValidationIssue{Field: "adb_port", Message: "ADB port must be 0 (off) or 1024-65535"})
		}
	}
	return issues
}

func (d *Driver) Set(ctx context.Context, req driver.SetRequest, stdout, _ io.Writer) error {
	if issues := d.ValidateSet(ctx, req); len(issues) > 0 {
		return errors.New(issues[0].Message)
	}
	dir := d.vmDir(req.Name)
	vmCfg, err := ReadVMConfig(dir)
	if err != nil {
		return err
	}
	ch := req.Changes
	if _, ok := ch["cpus"]; ok {
		vmCfg.CPUs = optInt(ch, "cpus", vmCfg.CPUs)
	}
	if v, ok := ch["memory"]; ok {
		norm, err := NormalizeQemuSize(fmt.Sprint(v))
		if err != nil {
			return err
		}
		vmCfg.Memory = norm
	}
	if v, ok := ch["firmware"]; ok {
		vmCfg.Firmware = strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
	}
	if v, ok := ch["graphics"]; ok {
		vmCfg.Graphics = strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
	}
	if v, ok := ch["hostmem"]; ok {
		if norm, err := NormalizeQemuSize(fmt.Sprint(v)); err == nil {
			vmCfg.HostMem = norm
		}
	}
	if v, ok := ch["disk_cache"]; ok {
		if norm, err := NormalizeDiskCache(fmt.Sprint(v)); err == nil {
			vmCfg.DiskCache = norm
		}
	}
	if v, ok := ch["resolution"]; ok {
		if _, _, norm, err := ParseResolution(fmt.Sprint(v)); err == nil {
			vmCfg.Resolution = norm
		}
	}
	if _, ok := ch["displays"]; ok {
		disp := optInt(ch, "displays", vmCfg.Displays)
		if disp >= 1 && disp <= 4 {
			vmCfg.Displays = disp
		}
	}
	if _, ok := ch["borderless"]; ok {
		vmCfg.Borderless = optBool(ch, "borderless", vmCfg.Borderless)
	}
	isoChanged := false
	if v, ok := ch["iso_path"]; ok {
		nextISO := strings.TrimSpace(fmt.Sprint(v))
		if nextISO != vmCfg.ISOPath {
			isoChanged = true
		}
		vmCfg.ISOPath = nextISO
	}
	if _, ok := ch["network"]; ok {
		vmCfg.Network = optBool(ch, "network", vmCfg.Network)
		if _, hasMode := ch["network_mode"]; !hasMode {
			if vmCfg.Network {
				if vmCfg.EffectiveNetworkMode() == "off" {
					vmCfg.NetworkMode = "nat"
				}
			} else {
				vmCfg.NetworkMode = "off"
			}
		}
	}
	if v, ok := ch["network_mode"]; ok {
		mode := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
		if mode == "off" || mode == "nat" || mode == "bridge" {
			vmCfg.NetworkMode = mode
			vmCfg.Network = (mode != "off")
		}
	}
	if v, ok := ch["uplink_guid"]; ok {
		vmCfg.UplinkGUID = strings.TrimSpace(fmt.Sprint(v))
	}
	if v, ok := ch["mac_address"]; ok {
		if norm, err := NormalizeMAC(fmt.Sprint(v)); err == nil && norm != "" {
			vmCfg.MACAddress = norm
		}
	}
	if vmCfg.MACAddress == "" && vmCfg.EffectiveNetworkMode() != "off" {
		vmCfg.MACAddress = GenerateRandomMAC()
	}
	if _, ok := ch["ssh_port"]; ok {
		vmCfg.SSHPort = optInt(ch, "ssh_port", vmCfg.SSHPort)
	}
	if _, ok := ch["adb_port"]; ok {
		vmCfg.ADBPort = optInt(ch, "adb_port", vmCfg.ADBPort)
	}
	if _, ok := ch["audio"]; ok {
		vmCfg.Audio = optBool(ch, "audio", vmCfg.Audio)
	}
	if _, ok := ch["clipboard"]; ok {
		vmCfg.Clipboard = optBool(ch, "clipboard", vmCfg.Clipboard)
	}
	if v, ok := ch["extra_args"]; ok {
		vmCfg.ExtraArgs = strings.TrimSpace(fmt.Sprint(v))
	}
	if err := WriteVMConfig(dir, vmCfg); err != nil {
		return err
	}
	if isoChanged {
		if st, _, rtState := d.liveState(dir); st == "running" && rtState.QMPSocket != "" {
			if vmCfg.ISOPath == "" {
				_ = tryHotEjectISO(ctx, rtState.QMPSocket)
			} else {
				_ = tryHotSwapISO(ctx, rtState.QMPSocket, vmCfg.ISOPath)
			}
		}
	}
	writeLine(stdout, fmt.Sprintf("Updated settings for VM %q", req.Name))
	return nil
}

func (d *Driver) Start(ctx context.Context, name string, stdout, stderr io.Writer) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := d.vmDir(name)
	vmCfg, err := ReadVMConfig(dir)
	if err != nil {
		return fmt.Errorf("read VM config: %w", err)
	}
	if state, pid, _ := d.liveState(dir); state == "running" && pid != nil {
		return fmt.Errorf("VM %q is already running (PID %d)", name, *pid)
	}
	cfg, inst, err := d.resolveRuntime()
	if err != nil {
		return fmt.Errorf("resolve %s runtime: %w", d.profile.RuntimeKind, err)
	}
	rep := host.Report{}
	if d.inspectHost != nil {
		rep = d.inspectHost(cfg.DataRoot)
	}
	spec, err := BuildLaunchSpec(&cfg, d.profile, inst, dir, vmCfg, rep)
	if err != nil {
		return err
	}
	for _, w := range spec.Warnings {
		writeLine(stderr, "warning: "+w)
	}

	_ = os.MkdirAll(filepath.Dir(spec.QMPSocket), 0o755)
	_ = os.Remove(spec.QMPSocket)
	if spec.RebootQMPSocket != "" {
		_ = os.MkdirAll(filepath.Dir(spec.RebootQMPSocket), 0o755)
		_ = os.Remove(spec.RebootQMPSocket)
	}

	if icoPath, ok, err := osicons.Materialize(cfg.XDGCacheDir(), d.profile.OSKind); err == nil && ok {
		if spec.Env == nil {
			spec.Env = map[string]string{}
		}
		spec.Env["LEMON_VM_ICON"] = icoPath
	}

	env := rt.BuildQemuChildEnv(&cfg, inst, spec.Env)
	logPath := QemuLogPath(dir)
	proc, err := startDetachedQemu(inst.QemuPath(), spec.Args, env, filepath.Dir(inst.QemuPath()), logPath)
	if err != nil {
		return fmt.Errorf("launch QEMU: %w", err)
	}
	// Verify QEMU finishes device/machine init (QMP answers) instead of
	// exiting early on bad args, WHPX init, or DLL errors.
	if err := waitForQemuReady(ctx, proc.Pid, spec.QMPSocket, logPath, 3*time.Second); err != nil {
		return err
	}

	st := RuntimeState{
		PID:               proc.Pid,
		StartedAt:         time.Now().UTC().Format(time.RFC3339),
		RuntimeCommit:     inst.Commit,
		QMPSocket:         spec.QMPSocket,
		RebootQMPSocket:   spec.RebootQMPSocket,
		EffectiveGraphics: spec.EffectiveGraphics,
	}
	_ = reims.ClearPausedState(dir)
	if err := WriteRuntimeState(dir, st); err != nil {
		return err
	}
	writeLine(stdout, fmt.Sprintf("Started %s VM %q (PID %d, graphics=%s, firmware=%s)",
		d.profile.OSKind, name, proc.Pid, spec.EffectiveGraphics, vmCfg.Firmware))
	return nil
}

func (d *Driver) Stop(ctx context.Context, name string, force bool, stdout, _ io.Writer) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := d.vmDir(name)
	state, pid, rtState := d.liveState(dir)
	if state != "running" || pid == nil {
		_ = reims.ClearPausedState(dir)
		ClearRuntimeState(dir)
		return nil
	}
	sock := rtState.QMPSocket
	if !force && sock != "" {
		wasPaused := reims.IsPausedForPID(dir, *pid)
		writeLine(stdout, fmt.Sprintf("Sending ACPI shutdown to %q via QMP...", name))
		qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		conn, err := qmp.Dial(qctx, "unix", sock)
		cancel()
		if err == nil {
			if wasPaused {
				_ = conn.Execute("cont", nil)
				_ = reims.ClearPausedState(dir)
			}
			_ = conn.Execute("system_powerdown", nil)
			_ = conn.Close()
			waitDeadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(waitDeadline) {
				if !isProcessAlive(*pid, qemuImageSuffix()) {
					_ = reims.ClearPausedState(dir)
					ClearRuntimeState(dir)
					_ = os.Remove(sock)
					writeLine(stdout, fmt.Sprintf("Stopped VM %q gracefully", name))
					return nil
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(250 * time.Millisecond):
				}
			}
		}
	}
	if sock != "" {
		qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if conn, err := qmp.Dial(qctx, "unix", sock); err == nil {
			_ = conn.Execute("quit", nil)
			_ = conn.Close()
		}
		cancel()
		time.Sleep(300 * time.Millisecond)
	}
	if isProcessAlive(*pid, qemuImageSuffix()) {
		if err := terminateProcess(*pid); err != nil {
			return fmt.Errorf("terminate QEMU PID %d: %w", *pid, err)
		}
	}
	_ = reims.ClearPausedState(dir)
	ClearRuntimeState(dir)
	if sock != "" {
		_ = os.Remove(sock)
	}
	if rtState.RebootQMPSocket != "" {
		_ = os.Remove(rtState.RebootQMPSocket)
	}
	writeLine(stdout, fmt.Sprintf("Stopped VM %q", name))
	return nil
}

// Pause halts the guest's vCPUs in RAM via QMP `stop` (0% host CPU, zero disk I/O)
// and records the paused PID sidecar in the VM directory.
func (d *Driver) Pause(ctx context.Context, name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := d.vmDir(name)
	state, pid, rtState := d.liveState(dir)
	if state != "running" || pid == nil || *pid <= 0 {
		return fmt.Errorf("VM %q is not running", name)
	}
	sock := rtState.QMPSocket
	if sock == "" {
		cfg := d.config()
		sock = QMPSocketPath(dir, cfg.TempDir(), name)
	}
	if err := qmp.PauseAt(ctx, sock); err != nil {
		return err
	}
	return reims.WritePausedState(dir, *pid)
}

// Unpause instantly resumes a QMP-paused guest in RAM via QMP `cont` and clears
// the paused PID sidecar.
func (d *Driver) Unpause(ctx context.Context, name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := d.vmDir(name)
	state, pid, rtState := d.liveState(dir)
	if state != "running" || pid == nil || *pid <= 0 {
		_ = reims.ClearPausedState(dir)
		return fmt.Errorf("VM %q is not running", name)
	}
	sock := rtState.QMPSocket
	if sock == "" {
		cfg := d.config()
		sock = QMPSocketPath(dir, cfg.TempDir(), name)
	}
	if err := qmp.ContAt(ctx, sock); err != nil {
		return err
	}
	return reims.ClearPausedState(dir)
}

func (d *Driver) Delete(_ context.Context, name string, keepFiles bool, stdout, _ io.Writer) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	dir := d.vmDir(name)
	if state, _, _ := d.liveState(dir); state == "running" {
		return fmt.Errorf("VM %q is running; stop it before deleting", name)
	}
	_, isExternal := LookupExternalVMDir(d.vmsRoot(), name)
	if keepFiles {
		if isExternal {
			_ = UnregisterExternalVM(d.vmsRoot(), name)
		} else {
			_ = os.Remove(filepath.Join(dir, vmConfigFile))
			_ = os.Remove(filepath.Join(dir, driver.OwnerMarkerFile))
		}
		ClearRuntimeState(dir)
		writeLine(stdout, fmt.Sprintf("Unregistered VM %q (kept disk files in %s)", name, dir))
		return nil
	}
	_ = UnregisterExternalVM(d.vmsRoot(), name)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	writeLine(stdout, fmt.Sprintf("Deleted VM %q (%s)", name, dir))
	return nil
}

// SnapshotEntry describes one qcow2 internal snapshot.
type SnapshotEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	VMSize  int64  `json:"vm_size,omitempty"`
	DateSec int64  `json:"date_sec,omitempty"`
}

// InvokeAction implements driver.ActionDriver for storage, snapshot, clone, ISO and log ops.
func (d *Driver) InvokeAction(ctx context.Context, vmName, action string, params map[string]any) (any, error) {
	if err := ValidateName(vmName); err != nil {
		return nil, err
	}
	dir := d.vmDir(vmName)
	vmCfg, err := ReadVMConfig(dir)
	if err != nil {
		return nil, fmt.Errorf("VM %q not found: %w", vmName, err)
	}
	switch action {
	case "eject_iso":
		vmCfg.ISOPath = ""
		if err := WriteVMConfig(dir, vmCfg); err != nil {
			return nil, err
		}
		hotEjected := false
		if st, _, rtState := d.liveState(dir); st == "running" && rtState.QMPSocket != "" {
			hotEjected = tryHotEjectISO(ctx, rtState.QMPSocket)
		}
		return map[string]any{"ejected": true, "hot_ejected": hotEjected}, nil

	case "attach_iso":
		iso := strings.TrimSpace(optString(params, "iso_path", ""))
		if iso != "" {
			if st, err := os.Stat(iso); err != nil || st.IsDir() {
				return nil, fmt.Errorf("ISO file not found: %s", iso)
			}
		}
		vmCfg.ISOPath = iso
		if err := WriteVMConfig(dir, vmCfg); err != nil {
			return nil, err
		}
		hotSwapped := false
		if st, _, rtState := d.liveState(dir); st == "running" && rtState.QMPSocket != "" {
			if iso == "" {
				hotSwapped = tryHotEjectISO(ctx, rtState.QMPSocket)
			} else {
				hotSwapped = tryHotSwapISO(ctx, rtState.QMPSocket, iso)
			}
		}
		return map[string]any{"iso_path": iso, "hotplugged": hotSwapped}, nil

	case "attach_guest_tools":
		iso := strings.TrimSpace(optString(params, "iso_path", ""))
		if iso == "" {
			return nil, errors.New("iso_path is required")
		}
		if st, err := os.Stat(iso); err != nil || st.IsDir() {
			return nil, fmt.Errorf("Guest Tools ISO not found: %s", iso)
		}
		vmCfg.GuestToolsISO = iso
		if err := WriteVMConfig(dir, vmCfg); err != nil {
			return nil, err
		}
		hotplugged := false
		if st, _, rtState := d.liveState(dir); st == "running" && rtState.QMPSocket != "" {
			hotplugged = tryHotplugToolsISO(ctx, rtState.QMPSocket, iso)
		}
		return map[string]any{"attached": true, "hotplugged": hotplugged, "iso_path": iso}, nil

	case "detach_guest_tools":
		vmCfg.GuestToolsISO = ""
		if err := WriteVMConfig(dir, vmCfg); err != nil {
			return nil, err
		}
		hotUnplugged := false
		if st, _, rtState := d.liveState(dir); st == "running" && rtState.QMPSocket != "" {
			hotUnplugged = tryHotUnplugToolsISO(ctx, rtState.QMPSocket)
		}
		return map[string]any{"attached": false, "hot_unplugged": hotUnplugged}, nil

	case "read_logs":
		lines := optInt(params, "lines", 200)
		if lines <= 0 {
			lines = 200
		}
		return readTailLines(QemuLogPath(dir), lines), nil

	case "qmp_socket":
		_, _, rtState := d.liveState(dir)
		if rtState.QMPSocket != "" {
			return rtState.QMPSocket, nil
		}
		cfg := d.config()
		return QMPSocketPath(dir, cfg.TempDir(), vmName), nil

	case "reboot_qmp_socket":
		_, _, rtState := d.liveState(dir)
		return rtState.RebootQMPSocket, nil

	case "snapshot_list":
		return d.listSnapshots(ctx, vmCfg.DiskPath(dir))

	case "snapshot_create":
		if st, _, _ := d.liveState(dir); st == "running" {
			return nil, errors.New("stop the VM before creating a disk snapshot")
		}
		snap := strings.TrimSpace(optString(params, "snapshot", ""))
		if snap == "" {
			return nil, errors.New("snapshot name is required")
		}
		cfg, inst, err := d.resolveRuntime()
		if err != nil {
			return nil, err
		}
		if err := d.runQemuImg(ctx, &cfg, inst, io.Discard, io.Discard, "snapshot", "-c", snap, vmCfg.DiskPath(dir)); err != nil {
			return nil, err
		}
		return map[string]any{"created": snap}, nil

	case "snapshot_restore":
		if st, _, _ := d.liveState(dir); st == "running" {
			return nil, errors.New("stop the VM before restoring a disk snapshot")
		}
		snap := strings.TrimSpace(optString(params, "snapshot", ""))
		if snap == "" {
			return nil, errors.New("snapshot name is required")
		}
		cfg, inst, err := d.resolveRuntime()
		if err != nil {
			return nil, err
		}
		if err := d.runQemuImg(ctx, &cfg, inst, io.Discard, io.Discard, "snapshot", "-a", snap, vmCfg.DiskPath(dir)); err != nil {
			return nil, err
		}
		return map[string]any{"restored": snap}, nil

	case "snapshot_delete":
		if st, _, _ := d.liveState(dir); st == "running" {
			return nil, errors.New("stop the VM before deleting a disk snapshot")
		}
		snap := strings.TrimSpace(optString(params, "snapshot", ""))
		if snap == "" {
			return nil, errors.New("snapshot name is required")
		}
		cfg, inst, err := d.resolveRuntime()
		if err != nil {
			return nil, err
		}
		if err := d.runQemuImg(ctx, &cfg, inst, io.Discard, io.Discard, "snapshot", "-d", snap, vmCfg.DiskPath(dir)); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": snap}, nil

	case "clone_cow":
		if st, _, _ := d.liveState(dir); st == "running" {
			return nil, errors.New("stop the source VM before creating a CoW clone")
		}
		targetName := strings.TrimSpace(optString(params, "target_name", ""))
		if err := ValidateName(targetName); err != nil {
			return nil, err
		}
		targetDir := d.vmDir(targetName)
		if _, err := os.Stat(filepath.Join(targetDir, vmConfigFile)); err == nil {
			return nil, fmt.Errorf("target VM %q already exists", targetName)
		}
		cfg, inst, err := d.resolveRuntime()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			return nil, err
		}
		srcDisk := vmCfg.DiskPath(dir)
		dstDisk := filepath.Join(targetDir, defaultDisk)
		if err := d.runQemuImg(ctx, &cfg, inst, io.Discard, io.Discard, "create", "-f", "qcow2", "-b", srcDisk, "-F", "qcow2", dstDisk); err != nil {
			_ = os.RemoveAll(targetDir)
			return nil, fmt.Errorf("create CoW clone disk: %w", err)
		}
		if srcVars := filepath.Join(dir, efiVarsFile); fileExists(srcVars) {
			_ = copyFile(srcVars, filepath.Join(targetDir, efiVarsFile))
		}
		cloneCfg := vmCfg
		cloneCfg.Name = targetName
		cloneCfg.DiskFile = defaultDisk
		cloneCfg.CloudInitISO = ""
		if cloneCfg.EffectiveNetworkMode() != "off" {
			cloneCfg.MACAddress = GenerateRandomMAC()
		}
		if cloneCfg.SSHPort > 0 && cloneCfg.SSHPort < 65535 {
			cloneCfg.SSHPort++
		}
		if cloneCfg.ADBPort > 0 {
			cloneCfg.ADBPort = d.nextAvailableADBPort("")
		}
		cloneCfg.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		if err := driver.WriteOwnerDriver(targetDir, d.ID()); err != nil {
			_ = os.RemoveAll(targetDir)
			return nil, err
		}
		if err := WriteVMConfig(targetDir, cloneCfg); err != nil {
			_ = os.RemoveAll(targetDir)
			return nil, err
		}
		return map[string]any{"name": targetName, "dir": targetDir}, nil

	case "resize_disk":
		if st, _, _ := d.liveState(dir); st == "running" {
			return nil, errors.New("stop the VM before resizing its disk")
		}
		sizeRaw := strings.TrimSpace(optString(params, "size", ""))
		resizeArg, sizeMiB, isRelative, err := NormalizeResizeSpec(sizeRaw)
		if err != nil {
			return nil, err
		}
		cfg, inst, err := d.resolveRuntime()
		if err != nil {
			return nil, err
		}
		diskPath := vmCfg.DiskPath(dir)
		if err := d.runQemuImg(ctx, &cfg, inst, io.Discard, io.Discard, "resize", diskPath, resizeArg); err != nil {
			return nil, err
		}
		finalSize := resizeArg
		if info, perr := d.probeImgInfo(ctx, &cfg, inst, diskPath); perr == nil && info.VirtualSize > 0 {
			finalSize = FormatMiB(info.VirtualSize / (1024 * 1024))
		} else if isRelative {
			if curMiB, cerr := ParseSizeMiB(vmCfg.DiskSize); cerr == nil {
				finalSize = FormatMiB(curMiB + sizeMiB)
			}
		}
		vmCfg.DiskSize = finalSize
		if err := WriteVMConfig(dir, vmCfg); err != nil {
			return nil, err
		}
		return map[string]any{"size": finalSize}, nil

	case "compact_disk":
		if st, _, _ := d.liveState(dir); st == "running" {
			return nil, errors.New("stop the VM before compacting its disk")
		}
		cfg, inst, err := d.resolveRuntime()
		if err != nil {
			return nil, err
		}
		diskPath := vmCfg.DiskPath(dir)
		beforeInfo, _ := os.Stat(diskPath)
		tmpDisk := diskPath + ".compact.tmp"
		_ = os.Remove(tmpDisk)
		if err := d.runQemuImg(ctx, &cfg, inst, io.Discard, io.Discard, "convert", "-O", "qcow2", diskPath, tmpDisk); err != nil {
			_ = os.Remove(tmpDisk)
			return nil, err
		}
		if err := os.Rename(tmpDisk, diskPath); err != nil {
			_ = os.Remove(tmpDisk)
			return nil, err
		}
		afterInfo, _ := os.Stat(diskPath)
		var beforeBytes, afterBytes int64
		if beforeInfo != nil {
			beforeBytes = beforeInfo.Size()
		}
		if afterInfo != nil {
			afterBytes = afterInfo.Size()
		}
		return map[string]any{
			"before_bytes": beforeBytes,
			"after_bytes":  afterBytes,
		}, nil

	default:
		return nil, fmt.Errorf("unsupported action %q for driver %s", action, d.ID())
	}
}

func (d *Driver) runQemuImg(ctx context.Context, cfg *config.Config, inst rt.Installed, stdout, stderr io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, inst.QemuImgPath(), args...)
	cmd.Env = rt.BuildQemuChildEnv(cfg, inst, nil)
	applyHiddenCmdAttrs(cmd)
	var errBuf bytes.Buffer
	if stdout != nil {
		cmd.Stdout = stdout
	}
	if stderr != nil {
		cmd.Stderr = io.MultiWriter(stderr, &errBuf)
	} else {
		cmd.Stderr = &errBuf
	}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return fmt.Errorf("qemu-img %s: %s (%w)", strings.Join(args, " "), msg, err)
		}
		return fmt.Errorf("qemu-img %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

type qemuImgInfoJSON struct {
	VirtualSize int64 `json:"virtual-size"`
	ActualSize  int64 `json:"actual-size"`
	Snapshots   []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		VMSize  int64  `json:"vm-state-size"`
		DateSec int64  `json:"date-sec"`
	} `json:"snapshots"`
}

func (d *Driver) probeImgInfo(ctx context.Context, cfg *config.Config, inst rt.Installed, diskPath string) (qemuImgInfoJSON, error) {
	var info qemuImgInfoJSON
	cmd := exec.CommandContext(ctx, inst.QemuImgPath(), "info", "--output=json", diskPath)
	cmd.Env = rt.BuildQemuChildEnv(cfg, inst, nil)
	applyHiddenCmdAttrs(cmd)
	out, err := cmd.Output()
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return info, err
	}
	return info, nil
}

func (d *Driver) probeVirtualSize(ctx context.Context, cfg *config.Config, inst rt.Installed, diskPath string) (int64, bool) {
	info, err := d.probeImgInfo(ctx, cfg, inst, diskPath)
	if err != nil || info.VirtualSize <= 0 {
		return 0, false
	}
	return info.VirtualSize, true
}

func (d *Driver) listSnapshots(ctx context.Context, diskPath string) ([]SnapshotEntry, error) {
	cfg, inst, err := d.resolveRuntime()
	if err != nil {
		return nil, err
	}
	info, err := d.probeImgInfo(ctx, &cfg, inst, diskPath)
	if err != nil {
		return nil, err
	}
	out := make([]SnapshotEntry, 0, len(info.Snapshots))
	for _, s := range info.Snapshots {
		out = append(out, SnapshotEntry{
			ID:      s.ID,
			Name:    s.Name,
			VMSize:  s.VMSize,
			DateSec: s.DateSec,
		})
	}
	return out, nil
}

func (d *Driver) nextAvailableADBPort(excludeName string) int {
	used := map[int]bool{}
	root := d.vmsRoot()
	seenDirs := map[string]bool{}
	collectDir := func(dir string) {
		key := strings.ToLower(filepath.Clean(dir))
		if seenDirs[key] {
			return
		}
		seenDirs[key] = true
		cfg, err := ReadVMConfig(dir)
		if err != nil {
			return
		}
		if excludeName != "" && strings.EqualFold(strings.TrimSpace(cfg.Name), strings.TrimSpace(excludeName)) {
			return
		}
		if cfg.ADBPort > 0 {
			used[cfg.ADBPort] = true
		}
		if cfg.SSHPort > 0 {
			used[cfg.SSHPort] = true
		}
	}
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				collectDir(filepath.Join(root, e.Name()))
			}
		}
	}
	for _, regDir := range ReadExternalRegistry(root) {
		collectDir(regDir)
	}
	start := d.profile.DefaultADBPort
	if start < 1024 || start > 65535 {
		start = 5555
	}
	// Follow standard Android ADB odd-port convention (5555, 5557, 5559, ...).
	for port := start; port <= 65535; port += 2 {
		if used[port] {
			continue
		}
		if isLocalTCPPortAvailable(port) {
			return port
		}
	}
	for port := start + 1; port <= 65535; port += 2 {
		if used[port] {
			continue
		}
		if isLocalTCPPortAvailable(port) {
			return port
		}
	}
	return start
}

func isLocalTCPPortAvailable(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func (d *Driver) describeDisk(diskPath, fallbackSize string) string {
	st, err := os.Stat(diskPath)
	if err != nil {
		return fallbackSize
	}
	actualGiB := float64(st.Size()) / (1024 * 1024 * 1024)
	if fallbackSize != "" {
		return fmt.Sprintf("%.1f GiB / %s", actualGiB, fallbackSize)
	}
	return fmt.Sprintf("%.1f GiB", actualGiB)
}

func readTailLines(path string, maxLines int) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func writeLine(w io.Writer, line string) {
	if w != nil {
		_, _ = fmt.Fprintln(w, line)
	}
}

func optString(m map[string]any, key, def string) string {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" {
		return def
	}
	return s
}

func optInt(m map[string]any, key string, def int) int {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	}
	return def
}

func optBool(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		low := strings.ToLower(strings.TrimSpace(t))
		if low == "true" || low == "1" || low == "yes" || low == "on" {
			return true
		}
		if low == "false" || low == "0" || low == "no" || low == "off" {
			return false
		}
	}
	return def
}

// tryHotplugToolsISO attempts to live-attach isoPath as a read-only USB storage
// device over QMP so a running Linux guest immediately sees LABEL=LEMONTOOLS
// without needing a reboot. Returns false cleanly if hot-plug is unavailable.
func tryHotplugToolsISO(ctx context.Context, sock, isoPath string) bool {
	qctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	conn, err := qmp.Dial(qctx, "unix", sock)
	if err != nil {
		return false
	}
	defer conn.Close()

	// Remove any previously hot-plugged device before attaching the fresh ISO.
	_ = conn.Execute("device_del", map[string]any{"id": "lemontools-usb"})
	time.Sleep(150 * time.Millisecond)
	_ = conn.Execute("blockdev-del", map[string]any{"node-name": "lemontools-node"})

	if err := conn.Execute("blockdev-add", map[string]any{
		"driver":    "raw",
		"node-name": "lemontools-node",
		"read-only": true,
		"file": map[string]any{
			"driver":    "file",
			"filename":  isoPath,
			"read-only": true,
		},
	}); err != nil {
		return false
	}
	if err := conn.Execute("device_add", map[string]any{
		"driver":    "usb-storage",
		"id":        "lemontools-usb",
		"drive":     "lemontools-node",
		"removable": true,
	}); err != nil {
		_ = conn.Execute("blockdev-del", map[string]any{"node-name": "lemontools-node"})
		return false
	}
	return true
}

func tryHotUnplugToolsISO(ctx context.Context, sock string) bool {
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := qmp.Dial(qctx, "unix", sock)
	if err != nil {
		return false
	}
	defer conn.Close()
	if err := conn.Execute("device_del", map[string]any{"id": "lemontools-usb"}); err != nil {
		return false
	}
	time.Sleep(150 * time.Millisecond)
	_ = conn.Execute("blockdev-del", map[string]any{"node-name": "lemontools-node"})
	return true
}

func waitForQemuReady(ctx context.Context, pid int, qmpSock, logPath string, maxWait time.Duration) error {
	return waitForQemuReadyWith(
		ctx,
		pid,
		qmpSock,
		logPath,
		maxWait,
		func(p int) bool { return isProcessAlive(p, "") },
		func(dctx context.Context, sock string) error {
			conn, err := qmp.Dial(dctx, "unix", sock)
			if err != nil {
				return err
			}
			_ = conn.Close()
			return nil
		},
	)
}

func waitForQemuReadyWith(
	ctx context.Context,
	pid int,
	qmpSock, logPath string,
	maxWait time.Duration,
	alive func(int) bool,
	dialQMP func(context.Context, string) error,
) error {
	waitCtx, cancelWait := context.WithTimeout(ctx, maxWait)
	defer cancelWait()

	monDone := make(chan struct{})
	go func() {
		defer close(monDone)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			if !alive(pid) {
				cancelWait()
				return
			}
			select {
			case <-waitCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	if qmpSock != "" && dialQMP != nil {
		for waitCtx.Err() == nil {
			if _, err := os.Stat(qmpSock); err == nil {
				if err := dialQMP(waitCtx, qmpSock); err == nil {
					break
				}
			}
			select {
			case <-waitCtx.Done():
			case <-time.After(60 * time.Millisecond):
			}
		}
	} else {
		<-waitCtx.Done()
	}

	cancelWait()
	<-monDone

	if !alive(pid) {
		time.Sleep(30 * time.Millisecond)
		tail := readTailLines(logPath, 20)
		if tail != "" {
			return fmt.Errorf("QEMU exited immediately after launch:\n%s", tail)
		}
		return errors.New("QEMU exited immediately after launch")
	}
	return nil
}
