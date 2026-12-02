//go:build windows

package installguide

import (
	"context"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/lemon-casino/UNR/internal/i18n"
)

type VMCloseChoice uint8

const (
	VMCloseCancel VMCloseChoice = iota
	VMCloseShutdown
	VMCloseSuspend
)

var setDialogFocus = user32.NewProc("SetFocus")

// ConfirmVMClose uses the same native card as the installation guide, owned by
// the display window. Keep the foreign window enabled so it remains usable if
// Lemon-UNR exits while the confirmation is open.
func ConfirmVMClose(ctx context.Context, owner uintptr, name string, loc i18n.Locale, theme Theme, canSuspend bool) (VMCloseChoice, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	desc := "window.close.description"
	if !canSuspend {
		desc = "window.close.description_no_suspend"
	}
	c := content{
		title:        i18n.M(loc, "window.close.title", i18n.Vars{"name": name}),
		body:         i18n.T(loc, desc),
		left:         i18n.T(loc, "stop"),
		right:        i18n.T(loc, "window.close.suspend"),
		cancel:       i18n.T(loc, "cancel"),
		disableRight: !canSuspend,
	}
	template := dialogTemplate(confirm, c, loc)
	flags := uintptr(scriptForLocale(loc)) << dialogScriptShift
	if resolveDark(theme) {
		flags |= dialogDark
	}
	hwnd, _, err := createDialog.Call(0, uintptr(unsafe.Pointer(&template[0])), owner, dialogProc, flags)
	if hwnd == 0 {
		return VMCloseCancel, fmt.Errorf("create VM close confirmation: %w", err)
	}
	defer destroyWindow.Call(hwnd)

	timer, _, err := setTimer.Call(0, 0, 200, 0)
	if timer == 0 {
		return VMCloseCancel, fmt.Errorf("track VM window: %w", err)
	}
	defer killTimer.Call(0, timer)

	centerVMCloseDialog(hwnd, owner)
	sendMessage.Call(hwnd, 0x0401, idCancel, 0) // DM_SETDEFID
	showWindow.Call(hwnd, 4)                    // SW_SHOWNOACTIVATE
	revealPanel(hwnd)
	if foreground, _, _ := getForeground.Call(); foreground == owner {
		if active, _, _ := setForeground.Call(hwnd); active != 0 {
			cancel, _, _ := getDlgItem.Call(hwnd, idCancel)
			setDialogFocus.Call(cancel)
		}
	}

	for ctx.Err() == nil {
		var msg message
		ret, _, err := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) == -1 {
			return VMCloseCancel, err
		}
		if ret == 0 {
			break
		}
		if currentOwner, _, _ := getWindow.Call(hwnd, 4); currentOwner != owner { // GW_OWNER
			break
		}
		if msg.id == 0x0113 && msg.hwnd == 0 { // WM_TIMER
			centerVMCloseDialog(hwnd, owner)
			continue
		}
		if msg.id == wmAction && msg.hwnd == hwnd {
			switch msg.wp {
			case idLeft:
				return VMCloseShutdown, nil
			case idRight:
				if canSuspend {
					return VMCloseSuspend, nil
				}
			case idCancel:
				return VMCloseCancel, nil
			}
		}
		if handled, _, _ := isDialogMessage.Call(hwnd, uintptr(unsafe.Pointer(&msg))); handled == 0 {
			translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
	return VMCloseCancel, nil
}

func centerVMCloseDialog(hwnd, owner uintptr) {
	if iconic, _, _ := isIconic.Call(owner); iconic != 0 {
		return
	}
	var client, bounds rect
	var origin point
	if ok, _, _ := getClientRect.Call(owner, uintptr(unsafe.Pointer(&client))); ok == 0 {
		return
	}
	if ok, _, _ := clientToScreen.Call(owner, uintptr(unsafe.Pointer(&origin))); ok == 0 {
		return
	}
	getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&bounds)))
	x := origin.x + (client.right-(bounds.right-bounds.left))/2
	y := origin.y + (client.bottom-(bounds.bottom-bounds.top))/2
	if x != bounds.left || y != bounds.top {
		// SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE | SWP_NOOWNERZORDER
		setWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, 0x0215)
	}
}
