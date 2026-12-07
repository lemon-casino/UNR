//go:build windows

package host

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmNull         = 0x0000
	wmCancelMode   = 0x001F
	wmLButtonDown  = 0x0201
	wmLButtonUp    = 0x0202
	wmRButtonDown  = 0x0204
	wmRButtonUp    = 0x0205
	wmMouseMove    = 0x0200
	wmTimer        = 0x0113
	wmApp          = 0x8000
	wmAppArm       = wmApp + 1
	wmAppMouseUp   = wmApp + 2
	wmAppStartDrag = wmApp + 3
	wmAppDisarm    = wmApp + 4

	wsPopup         = 0x80000000
	wsExTopmost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	swHide      = 0
	swShowNoAct = 4
	swShow      = 5
	lwaAlpha    = 0x00000002
	ulwAlpha    = 0x00000002
	acSrcOver   = 0x00
	acSrcAlpha  = 0x01
	gwHwndPrev  = 3
	vkLButton   = 0x01
	vkRButton   = 0x02
	vkEscape    = 0x1B

	dtCenter      = 0x00000001
	dtVCenter     = 0x00000004
	dtSingleLine  = 0x00000020
	dtEndEllipsis = 0x00008000
	dtNoPrefix    = 0x00000800

	dndDisarmTimerID   = 1
	dndExitMarginPx    = 6
	dndDragThresholdPx = 8
)

var (
	dndGdi32 = windows.NewLazySystemDLL("gdi32.dll")

	procRegisterClassExW           = user32.NewProc("RegisterClassExW")
	procCreateWindowExW            = user32.NewProc("CreateWindowExW")
	procDestroyWindow              = user32.NewProc("DestroyWindow")
	procDefWindowProcW             = user32.NewProc("DefWindowProcW")
	procTranslateMessage           = user32.NewProc("TranslateMessage")
	procDispatchMessageW           = user32.NewProc("DispatchMessageW")
	procPostMessageW               = user32.NewProc("PostMessageW")
	procClientToScreen             = user32.NewProc("ClientToScreen")
	procUpdateLayeredWindow        = user32.NewProc("UpdateLayeredWindow")
	procSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	procSetTimer                   = user32.NewProc("SetTimer")
	procKillTimer                  = user32.NewProc("KillTimer")
	procDrawTextW                  = user32.NewProc("DrawTextW")
	procSetActiveWindow            = user32.NewProc("SetActiveWindow")
	procReleaseCapture             = user32.NewProc("ReleaseCapture")
	procGetGUIThreadInfo           = user32.NewProc("GetGUIThreadInfo")
	procGetCursorPos               = user32.NewProc("GetCursorPos")

	procCreateCompatibleDC = dndGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC           = dndGdi32.NewProc("DeleteDC")
	procCreateDIBSection   = dndGdi32.NewProc("CreateDIBSection")
	procSelectObject       = dndGdi32.NewProc("SelectObject")
	procDeleteObject       = dndGdi32.NewProc("DeleteObject")
	procCreateFontW        = dndGdi32.NewProc("CreateFontW")
	procSetBkMode          = dndGdi32.NewProc("SetBkMode")
	procSetTextColor       = dndGdi32.NewProc("SetTextColor")

	dndClassOnce     sync.Once
	dndClassErr      error
	dndWndProcCB     uintptr
	dndMouseHookOnce sync.Once
	dndMouseHookCB   uintptr

	activeDnDRunner atomic.Pointer[winDragDropRunner]
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type bitmapInfo struct {
	bmiHeader bitmapInfoHeader
	bmiColors [1]uint32
}

type blendFunction struct {
	blendOp             byte
	blendFlags          byte
	sourceConstantAlpha byte
	alphaFormat         byte
}

type size2D struct {
	cx int32
	cy int32
}

type guiThreadInfo struct {
	cbSize        uint32
	flags         uint32
	hwndActive    uintptr
	hwndFocus     uintptr
	hwndCapture   uintptr
	hwndMenuOwner uintptr
	hwndMoveSize  uintptr
	hwndCaret     uintptr
	rcCaret       WindowRect
}

type pendingGuestDrag struct {
	target IMETarget
	vmHwnd uintptr
	paths  []string
}

type winDragDropRunner struct {
	bridge       *DragDropBridge
	staThreadID  uint32
	hookThreadID uint32
	hwnd         uintptr // invisible/visual IDropTarget overlay (WS_EX_NOACTIVATE)
	dragHwnd     uintptr // activatable 1x1 click-through helper for DoDragDrop foreground handoff
	staDone      chan struct{}
	hookDone     chan struct{}
	closeOnce    sync.Once
	closing      atomic.Bool

	// Guarded by stateMu: mouse-hook -> STA thread handoff.
	stateMu      sync.Mutex
	armTarget    IMETarget
	armVMHwnd    uintptr
	overlayShown bool
	dragActive   bool
	dragOutQueue []pendingGuestDrag

	// Updated exclusively on hookThread (single OS WH_MOUSE_LL thread).
	externalDrag   bool
	internalDrag   bool
	internalMoved  bool
	internalExited bool
	internalDownPt point
	internalTarget IMETarget
	internalVMHwnd uintptr
	internalRect   WindowRect

	// Cross-thread state between hookThread, worker goroutines, and staThread.
	lastUpHwnd      atomic.Uintptr
	lastUpPt        atomic.Uint64
	dragOutInFlight atomic.Bool
	oleDragActive   atomic.Bool
	oleDragCancel   atomic.Bool
	oleDragWake     chan struct{}
}

func dndOverlayClassName() *uint16 {
	p, _ := syscall.UTF16PtrFromString("ReimsGoDropOverlay")
	return p
}

func ensureDnDWindowClass(hInst uintptr) error {
	dndClassOnce.Do(func() {
		dndWndProcCB = syscall.NewCallback(dndOverlayWndProc)
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   dndWndProcCB,
			hInstance:     hInst,
			lpszClassName: dndOverlayClassName(),
		}
		atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			dndClassErr = fmt.Errorf("RegisterClassExW: %w", err)
		}
	})
	return dndClassErr
}

