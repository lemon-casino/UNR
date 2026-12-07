package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
)

func TestSetImageRootAndLayeredInfo(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	cfg.DataRoot = root
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: cfg}

	// Default image root is <DataRoot>/images.
	info := a.GetImageRootInfo()
	if info.IsCustom || filepath.Clean(info.Path) != filepath.Clean(filepath.Join(root, "images")) {
		t.Fatalf("default image root = %+v", info)
	}

	// Switch to custom image root.
	custom := filepath.Join(t.TempDir(), "custom-images")
	if err := a.SetImageRoot(custom); err != nil {
		t.Fatalf("SetImageRoot failed: %v", err)
	}
	info = a.GetImageRootInfo()
	if !info.IsCustom || filepath.Clean(info.Path) != filepath.Clean(custom) {
		t.Fatalf("custom image root = %+v", info)
	}

	// Write layered test files and verify per-OS accounting.
	for _, rel := range []string{
		"macos/macOS-Tahoe-26.7.3-25G342-offline-installer.img",
		"linux/ubuntu/24.04/ubuntu-24.04.5.1-desktop-amd64.iso",
		"android/bliss-os/16.9.7/Bliss-v16.9.7-x86_64-OFFICIAL-gapps-20241011.iso",
	} {
		p := filepath.Join(custom, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	info = a.GetImageRootInfo()
	if info.MacOSBytes != 10 || info.LinuxBytes != 10 || info.AndroidBytes != 10 || info.TotalBytes != 30 {
		t.Fatalf("unexpected layered sizes: %+v", info)
	}

	// Deleting an ISO attached to a QEMU VM must be refused.
	isoPath := filepath.Join(custom, "linux", "ubuntu", "24.04", "ubuntu-24.04.5.1-desktop-amd64.iso")
	vmDir := filepath.Join(cfg.QemuVMsDir(), "ubuntu-dev")
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	escaped := strings.ReplaceAll(isoPath, `\`, `\\`)
	if err := os.WriteFile(filepath.Join(vmDir, "vm.json"), []byte(`{"name":"ubuntu-dev","iso_path":"`+escaped+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteCachedImage("linux/ubuntu/24.04/ubuntu-24.04.5.1-desktop-amd64.iso"); err == nil || !strings.Contains(err.Error(), "ubuntu-dev") {
		t.Fatalf("expected refusal when ISO is attached to VM, got: %v", err)
	}

	// Resetting to empty restores default <DataRoot>/images.
	if err := a.SetImageRoot(""); err != nil {
		t.Fatalf("reset SetImageRoot failed: %v", err)
	}
	info = a.GetImageRootInfo()
	if info.IsCustom || filepath.Clean(info.Path) != filepath.Clean(filepath.Join(root, "images")) {
		t.Fatalf("reset image root = %+v", info)
	}
}
