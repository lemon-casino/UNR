//go:build windows

package host

import (
	"fmt"
	"log"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	inputKeyboard      = 1
	keyEventfKeyUp     = 0x0002
	llkhfExtended      = 0x00000001
	llkhfInjected      = 0x00000010
	vkMenuMask         = 0xE8 // Unassigned VK used by AutoHotkey/PowerToys to suppress Alt-menu & Win Start Menu
	desktopReadObjects = 0x0001

	shortcutHookTimerMS     = 50
	shortcutHookSettleTicks = 10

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
	procGetAsyncKeyState     = user32.NewProc("GetAsyncKeyState")
	procHookSetTimer         = user32.NewProc("SetTimer")
	procHookKillTimer        = user32.NewProc("KillTimer")
	procHookGetWindowTextW   = user32.NewProc("GetWindowTextW")
	procHookOpenInputDesktop = user32.NewProc("OpenInputDesktop")
	procHookCloseDesktop     = user32.NewProc("CloseDesktop")

	activeShortcutHook atomic.Pointer[shortcutKeyboardHook]
	shortcutHookCBOnce sync.Once
	shortcutHookCB     uintptr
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

// hookInputDesktopAccessible returns false while a secure desktop (UAC prompt
// or Windows lock screen) is active, where WH_KEYBOARD_LL receives no key-ups.
func hookInputDesktopAccessible() bool {
	hDesk, _, _ := procHookOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if hDesk == 0 {
		return false
	}
	_, _, _ = procHookCloseDesktop.Call(hDesk)
	return true
}

// shortcutPhysicalModifiers tracks left/right physical modifier keys directly
// from WH_KEYBOARD_LL so SDL3 swallowing modifiers inside a captured VM window
// (which causes GetAsyncKeyState to report them as released) never breaks
// shortcut remapping.
type shortcutPhysicalModifiers struct {
	lCtrl, rCtrl   bool
	lAlt, rAlt     bool
	lShift, rShift bool
	lWin, rWin     bool
}

func (m *shortcutPhysicalModifiers) handle(vk uint32, down, injected bool) {
	if injected {
		return
	}
	switch vk {
	case vkLControl:
		m.lCtrl = down
	case vkRControl:
		m.rCtrl = down
	case vkLMenu:
		m.lAlt = down
	case vkRMenu:
		m.rAlt = down
	case vkLShift:
		m.lShift = down
	case vkRShift:
		m.rShift = down
	case vkLWin:
		m.lWin = down
	case vkRWin:
		m.rWin = down
	}
}

func (m *shortcutPhysicalModifiers) seedFromAsync() {
	m.lCtrl = asyncKeyDown(vkLControl)
	m.rCtrl = asyncKeyDown(vkRControl)
	m.lAlt = asyncKeyDown(vkLMenu)
	m.rAlt = asyncKeyDown(vkRMenu)
	m.lShift = asyncKeyDown(vkLShift)
	m.rShift = asyncKeyDown(vkRShift)
	m.lWin = asyncKeyDown(vkLWin)
	m.rWin = asyncKeyDown(vkRWin)
}

func (m *shortcutPhysicalModifiers) reconcile(vmForeground bool) {
	if vmForeground {
		// SDL3 swallows modifiers in a focused VM window, so GetAsyncKeyState
		// reports physically held modifiers as released there.
		return
	}
	if m.lCtrl && !asyncKeyDown(vkLControl) {
		m.lCtrl = false
	}
	if m.rCtrl && !asyncKeyDown(vkRControl) {
		m.rCtrl = false
	}
	if m.lAlt && !asyncKeyDown(vkLMenu) {
		m.lAlt = false
	}
	if m.rAlt && !asyncKeyDown(vkRMenu) {
		m.rAlt = false
	}
	if m.lShift && !asyncKeyDown(vkLShift) {
		m.lShift = false
	}
	if m.rShift && !asyncKeyDown(vkRShift) {
		m.rShift = false
	}
	if m.lWin && !asyncKeyDown(vkLWin) {
		m.lWin = false
	}
	if m.rWin && !asyncKeyDown(vkRWin) {
		m.rWin = false
	}
}

func (m *shortcutPhysicalModifiers) read(includeAsync bool) (ShortcutModMask, []string) {
	var mask ShortcutModMask
	release := make([]string, 0, 4)

	lCtrl := m.lCtrl || (includeAsync && asyncKeyDown(vkLControl))
	rCtrl := m.rCtrl || (includeAsync && asyncKeyDown(vkRControl))
	if lCtrl {
		mask |= ShortcutModCtrl
		release = append(release, "ctrl")
	}
	if rCtrl {
		mask |= ShortcutModCtrl
		release = append(release, "ctrl_r")
	}

	lAlt := m.lAlt || (includeAsync && asyncKeyDown(vkLMenu))
	rAlt := m.rAlt || (includeAsync && asyncKeyDown(vkRMenu))
	if lAlt {
		mask |= ShortcutModAlt
		release = append(release, "alt")
	}
	if rAlt {
		mask |= ShortcutModAlt
		release = append(release, "alt_r")
	}

	lShift := m.lShift || (includeAsync && asyncKeyDown(vkLShift))
	rShift := m.rShift || (includeAsync && asyncKeyDown(vkRShift))
	if lShift {
		mask |= ShortcutModShift
		release = append(release, "shift")
	}
	if rShift {
		mask |= ShortcutModShift
		release = append(release, "shift_r")
	}

	lWin := m.lWin || (includeAsync && asyncKeyDown(vkLWin))
	rWin := m.rWin || (includeAsync && asyncKeyDown(vkRWin))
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
		if h := activeShortcutHook.Load(); h != nil && h.handleKey(wParam, kbd) {
			return 1
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(kbd)))
	return r
}

