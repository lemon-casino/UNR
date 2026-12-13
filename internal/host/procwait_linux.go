//go:build linux

package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ErrOtherProcess: the PID now names a process other than the one expected.
var ErrOtherProcess = errors.New("pid belongs to another process")

func verifyLinuxProcessImage(pid uint32, imageSuffix string) error {
	want := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(imageSuffix), ".exe"))
	if want == "" {
		return nil
	}
	wantBase := filepath.Base(strings.ReplaceAll(want, `\`, "/"))
	if exeTarget, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil && exeTarget != "" {
		exeClean := strings.ToLower(strings.TrimSuffix(exeTarget, " (deleted)"))
		if strings.HasSuffix(exeClean, want) || filepath.Base(exeClean) == wantBase {
			return nil
		}
		return ErrOtherProcess
	}
	if commBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
		comm := strings.ToLower(strings.TrimSpace(string(commBytes)))
		// Linux task.comm is truncated to 15 chars (TASK_COMM_LEN - 1).
		prefix := wantBase
		if len(prefix) > 15 {
			prefix = prefix[:15]
		}
		if comm != "" && (comm == prefix || strings.HasPrefix(wantBase, comm)) {
			return nil
		}
		if comm != "" {
			return ErrOtherProcess
		}
	}
	return nil
}

// WaitProcessExit blocks until pid terminates or ctx is canceled, using Linux
// pidfd_open(2) + poll(2) on Linux 5.3+ with fallback to kill(pid, 0) polling.
func WaitProcessExit(ctx context.Context, pid uint32, imageSuffix string) error {
	if pid == 0 {
		return nil
	}
	if err := syscall.Kill(int(pid), 0); errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if err := verifyLinuxProcessImage(pid, imageSuffix); err != nil {
		return err
	}

	if pidfd, err := unix.PidfdOpen(int(pid), 0); err == nil {
		defer unix.Close(pidfd)
		if err := verifyLinuxProcessImage(pid, imageSuffix); err != nil {
			return err
		}
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			fds := []unix.PollFd{{Fd: int32(pidfd), Events: unix.POLLIN}}
			n, perr := unix.Poll(fds, 250)
			if perr != nil && !errors.Is(perr, syscall.EINTR) {
				break
			}
			if n > 0 && fds[0].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0 {
				return nil
			}
		}
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := syscall.Kill(int(pid), 0); errors.Is(err, syscall.ESRCH) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
