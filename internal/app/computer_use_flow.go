package app

import (
	"context"
	"errors"

	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	"github.com/lemon-casino/UNR/internal/qmp"
)

func (a *App) computerUseService() (builtin.ComputerUseService, error) {
	a.mu.Lock()
	mgr := a.pluginMgr
	a.mu.Unlock()
	if mgr == nil {
		return nil, errors.New("computer_use_unavailable: plugin manager is not ready")
	}
	raw, ok := mgr.Registry().LookupService(builtin.ServiceComputerUse)
	if !ok {
		return nil, errors.New("computer_use_unavailable: Computer Use plugin is disabled")
	}
	svc, ok := raw.(builtin.ComputerUseService)
	if !ok || svc == nil {
		return nil, errors.New("computer_use_unavailable: Computer Use service is unavailable")
	}
	return svc, nil
}

func (a *App) screendumpVM(ctx context.Context, vmDir, path string) (string, error) {
	if svc, err := a.computerUseService(); err == nil {
		return svc.Screendump(ctx, vmDir, path)
	}
	return qmp.ScreendumpVM(ctx, vmDir, path)
}

func (a *App) typeTextVM(ctx context.Context, vmDir, text string, progress func(done, total int)) (int, error) {
	if svc, err := a.computerUseService(); err == nil {
		return svc.TypeText(ctx, vmDir, text, progress)
	}
	return qmp.TypeIntoVM(ctx, vmDir, text, progress)
}

func (a *App) sendPasteShortcutVM(ctx context.Context, vmDir string) error {
	if svc, err := a.computerUseService(); err == nil {
		return svc.SendPasteShortcut(ctx, vmDir)
	}
	return qmp.SendPasteShortcut(ctx, vmDir)
}
