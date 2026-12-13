package reims

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/host"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

type relocatedVMConfig struct {
	Disk string
	Q35  struct {
		Installer    string
		OpenCore     string
		FirmwareCode string
		FirmwareVars string
	}
	VMApple struct {
		Aux string
	}
	GPU struct {
		DriverFile string
	}
	ExtraArgs []string
	ExtraEnv  map[string]string
}

type relocationTools struct {
	cfg   *config.Config
	reims *rt.Installed
}

func (tools *relocationTools) activeReims() (*rt.Installed, error) {
	if tools.reims != nil {
		return tools.reims, nil
	}
	active, err := rt.ResolveActive(tools.cfg)
	tools.reims = active
	return active, err
}

// PrepareRelocatedVMs updates the target registry before using it for ctl
// commands. A custom registry or an external VM must never receive writes.
func PrepareRelocatedVMs(ctx context.Context, source string, cfg *config.Config, move func(string) string) error {
	return (&relocationTools{cfg: cfg}).prepareVMs(ctx, source, move)
}

func (tools *relocationTools) prepareVMs(ctx context.Context, source string, move func(string) string) error {
	cfg := tools.cfg
	for _, key := range []string{"REIMS_CTL_CONFIG_DIR", "REIMS_CTL_DATA_DIR"} {
		if os.Getenv(key) != "" {
			return fmt.Errorf("clear %s before moving the data folder", key)
		}
	}
	if _, err := RelocateRegisteredVMs(cfg.DataRoot, source); err != nil {
		return err
	}
	if err := relocateDeferredVMs(filepath.Join(registryDirForDataRoot(cfg.DataRoot), "migrations.toml"), move); err != nil {
		return err
	}
	vms, err := ListRegisteredVMs(cfg.DataRoot)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, vm := range vms {
		if seen[vm.Name] {
			return fmt.Errorf("duplicate VM registration: %s", vm.Name)
		}
		seen[vm.Name] = true
	}
	for _, vm := range vms {
		rel, copied := config.RelativeDataPath(cfg.DataRoot, vm.Dir)
		oldDir := vm.Dir
		if copied {
			oldDir = filepath.Join(source, rel)
		}
		if err := tools.prepareVM(ctx, vm.Name, oldDir, vm.Dir, copied, move); err != nil {
			return fmt.Errorf("%s: %w", vm.Name, err)
		}
	}
	return nil
}

func parseTOMLStringArray(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return nil, false
	}
	inner := s[1 : len(s)-1]
	var out []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\r' || inner[i] == '\n' || inner[i] == ',') {
			i++
		}
		if i >= len(inner) {
			break
		}
		if inner[i] == '#' {
			for i < len(inner) && inner[i] != '\n' {
				i++
			}
			continue
		}
		quote := inner[i]
		if quote != '\'' && quote != '"' {
			return nil, false
		}
		start := i
		i++
		escaped := false
		for i < len(inner) {
			c := inner[i]
			if quote == '"' && escaped {
				escaped = false
				i++
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				i++
				continue
			}
			if c == quote {
				i++
				break
			}
			i++
		}
		val, ok := parseTOMLStringValue(inner[start:i])
		if !ok {
			return nil, false
		}
		out = append(out, val)
	}
	return out, true
}

func parseRelocatedVMConfig(raw []byte) (relocatedVMConfig, error) {
	var cfg relocatedVMConfig
	cfg.ExtraEnv = make(map[string]string)
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	section := ""
	for i := 0; i < len(lines); i++ {
		line := stripTOMLComment(lines[i])
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		rawKey := strings.TrimSpace(k)
		if unq, uok := parseTOMLStringValue(rawKey); uok {
			rawKey = unq
		}
		key := strings.ToLower(rawKey)
		val := strings.TrimSpace(v)
		if strings.HasPrefix(val, "[") && !strings.HasSuffix(val, "]") {
			var b strings.Builder
			b.WriteString(val)
			for i+1 < len(lines) {
				i++
				next := stripTOMLComment(lines[i])
				b.WriteByte('\n')
				b.WriteString(next)
				if strings.HasSuffix(next, "]") {
					break
				}
			}
			val = b.String()
		}
		switch section {
		case "":
			switch key {
			case "disk":
				if s, ok := parseTOMLStringValue(val); ok {
					cfg.Disk = s
				}
			case "extra_args":
				if arr, ok := parseTOMLStringArray(val); ok {
					cfg.ExtraArgs = arr
				}
			}
		case "q35":
			if s, ok := parseTOMLStringValue(val); ok {
				switch key {
				case "installer":
					cfg.Q35.Installer = s
				case "opencore":
					cfg.Q35.OpenCore = s
				case "firmware_code":
					cfg.Q35.FirmwareCode = s
				case "firmware_vars":
					cfg.Q35.FirmwareVars = s
				}
			}
		case "vmapple":
			if key == "aux" {
				if s, ok := parseTOMLStringValue(val); ok {
					cfg.VMApple.Aux = s
				}
			}
		case "gpu":
			if key == "driver_file" {
				if s, ok := parseTOMLStringValue(val); ok {
					cfg.GPU.DriverFile = s
				}
			}
		case "extra_env":
			if s, ok := parseTOMLStringValue(val); ok {
				cfg.ExtraEnv[rawKey] = s
			}
		}
	}
	return cfg, nil
}