func getDnDMouseHookCallback() uintptr {
	dndMouseHookOnce.Do(func() {
		dndMouseHookCB = syscall.NewCallback(dndMouseLowLevelProc)
	})
	return dndMouseHookCB
}

func startWinDragDropRunner(b *DragDropBridge) (*winDragDropRunner, error) {
	r := &winDragDropRunner{
		bridge:      b,
		staDone:     make(chan struct{}),
		hookDone:    make(chan struct{}),
		oleDragWake: make(chan struct{}, 1),
	}
	activeDnDRunner.Store(r)

	// Start the OLE STA thread first so r.hwnd and r.dragHwnd exist before
	// WH_MOUSE_LL begins posting messages from the dedicated hook thread.
	staReady := make(chan error, 1)
	go r.staThread(staReady)
	if err := <-staReady; err != nil {
		activeDnDRunner.CompareAndSwap(r, nil)
		return nil, err
	}

	// Keep WH_MOUSE_LL on its own ultra-lightweight OS thread so GDI rendering,
	// cross-process COM calls, and DoDragDrop can NEVER stall Windows mouse input.
	hookReady := make(chan error, 1)
	go r.hookThread(hookReady)
	if err := <-hookReady; err != nil {
		activeDnDRunner.CompareAndSwap(r, nil)
		if r.staThreadID != 0 {
			_, _, _ = procPostThreadMessageW.Call(uintptr(r.staThreadID), wmQuit, 0, 0)
		}
		<-r.staDone
		return nil, err
	}
	return r, nil
}

func (r *winDragDropRunner) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.closing.Store(true)
		r.oleDragCancel.Store(true)
		r.signalOLEDragWake()
		activeDnDRunner.CompareAndSwap(r, nil)
		if r.hookThreadID != 0 {
			_, _, _ = procPostThreadMessageW.Call(uintptr(r.hookThreadID), wmQuit, 0, 0)
		}
		<-r.hookDone
		if r.staThreadID != 0 {
			if r.oleDragActive.Load() {
				r.abortActiveOLEDrag()
			}
			_, _, _ = procPostThreadMessageW.Call(uintptr(r.staThreadID), wmQuit, 0, 0)
		}
		<-r.staDone
	})
}

func (r *winDragDropRunner) signalOLEDragWake() {
	select {
	case r.oleDragWake <- struct{}{}:
	default:
	}
}

func (r *winDragDropRunner) staCaptureWindow() uintptr {
	if r.staThreadID == 0 {
		return 0
	}
	var info guiThreadInfo
	info.cbSize = uint32(unsafe.Sizeof(info))
	if ok, _, _ := procGetGUIThreadInfo.Call(uintptr(r.staThreadID), uintptr(unsafe.Pointer(&info))); ok != 0 {
		return info.hwndCapture
	}
	return 0
}

func (r *winDragDropRunner) abortActiveOLEDrag() {
	r.oleDragCancel.Store(true)
	if capHwnd := r.staCaptureWindow(); capHwnd != 0 {
		procPostMessageW.Call(capHwnd, wmKeyDown, vkEscape, 0)
		procPostMessageW.Call(capHwnd, wmCancelMode, 0, 0)
	}
	if r.dragHwnd != 0 {
		procPostMessageW.Call(r.dragHwnd, wmKeyDown, vkEscape, 0)
		procPostMessageW.Call(r.dragHwnd, wmCancelMode, 0, 0)
	}
	if r.staThreadID != 0 {
		procPostThreadMessageW.Call(uintptr(r.staThreadID), wmKeyDown, vkEscape, 0)
		procPostThreadMessageW.Call(uintptr(r.staThreadID), wmNull, 0, 0)
	}
}

func (r *winDragDropRunner) hookThread(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(r.hookDone)

	tid, _, _ := procGetCurrentThreadId.Call()
	r.hookThreadID = uint32(tid)

	var msg winMsg
	_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	hhook, _, err := procSetWindowsHookExW.Call(whMouseLL, getDnDMouseHookCallback(), hInst, 0)
	if hhook == 0 {
		ready <- fmt.Errorf("SetWindowsHookExW(WH_MOUSE_LL): %w", err)
		return
	}
	defer procUnhookWindowsHookEx.Call(hhook)

	ready <- nil

	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
	}
}

