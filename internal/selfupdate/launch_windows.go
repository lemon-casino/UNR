//go:build windows

package selfupdate

import (
	"errors"
	"os/exec"
	"syscall"
)

const detachedProcess = 0x00000008

// Launch starts exe with args detached from this process, so it outlives the
// quit that follows.
func Launch(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return err
	}
	if cmd.Process == nil {
		return errors.New("new Lemon-UNR did not start")
	}
	return cmd.Process.Release()
}
