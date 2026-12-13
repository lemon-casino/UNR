//go:build linux

package packetbridge

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lemon-casino/UNR/internal/networkmsg"
	"golang.org/x/sys/unix"
)

func unixPeerPIDLinux(conn *net.UnixConn) (uint32, error) {
	rc, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var sockErr error
	if err := rc.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if sockErr != nil {
		return 0, sockErr
	}
	if cred == nil || cred.Pid <= 0 {
		return 0, networkmsg.Error("packet_peer", nil)
	}
	return uint32(cred.Pid), nil
}

// AuthorizeQEMUPeer verifies over AF_UNIX SO_PEERCRED that the connecting peer
// is the expected QEMU executable and matches <vmDir>/qemu.pid.
func AuthorizeQEMUPeer(ctx context.Context, conn net.Conn, vmDir, qemuPath string) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return networkmsg.Error("legacy_transport", nil)
	}
	if vmDir == "" || qemuPath == "" {
		return networkmsg.Error("packet_peer", nil)
	}
	pid, err := unixPeerPIDLinux(uc)
	if err != nil || pid == 0 {
		return networkmsg.Error("packet_peer", err)
	}

	actual, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return err
	}
	expected, err := os.Stat(qemuPath)
	if err != nil || !os.SameFile(actual, expected) {
		return networkmsg.Error("packet_peer", err)
	}

	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := syscall.Kill(int(pid), 0); err != nil {
			return networkmsg.Error("packet_peer", err)
		}
		data, err := os.ReadFile(filepath.Join(vmDir, "qemu.pid"))
		if err == nil {
			registered, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 32)
			if err == nil && registered == uint64(pid) {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func authorizePeer(ctx context.Context, conn net.Conn, cfg Config) error {
	return AuthorizeQEMUPeer(ctx, conn, cfg.VMDir, cfg.QEMUPath)
}