func (r *winDragDropRunner) staThread(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(r.staDone)

	tid, _, _ := procGetCurrentThreadId.Call()
	r.staThreadID = uint32(tid)

	var msg winMsg
	_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)

	hr, _, _ := procOleInitialize.Call(0)
	if int32(hr) < 0 {
		ready <- fmt.Errorf("OleInitialize: 0x%x", uint32(hr))
		return
	}
	defer procOleUninitialize.Call()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	if err := ensureDnDWindowClass(hInst); err != nil {
		ready <- err
		return
	}

	hwnd, _, err := procCreateWindowExW.Call(
		wsExLayered|wsExToolWindow|wsExNoActivate,
		uintptr(unsafe.Pointer(dndOverlayClassName())),
		0,
		wsPopup,
		0, 0, 1, 1,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		ready <- fmt.Errorf("CreateWindowExW(ReimsGoDropOverlay): %w", err)
		return
	}
	r.hwnd = hwnd
	defer procDestroyWindow.Call(hwnd)

	// Dedicated activatable, click-through 1x1 window used exclusively to hold
	// foreground focus when handing a guest drag over to Windows OLE DoDragDrop.
	dragHwnd, _, err := procCreateWindowExW.Call(
		wsExLayered|wsExToolWindow|wsExTransparent,
		uintptr(unsafe.Pointer(dndOverlayClassName())),
		0,
		wsPopup,
		0, 0, 1, 1,
		0, 0, hInst, 0,
	)
	if dragHwnd == 0 {
		ready <- fmt.Errorf("CreateWindowExW(ReimsGoDragHost): %w", err)
		return
	}
	procSetLayeredWindowAttributes.Call(dragHwnd, 0, 1, lwaAlpha)
	r.dragHwnd = dragHwnd
	defer procDestroyWindow.Call(dragHwnd)

	dt := newOLEDropTarget(
		r.handleOLEDropEnter,
		r.handleOLEDropLeave,
		r.handleOLEDropComplete,
	)
	if hr, _, _ := procRegisterDragDrop.Call(hwnd, dt.addr); int32(hr) < 0 {
		dtRelease(dt.addr)
		ready <- fmt.Errorf("RegisterDragDrop: 0x%x", uint32(hr))
		return
	}
	defer func() {
		procRevokeDragDrop.Call(hwnd)
		dtRelease(dt.addr)
	}()

	ready <- nil

	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func dndOverlayWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	r := activeDnDRunner.Load()
	if r != nil && hwnd == r.hwnd {
		switch msg {
		case wmAppArm:
			r.armOverlayOnSTA()
			return 0
		case wmAppMouseUp:
			r.scheduleDisarmOnSTA()
			return 0
		case wmAppDisarm:
			r.disarmIfInactiveOnSTA()
			return 0
		case wmTimer:
			if wp == dndDisarmTimerID {
				procKillTimer.Call(hwnd, dndDisarmTimerID)
				r.disarmIfIdleOnSTA()
				return 0
			}
		case wmAppStartDrag:
			r.drainGuestDragOutOnSTA()
			return 0
		}
	}
	res, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
	return res
}

func (r *winDragDropRunner) matchVMWindowAtPoint(pt point) (uintptr, IMETarget, bool) {
	if r == nil || r.bridge == nil {
		return 0, IMETarget{}, false
	}
	m := r.bridge.targetByPID.Load()
	if m == nil || len(*m) == 0 {
		return 0, IMETarget{}, false
	}
	var hwnd uintptr
	if unsafe.Sizeof(uintptr(0)) == 8 {
		packed := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
		hwnd, _, _ = procWindowFromPoint.Call(packed)
		if hwnd != 0 {
			if root, _, _ := procGetAncestor.Call(hwnd, gaRoot); root != 0 {
				hwnd = root
			}
		}
	}
	if hwnd == 0 || hwnd == r.hwnd || hwnd == r.dragHwnd {
		return 0, IMETarget{}, false
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 0, IMETarget{}, false
	}
	t, ok := (*m)[pid]
	return hwnd, t, ok
}

func windowAtPoint(pt point) uintptr {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return 0
	}
	packed := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
	hwnd, _, _ := procWindowFromPoint.Call(packed)
	return hwnd
}

func packPoint(pt point) uint64 {
	return uint64(uint32(pt.X)) | (uint64(uint32(pt.Y)) << 32)
}

func unpackPoint(v uint64) point {
	return point{X: int32(uint32(v)), Y: int32(uint32(v >> 32))}
}

func pointInRect(pt point, rc WindowRect) bool {
	return pt.X >= rc.Left && pt.X < rc.Right && pt.Y >= rc.Top && pt.Y < rc.Bottom
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func (r *winDragDropRunner) recordMouseUp(pt point) {
	r.lastUpPt.Store(packPoint(pt))
	r.lastUpHwnd.Store(windowAtPoint(pt))
}

func getClientScreenRect(hwnd uintptr) (WindowRect, bool) {
	var client WindowRect
	if ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return WindowRect{}, false
	}
	if client.Right <= 0 || client.Bottom <= 0 {
		return WindowRect{}, false
	}
	origin := point{X: 0, Y: 0}
	if ok, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&origin))); ok == 0 {
		return WindowRect{}, false
	}
	return WindowRect{
		Left:   origin.X,
		Top:    origin.Y,
		Right:  origin.X + client.Right,
		Bottom: origin.Y + client.Bottom,
	}, true
}

