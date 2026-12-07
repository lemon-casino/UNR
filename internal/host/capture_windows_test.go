//go:build windows

package host

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestCaptureWindowClientMatchesTargetDPISurface(t *testing.T) {
	if procCapGetWindowDpiCtx.Find() != nil || procCapSetThreadDpiCtx.Find() != nil {
		t.Skip("DPI awareness context APIs unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const (
		dpiContextUnaware    = ^uintptr(0) // DPI_AWARENESS_CONTEXT_UNAWARE (-1)
		dpiContextPerMonV2   = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
		wsOverlappedWindow   = 0x00CF0000
		swShowNoActivate     = 4
		pmRemove             = 1
		logicalClientWidth   = 200
		logicalClientHeight  = 120
	)

	procRegClass := capUser32.NewProc("RegisterClassExW")
	procCreateWin := capUser32.NewProc("CreateWindowExW")
	procDestroyWin := capUser32.NewProc("DestroyWindow")
	procDefWndProc := capUser32.NewProc("DefWindowProcW")
	procShowWin := capUser32.NewProc("ShowWindow")
	procUpdateWin := capUser32.NewProc("UpdateWindow")
	procAdjustRect := capUser32.NewProc("AdjustWindowRectEx")
	procPeekMsg := capUser32.NewProc("PeekMessageW")
	procDispatchMsg := capUser32.NewProc("DispatchMessageW")
	procSolidBrush := capGdi32.NewProc("CreateSolidBrush")

	type wndClassExW struct {
		Size, Style uint32
		WndProc     uintptr
		ClsExtra    int32
		WndExtra    int32
		Instance    uintptr
		Icon        uintptr
		Cursor      uintptr
		Background  uintptr
		MenuName    *uint16
		ClassName   *uint16
		IconSm      uintptr
	}

	origCtx, _, _ := procCapSetThreadDpiCtx.Call(dpiContextUnaware)
	if origCtx != 0 {
		defer procCapSetThreadDpiCtx.Call(origCtx)
	}

	clsName, _ := syscall.UTF16PtrFromString("LemonCaptureDpiTestWnd")
	brush, _, _ := procSolidBrush.Call(0x0022CC44) // distinct green BGR
	if brush == 0 {
		t.Fatal("CreateSolidBrush failed")
	}
	defer procCapDeleteObject.Call(brush)

	wc := wndClassExW{
		Size: uint32(unsafe.Sizeof(wndClassExW{})),
		WndProc: syscall.NewCallback(func(h, m, w, l uintptr) uintptr {
			r, _, _ := procDefWndProc.Call(h, m, w, l)
			return r
		}),
		Background: brush,
		ClassName:  clsName,
	}
	procRegClass.Call(uintptr(unsafe.Pointer(&wc)))

	rc := WindowRect{Right: logicalClientWidth, Bottom: logicalClientHeight}
	procAdjustRect.Call(uintptr(unsafe.Pointer(&rc)), wsOverlappedWindow, 0, 0)
	hwnd, _, _ := procCreateWin.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(clsName)),
		wsOverlappedWindow,
		uintptr(40),
		uintptr(40),
		uintptr(rc.Right-rc.Left),
		uintptr(rc.Bottom-rc.Top),
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		t.Fatal("CreateWindowExW failed")
	}
	defer procDestroyWin.Call(hwnd)
	procShowWin.Call(hwnd, swShowNoActivate)
	procUpdateWin.Call(hwnd)

	dwmapi := syscall.NewLazyDLL("dwmapi.dll")
	procDwmFlush := dwmapi.NewProc("DwmFlush")
	var msg [7]uintptr
	pump := func() {
		for i := 0; i < 40; i++ {
			if ok, _, _ := procPeekMsg.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove); ok == 0 {
				break
			}
			procDispatchMsg.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
	pump()
	if procDwmFlush.Find() == nil {
		procDwmFlush.Call()
		procDwmFlush.Call()
	}
	pump()

	// Simulate Per-Monitor-V2 host process (lemon-unr.exe) capturing a DPI-unaware SDL2 window.
	procCapSetThreadDpiCtx.Call(dpiContextPerMonV2)
	var pmv2Rect WindowRect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&pmv2Rect)))
	t.Logf("PMv2 GetClientRect=%dx%d", pmv2Rect.Right-pmv2Rect.Left, pmv2Rect.Bottom-pmv2Rect.Top)

	img, err := captureWindowClient(hwnd)
	if err != nil {
		if os.Getenv("CI") != "" && strings.Contains(err.Error(), "captured frame is empty") {
			t.Skipf("skipping DWM PrintWindow check on headless CI runner: %v", err)
		}
		t.Fatalf("captureWindowClient: %v", err)
	}
	b := img.Bounds()
	t.Logf("captureWindowClient returned %dx%d", b.Dx(), b.Dy())
	if b.Dx() != logicalClientWidth || b.Dy() != logicalClientHeight {
		t.Fatalf("captured size = %dx%d, want %dx%d (must not include DPI-scaled black margin)", b.Dx(), b.Dy(), logicalClientWidth, logicalClientHeight)
	}
	// Verify the bottom-right corner is painted (not unfilled black margin).
	r, g, bl, a := img.At(b.Dx()-2, b.Dy()-2).RGBA()
	if a == 0 || (r|g|bl) == 0 {
		t.Fatalf("bottom-right pixel (%d,%d) is black/empty: rgba=(%d,%d,%d,%d)", b.Dx()-2, b.Dy()-2, r>>8, g>>8, bl>>8, a>>8)
	}
}
