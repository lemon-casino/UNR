//go:build windows

package host

import (
	"errors"
	"image"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	capUser32               = syscall.NewLazyDLL("user32.dll")
	capGdi32                = syscall.NewLazyDLL("gdi32.dll")
	procCapPrintWindow      = capUser32.NewProc("PrintWindow")
	procCapGetDC            = capUser32.NewProc("GetDC")
	procCapReleaseDC        = capUser32.NewProc("ReleaseDC")
	procCapGetWindowDpiCtx  = capUser32.NewProc("GetWindowDpiAwarenessContext")
	procCapSetThreadDpiCtx  = capUser32.NewProc("SetThreadDpiAwarenessContext")
	procCapCreateCompDC     = capGdi32.NewProc("CreateCompatibleDC")
	procCapCreateCompBmp    = capGdi32.NewProc("CreateCompatibleBitmap")
	procCapSelectObject     = capGdi32.NewProc("SelectObject")
	procCapDeleteObject     = capGdi32.NewProc("DeleteObject")
	procCapDeleteDC         = capGdi32.NewProc("DeleteDC")
	procCapGetDIBits        = capGdi32.NewProc("GetDIBits")
)

const (
	pwClientOnly        = 0x00000001
	pwRenderFullContent = 0x00000002
	dibRGBColors        = 0
	biRGB               = 0
)

type capBitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type capBitmapInfo struct {
	Header capBitmapInfoHeader
	Colors [1]uint32
}

// CaptureProcessWindow captures the live client-area contents of pid's display
// window via DWM PrintWindow (PW_CLIENTONLY | PW_RENDERFULLCONTENT), which
// captures hardware-accelerated OpenGL/Vulkan SDL2 surfaces that QEMU QMP
// screendump cannot read in 3D VirGL/Venus mode.
func CaptureProcessWindow(pid uint32) (image.Image, error) {
	if pid == 0 {
		return nil, errors.New("invalid pid")
	}
	hwnd := ProcessDisplayWindow(pid)
	if hwnd == 0 {
		hwnd = fallbackFocusWindow(pid)
	}
	if hwnd == 0 {
		return nil, ErrDisplayWindowNotFound
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		return nil, errors.New("window is minimized")
	}
	return captureWindowClient(hwnd)
}

// captureWindowClient renders hwnd's client surface in hwnd's own DPI awareness
// context so GetClientRect matches the backing surface size PrintWindow draws
// (preventing black right/bottom borders when a Per-Monitor-V2 host captures a
// DPI-unaware SDL2/QEMU window on 125%/150%/200% displays).
func captureWindowClient(hwnd uintptr) (image.Image, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var prevDpiCtx uintptr
	if procCapGetWindowDpiCtx.Find() == nil && procCapSetThreadDpiCtx.Find() == nil {
		if winCtx, _, _ := procCapGetWindowDpiCtx.Call(hwnd); winCtx != 0 {
			prevDpiCtx, _, _ = procCapSetThreadDpiCtx.Call(winCtx)
		}
	}
	if prevDpiCtx != 0 {
		defer procCapSetThreadDpiCtx.Call(prevDpiCtx)
	}

	var client WindowRect
	if ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return nil, errors.New("GetClientRect failed")
	}
	w := int(client.Right - client.Left)
	h := int(client.Bottom - client.Top)
	if w < 16 || h < 16 || w > 16384 || h > 16384 {
		return nil, errors.New("window client area too small or invalid")
	}

	hdcWin, _, _ := procCapGetDC.Call(hwnd)
	if hdcWin == 0 {
		return nil, errors.New("GetDC failed")
	}
	defer procCapReleaseDC.Call(hwnd, hdcWin)

	hdcMem, _, _ := procCapCreateCompDC.Call(hdcWin)
	if hdcMem == 0 {
		return nil, errors.New("CreateCompatibleDC failed")
	}
	defer procCapDeleteDC.Call(hdcMem)

	hBmp, _, _ := procCapCreateCompBmp.Call(hdcWin, uintptr(w), uintptr(h))
	if hBmp == 0 {
		return nil, errors.New("CreateCompatibleBitmap failed")
	}
	defer procCapDeleteObject.Call(hBmp)

	oldObj, _, _ := procCapSelectObject.Call(hdcMem, hBmp)
	defer procCapSelectObject.Call(hdcMem, oldObj)

	ok, _, _ := procCapPrintWindow.Call(hwnd, hdcMem, pwClientOnly|pwRenderFullContent)
	if ok == 0 {
		// Retry without PW_CLIENTONLY on older drivers/windows.
		ok, _, _ = procCapPrintWindow.Call(hwnd, hdcMem, pwRenderFullContent)
		if ok == 0 {
			return nil, errors.New("PrintWindow failed")
		}
	}

	bi := capBitmapInfo{
		Header: capBitmapInfoHeader{
			Size:        uint32(unsafe.Sizeof(capBitmapInfoHeader{})),
			Width:       int32(w),
			Height:      int32(-h), // top-down DIB
			Planes:      1,
			BitCount:    32,
			Compression: biRGB,
		},
	}
	buf := make([]byte, w*h*4)
	lines, _, _ := procCapGetDIBits.Call(
		hdcMem,
		hBmp,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
	)
	if lines == 0 {
		return nil, errors.New("GetDIBits failed")
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	nonZero := false
	for i := 0; i < len(buf); i += 4 {
		b, g, r := buf[i], buf[i+1], buf[i+2]
		if !nonZero && (r|g|b) != 0 {
			nonZero = true
		}
		img.Pix[i] = r
		img.Pix[i+1] = g
		img.Pix[i+2] = b
		img.Pix[i+3] = 255
	}
	if !nonZero {
		return nil, errors.New("captured frame is empty")
	}
	return img, nil
}
