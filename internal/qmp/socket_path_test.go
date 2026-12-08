package qmp

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/testutil/socketdir"
)

func TestFNV1a64MatchesReimsCtlWindowsHash(t *testing.T) {
	// Exact path logged by reims-ctl 2026-12-07.d9a69fa on Windows (std::fs::canonicalize):
	//   \\?\F:\Data\lemon-unr\data\reims-ctl\vms\macos-tahoe-2 -> fda3eaa309c37be9.qmp
	const canonical = `\\?\F:\Data\lemon-unr\data\reims-ctl\vms\macos-tahoe-2`
	if got := fnv1a64Hex(canonical); got != "fda3eaa309c37be9" {
		t.Fatalf("fnv1a64Hex(%q) = %q, want fda3eaa309c37be9", canonical, got)
	}
}

func TestInferDataRootTempDir(t *testing.T) {
	root := t.TempDir()
	vmDir := filepath.Join(root, "data", "reims-ctl", "vms", "macos-tahoe-2")
	want := filepath.Join(root, "tmp")
	if got := inferDataRootTempDir(vmDir); got != want {
		t.Fatalf("inferDataRootTempDir(%q) = %q, want %q", vmDir, got, want)
	}
	if got := inferDataRootTempDir(filepath.Join(root, "custom", "my-vm")); got != "" {
		t.Fatalf("inferDataRootTempDir(custom) = %q, want empty", got)
	}
}

func TestWindowsReimsCtlOutsideSocketDiscoveryAndRetry(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows reims-ctl outside socket test")
	}
	prev := getRuntimeTempDir()
	t.Cleanup(func() { SetRuntimeTempDir(prev) })

	root := socketdir.New(t)
	vmDir := filepath.Join(root, "data", "reims-ctl", "vms", "mac-test")
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tmpDir := filepath.Join(root, "tmp")
	reimsTmp := filepath.Join(tmpDir, "reims-ctl")
	if err := os.MkdirAll(reimsTmp, 0o755); err != nil {
		t.Fatal(err)
	}

	// Canonicalization must be invariant across slash style and case on Windows.
	spelledA := canonicalizePathForQMP(vmDir)
	spelledB := canonicalizePathForQMP(strings.ToLower(strings.ReplaceAll(vmDir, `\`, `/`)))
	if !strings.HasPrefix(spelledA, `\\?\`) {
		t.Fatalf("canonicalizePathForQMP(%q) = %q, want verbatim \\\\?\\ prefix", vmDir, spelledA)
	}
	if spelledA != spelledB {
		t.Fatalf("canonicalizePathForQMP case/slash mismatch: %q vs %q", spelledA, spelledB)
	}

	// Before any outside socket exists, SocketPath falls back to <vmDir>/qmp.sock
	// for backward compatibility with legacy reims-ctl and existing tests.
	SetRuntimeTempDir("")
	wantLegacy := filepath.Join(vmDir, "qmp.sock")
	if got := SocketPath(vmDir); got != wantLegacy {
		t.Fatalf("SocketPath(before create) = %q, want %q", got, wantLegacy)
	}

	// SocketPathForVM predicts the Windows outside socket before QEMU binds it.
	wantOutside := filepath.Join(reimsTmp, fnv1a64Hex(spelledA)+".qmp")
	if got := SocketPathForVM(vmDir, "mac-test", tmpDir); !strings.EqualFold(got, wantOutside) {
		t.Fatalf("SocketPathForVM(before create) = %q, want %q", got, wantOutside)
	}

	// Simulate QEMU creating the outside socket slightly after launch; DialSocketWithRetry
	// must pick it up via inferred <DataRoot>\tmp even without SetRuntimeTempDir.
	listenErr := make(chan error, 1)
	go func() {
		time.Sleep(120 * time.Millisecond)
		ln, err := net.Listen("unix", wantOutside)
		if err != nil {
			listenErr <- err
			return
		}
		listenErr <- nil
		defer ln.Close()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte(`{"QMP":{"version":{"qemu":{"major":11,"minor":1,"micro":90}},"capabilities":[]}}` + "\r\n"))
		buf := make([]byte, 256)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte(`{"return":{}}` + "\r\n"))
		time.Sleep(300 * time.Millisecond)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := DialSocketWithRetry(ctx, vmDir, 2*time.Second)
	if lerr := <-listenErr; lerr != nil {
		t.Fatalf("mock unix listen(%s) failed: %v", wantOutside, lerr)
	}
	if err != nil {
		t.Fatalf("DialSocketWithRetry failed to discover %s: %v", wantOutside, err)
	}
	_ = c.Close()

	// Once present, SocketPath must prefer the active outside socket.
	if got := SocketPath(vmDir); !strings.EqualFold(got, wantOutside) {
		t.Fatalf("SocketPath(active outside) = %q, want %q", got, wantOutside)
	}

	// For a VM outside DataRoot, SetRuntimeTempDir enables discovery.
	extDir := filepath.Join(root, "imported-vm")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	extSock := filepath.Join(reimsTmp, fnv1a64Hex(canonicalizePathForQMP(extDir))+".qmp")
	if err := os.WriteFile(extSock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	SetRuntimeTempDir(tmpDir)
	if got := SocketPath(extDir); !strings.EqualFold(got, extSock) {
		t.Fatalf("SocketPath(imported VM with SetRuntimeTempDir) = %q, want %q", got, extSock)
	}
}
