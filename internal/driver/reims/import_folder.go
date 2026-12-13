package reims

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
)

// VMRegistryEntry is one [[vm]] entry in <XDG_CONFIG_HOME>/reims-ctl/vms.toml.
type VMRegistryEntry struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// VMFolderInfo describes an existing reims-ctl / Lemon-UNR / Reims-Go VM folder
// inspected prior to importing it in place.
type VMFolderInfo struct {
	Dir               string `json:"dir"`
	Valid             bool   `json:"valid"`
	ErrorCode         string `json:"error_code,omitempty"`
	Error             string `json:"error,omitempty"`
	ConfigName        string `json:"config_name,omitempty"`
	SuggestedName     string `json:"suggested_name,omitempty"`
	AvailableName     string `json:"available_name,omitempty"`
	Profile           string `json:"profile,omitempty"`
	CPUs              int    `json:"cpus,omitempty"`
	MemoryMiB         int    `json:"memory_mib,omitempty"`
	Memory            string `json:"memory,omitempty"`
	Disk              string `json:"disk,omitempty"`
	DiskPath          string `json:"disk_path,omitempty"`
	DiskFormat        string `json:"disk_format,omitempty"`
	DiskController    string `json:"disk_controller,omitempty"`
	DiskVirtualBytes  uint64 `json:"disk_virtual_bytes,omitempty"`
	DiskActualBytes   uint64 `json:"disk_actual_bytes,omitempty"`
	Graphics          string `json:"graphics,omitempty"`
	Resolution        string `json:"resolution,omitempty"`
	Network           bool   `json:"network"`
	SSHPort           int    `json:"ssh_port,omitempty"`
	HasOpenCore       bool   `json:"has_opencore"`
	HasFirmware       bool   `json:"has_firmware"`
	MacOSRelease      string `json:"macos_release,omitempty"`
	HasLegacySidecars bool   `json:"has_legacy_sidecars"`
	AlreadyImported   bool   `json:"already_imported"`
	ExistingName      string `json:"existing_name,omitempty"`
	NameTaken         bool   `json:"name_taken"`
	DetectedDiskFile  string `json:"detected_disk_file,omitempty"`
	DriverID          string `json:"driver_id,omitempty"`
	OSKind            string `json:"os_kind,omitempty"`
}

// legacySidecarMapping maps pre-rename Reims-Go per-VM sidecar files to their
// Lemon-UNR equivalents so imported Reims-Go VM folders keep Guest Tools tokens,
// SSH username, macOS version badge, CPU affinity, port forwards, and notes.
var legacySidecarMapping = []struct {
	oldName string
	newName string
	mode    os.FileMode
}{
	{".reims-go-tools.json", ".lemon-unr-tools.json", 0o600},
	{".reims-go-affinity.json", ".lemon-unr-affinity.json", 0o644},
	{".reims-go-display.json", ".lemon-unr-display.json", 0o644},
	{".reims-go-aspect-lock-runtime.json", ".lemon-unr-aspect-lock-runtime.json", 0o600},
	{".reims-go-nested-virt.json", ".lemon-unr-nested-virt.json", 0o644},
	{".reims-go-arg-ledger.json", ".lemon-unr-arg-ledger.json", 0o644},
	{".reims-go-guest-lang", ".lemon-unr-guest-lang", 0o644},
	{".reims-go-macos", ".lemon-unr-macos", 0o644},
	{".reims-go-ssh-user", ".lemon-unr-ssh-user", 0o644},
	{".reims-go-note", ".lemon-unr-note", 0o644},
	{".reims-go-portfwd.json", ".lemon-unr-portfwd.json", 0o644},
	{".reims-go-proxy.json", ".lemon-unr-proxy.json", 0o644},
	{".reims-go-driver", ".lemon-unr-driver", 0o644},
	{".reims-go-recovery-picker", ".lemon-unr-recovery-picker", 0o644},
	{".reims-go-install-guide.json", ".lemon-unr-install-guide.json", 0o644},
	{".reims-go-cow-disk", ".lemon-unr-cow-disk", 0o644},
	{".reims-go-computer-use", ".lemon-unr-computer-use", 0o600},
	{".reims-go-provision.img", ".lemon-unr-provision.img", 0o600},
	{".reims-go-provision-staged", ".lemon-unr-provision-staged", 0o600},
	{".reims-go-provision-wipe", ".lemon-unr-provision-wipe", 0o600},
	{".reims-go-provision-ready", ".lemon-unr-provision-ready", 0o600},
}