func dndMouseLowLevelProc(nCode int32, wParam uintptr, ms *msLLHookStruct) uintptr {
	if nCode == hcAction && ms != nil && (ms.flags&llmhfInjected) == 0 {
		if r := activeDnDRunner.Load(); r != nil {
			// While our own OLE DoDragDrop is active, never arm our Host->VM
			// overlay or mutate drag state; only observe release/cancel to wake
			// the watchdog immediately if Windows drops a capture message.
			if r.oleDragActive.Load() {
				if wParam == wmLButtonUp {
					r.recordMouseUp(ms.pt)
					r.signalOLEDragWake()
				} else if wParam == wmRButtonDown {
					r.signalOLEDragWake()
				}
				res, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(ms)))
				return res
			}

			switch wParam {
			case wmLButtonDown, wmRButtonDown:
				vmHwnd, target, isVM := r.matchVMWindowAtPoint(ms.pt)
				if isVM && wParam == wmLButtonDown {
					r.externalDrag = false
					if rect, ok := getClientScreenRect(vmHwnd); ok && pointInRect(ms.pt, rect) {
						r.internalDrag = true
						r.internalMoved = false
						r.internalExited = false
						r.internalDownPt = ms.pt
						r.internalTarget = target
						r.internalVMHwnd = vmHwnd
						r.internalRect = rect
						r.lastUpHwnd.Store(0)
						r.lastUpPt.Store(0)
					} else {
						// Titlebar/window-frame drags move or resize the VM window;
						// never treat them as a macOS guest file drag.
						r.internalDrag = false
						r.internalMoved = false
						r.internalExited = false
					}
				} else if !isVM {
					r.internalDrag = false
					r.internalMoved = false
					r.internalExited = false
					r.externalDrag = true
				} else {
					r.internalDrag = false
					r.internalMoved = false
					r.internalExited = false
					r.externalDrag = false
				}
			case wmMouseMove:
				// Self-heal stale drag flags if a button-up was missed (e.g. UAC
				// desktop switch or elevated window), preventing stuck overlays.
				if (r.externalDrag || r.internalDrag) && !asyncKeyDown(vkLButton) && !asyncKeyDown(vkRButton) {
					r.externalDrag = false
					r.internalDrag = false
					r.internalMoved = false
					r.internalExited = false
					if r.hwnd != 0 {
						procPostMessageW.Call(r.hwnd, wmAppDisarm, 0, 0)
					}
				} else if r.externalDrag {
					if vmHwnd, target, isVM := r.matchVMWindowAtPoint(ms.pt); isVM {
						r.stateMu.Lock()
						already := r.overlayShown && r.armVMHwnd == vmHwnd
						r.armTarget = target
						r.armVMHwnd = vmHwnd
						r.stateMu.Unlock()
						if !already && r.hwnd != 0 {
							procPostMessageW.Call(r.hwnd, wmAppArm, 0, 0)
						}
					} else {
						r.stateMu.Lock()
						shouldDisarm := r.overlayShown && !r.dragActive
						r.stateMu.Unlock()
						if shouldDisarm && r.hwnd != 0 {
							procPostMessageW.Call(r.hwnd, wmAppDisarm, 0, 0)
						}
					}
				} else if r.internalDrag {
					if !r.internalMoved &&
						(absInt32(ms.pt.X-r.internalDownPt.X) >= dndDragThresholdPx ||
							absInt32(ms.pt.Y-r.internalDownPt.Y) >= dndDragThresholdPx) {
						r.internalMoved = true
					}
					if !r.internalExited && r.internalMoved && r.internalRect.Right > r.internalRect.Left {
						rc := r.internalRect
						outside := ms.pt.X < rc.Left-dndExitMarginPx ||
							ms.pt.X > rc.Right+dndExitMarginPx ||
							ms.pt.Y < rc.Top-dndExitMarginPx ||
							ms.pt.Y > rc.Bottom+dndExitMarginPx
						if outside {
							r.internalExited = true
							target := r.internalTarget
							vmHwnd := r.internalVMHwnd
							go r.handleGuestDragExited(target, vmHwnd)
						}
					}
				}
			case wmLButtonUp, wmRButtonUp:
				r.recordMouseUp(ms.pt)
				if r.externalDrag {
					r.externalDrag = false
					if r.hwnd != 0 {
						procPostMessageW.Call(r.hwnd, wmAppMouseUp, 0, 0)
					}
				}
				if r.internalDrag {
					exited := r.internalExited
					moved := r.internalMoved
					target := r.internalTarget
					r.internalDrag = false
					r.internalMoved = false
					r.internalExited = false
					// Only refresh macOS drag pasteboard baseline after an actual
					// pointer drag inside the VM (plain clicks never start a drag).
					if !exited && moved && r.bridge.cb.OnGuestDragEnd != nil {
						go r.bridge.cb.OnGuestDragEnd(target)
					}
				}
			}
		}
	}
	res, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(ms)))
	return res
}