func (h *shortcutKeyboardHook) handleKey(wParam uintptr, kbd *kbdLLHookStruct) bool {
	isDown := wParam == wmKeyDown || wParam == wmSysKeyDown
	isUp := wParam == wmKeyUp || wParam == wmSysKeyUp
	if !isDown && !isUp {
		return false
	}
	injected := (kbd.flags & llkhfInjected) != 0
	if isModifierVK(kbd.vkCode) {
		h.physical.handle(kbd.vkCode, isDown, injected)
		return false
	}
	// Never interfere with Unicode IME packets or our own injected mask key.
	if kbd.vkCode == vkPacket || (injected && kbd.dwExtraInfo == reimsInjectedInputMagic) {
		return false
	}
	b := h.bridge
	if b == nil {
		return false
	}
	vk := kbd.vkCode
	if isUp {
		return vk < 256 && b.suppressedVKs[vk].Swap(false)
	}
	if !hookInputDesktopAccessible() {
		h.resetKeys()
		return false
	}
	target, ok := b.matchForegroundTarget()
	if !ok {
		return false
	}
	matcher := b.matcher.Load()
	if matcher == nil || matcher.Len() == 0 {
		return false
	}
	mods, releaseQCodes := h.physical.read(true)
	extended := (kbd.flags & llkhfExtended) != 0
	rule, hit := matcher.Match(mods, vk, extended)
	if !hit {
		return false
	}
	alreadyDown := false
	if vk < 256 {
		alreadyDown = b.suppressedVKs[vk].Swap(true)
	}
	if alreadyDown && !rule.Repeatable {
		return true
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
	return true
}

func (h *shortcutKeyboardHook) resetKeys() {
	h.physical = shortcutPhysicalModifiers{}
	if h.bridge != nil {
		for i := range h.bridge.suppressedVKs {
			h.bridge.suppressedVKs[i].Store(false)
		}
	}
}

func (h *shortcutKeyboardHook) foregroundVMWindow() (uintptr, string) {
	if h.bridge == nil {
		return 0, ""
	}
	m := h.bridge.targetByPID.Load()
	if m == nil || len(*m) == 0 {
		return 0, ""
	}
	window, _, _ := procGetForegroundWindow.Call()
	if window == 0 {
		return 0, ""
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(window, uintptr(unsafe.Pointer(&pid)))
	if _, found := (*m)[pid]; !found {
		return 0, ""
	}
	var title [256]uint16
	n, _, _ := procHookGetWindowTextW.Call(window, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	return window, syscall.UTF16ToString(title[:n])
}

// needsPromotion reports when SDL3 may have installed its keyboard hook above
// ours: whenever a VM window gains focus or its title changes (e.g. keyboard
// grab/capture state changes), plus once more after a short settle delay.
func (h *shortcutKeyboardHook) needsPromotion(window uintptr, title string) bool {
	if window != h.foreground || title != h.title {
		h.foreground, h.title = window, title
		h.settleTicks = 0
		if window != 0 {
			h.settleTicks = shortcutHookSettleTicks
		}
		return window != 0
	}
	if h.settleTicks == 0 {
		return false
	}
	h.settleTicks--
	return h.settleTicks == 0
}

type shortcutKeyboardHook struct {
	bridge      *ShortcutBridge
	threadID    uint32
	done        chan struct{}
	closeOnce   sync.Once
	physical    shortcutPhysicalModifiers
	foreground  uintptr
	title       string
	settleTicks int
}

func startShortcutKeyboardHook(b *ShortcutBridge) (*shortcutKeyboardHook, error) {
	h := &shortcutKeyboardHook{
		bridge: b,
		done:   make(chan struct{}),
	}
	activeShortcutHook.Store(h)
	ready := make(chan error, 1)
	go h.hookThread(ready)
	if err := <-ready; err != nil {
		activeShortcutHook.CompareAndSwap(h, nil)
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

	if hookInputDesktopAccessible() {
		h.physical.seedFromAsync()
	}

	timer, _, _ := procHookSetTimer.Call(0, 0, shortcutHookTimerMS, 0)
	if timer != 0 {
		defer procHookKillTimer.Call(0, timer)
	}

	hMod, _, _ := procGetModuleHandleW.Call(0)
	hhook, _, err := procSetWindowsHookExW.Call(whKeyboardLL, getShortcutHookCallback(), hMod, 0)
	if hhook == 0 {
		ready <- fmt.Errorf("SetWindowsHookExW(WH_KEYBOARD_LL): %w", err)
		return
	}
	defer func() { _, _, _ = procUnhookWindowsHookEx.Call(hhook) }()
	// Keep the fullscreen hotkey hook at the very top of the WH_KEYBOARD_LL chain:
	// FullscreenHotkey -> ShortcutBridge -> SDL3.
	prioritizeFullscreenHotkeyHook()
	ready <- nil

	promote := func() bool {
		next, _, perr := procSetWindowsHookExW.Call(whKeyboardLL, getShortcutHookCallback(), hMod, 0)
		if next == 0 {
			log.Printf("shortcut remap: SetWindowsHookExW failed while reprioritizing hook: %v", perr)
			return false
		}
		_, _, _ = procUnhookWindowsHookEx.Call(hhook)
		hhook = next
		prioritizeFullscreenHotkeyHook()
		return true
	}

	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			return
		}
		if msg.message == wmTimer {
			if !hookInputDesktopAccessible() {
				h.resetKeys()
				continue
			}
			window, title := h.foregroundVMWindow()
			h.physical.reconcile(window != 0)
			if h.needsPromotion(window, title) && !promote() {
				return
			}
		}
	}
}

func (h *shortcutKeyboardHook) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		activeShortcutHook.CompareAndSwap(h, nil)
		if h.threadID != 0 {
			_, _, _ = procPostThreadMessageW.Call(uintptr(h.threadID), wmQuit, 0, 0)
		}
		<-h.done
	})
}