// VMsRegistryPath returns reims-ctl's VM registry path under xdgConfigDir.
func VMsRegistryPath(xdgConfigDir string) string {
	return filepath.Join(xdgConfigDir, "reims-ctl", "vms.toml")
}

// SameDirPath compares two directory paths for equivalence (case-insensitive on Windows).
func SameDirPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if absA, err := filepath.Abs(a); err == nil {
		a = absA
	} else {
		a = filepath.Clean(a)
	}
	if absB, err := filepath.Abs(b); err == nil {
		b = absB
	} else {
		b = filepath.Clean(b)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// stripTOMLComment removes a trailing `# ...` comment while ignoring `#` inside
// single-quoted literal strings or double-quoted basic strings.
func stripTOMLComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '#':
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func parseTOMLStringValue(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return v[1 : len(v)-1], true
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		u, err := strconv.Unquote(v)
		if err == nil {
			return u, true
		}
		return v[1 : len(v)-1], true
	}
	return "", false
}

func formatTOMLLiteralOrBasic(s string) string {
	if !strings.ContainsAny(s, "'\r\n") {
		return "'" + s + "'"
	}
	return strconv.Quote(s)
}

// ReadVMsRegistry parses <xdgConfigDir>/reims-ctl/vms.toml.
// A missing registry file returns an empty slice and nil error.
func ReadVMsRegistry(xdgConfigDir string) ([]VMRegistryEntry, error) {
	return readRegisteredVMs(filepath.Join(xdgConfigDir, "reims-ctl"))
}

