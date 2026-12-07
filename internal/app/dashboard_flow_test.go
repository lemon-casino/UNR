package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadMacOSVMTomlSummary(t *testing.T) {
	dir := t.TempDir()
	toml := `
name = "macos-tahoe"
cpus = 8
memory_mib = 16384
graphics = "reims-vgpu"
disk = "disk.qcow2"

[display]
resolution = "2560x1440"
count = 2
borderless = true

[network]
ssh_port = 2222 # forwarded

[q35]
disk_controller = "nvme"
installer = "InstallAssistant.pkg"
recovery = false
`
	if err := os.WriteFile(filepath.Join(dir, "vm.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	got := readMacOSVMTomlSummary(dir)
	if got.CPUs != 8 {
		t.Fatalf("CPUs = %d, want 8", got.CPUs)
	}
	if got.Memory != "16G" {
		t.Fatalf("Memory = %q, want 16G", got.Memory)
	}
	if got.Graphics != "reims-vgpu" {
		t.Fatalf("Graphics = %q, want reims-vgpu", got.Graphics)
	}
	if got.Resolution != "2560x1440" || got.Displays != 2 || !got.Borderless {
		t.Fatalf("Display mismatch: %+v", got)
	}
	if got.SSHPort != 2222 {
		t.Fatalf("SSHPort = %d, want 2222", got.SSHPort)
	}
	if got.DiskController != "nvme" || !got.HasInstaller || got.RecoveryMode {
		t.Fatalf("Q35 mismatch: %+v", got)
	}
}

func TestRecordActivityRingBufferNewestFirst(t *testing.T) {
	a := &App{}
	for i := 0; i < maxActivityItems+5; i++ {
		a.recordActivity("vm", "ok", "vm-1", "vm.start", "detail")
	}
	items := a.GetRecentActivities()
	if len(items) != maxActivityItems {
		t.Fatalf("len(activities) = %d, want %d", len(items), maxActivityItems)
	}
	if items[0].ID <= items[len(items)-1].ID {
		t.Fatalf("expected newest-first order, got first=%d last=%d", items[0].ID, items[len(items)-1].ID)
	}
}