func (r *winDragDropRunner) armOverlayOnSTA() {
	r.stateMu.Lock()
	vmHwnd := r.armVMHwnd
	alreadyActive := r.dragActive
	r.stateMu.Unlock()
	if vmHwnd == 0 || r.hwnd == 0 {
		return
	}
	rc, ok := getClientScreenRect(vmHwnd)
	if !ok {
		return
	}
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	if w < 64 || h < 64 {
		return
	}

	procKillTimer.Call(r.hwnd, dndDisarmTimerID)

	// Place strictly right above vmHwnd without covering foreground apps (Explorer)
	// or Explorer's topmost SysDragImage preview.
	insertAfter := uintptr(hwndTop)
	if prev, _, _ := procGetWindow.Call(vmHwnd, gwHwndPrev); prev != 0 && prev != r.hwnd {
		prevEx, _ := getWindowLong(prev, gwlExStyle)
		vmEx, _ := getWindowLong(vmHwnd, gwlExStyle)
		if (prevEx&wsExTopmost) == 0 || (vmEx&wsExTopmost) != 0 {
			insertAfter = prev
		}
	}

	if !alreadyActive {
		r.renderOverlaySurface(rc.Left, rc.Top, w, h, false, "")
	}
	procSetWindowPos.Call(
		r.hwnd,
		insertAfter,
		uintptr(rc.Left), uintptr(rc.Top),
		uintptr(w), uintptr(h),
		swpNoActivate|swpShowWindow,
	)

	r.stateMu.Lock()
	r.overlayShown = true
	r.stateMu.Unlock()
}

const swpNoActivate = 0x0010

func (r *winDragDropRunner) hideOverlayOnSTA() {
	procKillTimer.Call(r.hwnd, dndDisarmTimerID)
	if r.hwnd != 0 {
		procShowWindow.Call(r.hwnd, swHide)
	}
	r.stateMu.Lock()
	r.overlayShown = false
	r.dragActive = false
	r.stateMu.Unlock()
}

func (r *winDragDropRunner) scheduleDisarmOnSTA() {
	r.stateMu.Lock()
	shown := r.overlayShown
	active := r.dragActive
	r.stateMu.Unlock()
	if !shown {
		return
	}
	if !active {
		// Never entered OLE DragEnter (e.g. non-file drag); hide immediately.
		r.hideOverlayOnSTA()
		return
	}
	// Give OLE DoDragDrop a brief window to invoke IDropTarget::Drop after LBUTTONUP.
	procSetTimer.Call(r.hwnd, dndDisarmTimerID, 250, 0)
}

func (r *winDragDropRunner) disarmIfIdleOnSTA() {
	r.hideOverlayOnSTA()
}

func (r *winDragDropRunner) disarmIfInactiveOnSTA() {
	r.stateMu.Lock()
	shouldHide := r.overlayShown && !r.dragActive
	r.stateMu.Unlock()
	if shouldHide {
		r.hideOverlayOnSTA()
	}
}

func (r *winDragDropRunner) handleOLEDropEnter(hasFiles bool) {
	if !hasFiles {
		r.hideOverlayOnSTA()
		return
	}
	r.stateMu.Lock()
	r.dragActive = true
	vmHwnd := r.armVMHwnd
	target := r.armTarget
	r.stateMu.Unlock()

	rc, ok := getClientScreenRect(vmHwnd)
	if !ok {
		return
	}
	label := "Drop to copy to macOS Desktop"
	if r.bridge.cb.LabelForVM != nil {
		if s := r.bridge.cb.LabelForVM(target.VMName); s != "" {
			label = s
		}
	}
	r.renderOverlaySurface(rc.Left, rc.Top, rc.Right-rc.Left, rc.Bottom-rc.Top, true, label)
}

func (r *winDragDropRunner) handleOLEDropLeave() {
	r.hideOverlayOnSTA()
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (r *winDragDropRunner) handleOLEDropComplete(paths []string) {
	r.stateMu.Lock()
	target := r.armTarget
	vmHwnd := r.armVMHwnd
	r.stateMu.Unlock()

	var dropPt DropPoint
	var pt point
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		if rc, rcOK := getClientScreenRect(vmHwnd); rcOK && rc.Right > rc.Left && rc.Bottom > rc.Top {
			rx := float64(pt.X-rc.Left) / float64(rc.Right-rc.Left)
			ry := float64(pt.Y-rc.Top) / float64(rc.Bottom-rc.Top)
			dropPt = DropPoint{X: clamp01(rx), Y: clamp01(ry), Valid: true}
		}
	}

	r.hideOverlayOnSTA()
	if len(paths) == 0 {
		return
	}
	if r.bridge.cb.OnDropToVMAt != nil {
		go r.bridge.cb.OnDropToVMAt(target, paths, dropPt)
		return
	}
	if r.bridge.cb.OnDropToVM != nil {
		go r.bridge.cb.OnDropToVM(target, paths)
	}
}

