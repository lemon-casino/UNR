package app

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHHostAlias(t *testing.T) {
	if got := sshHostAlias("macos-tahoe"); got != "reims-macos-tahoe" {
		t.Fatalf("alias = %q", got)
	}
	if got := sshHostAlias("My Mac 26"); got != "reims-my-mac-26" {
		t.Fatalf("alias = %q", got)
	}
}

func TestUpsertSSHConfigBlockIdempotent(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config")
	initial := "Host prod\n    HostName 10.0.0.5\n"
	if err := os.WriteFile(cfg, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := upsertSSHConfigBlock(cfg, "macos-tahoe", "reims-macos-tahoe", 2222, "alice"); err != nil {
		t.Fatal(err)
	}
	b1, _ := os.ReadFile(cfg)
	s1 := string(b1)
	if !strings.Contains(s1, "Host prod") || !strings.Contains(s1, "Host reims-macos-tahoe") || !strings.Contains(s1, "Port 2222") || !strings.Contains(s1, "User alice") {
		t.Fatalf("unexpected first config:\n%s", s1)
	}

	// Updating port and user must replace the block in place without duplicating it.
	if err := upsertSSHConfigBlock(cfg, "macos-tahoe", "reims-macos-tahoe", 2223, "bob"); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(cfg)
	s2 := string(b2)
	if strings.Count(s2, "Host reims-macos-tahoe") != 1 {
		t.Fatalf("expected single block, got:\n%s", s2)
	}
	if !strings.Contains(s2, "Port 2223") || !strings.Contains(s2, "User bob") || strings.Contains(s2, "User alice") {
		t.Fatalf("block not updated:\n%s", s2)
	}
	if !strings.Contains(s2, "Host prod") {
		t.Fatalf("existing user config lost:\n%s", s2)
	}
}

func TestSyncManagedSSHConfigPort(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config")
	// Missing file returns false without creating one.
	if updated, err := syncManagedSSHConfigPortFile(cfg, "macos-tahoe", 2224); err == nil || updated {
		t.Fatalf("missing config should not create block: updated=%v err=%v", updated, err)
	}
	if err := upsertSSHConfigBlock(cfg, "macos-tahoe", "reims-macos-tahoe", 2222, "alice"); err != nil {
		t.Fatal(err)
	}
	updated, err := syncManagedSSHConfigPortFile(cfg, "macos-tahoe", 2224)
	if err != nil || !updated {
		t.Fatalf("syncManagedSSHConfigPortFile = %v, %v", updated, err)
	}
	raw, _ := os.ReadFile(cfg)
	text := string(raw)
	if !strings.Contains(text, "Port 2224") || strings.Contains(text, "Port 2222") || !strings.Contains(text, "User alice") {
		t.Fatalf("unexpected synced ssh config:\n%s", text)
	}
	// Unmanaged VM name is untouched.
	if updated, err := syncManagedSSHConfigPortFile(cfg, "other-vm", 2225); err != nil || updated {
		t.Fatalf("unmanaged vm sync = %v, %v", updated, err)
	}
}

func TestProbeSSHPort(t *testing.T) {
	// 1. Mock SSH server sending OpenSSH banner -> ready.
	lnBanner, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lnBanner.Close()
	go func() {
		conn, err := lnBanner.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "SSH-2.0-OpenSSH_9.9\r\n")
	}()
	portBanner := lnBanner.Addr().(*net.TCPAddr).Port
	res := ProbeSSHPort(portBanner)
	if res.Status != "ready" || res.Banner != "SSH-2.0-OpenSSH_9.9" {
		t.Fatalf("expected ready banner, got %+v", res)
	}

	// 2. Mock SLIRP listener accepting then immediately closing (guest Remote Login off) -> guest_ssh_disabled.
	lnClose, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lnClose.Close()
	go func() {
		conn, err := lnClose.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}()
	portClose := lnClose.Addr().(*net.TCPAddr).Port
	res = ProbeSSHPort(portClose)
	if res.Status != "guest_ssh_disabled" {
		t.Fatalf("expected guest_ssh_disabled, got %+v", res)
	}

	// 3. Closed port -> port_closed.
	lnClosed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := lnClosed.Addr().(*net.TCPAddr).Port
	_ = lnClosed.Close()
	res = ProbeSSHPort(closedPort)
	if res.Status != "port_closed" {
		t.Fatalf("expected port_closed for %s, got %+v", fmt.Sprintf("127.0.0.1:%d", closedPort), res)
	}
}
