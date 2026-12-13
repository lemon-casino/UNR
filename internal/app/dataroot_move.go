package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/datamigrate"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/installer"
	"github.com/lemon-casino/UNR/internal/qmp"
	rt "github.com/lemon-casino/UNR/internal/runtime"
	"github.com/lemon-casino/UNR/internal/version"
)

var errRuntimeNotInstalledPlaceholder = errors.New("no active runtime")

func osMkdirAllForDir(filePath string) error {
	return os.MkdirAll(filepath.Dir(filePath), 0o755)
}

func resolveActiveRuntimeQuick(cfg *config.Config) (*rt.Installed, error) {
	return rt.ResolveActive(cfg)
}

func migrationPercent(done, total int64) float64 {
	if total <= 0 {
		return -1
	}
	if done >= total {
		return 100
	}
	if done <= 0 {
		return 0
	}
	return float64(done) * 100 / float64(total)
}

// MigrateDataRoot moves the current data folder's managed contents into an
// empty destination directory, updates internal VM/backing/plugin references,
// switches the active data root, and cleans migrated source files.
func (a *App) MigrateDataRoot(dir string) error {
	err := a.migrateDataRoot(dir, host.SyncQEMUASLR)
	if err == nil {
		return nil
	}
	a.emitLog("app", "Data folder migration failed: "+err.Error())
	var coded *i18n.CodedError
	var pathErr *os.PathError
	if !errors.As(err, &coded) && (errors.As(err, &pathErr) || errors.Is(err, os.ErrPermission)) {
		return errors.New(i18n.T(a.locale(), "err.dataroot.move_start"))
	}
	return err
}

