package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/cli"
	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/qemu"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	"github.com/lemon-casino/UNR/internal/qmp"
)

func TestMCPMultiOSMetadataAuthorizationAndADBStatus(t *testing.T) {
	root := t.TempDir()
	a, _ := New(nil, cli.WindowArgs{})
	a.needsSetup = false
	a.cfg = config.Default()
	a.cfg.DataRoot = root
	if err := a.cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a.initPlugins()
	defer a.shutdownPlugins()

	// Seed one Linux VM and one Android VM under qemu/vms.
	linuxDir := filepath.Join(a.cfg.QemuVMsDir(), "fedora-mcp")
	if err := os.MkdirAll(linuxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(linuxDir, "disk.qcow2"), []byte("qcow2"), 0o644)
	_ = driver.WriteOwnerDriver(linuxDir, driver.BuiltinQemuLinuxDriverID)
	_ = qemu.WriteVMConfig(linuxDir, qemu.VMConfig{
		SchemaVersion: 1, Name: "fedora-mcp", OSKind: "linux", DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs: 4, Memory: "4G", DiskFile: "disk.qcow2", DiskSize: "40G",
		Firmware: "uefi", Graphics: "venus", Network: true, SSHPort: 2222,
		ISOPath: filepath.Join(root, "fedora.iso"),
	})

	androidDir := filepath.Join(a.cfg.QemuVMsDir(), "bliss-mcp")
	if err := os.MkdirAll(androidDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(androidDir, "disk.qcow2"), []byte("qcow2"), 0o644)
	_ = driver.WriteOwnerDriver(androidDir, driver.BuiltinQemuAndroidDriverID)
	_ = qemu.WriteVMConfig(androidDir, qemu.VMConfig{
		SchemaVersion: 1, Name: "bliss-mcp", OSKind: "android", DriverID: driver.BuiltinQemuAndroidDriverID,
		CPUs: 4, Memory: "4G", DiskFile: "disk.qcow2", DiskSize: "32G",
		Firmware: "uefi", Graphics: "virgl", Network: true, ADBPort: 5555,
		ISOPath: filepath.Join(root, "bliss.iso"),
	})

	// Normalize driver-prefixed references for all built-in drivers.
	if got := normalizeComputerUseVMRef("builtin.driver.qemu-linux:fedora-mcp"); got != "fedora-mcp" {
		t.Fatalf("normalize linux ref = %q", got)
	}
	if got := normalizeComputerUseVMRef("builtin.driver.qemu-android:bliss-mcp"); got != "bliss-mcp" {
		t.Fatalf("normalize android ref = %q", got)
	}

	// Authorize both VMs for MCP via per-VM plugin settings.
	if err := a.SetPluginSettings(builtin.IDMCP, "fedora-mcp", map[string]any{"allow_ai_access": true}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetPluginSettings(builtin.IDMCP, "bliss-mcp", map[string]any{"allow_ai_access": true}); err != nil {
		t.Fatal(err)
	}

	// vm_list reports real driver_id, os_kind, capabilities, and normal phase even with ISO attached.
	listRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"vm_list","arguments":{}}}`))
	if err != nil {
		t.Fatalf("vm_list failed: %v", err)
	}
	listStr := string(listRaw)
	for _, want := range []string{
		`builtin.driver.qemu-linux`,
		`builtin.driver.qemu-android`,
		`\"os_kind\": \"linux\"`,
		`\"os_kind\": \"android\"`,
		`\"adb_port\": 5555`,
		`\"iso_attached\": true`,
	} {
		if !strings.Contains(listStr, want) {
			t.Fatalf("vm_list missing %s:\n%s", want, listStr)
		}
	}

	// adb_status succeeds for authorized Android VM and returns stopped probe status cleanly.
	adbRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"adb_status","arguments":{"vm":"builtin.driver.qemu-android:bliss-mcp"}}}`))
	if err != nil {
		t.Fatalf("adb_status failed: %v", err)
	}
	if !strings.Contains(string(adbRaw), `127.0.0.1:5555`) || !strings.Contains(string(adbRaw), `stopped`) {
		t.Fatalf("unexpected adb_status response: %s", adbRaw)
	}

	// guest_deliver_files returns clear Android guidance when Guest Tools are unsupported.
	delivRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"guest_deliver_files","arguments":{"vm":"bliss-mcp","paths":["C:\\test.txt"]}}}`))
	if err != nil {
		t.Fatalf("guest_deliver_files rpc error: %v", err)
	}
	if !strings.Contains(string(delivRaw), "adb_push") {
		t.Fatalf("expected Android adb_push hint, got: %s", delivRaw)
	}

	// qmp.SocketPath honors QEMU state.json custom qmp_socket path for deep/non-ASCII dirs.
	customSock := filepath.Join(root, "tmp", "qmp-qemu-custom.sock")
	if err := qemu.WriteRuntimeState(androidDir, qemu.RuntimeState{PID: 12345, QMPSocket: customSock}); err != nil {
		t.Fatal(err)
	}
	if got := qmp.SocketPath(androidDir); got != customSock {
		t.Fatalf("qmp.SocketPath = %q, want %q", got, customSock)
	}
}