func (r *winDragDropRunner) handleGuestDragExited(target IMETarget, vmHwnd uintptr) {
	if r.bridge.cb.OnDragFromVM == nil {
		return
	}
	if !r.dragOutInFlight.CompareAndSwap(false, true) {
		return
	}
	defer r.dragOutInFlight.Store(false)

	paths, ok := r.bridge.cb.OnDragFromVM(target)
	if !ok || len(paths) == 0 {
		return
	}

	// If the user is still holding the left mouse button, hand off to native
	// Windows OLE DoDragDrop on the STA thread so they can drop into ANY
	// Windows folder or app.
	if asyncKeyDown(vkLButton) && r.hwnd != 0 {
		r.stateMu.Lock()
		r.dragOutQueue = append(r.dragOutQueue, pendingGuestDrag{
			target: target,
			vmHwnd: vmHwnd,
			paths:  paths,
		})
		r.stateMu.Unlock()
		procPostMessageW.Call(r.hwnd, wmAppStartDrag, 0, 0)
		return
	}

	// User already released LMB before the transfer finished (e.g. fast flick or
	// large folder). Copy directly to the Windows Desktop or Explorer folder under
	// the release cursor, and put CF_HDROP onto the clipboard for non-shell apps.
	r.deliverGuestDragFallback(target, paths)
}

func (r *winDragDropRunner) isManagedDragForeground(fgHwnd, vmHwnd uintptr) bool {
	if fgHwnd == 0 {
		return false
	}
	if fgHwnd == vmHwnd || fgHwnd == r.dragHwnd || fgHwnd == r.hwnd {
		return true
	}
	pid := windowPID(fgHwnd)
	if pid == 0 {
		return false
	}
	if pid == uint32(os.Getpid()) {
		return true
	}
	if r.bridge != nil {
		if m := r.bridge.targetByPID.Load(); m != nil {
			if _, ok := (*m)[pid]; ok {
				return true
			}
		}
	}
	return false
}

// acquireDragForegroundOnSTA transfers foreground focus and mouse capture from
// the VM window to our invisible click-through dragHwnd so ole32!DoDragDrop
// actually receives WM_MOUSEMOVE / WM_LBUTTONUP. If Windows refuses foreground
// ownership, it returns false so the caller NEVER enters a hung DoDragDrop.
func (r *winDragDropRunner) acquireDragForegroundOnSTA(vmHwnd uintptr) bool {
	if r.dragHwnd == 0 || !asyncKeyDown(vkLButton) {
		return false
	}
	fgHwnd, _, _ := procGetForegroundWindow.Call()
	if !r.isManagedDragForeground(fgHwnd, vmHwnd) {
		return false
	}
	curTid, _, _ := procGetCurrentThreadId.Call()
	var fgTid uintptr
	if fgHwnd != 0 {
		fgTid, _, _ = procGetWindowThreadProcessId.Call(fgHwnd, 0)
	}

	procShowWindow.Call(r.dragHwnd, swShow)

	attached := false
	if fgTid != 0 && fgTid != curTid {
		if ok, _, _ := procAttachThreadInput.Call(curTid, fgTid, 1); ok != 0 {
			attached = true
		}
	}
	// Release QEMU's mouse capture within the shared input queue so Windows
	// routes mouse movement and LMB-up to ole32!DoDragDrop instead of QEMU.
	procReleaseCapture.Call()
	procBringWindowToTop.Call(r.dragHwnd)
	procSetForegroundWin.Call(r.dragHwnd)
	procSetActiveWindow.Call(r.dragHwnd)
	if attached {
		procAttachThreadInput.Call(curTid, fgTid, 0)
	}

	nowFg, _, _ := procGetForegroundWindow.Call()
	if nowFg != r.dragHwnd {
		procShowWindow.Call(r.dragHwnd, swHide)
		return false
	}
	return true
}

// watchOLEDrag guarantees ole32!DoDragDrop can never hang and leave Explorer's
// IDropTarget locked in DragEnter (which would break all host file dragging).
func (r *winDragDropRunner) watchOLEDrag(done <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()

	startedAt := time.Now()
	var releasedAt time.Time
	wakeDropPosted := false
	forceCancelPosted := false

	for {
		select {
		case <-done:
			return
		case <-r.oleDragWake:
		case <-ticker.C:
		}

		if r.closing.Load() || time.Since(startedAt) > 60*time.Second {
			r.abortActiveOLEDrag()
			return
		}

		if asyncKeyDown(vkLButton) {
			continue
		}
		if releasedAt.IsZero() {
			releasedAt = time.Now()
		}

		elapsed := time.Since(releasedAt)
		if !wakeDropPosted && elapsed >= 80*time.Millisecond {
			wakeDropPosted = true
			var pt point
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			lParam := uintptr(uint16(pt.X)) | (uintptr(uint16(pt.Y)) << 16)
			if capHwnd := r.staCaptureWindow(); capHwnd != 0 {
				procPostMessageW.Call(capHwnd, wmLButtonUp, 0, lParam)
			}
			if r.dragHwnd != 0 {
				procPostMessageW.Call(r.dragHwnd, wmLButtonUp, 0, lParam)
			}
			if r.staThreadID != 0 {
				procPostThreadMessageW.Call(uintptr(r.staThreadID), wmMouseMove, 0, lParam)
			}
		}
		if !forceCancelPosted && elapsed >= 300*time.Millisecond {
			forceCancelPosted = true
			r.abortActiveOLEDrag()
		}
	}
}

