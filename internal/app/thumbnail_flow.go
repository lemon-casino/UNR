package app

// VM screen thumbnails for the VM page: while a VM runs,
// grab one frame over its QMP socket (`screendump`), shrink it to a small
// JPEG and keep it under <data root>\cache\thumbs, so a stopped VM can still
// show its last screen. Nothing here touches vm.toml or the guest.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/thumb"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// VMThumbnail is one frame of a VM's screen as a data URL.
type VMThumbnail struct {
	DataURL    string `json:"data_url"`
	CapturedAt int64  `json:"captured_at"` // Unix milliseconds
	Live       bool   `json:"live"`        // captured just now from the running VM
}

const thumbWidth = 640

// thumbLocks keeps one capture per VM in flight: QMP serves a single client
// and the page polls on a timer.
var thumbLocks = struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}{locks: make(map[string]*sync.Mutex)}

func (a *App) thumbPath(name string) string {
	a.mu.Lock()
	dir := a.cfg.XDGCacheDir()
	a.mu.Unlock()
	return filepath.Join(dir, "thumbs", name+".jpg")
}

func vmThumbLock(name string) *sync.Mutex {
	thumbLocks.mu.Lock()
	defer thumbLocks.mu.Unlock()
	mu := thumbLocks.locks[name]
	if mu == nil {
		mu = &sync.Mutex{}
		thumbLocks.locks[name] = mu
	}
	return mu
}

// releaseVMThumbnail waits for an in-flight capture before releasing its lock,
// so an old request cannot install a new lock after the VM has been deleted.
func releaseVMThumbnail(name string) {
	mu := vmThumbLock(name)
	mu.Lock()
	thumbLocks.mu.Lock()
	if thumbLocks.locks[name] == mu {
		delete(thumbLocks.locks, name)
	}
	thumbLocks.mu.Unlock()
	mu.Unlock()
}

// removeVMThumbnail deletes the cached thumbnail JPEG for name while holding
// its capture lock so a recreated VM with the same name never shows a stale
// screenshot from the deleted instance.
func (a *App) removeVMThumbnail(name string) {
	path := a.thumbPath(name)
	mu := vmThumbLock(name)
	mu.Lock()
	_ = os.Remove(path)
	thumbLocks.mu.Lock()
	if thumbLocks.locks[name] == mu {
		delete(thumbLocks.locks, name)
	}
	thumbLocks.mu.Unlock()
	mu.Unlock()
}

// GetVMThumbnail returns the VM's screen: a fresh frame while it runs, else
// the last one saved. An empty DataURL means there is no frame to show.
func (a *App) GetVMThumbnail(name string) (VMThumbnail, error) {
	path := a.thumbPath(name)
	mu := vmThumbLock(name)
	if mu.TryLock() {
		defer mu.Unlock()
		if t, ok := a.captureThumb(name, path); ok {
			return t, nil
		}
	}
	return readThumb(path, false), nil
}

// FocusVMWindow brings a running VM's QEMU display window to the foreground,
// restoring it first if minimized and falling back to a live PID lookup when
// the polled cache is stale.
func (a *App) FocusVMWindow(name string) error {
	polledPID := 0
	if vm, ok := a.polledVM(name); ok && isLiveVMState(vm.State) && vm.PID != nil && *vm.PID > 0 {
		polledPID = *vm.PID
	}
	pid, err := focusVMWindow(
		a.baseCtx(),
		name,
		polledPID,
		a.liveDisplayVMPID,
		host.FocusProcessWindow,
	)
	if err != nil {
		return err
	}
	a.unfoldInstallGuide(name, pid)
	return nil
}

func focusVMWindow(
	ctx context.Context,
	name string,
	polledPID int,
	livePID func(context.Context, string) (int, error),
	focus func(uint32) bool,
) (int, error) {
	pid := polledPID
	if pid > 0 && focus(uint32(pid)) {
		return pid, nil
	}
	if livePID != nil {
		if freshPID, err := livePID(ctx, name); err == nil && freshPID > 0 && freshPID != pid {
			if focus(uint32(freshPID)) {
				return freshPID, nil
			}
			pid = freshPID
		}
	}
	if pid <= 0 {
		return 0, fmt.Errorf("VM %s is not running", name)
	}
	return 0, fmt.Errorf("could not locate display window for %s", name)
}

