//go:build linux

package host

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// IsProcessWindowFullscreen checks _NET_WM_STATE_FULLSCREEN on pid's X11/Xwayland window.
func IsProcessWindowFullscreen(pid uint32) bool {
	wid := findLinuxX11WindowID(pid)
	if wid == "" {
		return false
	}
	xprop, err := exec.LookPath("xprop")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, xprop, "-id", wid, "_NET_WM_STATE").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "_NET_WM_STATE_FULLSCREEN")
}

// ToggleProcessWindowFullscreen toggles _NET_WM_STATE_FULLSCREEN on pid's window
// via wmctrl or xdotool on Linux X11/Xwayland desktops.
func ToggleProcessWindowFullscreen(pid uint32) (bool, error) {
	wid := findLinuxX11WindowID(pid)
	if wid == "" {
		return false, errors.New("could not locate VM window on X11/Xwayland (install xdotool or wmctrl, or press Ctrl+Alt+Enter inside the VM window)")
	}
	wasFull := IsProcessWindowFullscreen(pid)
	if wmctrl, err := exec.LookPath("wmctrl"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
		err := exec.CommandContext(ctx, wmctrl, "-ir", wid, "-b", "toggle,fullscreen").Run()
		cancel()
		if err == nil {
			time.Sleep(60 * time.Millisecond)
			return IsProcessWindowFullscreen(pid), nil
		}
	}
	if xdotool, err := exec.LookPath("xdotool"); err == nil {
		action := "add"
		if wasFull {
			action = "remove"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
		err := exec.CommandContext(ctx, xdotool, "windowstate", "--"+action, "FULLSCREEN", wid).Run()
		cancel()
		if err == nil {
			return !wasFull, nil
		}
	}
	return wasFull, errors.New("toggling fullscreen on Linux requires wmctrl or xdotool (or press Ctrl+Alt+Enter in the VM window)")
}
