//go:build !windows

package host

import (
	"context"
	"errors"
)

func ApplyQEMUASLR(_, _ string) error {
	return errors.New("QEMU ASLR requires Windows")
}

func SyncQEMUASLR(ctx context.Context, _, _ string) error { return ctx.Err() }