type appFullscreenClient struct {
	app *App
}

func (fc appFullscreenClient) List(ctx context.Context) ([]reims.VMListItem, error) {
	return fc.app.listVMsInternal(ctx)
}

func (fc appFullscreenClient) Show(_ context.Context, name string) (reims.VMDetail, error) {
	return fc.app.GetVMDetail(name)
}

// ToggleVMFullscreen switches the running VM's display between full screen and windowed mode.
func (a *App) ToggleVMFullscreen(name string) (bool, error) {
	a.mu.Lock()
	preference := a.cfg.Locale
	a.mu.Unlock()
	loc := i18n.EffectiveLocale(preference)
	fullscreen, err := toggleVMFullscreen(context.Background(), name, loc, appFullscreenClient{app: a}, host.ToggleProcessWindowFullscreen)
	if err != nil {
		return false, err
	}
	a.emitLog(name, fmt.Sprintf("VM window full screen: %t", fullscreen))
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "reims:state-changed", true)
	}
	return fullscreen, nil
}

type fullscreenVMClient interface {
	Show(context.Context, string) (reims.VMDetail, error)
	List(context.Context) ([]reims.VMListItem, error)
}

func findRunningVMPID(vms []reims.VMListItem, name string) (uint32, bool) {
	for _, vm := range vms {
		if vm.Name == name && isLiveVMState(vm.State) && vm.PID != nil && *vm.PID > 0 {
			return uint32(*vm.PID), true
		}
	}
	return 0, false
}

func toggleVMFullscreen(ctx context.Context, name string, loc i18n.Locale, c fullscreenVMClient, toggleWindow func(uint32) (bool, error)) (bool, error) {
	vars := i18n.Vars{"name": name}
	beforeVMs, err := c.List(ctx)
	if err != nil {
		return false, i18n.NewCodedError(loc, "E_FULLSCREEN_FAILED", "err.fullscreen_failed", vars, err)
	}
	pidBefore, ok := findRunningVMPID(beforeVMs, name)
	if !ok {
		return false, i18n.NewCodedError(loc, "E_VM_NOT_RUNNING", "err.vm_not_running", vars, nil)
	}
	detail, err := c.Show(ctx, name)
	if err != nil {
		return false, i18n.NewCodedError(loc, "E_FULLSCREEN_FAILED", "err.fullscreen_failed", vars, err)
	}
	if !isLiveVMState(detail.State) {
		return false, i18n.NewCodedError(loc, "E_VM_NOT_RUNNING", "err.vm_not_running", vars, nil)
	}
	if detail.Graphics == "vmware-svga" {
		return false, i18n.NewCodedError(loc, "E_FULLSCREEN_VMWARE_SVGA", "err.fullscreen_vmware_svga", vars, nil)
	}
	afterVMs, err := c.List(ctx)
	if err != nil {
		return false, i18n.NewCodedError(loc, "E_FULLSCREEN_FAILED", "err.fullscreen_failed", vars, err)
	}
	pidAfter, ok := findRunningVMPID(afterVMs, name)
	if !ok || pidAfter != pidBefore {
		return false, i18n.NewCodedError(loc, "E_VM_NOT_RUNNING", "err.vm_not_running", vars, nil)
	}
	fullscreen, err := toggleWindow(pidAfter)
	if errors.Is(err, host.ErrDisplayWindowNotFound) {
		return false, i18n.NewCodedError(loc, "E_VM_WINDOW_NOT_FOUND", "err.vm_window_not_found", vars, err)
	}
	if err != nil {
		return false, i18n.NewCodedError(loc, "E_FULLSCREEN_FAILED", "err.fullscreen_failed", vars, err)
	}
	return fullscreen, nil
}

