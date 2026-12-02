package vmstart

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/plugin"
)

const (
	vmNestedVirtConfigFile = ".lemon-unr-nested-virt.json"
	KeyNestedVirt          = "nested-virt"
	nestedVirtProperty     = "driver=x86_64-cpu,property=vmx,value=on"
)

// VMNestedVirtConfig is persisted per VM in <vmDir>/.lemon-unr-nested-virt.json.
// The switch belongs to the VM; QEMU receives the corresponding `-global` flag
// at each cold start via the arg ledger.
type VMNestedVirtConfig struct {
	Enabled bool `json:"enabled"`
}

// ReadVMNestedVirt loads <vmDir>/.lemon-unr-nested-virt.json. A VM without the
// file has the switch off. A damaged/unreadable file returns an error so the VM
// never silently ignores an enabled switch.
func ReadVMNestedVirt(vmDir string) (VMNestedVirtConfig, error) {
	if strings.TrimSpace(vmDir) == "" {
		return VMNestedVirtConfig{}, nil
	}
	path := filepath.Join(vmDir, vmNestedVirtConfigFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return VMNestedVirtConfig{}, nil
	}
	if err != nil {
		return VMNestedVirtConfig{}, err
	}
	var cfg VMNestedVirtConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return VMNestedVirtConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// SaveVMNestedVirt persists the switch; disabling removes the sidecar file.
func SaveVMNestedVirt(vmDir string, cfg VMNestedVirtConfig) error {
	if strings.TrimSpace(vmDir) == "" {
		return errors.New("VM directory is empty")
	}
	dst := filepath.Join(vmDir, vmNestedVirtConfigFile)
	if !cfg.Enabled {
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(vmDir, vmNestedVirtConfigFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// AppendNestedVirtIntent adds or clears the managed VMX QEMU argument fragment
// according to the VM's persisted nested-virtualization switch and host WHPX
// capabilities.
func AppendNestedVirtIntent(in *plugin.StartIntent, locale i18n.Locale, vmDir, userArgs string, rep host.Report) {
	in.ClearKeys = append(in.ClearKeys, KeyNestedVirt)
	cfg, err := ReadVMNestedVirt(vmDir)
	if err != nil {
		in.Warnings = append(in.Warnings, i18n.NewCodedError(locale, "E_NESTED_VMX_CONFIG", "vmstart.nested_vmx.invalid", nil, err).Error())
		return
	}
	if !cfg.Enabled {
		return
	}
	if !rep.WHPXCaps.NestedVMX || rep.NeedsColdRebootWorkaround || strings.Contains(userArgs, "kernel-irqchip=off") {
		in.Warnings = append(in.Warnings, i18n.T(locale, "vmstart.nested_vmx.unavailable"))
		return
	}
	if strings.Contains(userArgs, "-global "+nestedVirtProperty) || strings.Contains(userArgs, "-global '"+nestedVirtProperty+"'") {
		return
	}
	in.Args = append(in.Args, plugin.ArgFragment{
		PluginID: in.PluginID,
		Key:      KeyNestedVirt,
		Tokens:   []string{"-global", nestedVirtProperty},
		Builtin:  true,
		Priority: 90,
	})
}
