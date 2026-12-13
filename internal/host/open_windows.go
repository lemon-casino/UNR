//go:build windows

package host

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	shell32OpenDLL        = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteWOpen = shell32OpenDLL.NewProc("ShellExecuteW")
	kernel32OpenDLL       = syscall.NewLazyDLL("kernel32.dll")
	procGetWindowsDirW    = kernel32OpenDLL.NewProc("GetWindowsDirectoryW")
)

func windowsDir() string {
	var buf [syscall.MAX_PATH]uint16
	n, _, _ := procGetWindowsDirW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n > 0 && n < uintptr(len(buf)) {
		return syscall.UTF16ToString(buf[:n])
	}
	for _, env := range []string{"SystemRoot", "WINDIR"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
	}
	return `C:\Windows`
}

// FindWindowsSystemBinary locates a standard Windows executable even when
// %PATH% is missing C:\Windows or System32 directories.
func FindWindowsSystemBinary(name string, relPaths ...string) string {
	winDir := windowsDir()
	for _, rel := range relPaths {
		cand := filepath.Join(winDir, rel)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func findWindowsExplorer() string {
	return FindWindowsSystemBinary("explorer.exe", "explorer.exe")
}

func shellOpenFolder(dir string) error {
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	const swShowNormal = 1
	r, _, callErr := procShellExecuteWOpen.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		swShowNormal,
	)
	// ShellExecuteW returns a value > 32 on success.
	if r <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteW open %s: %w", dir, callErr)
		}
		return fmt.Errorf("ShellExecuteW open %s failed (code %d)", dir, r)
	}
	return nil
}

// OpenFolder shows dir in File Explorer. explorer.exe exits non-zero even on
// success, so the process is started and not waited on. Uses the explicit
// Windows directory path (falling back to ShellExecuteW) so a trimmed %PATH%
// never causes "explorer.exe not found in %PATH%".
func OpenFolder(dir string) error {
	dir = filepath.Clean(dir)
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", dir)
	}
	if exe := findWindowsExplorer(); exe != "" {
		if err := exec.Command(exe, dir).Start(); err == nil {
			return nil
		}
	}
	return shellOpenFolder(dir)
}

// RevealFile selects a file in File Explorer.
func RevealFile(path string) error {
	absPath, err := absoluteFilePath(path)
	if err != nil {
		return err
	}
	exe := findWindowsExplorer()
	if exe == "" {
		exe = "explorer.exe"
	}
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: explorerSelectCommandLine(absPath)}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func explorerSelectCommandLine(absPath string) string {
	return `explorer.exe /select,"` + absPath + `"`
}

// OpenPOSIXTerminalShell is unused on Windows (callers use wt.exe / powershell.exe).
func OpenPOSIXTerminalShell(_, _ string) error {
	return fmt.Errorf("OpenPOSIXTerminalShell is not supported on Windows")
}

func absoluteFilePath(path string) (string, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("not a file: %s", absPath)
	}
	return absPath, nil
}