// CopyVMScreenshot captures a full-resolution frame from a running VM over QMP
// and writes it as a PNG/DIB image to the Windows clipboard.
func (a *App) CopyVMScreenshot(name string) error {
	vm, ok := a.polledVM(name)
	if !ok || !isLiveVMState(vm.State) || vm.Dir == "" {
		return fmt.Errorf("VM %s is not running", name)
	}
	mu := vmThumbLock(name)
	mu.Lock()
	defer mu.Unlock()

	var img image.Image
	if isNonMacOSVM(vm) && vm.PID != nil && *vm.PID > 0 {
		if captured, capErr := host.CaptureProcessWindow(uint32(*vm.PID)); capErr == nil && captured != nil {
			img = captured
		}
	}
	if img == nil {
		a.mu.Lock()
		tmp := a.cfg.TempDir()
		a.mu.Unlock()
		if err := os.MkdirAll(tmp, 0o755); err != nil {
			return err
		}
		raw := filepath.Join(tmp, "screenshot-"+name)
		defer os.Remove(raw)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		format, err := a.screendumpVM(ctx, vm.Dir, raw)
		if err != nil {
			return fmt.Errorf("capture screen: %w", err)
		}
		decoded, err := thumb.Load(raw, format)
		if err != nil {
			return fmt.Errorf("decode screen: %w", err)
		}
		img = decoded
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return fmt.Errorf("encode PNG: %w", err)
	}
	if err := (&guesttools.OSClipboard{}).WritePNG(buf.Bytes()); err != nil {
		return fmt.Errorf("copy image to clipboard: %w", err)
	}
	a.emitLog(name, "Copied VM screenshot to clipboard")
	return nil
}

func (a *App) captureThumb(name, path string) (VMThumbnail, bool) {
	typing.mu.Lock()
	busy := typing.busy[name]
	typing.mu.Unlock()
	if busy {
		return VMThumbnail{}, false
	}
	vm, ok := a.polledVM(name)
	if !ok || vm.State != "running" || vm.Dir == "" {
		return VMThumbnail{}, false
	}
	// The user is looking at the VM window itself, not this page: skip the
	// screendump, which runs on QEMU's main loop and writes a full-size frame
	// (about 25 MB at 4K) to disk.
	if vm.PID != nil && *vm.PID > 0 && host.ForegroundPID() == uint32(*vm.PID) {
		return VMThumbnail{}, false
	}
	var img image.Image
	// Non-macOS VirtIO-GPU 3D (VirGL/Venus) renders into an OpenGL scanout on
	// the SDL2 window; QMP screendump only reads the stale 2D VGA surface
	// (frozen on UEFI TianoCore). Prefer live DWM window capture when available.
	if isNonMacOSVM(vm) && vm.PID != nil && *vm.PID > 0 {
		if captured, capErr := host.CaptureProcessWindow(uint32(*vm.PID)); capErr == nil && captured != nil {
			img = thumb.Scale(captured, thumbWidth)
		}
	}
	if img == nil {
		a.mu.Lock()
		tmp := a.cfg.TempDir()
		a.mu.Unlock()
		if err := os.MkdirAll(tmp, 0o755); err != nil {
			return VMThumbnail{}, false
		}
		raw := filepath.Join(tmp, "screendump-"+name)
		defer os.Remove(raw)

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		format, err := a.screendumpVM(ctx, vm.Dir, raw)
		if err != nil {
			return VMThumbnail{}, false
		}
		loaded, err := thumb.LoadPreview(raw, format, thumbWidth)
		if err != nil || loaded == nil {
			return VMThumbnail{}, false
		}
		img = loaded
	}
	jpg, err := thumb.JPEG(img, 80)
	if err != nil {
		return VMThumbnail{}, false
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		part := path + ".part"
		if os.WriteFile(part, jpg, 0o644) == nil {
			_ = os.Rename(part, path)
		}
	}
	return VMThumbnail{
		DataURL:    "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpg),
		CapturedAt: time.Now().UnixMilli(),
		Live:       true,
	}, true
}

func isNonMacOSVM(vm reims.VMListItem) bool {
	return vm.DriverID != "" && vm.DriverID != driver.BuiltinReimsMacOSDriverID
}

func readThumb(path string, live bool) VMThumbnail {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return VMThumbnail{}
	}
	var at int64
	if st, err := os.Stat(path); err == nil {
		at = st.ModTime().UnixMilli()
	}
	return VMThumbnail{
		DataURL:    "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b),
		CapturedAt: at,
		Live:       live,
	}
}
