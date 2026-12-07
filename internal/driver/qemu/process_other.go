//go:build !windows

package qemu

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func applyHiddenCmdAttrs(_ *exec.Cmd) {}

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
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, err
	}
	_ = logFile.Close()
	proc := cmd.Process
	go func() {
		_, _ = proc.Wait()
	}()
	return proc, nil
}

func isProcessAlive(pid int, _ string) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func terminateProcess(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}
