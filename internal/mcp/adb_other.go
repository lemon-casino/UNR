//go:build !windows

package mcp

import "os/exec"

func applyHiddenADBAttrs(_ *exec.Cmd) {}
