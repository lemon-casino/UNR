package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
)

func createFixtureVMFolder(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"disk.qcow2", "opencore.qcow2", "OVMF_CODE.fd", "OVMF_VARS.fd"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	toml := strings.Join([]string{
		`name = "` + name + `"`,
		`profile = "q35-x86_64"`,
		`cpus = 4`,
		`memory_mib = 16384`,
		`disk = "disk.qcow2"`,
		`disk_format = "qcow2"`,
		`graphics = "reims-vgpu"`,
		`[q35]`,
		`opencore = "opencore.qcow2"`,
		`firmware_code = "OVMF_CODE.fd"`,
		`firmware_vars = "OVMF_VARS.fd"`,
		`disk_controller = "nvme"`,
		``,
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "vm.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestImportVMFolderCoreSuccessAndRollback(t *testing.T) {
	xdgCfg := t.TempDir()
	vmDir := filepath.Join(t.TempDir(), "Ios")
	createFixtureVMFolder(t, vmDir, "macos-tahoe")
	_ = os.WriteFile(filepath.Join(vmDir, ".reims-go-tools.json"), []byte(`{"enabled":true}`), 0o600)

	// 1. Verify failure rolls back both vms.toml and vm.toml rename.
	_, err := importVMFolderCore(context.Background(), xdgCfg, vmDir, "renamed-mac", i18n.EnUS, nil, func(context.Context, string) error {
		return errors.New("reims-ctl rejected config")
	}, nil)
	if err == nil {
		t.Fatal("expected verify error")
	}
	if entries, _ := reims.ReadVMsRegistry(xdgCfg); len(entries) != 0 {
		t.Fatalf("expected vms.toml rolled back, got %+v", entries)
	}
	if info := reims.InspectVMFolder(vmDir, i18n.EnUS); info.ConfigName != "macos-tahoe" {
		t.Fatalf("expected vm.toml name rolled back, got %q", info.ConfigName)
	}

	// 2. Successful import registers VM, adopts legacy sidecars, and writes owner driver marker.
	gotName, err := importVMFolderCore(context.Background(), xdgCfg, vmDir, "macos-tahoe", i18n.EnUS, nil, func(context.Context, string) error {
		return nil
	}, nil)
	if err != nil || gotName != "macos-tahoe" {
		t.Fatalf("import failed: name=%q err=%v", gotName, err)
	}
	entries, err := reims.ReadVMsRegistry(xdgCfg)
	if err != nil || len(entries) != 1 || entries[0].Name != "macos-tahoe" || !reims.SameDirPath(entries[0].Dir, vmDir) {
		t.Fatalf("unexpected registry entries: %+v err=%v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(vmDir, ".lemon-unr-tools.json")); err != nil {
		t.Fatalf("expected legacy tools sidecar adopted: %v", err)
	}
	if owner := driver.ReadOwnerDriver(vmDir); owner != builtin.IDDriverReimsMacOS {
		t.Fatalf("owner driver = %q, want %q", owner, builtin.IDDriverReimsMacOS)
	}

	// 3. Re-importing the same directory is rejected cleanly.
	if _, err := importVMFolderCore(context.Background(), xdgCfg, vmDir, "macos-tahoe-2", i18n.EnUS, entries, nil, nil); err == nil {
		t.Fatal("expected duplicate directory import to fail")
	}
}
