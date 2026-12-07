package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

var dndHintLimiter = struct {
	mu       sync.Mutex
	lastHint map[string]time.Time
}{
	lastHint: map[string]time.Time{},
}

func shouldLogDnDHint(key string) bool {
	dndHintLimiter.mu.Lock()
	defer dndHintLimiter.mu.Unlock()
	if time.Since(dndHintLimiter.lastHint[key]) < 15*time.Second {
		return false
	}
	dndHintLimiter.lastHint[key] = time.Now()
	return true
}

func (a *App) initDragDropBridge() {
	b := host.NewDragDropBridge(host.DragDropCallbacks{
		OnDropToVM: func(target host.IMETarget, paths []string) {
			a.handleVMWindowDrop(target.VMName, paths)
		},
		OnDragFromVM: func(target host.IMETarget) ([]string, bool) {
			return a.handleGuestDragOut(target.VMName)
		},
		OnGuestDragEnd: func(target host.IMETarget) {
			a.refreshGuestDragBaseline(target.VMName)
		},
		OnGuestDropComplete: func(target host.IMETarget, names []string) {
			a.emitLog(target.VMName, fmt.Sprintf("Dragged %d item(s) out of macOS to Windows: %s", len(names), strings.Join(names, ", ")))
			a.emitDnDNotice(map[string]any{
				"direction":   "to_host",
				"destination": "ole",
				"vm":          target.VMName,
				"names":       names,
			})
		},
		OnGuestCopyFallback: func(target host.IMETarget, destDir string, names []string, copiedToClipboard bool) {
			a.emitLog(target.VMName, fmt.Sprintf("Copied %d item(s) from macOS to %s: %s", len(names), destDir, strings.Join(names, ", ")))
			a.emitDnDNotice(map[string]any{
				"direction":   "to_host",
				"destination": destDir,
				"vm":          target.VMName,
				"names":       names,
				"clipboard":   copiedToClipboard,
			})
		},
		LabelForVM: func(vmName string) string {
			a.mu.Lock()
			loc := i18n.EffectiveLocale(a.cfg.Locale)
			a.mu.Unlock()
			nonMac := false
			if vm, ok := a.polledVM(vmName); ok && isNonMacOSVM(vm) {
				nonMac = true
			}
			if strings.HasPrefix(strings.ToLower(string(loc)), "zh") {
				if nonMac {
					return "松开以复制到虚拟机桌面 · " + vmName
				}
				return "松开以复制到 macOS 桌面 · " + vmName
			}
			if nonMac {
				return "Drop to copy to VM Desktop · " + vmName
			}
			return "Drop to copy to macOS Desktop · " + vmName
		},
		Log: a.emitLog,
	})
	a.mu.Lock()
	a.dragDropBridge = b
	a.mu.Unlock()
}

func (a *App) syncDragDropTargets(targets []host.IMETarget) {
	a.mu.Lock()
	b := a.dragDropBridge
	a.mu.Unlock()
	if b != nil {
		b.SetTargets(targets)
	}
}

func (a *App) emitDnDNotice(payload map[string]any) {
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	if ctx != nil {
		wailsRuntime.EventsEmit(ctx, "reims:dnd-notice", payload)
	}
}

// deliverHostPathsToVM sends one or more host files or directories into the VM.
// When Guest Tools v10+ is active, items stream directly onto macOS ~/Desktop;
// otherwise they are recursively copied into <DataRoot>/shared/<vmName> (ReimsShare).
func (a *App) deliverHostPathsToVM(name string, paths []string) (names []string, dest string, err error) {
	if len(paths) == 0 {
		return nil, "", nil
	}
	a.mu.Lock()
	srv := a.guestTools
	a.mu.Unlock()

	if srv != nil && srv.IsDnDReady(name) {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Minute)
		delivered, dErr := srv.DeliverHostDropToDesktop(ctx, name, paths)
		cancel()
		if dErr == nil {
			a.emitLog(name, fmt.Sprintf("Delivered %d item(s) directly to macOS Desktop: %s", len(delivered), strings.Join(delivered, ", ")))
			return delivered, "desktop", nil
		}
		if !errors.Is(dErr, guesttools.ErrGuestToolsNotConnected) && !errors.Is(dErr, guesttools.ErrGuestToolsDnDUnavailable) {
			a.emitLog(name, fmt.Sprintf("Direct Desktop drop failed (%v); falling back to ReimsShare.", dErr))
		}
	}

	sharedDir := a.vmSharedDir(name)
	copied, cErr := host.CopyPathsToDir(paths, sharedDir)
	if cErr != nil {
		return nil, "share", cErr
	}
	if len(copied) > 0 {
		a.emitLog(name, fmt.Sprintf("Delivered %d item(s) to shared folder (%s): %s", len(copied), sharedDir, strings.Join(copied, ", ")))
	}
	return copied, "share", nil
}

func (a *App) handleVMWindowDrop(vmName string, paths []string) {
	names, dest, err := a.deliverHostPathsToVM(vmName, paths)
	if err != nil {
		a.emitLog(vmName, "Drag-and-drop into VM failed: "+err.Error())
		a.emitDnDNotice(map[string]any{
			"direction": "to_guest",
			"vm":        vmName,
			"error":     err.Error(),
		})
		return
	}
	if len(names) == 0 {
		return
	}
	a.emitDnDNotice(map[string]any{
		"direction":   "to_guest",
		"destination": dest,
		"vm":          vmName,
		"names":       names,
	})
}

func (a *App) handleGuestDragOut(vmName string) ([]string, bool) {
	a.mu.Lock()
	srv := a.guestTools
	stageRoot := filepath.Join(a.cfg.TempDir(), "dnd-out")
	a.mu.Unlock()
	if srv == nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 3*time.Minute)
	defer cancel()
	res, err := srv.RequestGuestDragOut(ctx, vmName, stageRoot, false)
	if err != nil {
		if errors.Is(err, guesttools.ErrGuestToolsDnDUnavailable) {
			if shouldLogDnDHint("dragout-upgrade:"+vmName) {
				a.emitLog(vmName, "Drag out from macOS requires Guest Tools 10 (update Guest Tools to enable bidirectional drag-and-drop).")
			}
		} else if !errors.Is(err, guesttools.ErrGuestToolsNotConnected) && !errors.Is(err, context.Canceled) {
			if shouldLogDnDHint("dragout-err:"+vmName) {
				a.emitLog(vmName, "Drag out from macOS failed: "+err.Error())
			}
		}
		return nil, false
	}
	if res.Status != "ok" || len(res.Paths) == 0 {
		return nil, false
	}
	return res.Paths, true
}

func (a *App) refreshGuestDragBaseline(vmName string) {
	a.mu.Lock()
	srv := a.guestTools
	a.mu.Unlock()
	if srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 1*time.Second)
	defer cancel()
	_, _ = srv.RequestGuestDragOut(ctx, vmName, "", true)
}
