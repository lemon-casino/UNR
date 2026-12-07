//go:build windows

package host

import (
	"sync"
	"syscall"
	"unsafe"
)

var (
	procLoadImageW             = user32.NewProc("LoadImageW")
	procGetSystemMetricsForDpi = user32.NewProc("GetSystemMetricsForDpi")
	procSendMessageTimeoutW    = user32.NewProc("SendMessageTimeoutW")
)

const (
	wmGetIcon       = 0x007F
	wmSetIcon       = 0x0080
	iconSmall       = 0
	iconBig         = 1
	imageIcon       = 1
	lrLoadFromFile  = 0x00000010
	smCxIcon        = 11
	smCyIcon        = 12
	smCxSmIcon      = 49
	smCySmIcon      = 50
	smtoAbortIfHung = 0x0002
	iconMsgTimeout  = 500
)

type windowIconCacheKey struct {
	path string
	smW  int32
	smH  int32
	bigW int32
	bigH int32
}

type windowIconPair struct {
	small uintptr
	big   uintptr
}

var (
	windowIconCacheMu sync.Mutex
	// Cached HICON handles are intentionally kept alive for the lifetime of the
	// Lemon-UNR process because target VM windows reference them via WM_SETICON.
	windowIconCache = make(map[windowIconCacheKey]windowIconPair)
)

func windowDPIForIcon(hwnd uintptr) uint32 {
	if procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi >= 96 {
			return uint32(dpi)
		}
	}
	return 96
}

func systemMetricForDPI(index int32, dpi uint32) int32 {
	if dpi >= 96 && procGetSystemMetricsForDpi.Find() == nil {
		if v, _, _ := procGetSystemMetricsForDpi.Call(uintptr(index), uintptr(dpi)); v > 0 {
			return int32(v)
		}
	}
	if v, _, _ := procGetSystemMetrics.Call(uintptr(index)); v > 0 {
		return int32(v)
	}
	if index == smCxSmIcon || index == smCySmIcon {
		return 16
	}
	return 32
}

func loadIconFile(path string, w, h int32) uintptr {
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	hIcon, _, _ := procLoadImageW.Call(
		0,
		uintptr(unsafe.Pointer(pathPtr)),
		imageIcon,
		uintptr(w),
		uintptr(h),
		lrLoadFromFile,
	)
	return hIcon
}

func loadCachedWindowIcons(icoPath string, dpi uint32) (windowIconPair, bool) {
	smW := systemMetricForDPI(smCxSmIcon, dpi)
	smH := systemMetricForDPI(smCySmIcon, dpi)
	bigW := systemMetricForDPI(smCxIcon, dpi)
	bigH := systemMetricForDPI(smCyIcon, dpi)
	key := windowIconCacheKey{
		path: icoPath,
		smW:  smW,
		smH:  smH,
		bigW: bigW,
		bigH: bigH,
	}

	windowIconCacheMu.Lock()
	if pair, ok := windowIconCache[key]; ok {
		windowIconCacheMu.Unlock()
		return pair, pair.small != 0 || pair.big != 0
	}
	windowIconCacheMu.Unlock()

	pair := windowIconPair{
		small: loadIconFile(icoPath, smW, smH),
		big:   loadIconFile(icoPath, bigW, bigH),
	}
	if pair.small == 0 && pair.big == 0 {
		return windowIconPair{}, false
	}

	windowIconCacheMu.Lock()
	// If another goroutine populated the exact key concurrently, reuse its handles
	// and keep the cache consistent.
	if existing, ok := windowIconCache[key]; ok {
		windowIconCacheMu.Unlock()
		return existing, true
	}
	windowIconCache[key] = pair
	windowIconCacheMu.Unlock()
	return pair, true
}

func sendIconMessage(hwnd, msg, wParam, lParam uintptr) (uintptr, bool) {
	var result uintptr
	ok, _, _ := procSendMessageTimeoutW.Call(
		hwnd,
		msg,
		wParam,
		lParam,
		smtoAbortIfHung,
		iconMsgTimeout,
		uintptr(unsafe.Pointer(&result)),
	)
	return result, ok != 0
}

func processIconWindows(pid uint32) []uintptr {
	if pid == 0 {
		return nil
	}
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

	var out []uintptr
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
		out = append(out, hwnd)
	}
	return out
}

func applyIconToWindow(hwnd uintptr, icoPath string) bool {
	if hwnd == 0 || icoPath == "" {
		return false
	}
	pair, ok := loadCachedWindowIcons(icoPath, windowDPIForIcon(hwnd))
	if !ok {
		return false
	}
	applied := false
	if pair.small != 0 {
		cur, curOK := sendIconMessage(hwnd, wmGetIcon, iconSmall, 0)
		if curOK && cur == pair.small {
			applied = true
		} else if _, setOK := sendIconMessage(hwnd, wmSetIcon, iconSmall, pair.small); setOK {
			applied = true
		}
	}
	if pair.big != 0 {
		cur, curOK := sendIconMessage(hwnd, wmGetIcon, iconBig, 0)
		if curOK && cur == pair.big {
			applied = true
		} else if _, setOK := sendIconMessage(hwnd, wmSetIcon, iconBig, pair.big); setOK {
			applied = true
		}
	}
	return applied
}

// SetProcessWindowIcon applies the multi-DPI .ico file at icoPath to every
// visible top-level display window owned by pid via WM_SETICON (ICON_SMALL and
// ICON_BIG). It returns true when at least one display window was found and
// updated (or already displayed the matching icon handles).
func SetProcessWindowIcon(pid uint32, icoPath string) bool {
	if pid == 0 || icoPath == "" {
		return false
	}
	hwnds := processIconWindows(pid)
	if len(hwnds) == 0 {
		return false
	}
	anyApplied := false
	for _, hwnd := range hwnds {
		if applyIconToWindow(hwnd, icoPath) {
			anyApplied = true
		}
	}
	return anyApplied
}
