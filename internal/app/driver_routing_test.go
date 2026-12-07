package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/driver/qemu"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/plugin"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

func TestAppRoutesLinuxVMWithoutReimsRuntime(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{DataRoot: root}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	// Install ONLY a fake qemu-virtio runtime (no reims-vgpu runtime at all!).
	virtioDir := filepath.Join(cfg.RuntimesDir(), rt.KindQemuVirtio, "8499c4e")
	_ = os.MkdirAll(filepath.Join(virtioDir, "qemu", "bin"), 0o755)
	_ = os.MkdirAll(filepath.Join(virtioDir, "qemu", "share"), 0o755)
	mRaw, _ := json.Marshal(rt.Manifest{
		SchemaVersion: 2,
		Kind:          rt.KindQemuVirtio,
		RuntimeAPI:    "1.0.0",
		Origin:        "official",
		Commit:        "8499c4e",
		BuiltAt:       "2026-12-07T04:00:00Z",
		Capabilities:  []string{"virtio-gpu-venus", "virtio-gpu-virgl", "ovmf-x64"},
	})
	_ = os.WriteFile(filepath.Join(virtioDir, "manifest.json"), mRaw, 0o644)
	cfg.SetActiveRuntimeForKind(rt.KindQemuVirtio, "8499c4e")
	if err := config.Save("", cfg); err != nil {
		t.Fatal(err)
	}

	// Seed a Linux VM directly under <DataRoot>/data/qemu/vms/fedora-test.
	vmDir := filepath.Join(cfg.QemuVMsDir(), "fedora-test")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, "disk.qcow2"), make([]byte, 1024), 0o644)
	_ = os.WriteFile(filepath.Join(vmDir, "qemu.log"), []byte("boot ok\n"), 0o644)
	_ = driver.WriteOwnerDriver(vmDir, driver.BuiltinQemuLinuxDriverID)
	if err := qemu.WriteVMConfig(vmDir, qemu.VMConfig{
		SchemaVersion: 1,
		Name:          "fedora-test",
		OSKind:        "linux",
		DriverID:      driver.BuiltinQemuLinuxDriverID,
		CPUs:          4,
		Memory:        "4G",
		DiskFile:      "disk.qcow2",
		DiskSize:      "40G",
		Firmware:      "uefi",
		Graphics:      "venus",
		HostMem:       "4G",
		ISOPath:       filepath.Join(root, "live.iso"),
		Network:       true,
		SSHPort:       2222,
		Audio:         true,
		Clipboard:     true,
	}); err != nil {
		t.Fatal(err)
	}

	reg := plugin.NewRegistry(nil)
	_ = reg.Register(plugin.PluginDef{
		Manifest: plugin.Manifest{Schema: 1, ID: "test.core", Version: "1.0.0", DefaultEnabled: true},
		Source:   plugin.SourceBuiltin,
		Trust:    plugin.TrustOfficial,
		System:   true,
		Activate: func(_ context.Context, sc *plugin.Scope) error {
			sc.Registry().RegisterGuestDriver(sc, driver.BuiltinQemuLinuxDriverID, qemu.NewLinuxDriver(func() config.Config { return *cfg }))
			return nil
		},
	})
	reg.Reconcile(context.Background())

	router := driver.NewRouter(reg, func() string { return filepath.Join(cfg.XDGDataDir(), "reims-ctl", "vms") })
	router.AddVMRootDir(func() string { return cfg.QemuVMsDir() })

	a := &App{
		cfg:            cfg,
		driverRouter:   router,
		runtimeKinds:   rt.NewKindRegistry(),
		transitions:    make(map[string]string),
		pendingChanges: make(map[string][]PendingChange),
		diskPaths:      make(map[string]cachedDiskPath),
		procSamples:    make(map[string]host.ProcessSample),
	}

	// ActiveRuntimes reports qemu-virtio even with zero reims-vgpu runtimes.
	activeMap := a.activeRuntimesMap(cfg)
	if activeMap[rt.KindQemuVirtio] == nil || activeMap[rt.KindQemuVirtio].Commit != "8499c4e" {
		t.Fatalf("activeRuntimesMap = %+v, want qemu-virtio 8499c4e", activeMap)
	}

	// listVMsInternal returns fedora-test without error even without reims-vgpu.
	vms, err := a.listVMsInternal(context.Background())
	if err != nil || len(vms) != 1 || vms[0].Name != "fedora-test" || vms[0].OSKind != "linux" {
		t.Fatalf("listVMsInternal = %+v, err=%v", vms, err)
	}

	// GetVMDetail returns full Linux detail.
	det, err := a.GetVMDetail("fedora-test")
	if err != nil || det.DriverID != driver.BuiltinQemuLinuxDriverID || det.Firmware != "uefi" || det.Graphics != "venus" {
		t.Fatalf("GetVMDetail = %+v, err=%v", det, err)
	}

	// ApplyDriverSettings updates CPUs and graphics.
	if err := a.ApplyDriverSettings("fedora-test", map[string]any{"cpus": 6, "graphics": "virgl"}); err != nil {
		t.Fatalf("ApplyDriverSettings: %v", err)
	}
	det, _ = a.GetVMDetail("fedora-test")
	if det.CPUs != 6 || det.Graphics != "virgl" {
		t.Fatalf("detail after ApplyDriverSettings = %+v", det)
	}

	// ReadVMLogs reads qemu.log.
	logs, err := a.ReadVMLogs("fedora-test", false)
	if err != nil || logs != "boot ok" {
		t.Fatalf("ReadVMLogs = %q, err=%v", logs, err)
	}

	// EjectInstaller clears ISOPath.
	if err := a.EjectInstaller("fedora-test"); err != nil {
		t.Fatalf("EjectInstaller: %v", err)
	}
	det, _ = a.GetVMDetail("fedora-test")
	if det.HasInstaller {
		t.Fatal("expected ISO ejected")
	}

	// DeleteVM removes fedora-test cleanly.
	if err := a.DeleteVM("fedora-test", false); err != nil {
		t.Fatalf("DeleteVM: %v", err)
	}
	vms, _ = a.listVMsInternal(context.Background())
	if len(vms) != 0 {
		t.Fatalf("expected 0 VMs after delete, got %d", len(vms))
	}
}
