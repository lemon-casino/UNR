//go:build linux

package host

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ForegroundPID returns the PID owning the currently active X11/Xwayland window,
// or 0 if unavailable (e.g. strict Wayland compositor without X11 focus bridge).
func ForegroundPID() uint32 {
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		return 0
	}
	xdotool, err := exec.LookPath("xdotool")
	if err != nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, xdotool, "getactivewindow", "getwindowpid").Output()
	if err != nil {
		return 0
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(v)
}

func findLinuxX11WindowID(pid uint32) string {
	if pid == 0 || strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		return ""
	}
	pidStr := strconv.FormatUint(uint64(pid), 10)
	if xdotool, err := exec.LookPath("xdotool"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		out, err := exec.CommandContext(ctx, xdotool, "search", "--onlyvisible", "--pid", pidStr).Output()
		cancel()
		if err == nil {
			lines := strings.Fields(string(out))
			if len(lines) > 0 {
				return lines[len(lines)-1]
			}
		}
	}
	if wmctrl, err := exec.LookPath("wmctrl"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		out, err := exec.CommandContext(ctx, wmctrl, "-lp").Output()
		cancel()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 3 && fields[2] == pidStr {
					return fields[0]
				}
			}
		}
	}
	return ""
}

// FocusProcessWindow brings a running QEMU/vGPU window owned by pid to the foreground.
func FocusProcessWindow(pid uint32) bool {
	wid := findLinuxX11WindowID(pid)
	if wid == "" {
		return false
	}
	if xdotool, err := exec.LookPath("xdotool"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		err := exec.CommandContext(ctx, xdotool, "windowactivate", wid).Run()
		cancel()
		if err == nil {
			return true
		}
	}
	if wmctrl, err := exec.LookPath("wmctrl"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		err := exec.CommandContext(ctx, wmctrl, "-ia", wid).Run()
		cancel()
		if err == nil {
			return true
		}
	}
	return false
}
