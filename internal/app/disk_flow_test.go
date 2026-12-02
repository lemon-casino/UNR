package app

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
)

func TestGetDefenderExclusionCommand(t *testing.T) {
	a := &App{cfg: &config.Config{DataRoot: `D:\Rei's VMs`}}
	const want = `Add-MpPreference -ExclusionPath 'D:\Rei''s VMs' -ExclusionProcess 'qemu-system-x86_64.exe'`
	if got := a.GetDefenderExclusionCommand(); got != want {
		t.Fatalf("GetDefenderExclusionCommand = %q, want %q", got, want)
	}
}

func TestVMStatsDiskHeaderMeta(t *testing.T) {
	cfg := &config.Config{DataRoot: t.TempDir()}
	runtimeDir := filepath.Join(cfg.RuntimesDir(), "test")
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "manifest.json"), []byte(`{"commit":"test"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(cfg.DataRoot, "disk.qcow2")
	hdr := make([]byte, 104)
	copy(hdr, "QFI\xfb")
	binary.BigEndian.PutUint32(hdr[4:8], 3)
	binary.BigEndian.PutUint32(hdr[60:64], 2)
	binary.BigEndian.PutUint64(hdr[72:80], 0x10)
	if err := os.WriteFile(disk, hdr, 0o644); err != nil {
		t.Fatal(err)
	}

	a := &App{
		cfg:       cfg,
		lastVMsAt: time.Now(),
		diskPaths: map[string]cachedDiskPath{"test": {path: disk, at: time.Now()}},
	}
	stats, err := a.GetVMStats("test")
	if err != nil || !stats.DiskExtendedL2 || stats.DiskSnapshotCount != 2 {
		t.Fatalf("GetVMStats = %+v, %v", stats, err)
	}
}
