package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) collectExistingVMEntries(ctx context.Context, xdgConfigDir string) []reims.VMRegistryEntry {
	entries, _ := reims.ReadVMsRegistry(xdgConfigDir)
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		seen[strings.ToLower(strings.TrimSpace(e.Name))] = true
	}
	if c, err := a.client(); err == nil {
		if list, lerr := c.List(ctx); lerr == nil {
			for _, vm := range list {
				key := strings.ToLower(strings.TrimSpace(vm.Name))
				if !seen[key] {
					seen[key] = true
					entries = append(entries, reims.VMRegistryEntry{Name: vm.Name, Dir: vm.Dir})
				}
			}
		}
	}
	return entries
}

// InspectVMFolder inspects a user-selected directory to verify it holds an
// existing reims-ctl / Lemon-UNR VM (vm.toml + disk image) and checks for
// registration or name collisions against currently managed VMs.
func (a *App) InspectVMFolder(dir string) reims.VMFolderInfo {
	loc := a.locale()
	a.mu.Lock()
	cfgCopy := *a.cfg
	a.mu.Unlock()

	info := reims.InspectVMFolder(dir, loc)
	existing := a.collectExistingVMEntries(a.baseCtx(), cfgCopy.XDGConfigDir())
	reims.AnnotateImportConflicts(&info, existing)
	return info
}

// ImportVMFolder registers an existing VM folder (containing vm.toml and its
// disk/OpenCore files) in place inside reims-ctl's vms.toml registry, migrates
// any legacy `.reims-go-*` sidecar files to `.lemon-unr-*`, and verifies the
// VM via `reims-ctl show` (rolling back on error).
func (a *App) ImportVMFolder(dir, name string) (string, error) {
	loc := a.locale()
	a.mu.Lock()
	cfgCopy := *a.cfg
	a.mu.Unlock()

	c, err := a.client()
	if err != nil {
		return "", err
	}
	ctx := a.baseCtx()

	finalName, err := importVMFolderCore(ctx, cfgCopy.XDGConfigDir(), dir, name, loc, a.collectExistingVMEntries(ctx, cfgCopy.XDGConfigDir()), func(ctx context.Context, vmName string) error {
		_, showErr := c.Show(ctx, vmName)
		return showErr
	}, func(msg string) {
		a.emitLog(strings.TrimSpace(name), msg)
	})
	if err != nil {
		return "", err
	}

	a.emitLog(finalName, fmt.Sprintf("Imported existing VM %s from %s", finalName, filepath.Clean(strings.TrimSpace(dir))))
	a.wakePoll()
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return finalName, nil
}

func importVMFolderCore(
	ctx context.Context,
	xdgConfigDir string,
	dir string,
	name string,
	loc i18n.Locale,
	existing []reims.VMRegistryEntry,
	verify func(ctx context.Context, vmName string) error,
	logFn func(string),
) (string, error) {
	info := reims.InspectVMFolder(dir, loc)
	reims.AnnotateImportConflicts(&info, existing)

	if !info.Valid {
		msg := info.Error
		if msg == "" {
			msg = i18n.T(loc, "import.err.invalid_vm_toml")
		}
		return "", i18n.NewCodedError(loc, "E_VM_IMPORT_INVALID", "import.err.wrap", i18n.Vars{"detail": msg}, nil)
	}
	if info.AlreadyImported {
		return "", i18n.NewCodedError(loc, "E_VM_IMPORT_DUPLICATE_DIR", "import.err.already_imported", i18n.Vars{"name": info.ExistingName}, nil)
	}

	finalName := strings.TrimSpace(name)
	if finalName == "" {
		finalName = info.AvailableName
		if finalName == "" {
			finalName = info.SuggestedName
		}
	}
	for _, iss := range reims.ValidateCreateLocalized(reims.CreateOpts{Name: finalName, CPUs: max(info.CPUs, 1), Memory: info.Memory}, host.Report{}, loc) {
		if iss.Field == "name" {
			return "", i18n.NewCodedError(loc, "E_VM_IMPORT_INVALID_NAME", "validate."+iss.Code, i18n.Vars{"name": finalName}, nil)
		}
	}
	for _, e := range existing {
		if strings.EqualFold(strings.TrimSpace(e.Name), finalName) {
			return "", i18n.NewCodedError(loc, "E_VM_NAME_TAKEN", "validate.name_taken", i18n.Vars{"name": finalName}, nil)
		}
	}

	var rollbackConfig func()
	if info.ConfigName != "" && info.ConfigName != finalName {
		rb, _, uerr := reims.UpdateVMConfigName(info.Dir, finalName)
		if uerr != nil {
			return "", fmt.Errorf("update vm.toml name: %w", uerr)
		}
		rollbackConfig = rb
	}

	rollbackReg, err := reims.RegisterVMFolder(xdgConfigDir, finalName, info.Dir)
	if err != nil {
		if rollbackConfig != nil {
			rollbackConfig()
		}
		return "", err
	}

	if verify != nil {
		if verr := verify(ctx, finalName); verr != nil {
			rollbackReg()
			if rollbackConfig != nil {
				rollbackConfig()
			}
			return "", i18n.NewCodedError(loc, "E_VM_IMPORT_VERIFY", "import.err.verify_failed", i18n.Vars{"detail": verr.Error()}, verr)
		}
	}

	adopted := reims.AdoptLegacySidecars(info.Dir)
	if len(adopted) > 0 && logFn != nil {
		logFn(fmt.Sprintf("Adopted %d legacy config file(s) for %s: %s", len(adopted), finalName, strings.Join(adopted, ", ")))
	}
	if driver.ReadOwnerDriver(info.Dir) == "" {
		_ = driver.WriteOwnerDriver(info.Dir, builtin.IDDriverReimsMacOS)
	}
	return finalName, nil
}
