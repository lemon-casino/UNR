//go:build windows

package host

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	inputKeyboard     = 1
	keyEventfKeyUp    = 0x0002
	llkhfExtended     = 0x00000001
	llkhfInjected     = 0x00000010
	vkMenuMask        = 0xE8 // Unassigned VK used by AutoHotkey/PowerToys to suppress Alt-menu & Win Start Menu

	vkLShift   = 0xA0
	vkRShift   = 0xA1
	vkLControl = 0xA2
	vkRControl = 0xA3
	vkLMenu    = 0xA4
	vkRMenu    = 0xA5
	vkLWin     = 0x5B
	vkRWin     = 0x5C
	vkShift    = 0x10
	vkControl  = 0x11
	vkMenu     = 0x12
)

// winKeybdInput mirrors Win32 INPUT for INPUT_KEYBOARD on amd64 (40 bytes total).
type winKeybdInput struct {
	inputType   uint32
	_pad0       uint32
	wVk         uint16
	wScan       uint16
	dwFlags     uint32
	time        uint32
	_pad1       uint32
	dwExtraInfo uintptr
	_unionPad   uint64
}

var (
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")

	activeShortcutBridge atomic.Pointer[ShortcutBridge]
	shortcutHookCBOnce   sync.Once
	shortcutHookCB       uintptr
)

func getShortcutHookCallback() uintptr {
	shortcutHookCBOnce.Do(func() {
		shortcutHookCB = syscall.NewCallback(shortcutLowLevelKeyboardProc)
	})
	return shortcutHookCB
}

func isModifierVK(vk uint32) bool {
	switch vk {
	case vkLShift, vkRShift, vkShift,
		vkLControl, vkRControl, vkControl,
		vkLMenu, vkRMenu, vkMenu,
		vkLWin, vkRWin:
		return true
	default:
		return false
	}
}

func asyncKeyDown(vk uint32) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return (uint16(r) & 0x8000) != 0
}

func readPhysicalModifiers() (ShortcutModMask, []string) {
	var mask ShortcutModMask
	release := make([]string, 0, 4)

	lCtrl := asyncKeyDown(vkLControl)
	rCtrl := asyncKeyDown(vkRControl)
	if lCtrl {
		mask |= ShortcutModCtrl
		release = append(release, "ctrl")
	}
	if rCtrl {
		mask |= ShortcutModCtrl
		release = append(release, "ctrl_r")
	}

	lAlt := asyncKeyDown(vkLMenu)
	rAlt := asyncKeyDown(vkRMenu)
	if lAlt {
		mask |= ShortcutModAlt
		release = append(release, "alt")
	}
	if rAlt {
		mask |= ShortcutModAlt
		release = append(release, "alt_r")
	}

	lShift := asyncKeyDown(vkLShift)
	rShift := asyncKeyDown(vkRShift)
	if lShift {
		mask |= ShortcutModShift
		release = append(release, "shift")
	}
	if rShift {
		mask |= ShortcutModShift
		release = append(release, "shift_r")
	}

	lWin := asyncKeyDown(vkLWin)
	rWin := asyncKeyDown(vkRWin)
	if lWin {
		mask |= ShortcutModWin
		release = append(release, "meta_l")
	}
	if rWin {
		mask |= ShortcutModWin
		release = append(release, "meta_r")
	}
	return mask, release
}

// injectShortcutMaskKey emits an unassigned VK (0xE8) tagged with our magic
// value so releasing Alt or Win after a remapped shortcut will not activate
// the window menu bar or open the Windows Start Menu.
func injectShortcutMaskKey() {
	inputs := [2]winKeybdInput{
		{
			inputType:   inputKeyboard,
			wVk:         vkMenuMask,
			dwFlags:     0,
			dwExtraInfo: reimsInjectedInputMagic,
		},
		{
			inputType:   inputKeyboard,
			wVk:         vkMenuMask,
			dwFlags:     keyEventfKeyUp,
			dwExtraInfo: reimsInjectedInputMagic,
		},
	}
	_, _, _ = procSendInput.Call(
		uintptr(len(inputs)),
		uintptr(unsafe.Pointer(&inputs[0])),
		unsafe.Sizeof(inputs[0]),
	)
}

