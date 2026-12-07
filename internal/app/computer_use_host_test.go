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
	"github.com/lemon-casino/UNR/internal/driver/reims"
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

	// vm_eject_iso clears persisted ISO config for authorized Linux/Android VMs.
	ejectRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"vm_eject_iso","arguments":{"vm":"builtin.driver.qemu-linux:fedora-mcp"}}}`))
	if err != nil {
		t.Fatalf("vm_eject_iso failed: %v", err)
	}
	if !strings.Contains(string(ejectRaw), `\"ejected\": true`) || strings.Contains(string(ejectRaw), `"isError":true`) {
		t.Fatalf("unexpected vm_eject_iso response: %s", ejectRaw)
	}
	getRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"vm_get","arguments":{"vm":"fedora-mcp"}}}`))
	if err != nil {
		t.Fatalf("vm_get after eject failed: %v", err)
	}
	if !strings.Contains(string(getRaw), `\"iso_attached\": false`) {
		t.Fatalf("expected iso_attached=false after eject, got: %s", getRaw)
	}

	// vm_attach_iso rejects non-.iso files and missing files cleanly.
	txtPath := filepath.Join(root, "not-an-iso.txt")
	if err := os.WriteFile(txtPath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	badExtPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 15, "method": "tools/call",
		"params": map[string]any{"name": "vm_attach_iso", "arguments": map[string]any{"vm": "fedora-mcp", "iso_path": txtPath}},
	})
	badExtRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", badExtPayload)
	if err != nil {
		t.Fatalf("vm_attach_iso bad-ext rpc error: %v", err)
	}
	if !strings.Contains(string(badExtRaw), "invalid_iso") {
		t.Fatalf("expected invalid_iso error, got: %s", badExtRaw)
	}

	missingPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 16, "method": "tools/call",
		"params": map[string]any{"name": "vm_attach_iso", "arguments": map[string]any{"vm": "fedora-mcp", "iso_path": filepath.Join(root, "missing.iso")}},
	})
	missingRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", missingPayload)
	if err != nil {
		t.Fatalf("vm_attach_iso missing rpc error: %v", err)
	}
	if !strings.Contains(string(missingRaw), "iso_not_found") {
		t.Fatalf("expected iso_not_found error, got: %s", missingRaw)
	}

	// vm_attach_iso attaches a real .iso on Android/Linux and reflects it in vm_get.
	newISO := filepath.Join(root, "ubuntu-live.iso")
	if err := os.WriteFile(newISO, []byte("iso-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	attachPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 17, "method": "tools/call",
		"params": map[string]any{"name": "vm_attach_iso", "arguments": map[string]any{"vm": "fedora-mcp", "iso_path": newISO}},
	})
	attachRaw, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", attachPayload)
	if err != nil {
		t.Fatalf("vm_attach_iso rpc error: %v", err)
	}
	if !strings.Contains(string(attachRaw), `\"ok\": true`) || !strings.Contains(string(attachRaw), "ubuntu-live.iso") || strings.Contains(string(attachRaw), `"isError":true`) {
		t.Fatalf("unexpected vm_attach_iso response: %s", attachRaw)
	}
	getAfterAttach, err := a.pluginMgr.ChannelMessage(context.Background(), builtin.IDMCP, "mcp", json.RawMessage(`{"jsonrpc":"2.0","id":18,"method":"tools/call","params":{"name":"vm_get","arguments":{"vm":"fedora-mcp"}}}`))
	if err != nil {
		t.Fatalf("vm_get after attach failed: %v", err)
	}
	if !strings.Contains(string(getAfterAttach), `\"iso_attached\": true`) || !strings.Contains(string(getAfterAttach), "ubuntu-live.iso") {
		t.Fatalf("expected attached ISO reflected in vm_get, got: %s", getAfterAttach)
	}

	// macOS VMs always refuse MCP attach/eject with confirmation_required; drivers without CapUEFIISO return unsupported.
	macDet := reims.VMDetail{Name: "tahoe", OSKind: "macos", DriverID: driver.BuiltinReimsMacOSDriverID}
	if err := validateComputerUseISOTarget(macDet, true); err == nil || !strings.Contains(err.Error(), "confirmation_required") {
		t.Fatalf("expected macOS attach confirmation_required, got %v", err)
	}
	if err := validateComputerUseISOTarget(macDet, false); err == nil || !strings.Contains(err.Error(), "confirmation_required") {
		t.Fatalf("expected macOS eject confirmation_required, got %v", err)
	}
	noCapDet := reims.VMDetail{Name: "custom", OSKind: "linux", DriverID: "custom.driver", Capabilities: []string{driver.CapSSH}}
	if err := validateComputerUseISOTarget(noCapDet, false); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("expected unsupported error without CapUEFIISO, got %v", err)
	}
}
