//go:build !windows

package app

import "os/exec"

func hideADBProcWindow(_ *exec.Cmd) {}
