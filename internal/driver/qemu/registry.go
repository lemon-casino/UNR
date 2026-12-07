package qemu

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/i18n"
)

const externalRegistryFile = "vms-registry.json"

type externalRegistry struct {
	Version int               `json:"version"`
	VMs     map[string]string `json:"vms"`
}

func registryPath(vmsRoot string) string {
	return filepath.Join(filepath.Dir(filepath.Clean(vmsRoot)), externalRegistryFile)
}

// ReadExternalRegistry returns all externally registered non-macOS VM folders
// (map[name]absDir) stored alongside <DataRoot>/data/qemu/vms.
func ReadExternalRegistry(vmsRoot string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(registryPath(vmsRoot))
	if err != nil {
		return out
	}
	var reg externalRegistry
	if err := json.Unmarshal(raw, &reg); err != nil {
		return out
	}
	for k, v := range reg.VMs {
		name := strings.TrimSpace(k)
		dir := strings.TrimSpace(v)
		if name != "" && dir != "" {
			out[name] = filepath.Clean(dir)
		}
	}
	return out
}

func writeExternalRegistry(vmsRoot string, vms map[string]string) error {
	p := registryPath(vmsRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	reg := externalRegistry{Version: 1, VMs: vms}
	raw, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// RegisterExternalVM records name -> dir in the QEMU external VM registry and
// returns a rollback closure that restores the previous registry contents.
func RegisterExternalVM(vmsRoot, name, dir string) (func(), error) {
	name = strings.TrimSpace(name)
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	absDir, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return nil, err
	}
	absDir = filepath.Clean(absDir)
	prev := ReadExternalRegistry(vmsRoot)
	next := make(map[string]string, len(prev)+1)
	for k, v := range prev {
		if strings.EqualFold(k, name) {
			return nil, fmt.Errorf("VM %q is already registered", name)
		}
		next[k] = v
	}
	next[name] = absDir
	if err := writeExternalRegistry(vmsRoot, next); err != nil {
		return nil, err
	}
	return func() {
		_ = writeExternalRegistry(vmsRoot, prev)
	}, nil
}

// UnregisterExternalVM removes any external registry entry matching name.
func UnregisterExternalVM(vmsRoot, name string) error {
	prev := ReadExternalRegistry(vmsRoot)
	found := false
	for k := range prev {
		if strings.EqualFold(k, strings.TrimSpace(name)) {
			delete(prev, k)
			found = true
		}
	}
	if !found {
		return nil
	}
	return writeExternalRegistry(vmsRoot, prev)
}

// LookupExternalVMDir returns the registered directory for name if present.
func LookupExternalVMDir(vmsRoot, name string) (string, bool) {
	reg := ReadExternalRegistry(vmsRoot)
	if dir, ok := reg[name]; ok {
		return dir, true
	}
	for k, v := range reg {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// InspectVMFolder checks whether dir is an importable QEMU/Linux VM folder
// (containing vm.json and a readable disk file). Returns (info, true) when
// vm.json is present (even if invalid); returns (zero, false) when dir does
// not contain vm.json so callers can fall back to macOS vm.toml inspection.
func InspectVMFolder(dir string, loc i18n.Locale) (reims.VMFolderInfo, bool) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return reims.VMFolderInfo{}, false
	}
	absDir, err := filepath.Abs(cleanDir)
	if err == nil {
		cleanDir = absDir
	}
	cfgPath := filepath.Join(cleanDir, vmConfigFile)
	st, err := os.Stat(cfgPath)
	if err != nil || st.IsDir() {
		return reims.VMFolderInfo{}, false
	}
	info := reims.VMFolderInfo{
		Dir: cleanDir,
	}
	vmCfg, err := ReadVMConfig(cleanDir)
	if err != nil {
		info.ErrorCode = "invalid_vm_json"
		info.Error = fmt.Sprintf("Failed to parse %s: %v", vmConfigFile, err)
		return info, true
	}
	driverID := strings.TrimSpace(vmCfg.DriverID)
	if driverID == "" {
		driverID = driver.ReadOwnerDriver(cleanDir)
	}
	osKind := strings.TrimSpace(vmCfg.OSKind)
	if driverID == "" || driverID == driver.BuiltinReimsMacOSDriverID {
		if strings.EqualFold(osKind, "android") {
			driverID = driver.BuiltinQemuAndroidDriverID
		} else {
			driverID = driver.BuiltinQemuLinuxDriverID
		}
	}
	if osKind == "" {
		if driverID == driver.BuiltinQemuAndroidDriverID {
			osKind = "android"
		} else {
			osKind = "linux"
		}
	}
	info.DriverID = driverID
	info.OSKind = osKind
	info.Profile = osKind
	info.ConfigName = strings.TrimSpace(vmCfg.Name)
	info.SuggestedName = info.ConfigName
	if info.SuggestedName == "" {
		info.SuggestedName = filepath.Base(cleanDir)
	}
	info.CPUs = vmCfg.CPUs
	if info.CPUs <= 0 {
		info.CPUs = 4
	}
	info.Memory = vmCfg.Memory
	if mib, perr := ParseSizeMiB(vmCfg.Memory); perr == nil {
		info.MemoryMiB = int(mib)
	}
	diskPath := vmCfg.DiskPath(cleanDir)
	diskSt, derr := os.Stat(diskPath)
	if derr != nil || diskSt.IsDir() {
		info.ErrorCode = "missing_disk"
		info.Error = i18n.T(loc, "import.err.missing_disk", vmCfg.DiskFile)
		if info.Error == "import.err.missing_disk" {
			info.Error = fmt.Sprintf("VM disk file missing: %s", vmCfg.DiskFile)
		}
		return info, true
	}
	info.Disk = vmCfg.DiskFile
	info.DiskPath = diskPath
	info.DiskFormat = inferDiskFormat(diskPath)
	info.DiskController = "virtio-blk"
	info.DiskActualBytes = uint64(diskSt.Size())
	if vMiB, verr := ParseSizeMiB(vmCfg.DiskSize); verr == nil && vMiB > 0 {
		info.DiskVirtualBytes = uint64(vMiB) * 1024 * 1024
	}
	info.Graphics = vmCfg.Graphics
	info.Network = vmCfg.Network
	info.SSHPort = vmCfg.SSHPort
	info.HasFirmware = true
	info.Valid = true
	return info, true
}

// UpdateVMConfigName updates vm.json's name field in dir and returns a rollback closure.
func UpdateVMConfigName(dir, newName string) (func(), error) {
	cfgPath := filepath.Join(dir, vmConfigFile)
	origBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, err
	}
	vmCfg, err := ReadVMConfig(dir)
	if err != nil {
		return nil, err
	}
	if vmCfg.Name == newName {
		return func() {}, nil
	}
	vmCfg.Name = newName
	if err := WriteVMConfig(dir, vmCfg); err != nil {
		return nil, err
	}
	return func() {
		_ = os.WriteFile(cfgPath, origBytes, 0o644)
	}, nil
}

