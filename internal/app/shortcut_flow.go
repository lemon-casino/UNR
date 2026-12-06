package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/qmp"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	shortcutQueueCapacity = 8
	shortcutMaxBurst      = 4
	shortcutHoldDuration  = 16 * time.Millisecond
)

var shortcutQueues = struct {
	mu          sync.Mutex
	queues      map[string]chan host.ShortcutTrigger
	closing     map[string]bool
	lastErrAt   map[string]time.Time
	sendHookFor func(ctx context.Context, tr host.ShortcutTrigger) error // test seam
}{
	queues:    map[string]chan host.ShortcutTrigger{},
	closing:   map[string]bool{},
	lastErrAt: map[string]time.Time{},
}

func configToHostShortcutRules(cfg config.ShortcutRemapConfig) []host.ShortcutRule {
	if !cfg.Enabled || len(cfg.Bindings) == 0 {
		return nil
	}
	rules := make([]host.ShortcutRule, 0, len(cfg.Bindings))
	for _, b := range cfg.Bindings {
		if !b.Enabled {
			continue
		}
		rules = append(rules, host.ShortcutRule{
			ID:      b.ID,
			WinMods: append([]string(nil), b.WinMods...),
			WinKey:  b.WinKey,
			MacMods: append([]string(nil), b.MacMods...),
			MacKey:  b.MacKey,
		})
	}
	return rules
}

func (a *App) initShortcutBridge() {
	sb := host.NewShortcutBridge(a.enqueueShortcutTrigger)
	a.mu.Lock()
	a.shortcutBridge = sb
	eff := a.cfg.EffectiveShortcutRemap()
	a.mu.Unlock()
	sb.Configure(eff.Enabled, configToHostShortcutRules(eff))
}

func (a *App) syncShortcutTargets(targets []host.IMETarget) {
	a.mu.Lock()
	sb := a.shortcutBridge
	a.mu.Unlock()
	if sb != nil {
		sb.SetTargets(targets)
	}
}

// GetShortcutRemap returns the active Windows-to-macOS shortcut translation
// configuration (with built-in presets populated if never customized).
func (a *App) GetShortcutRemap() config.ShortcutRemapConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.EffectiveShortcutRemap()
}

// SetShortcutRemap validates, saves, and immediately applies the Windows-to-macOS
// shortcut translation configuration.
func (a *App) SetShortcutRemap(raw config.ShortcutRemapConfig) (config.ShortcutRemapConfig, error) {
	norm, err := config.NormalizeAndValidateShortcutRemap(raw)
	if err != nil {
		return config.ShortcutRemapConfig{}, err
	}
	if err := a.setPreference(func(cfg *config.Config) {
		cp := config.CloneShortcutRemapConfig(norm)
		cfg.ShortcutRemap = &cp
	}); err != nil {
		return config.ShortcutRemapConfig{}, err
	}
	a.mu.Lock()
	sb := a.shortcutBridge
	ctx := a.ctx
	a.mu.Unlock()
	if sb != nil {
		sb.Configure(norm.Enabled, configToHostShortcutRules(norm))
	}
	if ctx != nil {
		wailsRuntime.EventsEmit(ctx, "reims:state-changed", true)
	}
	return norm, nil
}

// ResetShortcutRemap restores the built-in Windows-to-macOS shortcut presets
// while preserving the current master enabled state.
func (a *App) ResetShortcutRemap() (config.ShortcutRemapConfig, error) {
	a.mu.Lock()
	enabled := a.cfg.EffectiveShortcutRemap().Enabled
	a.mu.Unlock()
	return a.SetShortcutRemap(config.ShortcutRemapConfig{
		Enabled:  enabled,
		Bindings: config.DefaultShortcutBindings(),
	})
}

func (a *App) enqueueShortcutTrigger(tr host.ShortcutTrigger) {
	vmName := tr.Target.VMName
	if vmName == "" || tr.Target.VMDir == "" {
		return
	}
	shortcutQueues.mu.Lock()
	ch, ok := shortcutQueues.queues[vmName]
	if !ok {
		ch = make(chan host.ShortcutTrigger, shortcutQueueCapacity)
		shortcutQueues.queues[vmName] = ch
		go a.runShortcutQueue(vmName, ch)
	}
	if shortcutQueues.closing[vmName] {
		shortcutQueues.mu.Unlock()
		return
	}
	select {
	case ch <- tr:
	default:
	}
	shortcutQueues.mu.Unlock()
}

func releaseVMShortcuts(vmName string) {
	shortcutQueues.mu.Lock()
	names := []string{vmName}
	if vmName == "" {
		names = make([]string, 0, len(shortcutQueues.queues))
		for name := range shortcutQueues.queues {
			names = append(names, name)
		}
	}
	for _, name := range names {
		ch := shortcutQueues.queues[name]
		if ch == nil {
			delete(shortcutQueues.lastErrAt, name)
		} else if !shortcutQueues.closing[name] {
			shortcutQueues.closing[name] = true
			close(ch)
		}
	}
	shortcutQueues.mu.Unlock()
}

func (a *App) runShortcutQueue(vmName string, ch <-chan host.ShortcutTrigger) {
	defer func() {
		shortcutQueues.mu.Lock()
		delete(shortcutQueues.queues, vmName)
		delete(shortcutQueues.lastErrAt, vmName)
		delete(shortcutQueues.closing, vmName)
		shortcutQueues.mu.Unlock()
	}()
	for first := range ch {
		a.deliverShortcutBurst(vmName, first, ch)
	}
}

func (a *App) deliverShortcutBurst(vmName string, first host.ShortcutTrigger, ch <-chan host.ShortcutTrigger) {
	shortcutQueues.mu.Lock()
	testHook := shortcutQueues.sendHookFor
	shortcutQueues.mu.Unlock()

	if testHook != nil {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 2*time.Second)
		defer cancel()
		_ = testHook(ctx, first)
		return
	}

	ctx, cancel := context.WithTimeout(a.baseCtx(), 2*time.Second)
	defer cancel()
	q, err := qmp.Dial(ctx, "unix", qmp.SocketPath(first.Target.VMDir))
	if err != nil {
		a.logShortcutError(vmName, err)
		return
	}
	defer q.Close()

	cur := first
	for sent := 0; sent < shortcutMaxBurst; sent++ {
		if err := qmp.PressComboWithRelease(ctx, q, shortcutHoldDuration, cur.ReleaseQCodes, cur.TargetQMods, cur.TargetQKey); err != nil {
			a.logShortcutError(vmName, err)
			return
		}
		if sent+1 >= shortcutMaxBurst {
			return
		}
		select {
		case next, ok := <-ch:
			if !ok {
				return
			}
			if next.Target.VMDir != first.Target.VMDir {
				// Re-enqueue for the new directory on a fresh connection.
				a.enqueueShortcutTrigger(next)
				return
			}
			cur = next
		default:
			return
		}
	}
}

func (a *App) logShortcutError(vmName string, err error) {
	shortcutQueues.mu.Lock()
	last := shortcutQueues.lastErrAt[vmName]
	shouldLog := time.Since(last) > 10*time.Second
	if shouldLog {
		shortcutQueues.lastErrAt[vmName] = time.Now()
	}
	shortcutQueues.mu.Unlock()
	if shouldLog {
		a.emitLog(vmName, fmt.Sprintf("Shortcut translation failed: %v", err))
	}
}