func relocateDeferredVMs(path string, move func(string) string) error {
	raw, err := readVMMetadata(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	content := strings.ReplaceAll(string(raw), "\r\n", "\n")
	lines := strings.Split(content, "\n")
	section := ""
	changed := false
	for i := 0; i < len(lines); i++ {
		line := stripTOMLComment(lines[i])
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		if section != "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "deferred") {
			continue
		}
		startLine := i
		val := strings.TrimSpace(v)
		if strings.HasPrefix(val, "[") && !strings.HasSuffix(val, "]") {
			var b strings.Builder
			b.WriteString(val)
			for i+1 < len(lines) {
				i++
				next := stripTOMLComment(lines[i])
				b.WriteByte('\n')
				b.WriteString(next)
				if strings.HasSuffix(next, "]") {
					break
				}
			}
			val = b.String()
		}
		arr, ok := parseTOMLStringArray(val)
		if !ok {
			continue
		}
		arrChanged := false
		quoted := make([]string, len(arr))
		for idx, item := range arr {
			next := move(item)
			if next != item {
				arrChanged = true
			}
			quoted[idx] = strconv.Quote(next)
		}
		if arrChanged {
			replacement := "deferred = [" + strings.Join(quoted, ", ") + "]"
			lines = append(lines[:startLine], append([]string{replacement}, lines[i+1:]...)...)
			changed = true
			break
		}
	}
	if !changed {
		return nil
	}
	return writeFileAtomic(path, []byte(strings.Join(lines, "\n")), 0o600)
}

