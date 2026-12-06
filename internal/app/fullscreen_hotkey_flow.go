package app

import (
	"strings"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type FullscreenHotkeyConfig struct {
	Enabled bool   `json:"enabled"`
	Hotkey  string `json:"hotkey"`
}

type FullscreenHotkeyStatus struct {
	Enabled       bool   `json:"enabled"`
	Hotkey        string `json:"hotkey"`
	DefaultHotkey string `json:"default_hotkey"`
	HookActive    bool   `json:"hook_active"`
}

type fullscreenHotkeyTargetCache struct {
	root      string
	supported map[host.IMETarget]bool
}

func (a *App) GetFullscreenHotkey() FullscreenHotkeyStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return FullscreenHotkeyStatus{
		Enabled:       a.cfg.FullscreenHotkeyEnabled,
		Hotkey:        effectiveFullscreenHotkey(a.cfg.FullscreenHotkey),
		DefaultHotkey: host.DefaultFullscreenHotkey,
		HookActive:    a.fullscreenHotkey.HookActive(),
	}
}

func (a *App) SetFullscreenHotkey(req FullscreenHotkeyConfig) (FullscreenHotkeyStatus, error) {
	_, canonical, err := host.ParseFullscreenHotkey(req.Hotkey)
	if err != nil {
		return FullscreenHotkeyStatus{}, err
	}
	a.mu.Lock()
	oldEnabled, oldHotkey := a.cfg.FullscreenHotkeyEnabled, a.cfg.FullscreenHotkey
	if req.Enabled != oldEnabled && strings.TrimSpace(req.Hotkey) == "" {
		canonical = effectiveFullscreenHotkey(oldHotkey)
	}
	a.cfg.FullscreenHotkeyEnabled = req.Enabled
	a.cfg.FullscreenHotkey = canonical
	if err := config.Save("", a.cfg); err != nil {
		a.cfg.FullscreenHotkeyEnabled = oldEnabled
		a.cfg.FullscreenHotkey = oldHotkey
		a.mu.Unlock()
		return FullscreenHotkeyStatus{}, err
	}
	ctx := a.ctx
	a.mu.Unlock()

	a.syncFullscreenHotkeyTargets()
	if ctx != nil {
		wailsRuntime.EventsEmit(ctx, "reims:state-changed", true)
	}
	return a.GetFullscreenHotkey(), nil
}

func effectiveFullscreenHotkey(raw string) string {
	_, canonical, err := host.ParseFullscreenHotkey(raw)
	if err != nil {
		return host.DefaultFullscreenHotkey
	}
	return canonical
}

func (a *App) syncFullscreenHotkeyTargets() {
	a.fullscreenSyncMu.Lock()
	defer a.fullscreenSyncMu.Unlock()
	a.mu.Lock()
	enabled, raw, root := a.cfg.FullscreenHotkeyEnabled, a.cfg.FullscreenHotkey, a.cfg.DataRoot
	vms := append([]reims.VMListItem(nil), a.lastVMs...)
	a.mu.Unlock()
	hotkey, _, err := host.ParseFullscreenHotkey(raw)
	if err != nil {
		hotkey, _, _ = host.ParseFullscreenHotkey(host.DefaultFullscreenHotkey)
	}
	var targets []host.IMETarget
	var cache fullscreenHotkeyTargetCache
	if enabled {
		cache = a.fullscreenTargets
		if cache.root != root {
			cache = fullscreenHotkeyTargetCache{root: root}
		}
		targets, cache.supported = a.fullscreenHotkeyTargets(vms, cache.supported)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.DataRoot == root && a.cfg.FullscreenHotkeyEnabled == enabled && a.cfg.FullscreenHotkey == raw {
		a.fullscreenTargets = cache
		a.fullscreenHotkey.Sync(enabled, hotkey, targets, a.onFullscreenHotkey)
	}
}

func (a *App) fullscreenHotkeyTargets(vms []reims.VMListItem, cached map[host.IMETarget]bool) ([]host.IMETarget, map[host.IMETarget]bool) {
	var targets []host.IMETarget
	support := make(map[host.IMETarget]bool, len(cached))
	for _, vm := range vms {
		if vm.State != "running" || vm.PID == nil || *vm.PID <= 0 {
			continue
		}
		target := host.IMETarget{VMName: vm.Name, VMDir: vm.Dir, PID: uint32(*vm.PID)}
		supported, known := cached[target]
		if !known {
			supported, known = a.fullscreenHotkeySupported(vm)
			if !known {
				continue
			}
		}
		support[target] = supported
		if supported {
			targets = append(targets, target)
		}
	}
	return targets, support
}

func (a *App) fullscreenHotkeySupported(vm reims.VMListItem) (supported, known bool) {
	// Only cache running details so a lookup that races startup can be retried.
	detail, err := a.GetVMDetail(vm.Name)
	return detail.Graphics != "vmware-svga", err == nil && detail.State == "running"
}

func (a *App) onFullscreenHotkey(target host.IMETarget, hwnd uintptr) {
	a.mu.Lock()
	if a.fullscreenShuttingDown || !a.cfg.FullscreenHotkeyEnabled {
		a.mu.Unlock()
		return
	}
	for _, vm := range a.lastVMs {
		if vm.State != "running" || vm.Name != target.VMName || vm.Dir != target.VMDir || vm.PID == nil || *vm.PID != int(target.PID) {
			continue
		}
		a.mu.Unlock()
		if !host.IsForegroundDisplayWindow(hwnd, target.PID) {
			return
		}
		if _, err := a.ToggleVMFullscreen(target.VMName); err != nil {
			a.emitLog(target.VMName, err.Error())
		}
		return
	}
	a.mu.Unlock()
}
