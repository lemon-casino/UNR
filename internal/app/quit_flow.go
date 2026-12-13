package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/i18n"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) beginVMStart() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.migratingData {
		return config.MigrationBusy(i18n.EffectiveLocale(a.cfg.Locale))
	}
	if a.quitMode != "" || a.allowQuit {
		return errors.New(i18n.T(a.cfg.Locale, "quitInProgress"))
	}
	a.vmStarts.Add(1)
	return nil
}

// QuitApp exits the desktop app and leaves its guests running.
func (a *App) QuitApp() {
	_ = a.quitApp(false)
}

// finishUpdateQuit atomically transitions a reserved "update" quit into a real
// app exit so concurrent operations cannot slip in between and block shutdown.
func (a *App) finishUpdateQuit() {
	a.mu.Lock()
	if a.quitMode == "update" {
		a.quitMode = ""
	}
	if a.allowQuit || a.quitMode != "" {
		a.mu.Unlock()
		return
	}
	a.allowQuit = true
	a.mu.Unlock()
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx)
	}
}

// ForceQuitApp powers off all running guests before exiting.
func (a *App) ForceQuitApp() error {
	return a.quitApp(true)
}

func (a *App) quitApp(force bool) error {
	a.mu.Lock()
	if a.migratingData {
		loc := i18n.EffectiveLocale(a.cfg.Locale)
		a.mu.Unlock()
		return config.MigrationBusy(loc)
	}
	if a.allowQuit || a.quitMode != "" {
		a.mu.Unlock()
		return nil
	}
	if force {
		a.quitMode = "force"
		a.mu.Unlock()
		a.emitStateChanged()
		a.vmStarts.Wait()
		err := a.forceStopRunningVMs(a.baseCtx())
		a.mu.Lock()
		if err != nil {
			a.quitMode = ""
			a.mu.Unlock()
			a.emitStateChanged()
			return err
		}
	}
	a.allowQuit = true
	a.mu.Unlock()
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx)
	}
	return nil
}

func (a *App) forceStopRunningVMs(ctx context.Context) error {
	c, err := a.client()
	if err != nil {
		// A fresh installation can quit before its first runtime is installed.
		a.mu.Lock()
		cfg := *a.cfg
		a.mu.Unlock()
		_, registryErr := os.Stat(filepath.Join(cfg.XDGConfigDir(), "reims-ctl", "vms.toml"))
		dirs, dirErr := os.ReadDir(filepath.Join(cfg.XDGDataDir(), "reims-ctl", "vms"))
		if os.IsNotExist(registryErr) && (os.IsNotExist(dirErr) || (dirErr == nil && len(dirs) == 0)) {
			return nil
		}
		return err
	}
	return stopListedVMs(ctx, c.Locale, c.List, func(ctx context.Context, name string) error {
		return a.stopVM(ctx, c, name, "--force")
	})
}

const quitVMTimeout = 10 * time.Second

func stopListedVMs(ctx context.Context, loc i18n.Locale, list func(context.Context) ([]reims.VMListItem, error), stop func(context.Context, string) error) error {
	stopped := make(map[string]bool)
	for {
		listCtx, cancel := context.WithTimeout(ctx, quitVMTimeout)
		vms, err := list(listCtx)
		cancel()
		if err != nil {
			return err
		}
		var next string
		for _, vm := range vms {
			if vm.State == "running" {
				if stopped[vm.Name] {
					return errors.New(i18n.M(loc, "err.quit.stop_failed", i18n.Vars{"name": vm.Name}))
				}
				if next == "" {
					next = vm.Name
				}
			}
		}
		if next == "" {
			return nil
		}
		stopCtx, cancel := context.WithTimeout(ctx, quitVMTimeout)
		err = stop(stopCtx, next)
		ctxErr := stopCtx.Err()
		cancel()
		if errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return errors.New(i18n.M(loc, "err.quit.timeout", i18n.Vars{"name": next}))
		}
		if err != nil {
			return errors.New(i18n.M(loc, "err.quit.stop_failed", i18n.Vars{"name": next}))
		}
		stopped[next] = true
	}
}