func (tools *relocationTools) prepareVM(ctx context.Context, name, oldDir, dir string, copied bool, move func(string) string) error {
	cfg := tools.cfg
	raw, err := readVMMetadata(filepath.Join(dir, "vm.toml"))
	if err != nil {
		return err
	}
	vm, err := parseRelocatedVMConfig(raw)
	if err != nil {
		return err
	}
	for _, path := range []string{vm.Disk, vm.Q35.OpenCore, vm.Q35.FirmwareCode, vm.Q35.FirmwareVars, vm.VMApple.Aux} {
		if path == "" || IsWindowsRawDevicePath(path) || (!filepath.IsAbs(path) && filepath.IsLocal(path)) {
			continue
		}
		old, current := resolveVMFile(oldDir, path), resolveVMFile(dir, path)
		if !samePathString(move(old), current) {
			return fmt.Errorf("the runtime cannot relocate this VM's disk or firmware path: %s", path)
		}
	}
	if vm.Disk != "" && !IsWindowsRawDevicePath(vm.Disk) {
		oldDisk, disk := resolveVMFile(oldDir, vm.Disk), resolveVMFile(dir, vm.Disk)
		if err := tools.relocateBackingChain(ctx, oldDisk, disk, move); err != nil {
			return err
		}
	}
	installerPath := vm.Q35.Installer
	if installerPath != "" {
		old, current := resolveVMFile(oldDir, installerPath), resolveVMFile(dir, installerPath)
		desired := move(old)
		if !samePathString(desired, current) && (filepath.IsAbs(installerPath) || !filepath.IsLocal(installerPath)) {
			installerPath = desired
		}
	}
	opts := vm.relocatedOptions(name, move)
	if !HasCtlSetChanges(opts) && installerPath == vm.Q35.Installer {
		return nil
	}
	if !copied {
		return fmt.Errorf("this external VM still uses files in the old data folder")
	}
	active, err := tools.activeReims()
	if err != nil {
		return err
	}
	client := NewClient(cfg, *active)
	if err := os.MkdirAll(cfg.TempDir(), 0o755); err != nil {
		return err
	}
	private, err := os.MkdirTemp(cfg.TempDir(), "relocate-vm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(private)
	// Scope reims-ctl to this single copied VM and suppress registry-wide upgrades.
	registry := fmt.Sprintf("[[vm]]\nname = %s\ndir = %s\n", strconv.Quote(name), strconv.Quote(dir))
	if err := os.WriteFile(filepath.Join(private, "vms.toml"), []byte(registry), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(private, "migrations.toml"), []byte("done = 4294967295\n"), 0o600); err != nil {
		return err
	}
	client.Env = append(client.Env, "REIMS_CTL_CONFIG_DIR="+private, "REIMS_CTL_DATA_DIR="+filepath.Join(cfg.XDGDataDir(), "reims-ctl"))
	if HasCtlSetChanges(opts) {
		if err := client.Set(ctx, opts, io.Discard, io.Discard); err != nil {
			return fmt.Errorf("relocate VM settings: %w", err)
		}
	}
	if installerPath != vm.Q35.Installer {
		return client.Insert(ctx, name, installerPath, io.Discard, io.Discard)
	}
	return nil
}

func resolveVMFile(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

func (vm relocatedVMConfig) relocatedOptions(name string, move func(string) string) SetOpts {
	opts := SetOpts{Name: name}
	if RelocateArgs(vm.ExtraArgs, move) {
		args := JoinShellArgs(vm.ExtraArgs)
		opts.ExtraArgs = &args
	}
	for key, value := range vm.ExtraEnv {
		if path := move(value); path != value {
			opts.Env = append(opts.Env, key+"="+path)
		}
	}
	sort.Strings(opts.Env)
	if path := move(vm.GPU.DriverFile); path != vm.GPU.DriverFile {
		opts.GPU = path
	}
	return opts
}

// RelocateArgs updates paths in decoded QEMU arguments without changing argument boundaries.
func RelocateArgs(args []string, move func(string) string) bool {
	changed := false
	for i, arg := range args {
		if next := relocateArg(arg, move); next != arg {
			args[i] = next
			changed = true
		}
	}
	return changed
}

// RelocateArgToken keeps the ledger's shell quoting valid when a moved path
// gains or loses spaces.
func RelocateArgToken(arg string, move func(string) string) string {
	word := arg
	if len(arg) >= 2 && (arg[0] == '"' || arg[0] == '\'') && arg[len(arg)-1] == arg[0] {
		word = arg[1 : len(arg)-1]
	}
	if next := relocateArg(word, move); next != word {
		return quoteQEMUArgIfNeeded(next)
	}
	return arg
}

func relocateArg(arg string, move func(string) string) string {
	if next := move(arg); next != arg {
		return filepath.ToSlash(next)
	}
	fields := qemuFields(arg)
	changed := false
	for i, field := range fields {
		prefix, value, ok := strings.Cut(field, "=")
		if ok {
			prefix += "="
		} else if value, ok = strings.CutPrefix(field, "unix:"); ok {
			prefix = "unix:"
		} else {
			continue
		}
		path := strings.ReplaceAll(value, "\x00", ",")
		if next := move(path); next != path {
			fields[i] = prefix + strings.ReplaceAll(filepath.ToSlash(next), ",", "\x00")
			changed = true
		}
	}
	if !changed {
		return arg
	}
	return strings.ReplaceAll(strings.Join(fields, ","), "\x00", ",,")
}

// RelocateBackingChain follows the source chain and rewrites only links on
// verified copies. Rebase changes the header while preserving disk snapshots.
func RelocateBackingChain(ctx context.Context, cfg *config.Config, oldDisk, disk string, move func(string) string) error {
	return (&relocationTools{cfg: cfg}).relocateBackingChain(ctx, oldDisk, disk, move)
}

func (tools *relocationTools) relocateBackingChain(ctx context.Context, oldDisk, disk string, move func(string) string) error {
	seen := map[string]bool{}
	for !seen[oldDisk] {
		seen[oldDisk] = true
		oldBacking, linked, err := host.ReadQCOW2BackingPath(oldDisk)
		if !linked && (errors.Is(err, os.ErrNotExist) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
			return nil
		}
		if err != nil || !linked {
			return err
		}
		backing := move(oldBacking)
		current, _, err := host.ReadQCOW2BackingPath(disk)
		if err != nil {
			return err
		}
		if !samePathString(current, backing) {
			_, copied := config.RelativeDataPath(tools.cfg.DataRoot, disk)
			if !copied || samePathString(oldDisk, disk) || !samePathString(move(oldDisk), disk) {
				return fmt.Errorf("external disk %s uses a backing file in the old data folder", disk)
			}
			if err := tools.changeBackingPath(ctx, disk, backing); err != nil {
				return err
			}
		}
		oldDisk, disk = oldBacking, backing
	}
	return fmt.Errorf("cyclic backing chain at %s", disk)
}

func (tools *relocationTools) changeBackingPath(ctx context.Context, disk, backing string) error {
	cfg := tools.cfg
	active, err := tools.activeReims()
	if err != nil {
		if active, err = rt.ResolveForKind(cfg, rt.KindQemuVirtio); err != nil {
			return err
		}
	}
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, active.QemuImgPath(), args...)
		configureCmd(cmd)
		cmd.Env = rt.BuildChildEnv(cfg, *active)
		return cmd.Output()
	}
	raw, err := run("info", "--output=json", backing)
	if err != nil {
		return fmt.Errorf("inspect backing image %s: %w", backing, err)
	}
	var info struct{ Format string }
	if err := json.Unmarshal(raw, &info); err != nil {
		return err
	}
	if _, err := run("rebase", "-u", "-f", "qcow2", "-F", info.Format, "-b", backing, disk); err != nil {
		return fmt.Errorf("relocate backing image for %s: %w", disk, err)
	}
	current, linked, err := host.ReadQCOW2BackingPath(disk)
	if err != nil {
		return err
	}
	if !linked || !samePathString(current, backing) {
		return fmt.Errorf("backing path was not updated for %s", disk)
	}
	return nil
}