func (r *winDragDropRunner) waitReleaseAndDeliverFallback(item pendingGuestDrag) {
	deadline := time.Now().Add(30 * time.Second)
	for asyncKeyDown(vkLButton) {
		if r.closing.Load() || time.Now().After(deadline) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	if r.closing.Load() {
		return
	}
	// Give WH_MOUSE_LL a brief moment to record lastUpHwnd/lastUpPt if LMB just released.
	time.Sleep(20 * time.Millisecond)
	r.deliverGuestDragFallback(item.target, item.paths)
}

func (r *winDragDropRunner) drainGuestDragOutOnSTA() {
	for {
		r.stateMu.Lock()
		if len(r.dragOutQueue) == 0 {
			r.stateMu.Unlock()
			return
		}
		item := r.dragOutQueue[0]
		r.dragOutQueue = r.dragOutQueue[1:]
		r.stateMu.Unlock()

		if !asyncKeyDown(vkLButton) {
			go r.deliverGuestDragFallback(item.target, item.paths)
			continue
		}

		r.hideOverlayOnSTA()
		if !r.acquireDragForegroundOnSTA(item.vmHwnd) {
			// Foreground takeover was refused; never call DoDragDrop without
			// foreground ownership (which would stall Explorer's drop target).
			go r.waitReleaseAndDeliverFallback(item)
			continue
		}

		deskDir := WindowsDesktopDir()
		newDeskNames := filterNewDesktopNames(deskDir, item.paths)

		r.oleDragCancel.Store(false)
		r.oleDragActive.Store(true)
		watchDone := make(chan struct{})
		go r.watchOLEDrag(watchDone)

		hr, _, dropped := runOLEDoDragDrop(item.paths, &r.oleDragCancel)

		close(watchDone)
		r.oleDragActive.Store(false)
		r.oleDragCancel.Store(false)
		procReleaseCapture.Call()
		procShowWindow.Call(r.dragHwnd, swHide)

		if dropped {
			if len(newDeskNames) > 0 {
				upHwnd := r.lastUpHwnd.Load()
				upPt := unpackPoint(r.lastUpPt.Load())
				if upHwnd == 0 || upHwnd == r.hwnd || upHwnd == r.dragHwnd {
					var pt point
					if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
						upPt = pt
						upHwnd = windowAtPoint(pt)
					}
				}
				if dst, kind := resolveDropDestination(upHwnd); kind == dropTargetDesktop && dst != "" {
					go positionDesktopItemsAtPoint(dst, newDeskNames, upPt, true)
				}
			}
			if r.bridge.cb.OnGuestDropComplete != nil {
				names := make([]string, len(item.paths))
				for i, p := range item.paths {
					names[i] = baseName(p)
				}
				go r.bridge.cb.OnGuestDropComplete(item.target, names)
			}
		} else if hr != dragDropSCancel && !r.closing.Load() {
			if asyncKeyDown(vkLButton) {
				go r.waitReleaseAndDeliverFallback(item)
			} else {
				go r.deliverGuestDragFallback(item.target, item.paths)
			}
		}
	}
}

