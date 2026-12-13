//go:build linux

package selfupdate

import (
	"os/exec"
	"syscall"
)

// Launch starts exe with args in a detached session so it outlives the exiting client.
func Launch(exe string, args []string) error {
	_, err := launch(exe, args)
	return err
}

func launch(exe string, args []string) (bool, error) {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	return true, cmd.Process.Release()
}
