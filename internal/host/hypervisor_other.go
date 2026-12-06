//go:build !windows

package host

import (
	"context"
	"fmt"
	"runtime"
)

func currentBootSession() bootSession {
	return bootSession{}
}

func SetHypervisorBootElevated(_ context.Context, _ bool) error {
	return fmt.Errorf("hypervisor boot configuration is only supported on Windows (current OS: %s)", runtime.GOOS)
}

func OpenWindowsCoreIsolation() error {
	return fmt.Errorf("Windows Security Core Isolation is only available on Windows (current OS: %s)", runtime.GOOS)
}