func (a *App) migrateDataRoot(dir string, syncPolicy func(context.Context, string, string) error) (err error) {
	loc := a.locale()
	if !a.selectionMu.TryLock() {
		return i18n.NewCodedError(loc, "E_DATAROOT_IN_USE", "err.dataroot.in_use", nil, nil)
	}
	defer a.selectionMu.Unlock()
	if err := a.requireWritableDataRoot(); err != nil {
		return err
	}
	dir = strings.TrimSpace(dir)
	if err := validateDataRoot(dir, loc); err != nil {
		return err
	}
	dir = filepath.Clean(dir)
	for _, key := range []string{"LEMON_UNR_DATA_ROOT", "REIMS_CTL_CONFIG_DIR", "REIMS_CTL_DATA_DIR"} {
		if os.Getenv(key) != "" {
			return i18n.NewCodedError(loc, "E_DATAROOT_OVERRIDE", "err.dataroot.override", i18n.Vars{"name": key}, nil)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	vms, release, err := a.beginDataRootMigration(dir)
	if err != nil {
		return err
	}
	defer release()
	// Let an already-authorized preference write finish before taking the snapshot.
	a.configMu.Lock()
	a.mu.Lock()
	prev := *a.cfg
	quitting := a.allowQuit || a.quitMode != ""
	a.migratingData = !quitting
	a.mu.Unlock()
	a.configMu.Unlock()
	if quitting {
		return errors.New(i18n.T(loc, "quitInProgress"))
	}
	a.vmStarts.Wait()
	var taskID string
	var switched bool
	defer func() {
		a.mu.Lock()
		a.migratingData = false
		a.mu.Unlock()
		if taskID == "" {
			return
		}
		if switched {
			a.mu.Lock()
			a.nativeAspectLocks = nil
			a.aspectLockResolutions = nil
			a.mu.Unlock()
			a.resetDataRootCaches()
		}
		a.reloadPlugins()
		a.syncFullscreenHotkeyTargets()
		a.syncAspectLockTargets()
		a.wakePoll()
		tasks.finish(taskID, "", err)
		a.emitStateChanged()
	}()
	ctx := a.baseCtx()
	unlockRuntime, err := rt.LockRuntimeTree(ctx, prev.RuntimesDir())
	if err != nil {
		return err
	}
	defer unlockRuntime()
	if err := rt.RefreshSelection(&prev); err != nil {
		return err
	}
	roots := a.migrationVMRoots(prev.DataRoot, vms)
	for _, task := range tasks.list() {
		if task.Status == TaskRunning {
			return i18n.NewCodedError(loc, "E_DATAROOT_BUSY_TASKS", "err.dataroot.busy_tasks", nil, nil)
		}
	}
	a.ensureTaskEmitter()
	taskID = tasks.start("data-root-migrate", dir, "", nil)
	a.mu.Lock()
	hasPlugins := a.pluginMgr != nil
	a.mu.Unlock()
	if hasPlugins {
		a.shutdownPlugins()
	}
	switched, err = datamigrate.Relocate(prev.DataRoot, dir, func() error {
		return a.activateMigratedDataRoot(ctx, &prev, dir, syncPolicy)
	}, func(done, total int64) {
		tasks.update(taskID, installer.Update{
			Kind:    installer.KindProgress,
			Done:    done,
			Total:   total,
			Percent: migrationPercent(done, total),
		})
	}, roots...)
	return dataRootMoveError(loc, switched, err)
}

func (a *App) migrationVMRoots(source string, vms []reims.VMListItem) []string {
	var roots []string
	for _, vm := range vms {
		if vm.Dir == "" {
			continue
		}
		if rel, ok := config.RelativeDataPath(source, vm.Dir); ok && rel != "." {
			roots = append(roots, rel)
		}
	}
	if regVMs, err := reims.ListRegisteredVMs(source); err == nil {
		for _, vm := range regVMs {
			if rel, ok := config.RelativeDataPath(source, vm.Dir); ok && rel != "." {
				roots = append(roots, rel)
			}
		}
	}
	return roots
}

func (a *App) activateMigratedDataRoot(ctx context.Context, prev *config.Config, dir string, syncPolicy func(context.Context, string, string) error) error {
	next := *prev
	next.DataRoot = dir
	if _, err := datamigrate.Run(dir, version.Version); err != nil {
		return err
	}
	if err := datamigrate.PrepareRelocation(ctx, prev.DataRoot, &next); err != nil {
		return err
	}
	release, err := rt.LockSelection(ctx, next.RuntimesDir())
	if err != nil {
		return err
	}
	defer release()
	restore, err := a.moveDataRootASLR(ctx, prev, &next, true, syncPolicy)
	if err != nil {
		return err
	}
	if err := rt.SavePreferences(&next); err != nil {
		return errors.Join(err, restore())
	}
	if err := config.SaveLocation(dir); err != nil {
		return errors.Join(err, restore())
	}
	a.mu.Lock()
	a.cfg = &next
	a.syncGitHubMirrorLocked()
	if a.guestTools != nil {
		a.guestTools.SetHostDNSConfig(a.hostDNSConfigLocked())
	}
	a.mu.Unlock()
	qmp.SetRuntimeTempDir(next.TempDir())
	a.syncClipboardStagingDir()

	appUpdateReady.Lock()
	if rel, ok := config.RelativeDataPath(prev.DataRoot, appUpdateReady.path); ok {
		appUpdateReady.path = filepath.Join(dir, rel)
	}
	appUpdateReady.Unlock()
	return nil
}

func dataRootMoveError(loc i18n.Locale, switched bool, err error) error {
	var coded *i18n.CodedError
	switch {
	case err == nil:
		return nil
	case switched:
		return i18n.NewCodedError(loc, "E_DATAROOT_CLEANUP", "err.dataroot.cleanup", nil, err)
	case errors.Is(err, datamigrate.ErrOverlappingRoots):
		return i18n.NewCodedError(loc, "E_DATAROOT_OVERLAP", "err.dataroot.overlap", nil, nil)
	case errors.Is(err, datamigrate.ErrTargetNotEmpty):
		return i18n.NewCodedError(loc, "E_DATAROOT_NOT_EMPTY", "err.dataroot.not_empty", nil, nil)
	case errors.Is(err, datamigrate.ErrSparseUnsupported):
		return i18n.NewCodedError(loc, "E_DATAROOT_SPARSE_UNSUPPORTED", "err.dataroot.sparse_unsupported", nil, err)
	case errors.As(err, &coded):
		return err
	default:
		return i18n.NewCodedError(loc, "E_DATAROOT_MOVE", "err.dataroot.move", nil, err)
	}
}