func baseName(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' || p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

func (r *winDragDropRunner) deliverGuestDragFallback(target IMETarget, paths []string) {
	upHwnd := r.lastUpHwnd.Load()
	upPt := unpackPoint(r.lastUpPt.Load())
	if upHwnd == 0 {
		var pt point
		if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
			upPt = pt
			upHwnd = windowAtPoint(pt)
		}
	} else if upHwnd == r.hwnd || upHwnd == r.dragHwnd {
		upHwnd = windowAtPoint(upPt)
	}
	// If the user dragged back into the VM window before releasing, treat as cancelled.
	if _, _, isVM := r.matchVMWindowAtPoint(upPt); isVM {
		return
	}
	destDir, targetKind := resolveDropDestination(upHwnd)
	if destDir == "" {
		return
	}
	copied, err := CopyPathsToDir(paths, destDir)
	if err != nil {
		if r.bridge.cb.Log != nil {
			r.bridge.cb.Log(target.VMName, "Guest drag-out copy failed: "+err.Error())
		}
		return
	}
	if len(copied) == 0 {
		return
	}
	if targetKind == dropTargetDesktop {
		// Position the newly copied Desktop icons at the exact release spot
		// (when Windows Desktop Auto Arrange is off).
		go positionDesktopItemsAtPoint(destDir, append([]string(nil), copied...), upPt, false)
	}
	copiedClip := false
	if targetKind == dropTargetOther {
		// Also place the destination paths on the Windows clipboard so Ctrl+V works
		// immediately in apps like Chrome/WeChat if the user released before transfer finished.
		full := make([]string, len(copied))
		for i, name := range copied {
			full[i] = destDir + `\` + name
		}
		copiedClip = WriteFilesToClipboard(full)
	}
	if r.bridge.cb.OnGuestCopyFallback != nil {
		r.bridge.cb.OnGuestCopyFallback(target, destDir, copied, copiedClip)
	}
}

// renderOverlaySurface draws either an invisible 1-alpha hit-test plane (when
// armed before DragEnter) or a sleek macOS-style translucent border + centered
// dark capsule pill via UpdateLayeredWindow.
func (r *winDragDropRunner) renderOverlaySurface(screenX, screenY, w, h int32, visible bool, label string) {
	if r.hwnd == 0 || w <= 0 || h <= 0 {
		return
	}
	hdc, _, _ := procCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return
	}
	defer procDeleteDC.Call(hdc)

	bi := bitmapInfo{
		bmiHeader: bitmapInfoHeader{
			biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			biWidth:       w,
			biHeight:      -h, // top-down DIB
			biPlanes:      1,
			biBitCount:    32,
			biCompression: 0, // BI_RGB
		},
	}
	var bits unsafe.Pointer
	hBmp, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hBmp == 0 || bits == nil {
		return
	}
	defer procDeleteObject.Call(hBmp)
	oldBmp, _, _ := procSelectObject.Call(hdc, hBmp)
	defer procSelectObject.Call(hdc, oldBmp)

	pixels := unsafe.Slice((*uint32)(bits), int(w)*int(h))

	if !visible {
		// Premultiplied ARGB(1, 0, 0, 0): invisible to the human eye, hit-testable by Win32 OLE.
		for i := range pixels {
			pixels[i] = 0x01000000
		}
	} else {
		// Subtle blue translucent wash + crisp 4px Apple-blue inner frame.
		const (
			washPixel   uint32 = 0x16021126 // alpha=22, premultiplied blue tint
			borderPixel uint32 = 0xD80A6FD8 // alpha=216, premultiplied #0A84FF
			pillBg      uint32 = 0xE614161B // alpha=230, premultiplied dark capsule
			pillEdge    uint32 = 0x45454A54 // alpha=69, subtle light hairline
		)
		const borderW int32 = 4
		for y := int32(0); y < h; y++ {
			row := int(y) * int(w)
			isEdgeY := y < borderW || y >= h-borderW
			for x := int32(0); x < w; x++ {
				if isEdgeY || x < borderW || x >= w-borderW {
					pixels[row+int(x)] = borderPixel
				} else {
					pixels[row+int(x)] = washPixel
				}
			}
		}

		// Centered rounded capsule pill.
		pillW := min(max(int32(340), w/3), w-40)
		pillH := int32(48)
		pillX := (w - pillW) / 2
		pillY := (h - pillH) / 2
		rad := pillH / 2
		if pillW > 80 && pillH > 20 && pillX >= 0 && pillY >= 0 {
			for dy := int32(0); dy < pillH; dy++ {
				row := int(pillY+dy) * int(w)
				for dx := int32(0); dx < pillW; dx++ {
					cx := int32(0)
					if dx < rad {
						cx = rad - dx
					} else if dx >= pillW-rad {
						cx = dx - (pillW - rad - 1)
					}
					cy := dy - rad
					if cx > 0 {
						d2 := cx*cx + cy*cy
						if d2 > rad*rad {
							continue
						}
						if d2 >= (rad-1)*(rad-1) {
							pixels[row+int(pillX+dx)] = pillEdge
							continue
						}
					} else if dy == 0 || dy == pillH-1 {
						pixels[row+int(pillX+dx)] = pillEdge
						continue
					}
					pixels[row+int(pillX+dx)] = pillBg
				}
			}

			// Draw crisp white label via GDI DrawTextW, then restore opaque alpha
			// on painted text pixels (GDI zeroes the alpha byte of rendered glyphs).
			if label != "" {
				fontName, _ := syscall.UTF16PtrFromString("Segoe UI")
				hFont, _, _ := procCreateFontW.Call(
					uintptr(^uint32(17)+1), // -18px height
					0, 0, 0,
					600, // FW_SEMIBOLD
					0, 0, 0, 1, 0, 0, 5, 0,
					uintptr(unsafe.Pointer(fontName)),
				)
				if hFont != 0 {
					oldFont, _, _ := procSelectObject.Call(hdc, hFont)
					procSetBkMode.Call(hdc, 1) // TRANSPARENT
					procSetTextColor.Call(hdc, 0x00FFFFFF)
					txt, _ := syscall.UTF16FromString(label)
					rcText := WindowRect{
						Left:   pillX + 18,
						Top:    pillY,
						Right:  pillX + pillW - 18,
						Bottom: pillY + pillH,
					}
					procDrawTextW.Call(
						hdc,
						uintptr(unsafe.Pointer(&txt[0])),
						uintptr(len(txt)-1),
						uintptr(unsafe.Pointer(&rcText)),
						dtCenter|dtVCenter|dtSingleLine|dtEndEllipsis|dtNoPrefix,
					)
					procSelectObject.Call(hdc, oldFont)
					procDeleteObject.Call(hFont)

					// Fixup alpha channel on GDI-painted text pixels inside the pill.
					for y := pillY + 2; y < pillY+pillH-2; y++ {
						row := int(y) * int(w)
						for x := pillX + 12; x < pillX+pillW-12; x++ {
							px := pixels[row+int(x)]
							if (px & 0xFF000000) == 0 {
								// GDI overwrote alpha with 0 where text was drawn.
								pixels[row+int(x)] = 0xFF000000 | (px & 0x00FFFFFF)
							}
						}
					}
				}
			}
		}
	}

	ptDst := point{X: screenX, Y: screenY}
	ptSrc := point{X: 0, Y: 0}
	sz := size2D{cx: w, cy: h}
	blend := blendFunction{
		blendOp:             acSrcOver,
		sourceConstantAlpha: 255,
		alphaFormat:         acSrcAlpha,
	}
	procUpdateLayeredWindow.Call(
		r.hwnd,
		0,
		uintptr(unsafe.Pointer(&ptDst)),
		uintptr(unsafe.Pointer(&sz)),
		hdc,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
}