func readRegisteredVMs(registryDir string) ([]VMRegistryEntry, error) {
	p := filepath.Join(registryDir, "vms.toml")
	raw, err := readVMMetadata(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []VMRegistryEntry
	var cur *VMRegistryEntry
	flush := func() {
		if cur != nil && (cur.Name != "" || cur.Dir != "") {
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := stripTOMLComment(rawLine)
		if line == "" {
			continue
		}
		if line == "[[vm]]" {
			flush()
			cur = &VMRegistryEntry{}
			continue
		}
		if strings.HasPrefix(line, "[") {
			flush()
			continue
		}
		if cur == nil {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		strVal, ok := parseTOMLStringValue(v)
		if !ok {
			continue
		}
		switch key {
		case "name":
			cur.Name = strings.TrimSpace(strVal)
		case "dir":
			cur.Dir = strings.TrimSpace(strVal)
		}
	}
	flush()
	return out, nil
}

// vmSystemDisk mirrors reims-ctl's Vm::disk, resolving relative paths against
// the registered VM directory.
func vmSystemDisk(dir string) (string, error) {
	raw, err := readVMMetadata(filepath.Join(dir, "vm.toml"))
	if err != nil {
		return "", err
	}
	var disk string
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := stripTOMLComment(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			break
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "disk") {
			continue
		}
		strVal, ok := parseTOMLStringValue(v)
		if !ok {
			return "", fmt.Errorf("invalid disk value in %s", filepath.Join(dir, "vm.toml"))
		}
		disk = strings.TrimSpace(strVal)
		break
	}
	if disk == "" {
		return "", fmt.Errorf("VM config in %s has no system disk", dir)
	}
	if filepath.IsAbs(disk) {
		return filepath.Clean(disk), nil
	}
	return filepath.Join(dir, disk), nil
}

// RegisterVMFolder appends a [[vm]] entry to <xdgConfigDir>/reims-ctl/vms.toml
// atomically, returning a rollback callback to restore the prior file state if
// downstream verification fails.
func RegisterVMFolder(xdgConfigDir, name, vmDir string) (rollback func(), err error) {
	noop := func() {}
	name = strings.TrimSpace(name)
	if !reVMName.MatchString(name) {
		return noop, fmt.Errorf("invalid VM name %q", name)
	}
	vmDir = strings.TrimSpace(vmDir)
	if vmDir == "" {
		return noop, errors.New("VM directory is required")
	}
	if abs, absErr := filepath.Abs(vmDir); absErr == nil {
		vmDir = abs
	} else {
		vmDir = filepath.Clean(vmDir)
	}
	st, err := os.Stat(vmDir)
	if err != nil {
		return noop, fmt.Errorf("VM directory not found: %w", err)
	}
	if !st.IsDir() {
		return noop, fmt.Errorf("not a directory: %s", vmDir)
	}
	if _, err := os.Stat(filepath.Join(vmDir, "vm.toml")); err != nil {
		return noop, fmt.Errorf("vm.toml not found in %s", vmDir)
	}

	existing, err := ReadVMsRegistry(xdgConfigDir)
	if err != nil {
		return noop, fmt.Errorf("read vms.toml: %w", err)
	}
	for _, e := range existing {
		if strings.EqualFold(e.Name, name) {
			return noop, fmt.Errorf("a VM named %q already exists", name)
		}
		if SameDirPath(e.Dir, vmDir) {
			return noop, fmt.Errorf("VM folder %s is already registered as %q", vmDir, e.Name)
		}
	}

	regPath := VMsRegistryPath(xdgConfigDir)
	if err := os.MkdirAll(filepath.Dir(regPath), 0o755); err != nil {
		return noop, err
	}
	prevRaw, prevErr := os.ReadFile(regPath)
	existed := prevErr == nil
	if prevErr != nil && !errors.Is(prevErr, os.ErrNotExist) {
		return noop, prevErr
	}

	var buf bytes.Buffer
	if len(prevRaw) > 0 {
		buf.Write(prevRaw)
		if !bytes.HasSuffix(prevRaw, []byte("\n")) {
			buf.WriteByte('\n')
		}
		if !bytes.HasSuffix(prevRaw, []byte("\n\n")) && !bytes.HasSuffix(prevRaw, []byte("\r\n\r\n")) {
			buf.WriteByte('\n')
		}
	}
	fmt.Fprintf(&buf, "[[vm]]\nname = %s\ndir = %s\n", strconv.Quote(name), formatTOMLLiteralOrBasic(vmDir))

	if err := writeFileAtomic(regPath, buf.Bytes(), 0o644); err != nil {
		return noop, err
	}
	rollback = func() {
		if existed {
			_ = writeFileAtomic(regPath, prevRaw, 0o644)
		} else {
			_ = os.Remove(regPath)
		}
	}
	return rollback, nil
}

// UpdateVMConfigName updates ONLY the top-level `name = "..."` field of vm.toml
// when the user imports a folder under a different name, preventing QMP socket
// filename collisions in %TEMP%/reims-ctl/<name>.qmp with another VM of the
// original name. Returns a rollback callback that restores exact prior bytes.
func UpdateVMConfigName(vmDir, newName string) (rollback func(), changed bool, err error) {
	noop := func() {}
	newName = strings.TrimSpace(newName)
	if !reVMName.MatchString(newName) {
		return noop, false, fmt.Errorf("invalid VM name %q", newName)
	}
	cfgPath := filepath.Join(vmDir, "vm.toml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return noop, false, err
	}
	sep := "\n"
	if bytes.Contains(raw, []byte("\r\n")) {
		sep = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	replaced := false
	for i, rawLine := range lines {
		trimmed := stripTOMLComment(rawLine)
		if strings.HasPrefix(trimmed, "[") {
			break
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "name") {
			continue
		}
		if cur, ok := parseTOMLStringValue(v); ok && cur == newName {
			return noop, false, nil
		}
		lines[i] = "name = " + strconv.Quote(newName)
		replaced = true
		break
	}
	if !replaced {
		lines = append([]string{"name = " + strconv.Quote(newName)}, lines...)
	}
	next := []byte(strings.Join(lines, sep))
	if bytes.Equal(next, raw) {
		return noop, false, nil
	}
	if err := writeFileAtomic(cfgPath, next, 0o644); err != nil {
		return noop, false, err
	}
	return func() {
		_ = writeFileAtomic(cfgPath, raw, 0o644)
	}, true, nil
}

// AdoptLegacySidecars non-destructively copies pre-rename `.reims-go-*` sidecar
// files in vmDir to `.lemon-unr-*` when the target file does not yet exist.
// Returns the list of newly adopted target filenames.
func AdoptLegacySidecars(vmDir string) []string {
	var adopted []string
	for _, m := range legacySidecarMapping {
		src := filepath.Join(vmDir, m.oldName)
		dst := filepath.Join(vmDir, m.newName)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.WriteFile(dst, data, m.mode); err == nil {
			adopted = append(adopted, m.newName)
		}
	}
	return adopted
}

func hasPendingLegacySidecars(vmDir string) bool {
	for _, m := range legacySidecarMapping {
		if _, err := os.Stat(filepath.Join(vmDir, m.newName)); err == nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(vmDir, m.oldName)); err == nil {
			return true
		}
	}
	return false
}

// InspectVMFolder validates dir as an existing reims-ctl / Lemon-UNR VM folder
// and returns a read-only summary of its vm.toml and disk files.
func InspectVMFolder(dir string, loc i18n.Locale) VMFolderInfo {
	dir = strings.TrimSpace(dir)
	info := VMFolderInfo{Dir: dir}
	if dir == "" {
		info.ErrorCode = "not_found"
		info.Error = i18n.T(loc, "import.err.not_found")
		return info
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	} else {
		dir = filepath.Clean(dir)
	}
	info.Dir = dir

	st, err := os.Stat(dir)
	if err != nil {
		info.ErrorCode = "not_found"
		info.Error = i18n.T(loc, "import.err.not_found")
		return info
	}
	if !st.IsDir() {
		info.ErrorCode = "not_dir"
		info.Error = i18n.T(loc, "import.err.not_dir")
		return info
	}

	cfgPath := filepath.Join(dir, "vm.toml")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if disk := detectLooseDiskImage(dir); disk != "" {
			info.DetectedDiskFile = disk
			info.ErrorCode = "missing_vm_toml_has_disk"
			info.Error = i18n.T(loc, "import.err.missing_vm_toml_has_disk", filepath.Base(disk))
		} else {
			info.ErrorCode = "missing_vm_toml"
			info.Error = i18n.T(loc, "import.err.missing_vm_toml")
		}
		return info
	}

	parsed := parseVMConfigSummary(string(raw))
	info.ConfigName = parsed.name
	info.Profile = parsed.profile
	info.CPUs = parsed.cpus
	info.MemoryMiB = parsed.memoryMiB
	info.Memory = formatMemoryMiB(parsed.memoryMiB)
	info.Disk = parsed.disk
	info.DiskFormat = parsed.diskFormat
	info.DiskController = parsed.diskController
	if info.DiskController == "" {
		info.DiskController = "ahci"
	}
	info.Graphics = parsed.graphics
	if info.Graphics == "" {
		info.Graphics = "reims-vgpu"
	}
	info.Resolution = parsed.resolution
	info.Network = parsed.networkEnabled
	info.SSHPort = parsed.sshPort
	info.SuggestedName = suggestImportedVMName(parsed.name, filepath.Base(dir))

	if strings.TrimSpace(parsed.disk) == "" {
		info.ErrorCode = "invalid_vm_toml"
		info.Error = i18n.T(loc, "import.err.invalid_vm_toml")
		return info
	}

	diskPath := parsed.disk
	if !filepath.IsAbs(diskPath) {
		diskPath = filepath.Join(dir, diskPath)
	}
	diskPath = filepath.Clean(diskPath)
	info.DiskPath = diskPath
	if dst, derr := os.Stat(diskPath); derr != nil || dst.IsDir() {
		info.ErrorCode = "missing_disk"
		info.Error = i18n.T(loc, "import.err.missing_disk", parsed.disk)
		return info
	}
	if usage, uerr := host.InspectDiskUsage(diskPath); uerr == nil {
		info.DiskVirtualBytes = usage.VirtualBytes
		info.DiskActualBytes = usage.ActualBytes
		if info.DiskFormat == "" {
			info.DiskFormat = usage.Format
		}
	}

	oc := parsed.opencore
	if oc == "" {
		oc = "opencore.qcow2"
	}
	if !filepath.IsAbs(oc) {
		oc = filepath.Join(dir, oc)
	}
	if st, err := os.Stat(oc); err == nil && !st.IsDir() {
		info.HasOpenCore = true
	}

	fwCode := parsed.firmwareCode
	if fwCode == "" {
		fwCode = "OVMF_CODE.fd"
	}
	if !filepath.IsAbs(fwCode) {
		fwCode = filepath.Join(dir, fwCode)
	}
	fwVars := parsed.firmwareVars
	if fwVars == "" {
		fwVars = "OVMF_VARS.fd"
	}
	if !filepath.IsAbs(fwVars) {
		fwVars = filepath.Join(dir, fwVars)
	}
	if st1, err1 := os.Stat(fwCode); err1 == nil && !st1.IsDir() {
		if st2, err2 := os.Stat(fwVars); err2 == nil && !st2.IsDir() {
			info.HasFirmware = true
		}
	}

	for _, relFile := range []string{".lemon-unr-macos", ".reims-go-macos"} {
		if b, rerr := os.ReadFile(filepath.Join(dir, relFile)); rerr == nil {
			if s := strings.TrimSpace(string(b)); s != "" {
				info.MacOSRelease = s
				break
			}
		}
	}
	info.HasLegacySidecars = hasPendingLegacySidecars(dir)
	info.Valid = true
	return info
}

// AnnotateImportConflicts checks info against existing registered VMs and fills
// AlreadyImported, ExistingName, NameTaken, and AvailableName.
func AnnotateImportConflicts(info *VMFolderInfo, existing []VMRegistryEntry) {
	if info == nil {
		return
	}
	taken := make(map[string]bool, len(existing))
	for _, e := range existing {
		taken[strings.ToLower(strings.TrimSpace(e.Name))] = true
		if info.Dir != "" && SameDirPath(e.Dir, info.Dir) {
			info.AlreadyImported = true
			info.ExistingName = e.Name
		}
	}
	base := info.SuggestedName
	if base == "" {
		base = "macos-imported"
	}
	if taken[strings.ToLower(base)] {
		info.NameTaken = true
		for i := 2; i < 1000; i++ {
			cand := fmt.Sprintf("%s-%d", base, i)
			if len(cand) > 64 {
				cand = fmt.Sprintf("%s-%d", base[:64-len(strconv.Itoa(i))-1], i)
			}
			if !taken[strings.ToLower(cand)] {
				info.AvailableName = cand
				break
			}
		}
	} else {
		info.NameTaken = false
		info.AvailableName = base
	}
}

type vmConfigSummary struct {
	name           string
	profile        string
	cpus           int
	memoryMiB      int
	disk           string
	diskFormat     string
	graphics       string
	resolution     string
	networkEnabled bool
	sshPort        int
	opencore       string
	firmwareCode   string
	firmwareVars   string
	diskController string
}

func parseVMConfigSummary(text string) vmConfigSummary {
	var s vmConfigSummary
	section := ""
	for _, rawLine := range strings.Split(text, "\n") {
		line := stripTOMLComment(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(strings.Trim(line, "[]")))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch section {
		case "":
			switch key {
			case "name":
				if str, ok := parseTOMLStringValue(val); ok {
					s.name = strings.TrimSpace(str)
				}
			case "profile":
				if str, ok := parseTOMLStringValue(val); ok {
					s.profile = strings.TrimSpace(str)
				}
			case "cpus":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					s.cpus = n
				}
			case "memory_mib":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					s.memoryMiB = n
				}
			case "disk":
				if str, ok := parseTOMLStringValue(val); ok {
					s.disk = strings.TrimSpace(str)
				}
			case "disk_format":
				if str, ok := parseTOMLStringValue(val); ok {
					s.diskFormat = strings.TrimSpace(str)
				}
			case "graphics":
				if str, ok := parseTOMLStringValue(val); ok {
					s.graphics = strings.TrimSpace(str)
				}
			}
		case "display":
			if key == "resolution" {
				if str, ok := parseTOMLStringValue(val); ok {
					s.resolution = strings.TrimSpace(str)
				}
			}
		case "network":
			switch key {
			case "enabled":
				s.networkEnabled = strings.EqualFold(val, "true")
			case "ssh_port":
				if n, err := strconv.Atoi(val); err == nil && n > 0 {
					s.sshPort = n
				}
			}
		case "q35":
			switch key {
			case "opencore":
				if str, ok := parseTOMLStringValue(val); ok {
					s.opencore = strings.TrimSpace(str)
				}
			case "firmware_code":
				if str, ok := parseTOMLStringValue(val); ok {
					s.firmwareCode = strings.TrimSpace(str)
				}
			case "firmware_vars":
				if str, ok := parseTOMLStringValue(val); ok {
					s.firmwareVars = strings.TrimSpace(str)
				}
			case "disk_controller":
				if str, ok := parseTOMLStringValue(val); ok {
					s.diskController = strings.TrimSpace(str)
				}
			}
		}
	}
	return s
}

func formatMemoryMiB(mib int) string {
	if mib <= 0 {
		return ""
	}
	if mib%1024 == 0 {
		return fmt.Sprintf("%dG", mib/1024)
	}
	return fmt.Sprintf("%dM", mib)
}

func suggestImportedVMName(configName, folderBase string) string {
	for _, raw := range []string{configName, folderBase} {
		cand := sanitizeVMNameCandidate(raw)
		if cand != "" && reVMName.MatchString(cand) {
			return cand
		}
	}
	return "macos-imported"
}

func sanitizeVMNameCandidate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteByte('-')
		}
	}
	s := strings.TrimLeft(b.String(), "._-")
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

func detectLooseDiskImage(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var fallback string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		low := strings.ToLower(name)
		if low == "opencore.qcow2" || strings.HasSuffix(low, "-tools.img") || strings.Contains(low, "helper") {
			continue
		}
		ext := filepath.Ext(low)
		if ext != ".qcow2" && ext != ".vmdk" && ext != ".raw" && ext != ".img" {
			continue
		}
		full := filepath.Join(dir, name)
		if low == "disk.qcow2" {
			return full
		}
		if fallback == "" {
			fallback = full
		}
	}
	return fallback
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
