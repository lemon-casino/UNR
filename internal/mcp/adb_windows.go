//go:build windows

package mcp

import (
	"os/exec"
	"syscall"
)

func applyHiddenADBAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