func (b *ShortcutBridge) matchForegroundTarget() (IMETarget, bool) {
	m := b.targetByPID.Load()
	if m == nil || len(*m) == 0 {
		return IMETarget{}, false
	}
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return IMETarget{}, false
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return IMETarget{}, false
	}
	t, ok := (*m)[pid]
	return t, ok
}

func shortcutLowLevelKeyboardProc(nCode int32, wParam uintptr, kbd *kbdLLHookStruct) uintptr {
	if nCode == hcAction && kbd != nil {
		// Never interfere with Unicode IME packets or our own injected mask key.
		if kbd.vkCode != vkPacket &&
			!((kbd.flags&llkhfInjected) != 0 && kbd.dwExtraInfo == reimsInjectedInputMagic) &&
			!isModifierVK(kbd.vkCode) {
			if b := activeShortcutBridge.Load(); b != nil {
				vk := kbd.vkCode
				switch wParam {
				case wmKeyUp, wmSysKeyUp:
					if vk < 256 && b.suppressedVKs[vk].Swap(false) {
						return 1
					}
				case wmKeyDown, wmSysKeyDown:
					if target, ok := b.matchForegroundTarget(); ok {
						if matcher := b.matcher.Load(); matcher != nil && matcher.Len() > 0 {
							mods, releaseQCodes := readPhysicalModifiers()
							extended := (kbd.flags & llkhfExtended) != 0
							if rule, hit := matcher.Match(mods, vk, extended); hit {
								alreadyDown := false
								if vk < 256 {
									alreadyDown = b.suppressedVKs[vk].Swap(true)
								}
								if alreadyDown && !rule.Repeatable {
									return 1
								}
								if !alreadyDown && (mods&(ShortcutModAlt|ShortcutModWin)) != 0 {
									injectShortcutMaskKey()
								}
								if b.onTrigger != nil {
									b.onTrigger(ShortcutTrigger{
										RuleID:        rule.ID,
										Target:        target,
										ReleaseQCodes: releaseQCodes,
										TargetQMods:   rule.TargetQMods,
										TargetQKey:    rule.TargetQKey,
									})
								}
								return 1
							}
						}
					}
				}
			}
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(kbd)))
	return r
}

type shortcutKeyboardHook struct {
	bridge    *ShortcutBridge
	threadID  uint32
	done      chan struct{}
	closeOnce sync.Once
}

func startShortcutKeyboardHook(b *ShortcutBridge) (*shortcutKeyboardHook, error) {
	h := &shortcutKeyboardHook{
		bridge: b,
		done:   make(chan struct{}),
	}
	activeShortcutBridge.Store(b)
	ready := make(chan error, 1)
	go h.hookThread(ready)
	if err := <-ready; err != nil {
		activeShortcutBridge.CompareAndSwap(b, nil)
		return nil, err
	}
	return h, nil
}

func (h *shortcutKeyboardHook) hookThread(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(h.done)

	tid, _, _ := procGetCurrentThreadId.Call()
	h.threadID = uint32(tid)

	var msg winMsg
	_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)

	hMod, _, _ := procGetModuleHandleW.Call(0)
	hhook, _, err := procSetWindowsHookExW.Call(whKeyboardLL, getShortcutHookCallback(), hMod, 0)
	if hhook == 0 {
		ready <- fmt.Errorf("SetWindowsHookExW(WH_KEYBOARD_LL): %w", err)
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

func (h *shortcutKeyboardHook) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		activeShortcutBridge.CompareAndSwap(h.bridge, nil)
		if h.threadID != 0 {
			_, _, _ = procPostThreadMessageW.Call(uintptr(h.threadID), wmQuit, 0, 0)
		}
		<-h.done
	})
}
