package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/datamigrate"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/i18n"
)

func (a *App) requireWritableDataRoot() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.requireWritableDataRootLocked()
}

func (a *App) requireWritableDataRootLocked() error {
	rawLoc := i18n.Auto
	root := ""
	if a.cfg != nil {
		rawLoc = a.cfg.Locale
		root = strings.TrimSpace(a.cfg.DataRoot)
	}
	loc := i18n.EffectiveLocale(rawLoc)
	if a.migratingData {
		return config.MigrationBusy(loc)
	}
	if a.needsSetup || root == "" {
		return i18n.NewCodedError(loc, "E_DATAROOT_SETUP", "err.dataroot.needs_setup", nil, nil)
	}
	return nil
}

func (a *App) beginDataRootMigration(target string) ([]reims.VMListItem, func(), error) {
	loc := a.locale()
	releaseLocation, err := config.LockForMigration(loc)
	if err != nil {
		return nil, nil, err
	}
	locationPath := config.LocationPath()
	if locationPath != "" {
		if err := osMkdirAllForDir(locationPath); err != nil {
			releaseLocation()
			return nil, nil, err
		}
		if err := writable(filepath.Dir(locationPath)); err != nil {
			releaseLocation()
			return nil, nil, err
		}
	}
	a.mu.Lock()
	sourceRoot := a.cfg.DataRoot
	a.mu.Unlock()
	busy := i18n.NewCodedError(loc, "E_DATAROOT_BUSY", "err.dataroot.in_use", nil, nil)
	releaseFolders, err := datamigrate.LockFolders(sourceRoot, target, busy)
	if err != nil {
		releaseLocation()
		if errors.Is(err, datamigrate.ErrOverlappingRoots) || errors.Is(err, datamigrate.ErrTargetNotEmpty) {
			err = dataRootMoveError(loc, false, err)
		}
		return nil, nil, err
	}
	release := func() {
		releaseFolders()
		releaseLocation()
	}
	if err := a.checkDataRootSwitch(loc); err != nil {
		release()
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
	defer cancel()
	vms, err := a.listVMsInternal(ctx)
	if err != nil && !errors.Is(err, errRuntimeNotInstalledPlaceholder) {
		// When no runtime is installed yet, macOS VMs may not be queryable via reims-ctl;
		// check registered VM PIDs or non-macOS VMs if available.
		a.mu.Lock()
		cfgCopy := *a.cfg
		a.mu.Unlock()
		if _, activeErr := resolveActiveRuntimeQuick(&cfgCopy); activeErr == nil {
			release()
			return nil, nil, i18n.NewCodedError(loc, "E_DATAROOT_VM_INVENTORY", "err.dataroot.inventory", nil, err)
		}
	}
	for _, vm := range vms {
		if vm.State != "stopped" && vm.State != "suspended" {
			release()
			return nil, nil, i18n.NewCodedError(loc, "E_DATAROOT_BUSY_VMS", "err.dataroot.vm_not_stopped", i18n.Vars{"name": vm.Name}, nil)
		}
	}
	return vms, release, nil
}
