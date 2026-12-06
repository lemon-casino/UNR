//go:build windows

package host

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	procEnumWindows           = user32.NewProc("EnumWindows")
	procIsWindowVisible       = user32.NewProc("IsWindowVisible")
	procIsIconic              = user32.NewProc("IsIconic")
	procShowWindow            = user32.NewProc("ShowWindow")
	procSetForegroundWin      = user32.NewProc("SetForegroundWindow")
	procAllowSetForegroundWin = user32.NewProc("AllowSetForegroundWindow")
	procBringWindowToTop      = user32.NewProc("BringWindowToTop")
	procAttachThreadInput     = user32.NewProc("AttachThreadInput")
)

const (
	swRestore     = 9
	hwndTopmost   = ^uintptr(0)
	hwndNoTopmost = ^uintptr(1)
)

// ForegroundPID returns the process that owns the foreground window, or 0
// when there is none (locked screen, desktop focused).
func ForegroundPID() uint32 {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return 0
	}
	return windowPID(hwnd)
}

func windowPID(hwnd uintptr) uint32 {
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

var (
	focusEnumMu         sync.Mutex
	focusEnumOnce       sync.Once
	focusEnumCB         uintptr
	focusEnumTargetPID  uint32
	focusEnumCandidates []uintptr
)

func enumFocusWindowProc(hwnd uintptr, _ uintptr) uintptr {
	if windowPID(hwnd) == focusEnumTargetPID {
		focusEnumCandidates = append(focusEnumCandidates, hwnd)
	}
	return 1
}

// fallbackFocusWindow locates the largest visible, unowned, non-dialog window
// belonging to pid when ProcessDisplayWindow finds no >=480x300 display window
// (for example, a user-resized SDL window down to 320x200), while still
// skipping zero-size or auxiliary helper windows.
func fallbackFocusWindow(pid uint32) uintptr {
	focusEnumOnce.Do(func() {
		focusEnumCB = syscall.NewCallback(enumFocusWindowProc)
	})
	focusEnumMu.Lock()
	focusEnumTargetPID = pid
	focusEnumCandidates = nil
	_, _, _ = procEnumWindows.Call(focusEnumCB, 0)
	candidates := focusEnumCandidates
	focusEnumCandidates = nil
	focusEnumMu.Unlock()

	var best uintptr
	var bestArea int64
	for _, hwnd := range candidates {
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			continue
		}
		if owner, _, _ := procGetWindow.Call(hwnd, gwOwner); owner != 0 {
			continue
		}
		var className [32]uint16
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&className[0])), uintptr(len(className)))
		if n == 0 || syscall.UTF16ToString(className[:n]) == "#32770" {
			continue
		}
		w, h := windowCandidateSize(hwnd)
		if w < minFocusFallbackW || h < minFocusFallbackH {
			continue
		}
		area := int64(w) * int64(h)
		if area > bestArea {
			bestArea = area
			best = hwnd
		}
	}
	return best
}

func windowCandidateSize(hwnd uintptr) (int32, int32) {
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		placement, err := getWindowPlacement(hwnd)
		if err != nil {
			return 0, 0
		}
		return placement.Normal.Right - placement.Normal.Left, placement.Normal.Bottom - placement.Normal.Top
	}
	var client WindowRect
	if ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return 0, 0
	}
	return client.Right - client.Left, client.Bottom - client.Top
}

// ensureWindowOnScreen moves a non-minimized window back onto the nearest
// monitor's work area when its rectangle no longer overlaps any connected
// display (for example, after a monitor disconnect or hybrid-GPU display change).
func ensureWindowOnScreen(hwnd uintptr) {
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		return
	}
	var winRect WindowRect
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&winRect))); ok == 0 {
		return
	}
	monitors, err := enumerateDisplayMonitors()
	if err != nil || len(monitors) == 0 {
		return
	}
	workAreas := make([]WindowRect, 0, len(monitors))
	for _, m := range monitors {
		workAreas = append(workAreas, WindowRect(m.info.Work))
	}
	if isWindowRectVisibleOnMonitors(winRect, workAreas) {
		return
	}
	hmon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
	if hmon == 0 {
		return
	}
	var mi monitorInfoExW
	mi.Size = uint32(unsafe.Sizeof(mi))
	if ok, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi))); ok == 0 {
		return
	}
	bounds := rescueOffscreenWindowRect(winRect, WindowRect(mi.Work))
	_ = setWindowRect(hwnd, bounds, swpNoOwnerZOrder|swpShowWindow)
}

// FocusProcessWindow finds the primary display window belonging to pid,
// restores it if minimized, rescues it onto a visible monitor if off-screen,
// and brings it to the foreground.
func FocusProcessWindow(pid uint32) bool {
	if pid == 0 {
		return false
	}
	found := ProcessDisplayWindow(pid)
	if found == 0 {
		found = fallbackFocusWindow(pid)
	}
	if found == 0 {
		return false
	}
	iconic, _, _ := procIsIconic.Call(found)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(found, swRestore)
	}
	ensureWindowOnScreen(found)
	focusWindow(found)
	return true
}

func focusWindow(hwnd uintptr) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var targetPID uint32
	targetTid, _, _ := procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&targetPID)))
	if targetPID != 0 {
		_, _, _ = procAllowSetForegroundWin.Call(uintptr(targetPID))
	}
	fgHwnd, _, _ := procGetForegroundWindow.Call()
	curTid, _, _ := procGetCurrentThreadId.Call()
	var fgTid uintptr
	if fgHwnd != 0 {
		fgTid, _, _ = procGetWindowThreadProcessId.Call(fgHwnd, 0)
	}
	attachedFg := false
	attachedTarget := false
	if fgTid != 0 && fgTid != curTid {
		if r, _, _ := procAttachThreadInput.Call(curTid, fgTid, 1); r != 0 {
			attachedFg = true
		}
	}
	if targetTid != 0 && targetTid != curTid && targetTid != fgTid {
		if r, _, _ := procAttachThreadInput.Call(curTid, targetTid, 1); r != 0 {
			attachedTarget = true
		}
	}
	_, _, _ = procBringWindowToTop.Call(hwnd)
	_, _, _ = procSetForegroundWin.Call(hwnd)
	if nowFg, _, _ := procGetForegroundWindow.Call(); nowFg != hwnd {
		// If Windows' foreground lock rejected SetForegroundWindow, raise Z-order
		// via TOPMOST -> NOTOPMOST (preserving already-topmost windows) and retry.
		exStyle, err := getWindowLong(hwnd, gwlExStyle)
		wasTopmost := err == nil && exStyle&wsExTopmost != 0
		_, _, _ = procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
		if !wasTopmost {
			_, _, _ = procSetWindowPos.Call(hwnd, hwndNoTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)
		}
		_, _, _ = procBringWindowToTop.Call(hwnd)
		_, _, _ = procSetForegroundWin.Call(hwnd)
	}
	if attachedTarget {
		_, _, _ = procAttachThreadInput.Call(curTid, targetTid, 0)
	}
	if attachedFg {
		_, _, _ = procAttachThreadInput.Call(curTid, fgTid, 0)
	}
}
