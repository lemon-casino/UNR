//go:build windows

package qemu

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	winCreateNewProcessGroup = 0x00000200
	winCreateNoWindow        = 0x08000000
	winProcessQueryLimited   = 0x1000
	winProcessTerminate      = 0x0001
	winStillActive           = 259
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
	procGetExitCodeProcess         = kernel32.NewProc("GetExitCodeProcess")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procTerminateProcess           = kernel32.NewProc("TerminateProcess")
)

func applyHiddenCmdAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: winCreateNoWindow,
	}
}

func startDetachedQemu(exe string, args []string, env []string, workDir string, logPath string) (*os.Process, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open qemu log: %w", err)
	}
	_, _ = fmt.Fprintf(logFile, "=== Lemon-UNR QEMU start %s ===\n%s %s\n\n",
		time.Now().UTC().Format(time.RFC3339), exe, strings.Join(args, " "))

	cmd := exec.Command(exe, args...)
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// CREATE_NO_WINDOW hides any stray console window without setting SW_HIDE
	// on the SDL2 GUI window created by QEMU.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winCreateNoWindow | winCreateNewProcessGroup,
	}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, err
	}
	// Child inherited the log handle; parent can close its duplicate now.
	_ = logFile.Close()
	proc := cmd.Process
	// Reap handle asynchronously when QEMU exits so we don't leak OS handles
	// while keeping QEMU detached from the Start() call.
	go func() {
		_, _ = proc.Wait()
	}()
	return proc, nil
}

// isProcessAlive reports whether pid is alive and (when imageSuffix != "")
// still refers to the expected executable so recycled PIDs never report running.
func isProcessAlive(pid int, imageSuffix string) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procOpenProcess.Call(uintptr(winProcessQueryLimited), 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)

	var code uint32
	if r, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code))); r == 0 || code != winStillActive {
		return false
	}
	if imageSuffix != "" {
		var buf [syscall.MAX_PATH * 2]uint16
		size := uint32(len(buf))
		if r, _, _ := procQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
			return false
		}
		img := strings.ToLower(syscall.UTF16ToString(buf[:size]))
		if !strings.HasSuffix(img, strings.ToLower(imageSuffix)) {
			return false
		}
	}
	return true
}

func terminateProcess(pid int) error {
	if pid <= 0 {
		return nil
	}
	h, _, err := procOpenProcess.Call(uintptr(winProcessTerminate), 0, uintptr(pid))
	if h == 0 {
		return nil
	}
	defer procCloseHandle.Call(h)
	r, _, terr := procTerminateProcess.Call(h, 1)
	if r == 0 {
		if terr != nil && terr != syscall.Errno(0) {
			return terr
		}
		return err
	}
	return nil
}