func sameCleanPath(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if aa, err := filepath.Abs(ca); err == nil {
		ca = aa
	}
	if ab, err := filepath.Abs(cb); err == nil {
		cb = ab
	}
	return strings.EqualFold(ca, cb)
}

// IsDirUnderVMsRoot reports whether dir is directly under vmsRoot.
func IsDirUnderVMsRoot(vmsRoot, dir string) bool {
	return sameCleanPath(filepath.Dir(filepath.Clean(dir)), vmsRoot)
}

// ImportExternalVMFolder registers an existing QEMU/Linux VM directory in place
// (updating vm.json if renamed and writing .lemon-unr-driver if missing).
func ImportExternalVMFolder(vmsRoot, dir, name string) (string, func(), error) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if abs, err := filepath.Abs(cleanDir); err == nil {
		cleanDir = abs
	}
	vmCfg, err := ReadVMConfig(cleanDir)
	if err != nil {
		return "", nil, err
	}
	finalName := strings.TrimSpace(name)
	if finalName == "" {
		finalName = strings.TrimSpace(vmCfg.Name)
	}
	if finalName == "" {
		finalName = filepath.Base(cleanDir)
	}
	if err := ValidateName(finalName); err != nil {
		return "", nil, err
	}
	// Check disk exists.
	if _, err := os.Stat(vmCfg.DiskPath(cleanDir)); err != nil {
		return "", nil, fmt.Errorf("VM disk missing: %w", err)
	}
	rollbackCfg, err := UpdateVMConfigName(cleanDir, finalName)
	if err != nil {
		return "", nil, err
	}
	var rollbackReg func()
	if !IsDirUnderVMsRoot(vmsRoot, cleanDir) || !strings.EqualFold(filepath.Base(cleanDir), finalName) {
		rb, rerr := RegisterExternalVM(vmsRoot, finalName, cleanDir)
		if rerr != nil {
			rollbackCfg()
			return "", nil, rerr
		}
		rollbackReg = rb
	}
	driverID := strings.TrimSpace(vmCfg.DriverID)
	if driverID == "" {
		if strings.EqualFold(strings.TrimSpace(vmCfg.OSKind), "android") {
			driverID = driver.BuiltinQemuAndroidDriverID
		} else {
			driverID = driver.BuiltinQemuLinuxDriverID
		}
	}
	if driver.ReadOwnerDriver(cleanDir) == "" {
		if werr := driver.WriteOwnerDriver(cleanDir, driverID); werr != nil {
			if rollbackReg != nil {
				rollbackReg()
			}
			rollbackCfg()
			return "", nil, werr
		}
	}
	rollbackAll := func() {
		if rollbackReg != nil {
			rollbackReg()
		}
		rollbackCfg()
	}
	return finalName, rollbackAll, nil
}

// EnsureExternalRegistered ensures custom --dir VMs created outside vmsRoot are
// tracked in vms-registry.json so List/Show/Start/Delete always discover them.
func EnsureExternalRegistered(vmsRoot, name, dir string) error {
	if IsDirUnderVMsRoot(vmsRoot, dir) && strings.EqualFold(filepath.Base(filepath.Clean(dir)), name) {
		return nil
	}
	_, err := RegisterExternalVM(vmsRoot, name, dir)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}
