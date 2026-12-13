package qemu

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/host"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

func setupFakeVirtioRuntime(t *testing.T, root string, caps []string, withVars bool) (*config.Config, rt.Installed) {
	t.Helper()
	cfg := &config.Config{DataRoot: root}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	rtDir := filepath.Join(cfg.RuntimesDir(), rt.KindQemuVirtio, "8499c4e")
	shareDir := filepath.Join(rtDir, "qemu", "share")
	binDir := filepath.Join(rtDir, "qemu", "bin")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "edk2-x86_64-code.fd"), []byte("ovmf-code"), 0o644); err != nil {
		t.Fatal(err)
	}
	if withVars {
		if err := os.WriteFile(filepath.Join(shareDir, "edk2-i386-vars.fd"), []byte("ovmf-vars"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := rt.Manifest{
		SchemaVersion: 2,
		Kind:          rt.KindQemuVirtio,
		RuntimeAPI:    "1.0.0",
		Origin:        "official",
		Commit:        "8499c4e",
		BuiltAt:       "2026-12-07T04:00:00Z",
		Capabilities:  caps,
	}
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(rtDir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.SetActiveRuntimeForKind(rt.KindQemuVirtio, "8499c4e")
	return cfg, rt.Installed{Kind: rt.KindQemuVirtio, Commit: "8499c4e", Dir: rtDir, Active: true, Manifest: m}
}

func TestBuildLaunchSpecLinuxVenusUEFIAndNVIDIAWorkaround(t *testing.T) {
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{
		"virtio-gpu-virgl", "virtio-gpu-venus", "virtio-gpu-blob-hostmem", "ovmf-x64", "win32-clipboard",
	}, true)

	vmDir := filepath.Join(cfg.QemuVMsDir(), "fedora-dev")
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644); err != nil {
		t.Fatal(err)
	}
	isoPath := filepath.Join(root, "fedora.iso")
	if err := os.WriteFile(isoPath, []byte("iso"), 0o644); err != nil {
		t.Fatal(err)
	}

	vmCfg := VMConfig{
		Name:      "fedora-dev",
		OSKind:    "linux",
		DriverID:  driver.BuiltinQemuLinuxDriverID,
		CPUs:      6,
		Memory:    "6G",
		DiskFile:  defaultDisk,
		DiskSize:  "40G",
		Firmware:  "uefi",
		Graphics:  "venus",
		HostMem:   "4G",
		ISOPath:   isoPath,
		Network:   true,
		SSHPort:   2223,
		Audio:     true,
		Clipboard: true,
	}
	rep := host.Report{
		GPUs: []host.GPUInfo{{Name: "NVIDIA GeForce RTX 3070 Laptop GPU", VendorID: "0x10de", Kind: host.GPUDiscrete}},
		WHPXCaps: host.WHPXCapabilities{
			KernelIrqchipAvailable: true,
			NestedVirtProperty:     true,
		},
	}

	spec, err := buildLaunchSpecForOS("windows", cfg, LinuxProfile(), inst, vmDir, vmCfg, rep)
	if err != nil {
		t.Fatalf("BuildLaunchSpec: %v", err)
	}
	if spec.EffectiveGraphics != "venus" {
		t.Fatalf("EffectiveGraphics = %q, want venus", spec.EffectiveGraphics)
	}
	if spec.Env["WINQ_DMABUF_SHIM_OFF"] != "1" {
		t.Fatalf("expected WINQ_DMABUF_SHIM_OFF=1 on NVIDIA Linux host, got %v", spec.Env)
	}
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"-machine q35,accel=whpx",
		"-cpu host",
		"-smp 6",
		"-m 6G",
		"if=pflash,format=raw,readonly=on,file=",
		"efivars.fd",
		"-device virtio-vga-gl,blob=on,hostmem=4G,venus=on",
		"-display sdl,gl=on",
		"-chardev qemu-vdagent,id=ch1,name=vdagent,clipboard=on",
		"-audiodev dsound,id=snd0,out.frequency=48000",
		"-device virtio-sound-pci,audiodev=snd0",
		"hostfwd=tcp:127.0.0.1:2223-:22",
		"-object iothread,id=io0",
		"drive=cd0,bootindex=1",
		"drive=hd0,bootindex=2,iothread=io0",
		"-qmp unix:",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q\nfull args: %s", want, joined)
		}
	}
	if _, err := os.Stat(filepath.Join(vmDir, efiVarsFile)); err != nil {
		t.Fatalf("expected per-VM efivars.fd created: %v", err)
	}

	// Verify Linux host launch spec uses KVM, PulseAudio, and linux-native-aio without Windows shims.
	t.Setenv("PULSE_SERVER", "unix:/run/user/1000/pulse/native")
	inst.Manifest.Capabilities = append(inst.Manifest.Capabilities, "linux-native-aio", "qemu-vdagent")
	vmCfg.DiskCache = "none"
	linuxSpec, err := buildLaunchSpecForOS("linux", cfg, LinuxProfile(), inst, vmDir, vmCfg, rep)
	if err != nil {
		t.Fatalf("buildLaunchSpecForOS(linux): %v", err)
	}
	if _, hasWinq := linuxSpec.Env["WINQ_DMABUF_SHIM_OFF"]; hasWinq {
		t.Fatalf("native Linux host must not set WINQ_DMABUF_SHIM_OFF: %v", linuxSpec.Env)
	}
	linuxJoined := strings.Join(linuxSpec.Args, " ")
	for _, want := range []string{
		"-machine q35,accel=kvm",
		"-audiodev pa,id=snd0,out.frequency=48000",
		"cache=none,aio=native",
		"-chardev qemu-vdagent,id=ch1,name=vdagent,clipboard=on",
	} {
		if !strings.Contains(linuxJoined, want) {
			t.Fatalf("linux args missing %q\nfull args: %s", want, linuxJoined)
		}
	}
}

func TestBuildLaunchSpecFallbackWhenVenusUnsupportedAndBIOS(t *testing.T) {
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-virgl"}, false)

	vmDir := filepath.Join(cfg.QemuVMsDir(), "ubuntu-bios")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644)

	vmCfg := VMConfig{
		Name:     "ubuntu-bios",
		OSKind:   "linux",
		DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs:     4,
		Memory:   "4G",
		DiskFile: defaultDisk,
		Firmware: "bios",
		Graphics: "venus",
		Network:  true,
	}
	spec, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, vmCfg, host.Report{})
	if err != nil {
		t.Fatalf("BuildLaunchSpec: %v", err)
	}
	if spec.EffectiveGraphics != "virgl" {
		t.Fatalf("EffectiveGraphics = %q, want virgl fallback", spec.EffectiveGraphics)
	}
	if joined := strings.Join(spec.Args, " "); !strings.Contains(joined, "-device virtio-vga-gl") {
		t.Fatalf("Legacy BIOS should keep virtio-vga-gl for SeaBIOS VGA ROM:\n%s", joined)
	}
	if len(spec.Warnings) == 0 {
		t.Fatal("expected fallback warning")
	}
	joined := strings.Join(spec.Args, " ")
	if strings.Contains(joined, "pflash") {
		t.Fatalf("BIOS mode should not include pflash: %s", joined)
	}
	if !strings.Contains(joined, "drive=hd0,bootindex=1") {
		t.Fatalf("without ISO, hd0 should be bootindex=1: %s", joined)
	}
	if _, ok := spec.Env["WINQ_DMABUF_SHIM_OFF"]; ok {
		t.Fatal("non-NVIDIA / virgl should not set WINQ_DMABUF_SHIM_OFF")
	}
}

func TestWriteNoCloudISOFormat(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "cidata.iso")
	err := WriteNoCloudISO(dest, CloudInitOpts{
		InstanceID: "test-1",
		Hostname:   "ubuntu-dev",
		Username:   "lemon",
		Password:   "s3cret",
		SSHPubKey:  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest lemon@host",
	})
	if err != nil {
		t.Fatalf("WriteNoCloudISO: %v", err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 27*isoSectorSize || len(raw)%isoSectorSize != 0 {
		t.Fatalf("unexpected ISO size %d", len(raw))
	}
	// Verify PVD at sector 16 and Joliet SVD at sector 17.
	pvd := raw[16*isoSectorSize : 17*isoSectorSize]
	if pvd[0] != 1 || string(pvd[1:6]) != "CD001" {
		t.Fatalf("invalid PVD header: %x %q", pvd[0], string(pvd[1:6]))
	}
	if strings.TrimSpace(string(pvd[40:72])) != "cidata" {
		t.Fatalf("PVD volume ID = %q, want cidata", strings.TrimSpace(string(pvd[40:72])))
	}
	svd := raw[17*isoSectorSize : 18*isoSectorSize]
	if svd[0] != 2 || string(svd[1:6]) != "CD001" || !bytes.Equal(svd[88:91], []byte{0x25, 0x2f, 0x45}) {
		t.Fatalf("invalid Joliet SVD header")
	}
	// Verify payloads are embedded.
	if !bytes.Contains(raw, []byte("instance-id: test-1\nlocal-hostname: ubuntu-dev\n")) {
		t.Fatal("meta-data missing from ISO")
	}
	if !bytes.Contains(raw, []byte("#cloud-config\nhostname: ubuntu-dev\n")) || !bytes.Contains(raw, []byte("name: 'lemon'")) {
		t.Fatal("user-data missing from ISO")
	}
}

func TestLinuxDriverValidationListSetAndActions(t *testing.T) {
	root := t.TempDir()
	cfg, _ := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus", "virtio-gpu-virgl"}, false)
	drv := NewLinuxDriver(func() config.Config { return *cfg })

	// Validation catches bad names and bad sizes.
	issues := drv.ValidateCreate(context.Background(), driver.CreateRequest{
		Name:    "../escape",
		Options: map[string]any{"cpus": 0, "memory": "128M", "firmware": "invalid"},
	})
	if len(issues) < 4 {
		t.Fatalf("expected >=4 validation issues, got %+v", issues)
	}

	// Manually seed a valid VM to test List/Show/Set/Delete/eject_iso without real qemu-img.
	vmDir := filepath.Join(cfg.QemuVMsDir(), "debian-1")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, defaultDisk), make([]byte, 1024), 0o644)
	_ = driver.WriteOwnerDriver(vmDir, drv.ID())
	_ = WriteVMConfig(vmDir, VMConfig{
		SchemaVersion: 1,
		Name:          "debian-1",
		OSKind:        "linux",
		DriverID:      drv.ID(),
		CPUs:          4,
		Memory:        "4G",
		DiskFile:      defaultDisk,
		DiskSize:      "40G",
		Firmware:      "uefi",
		Graphics:      "venus",
		HostMem:       "4G",
		ISOPath:       filepath.Join(root, "installer.iso"),
		Network:       true,
		SSHPort:       2222,
		Audio:         true,
		Clipboard:     true,
	})

	list, err := drv.List(context.Background())
	if err != nil || len(list) != 1 || list[0].Name != "debian-1" || list[0].State != "stopped" {
		t.Fatalf("List = %+v, err=%v", list, err)
	}
	if !slices.Contains(list[0].Capabilities, driver.CapVirtioGPU) {
		t.Fatalf("missing CapVirtioGPU: %v", list[0].Capabilities)
	}

	// Set updates memory and graphics.
	if err := drv.Set(context.Background(), driver.SetRequest{
		Name:    "debian-1",
		Changes: map[string]any{"cpus": 8, "memory": "8g", "graphics": "virgl", "ssh_port": 2225},
	}, nil, nil); err != nil {
		t.Fatalf("Set: %v", err)
	}
	det, err := drv.Show(context.Background(), "debian-1")
	if err != nil || det.CPUs != 8 || det.Memory != "8G" || det.DriverData["graphics"] != "virgl" {
		t.Fatalf("Show after Set = %+v, err=%v", det, err)
	}

	// eject_iso clears ISOPath.
	if _, err := drv.InvokeAction(context.Background(), "debian-1", "eject_iso", nil); err != nil {
		t.Fatalf("eject_iso: %v", err)
	}
	det, _ = drv.Show(context.Background(), "debian-1")
	if det.DriverData["iso_path"] != "" {
		t.Fatalf("expected iso_path cleared, got %v", det.DriverData["iso_path"])
	}

	// Delete removes the VM cleanly.
	if err := drv.Delete(context.Background(), "debian-1", false, nil, nil); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	list, _ = drv.List(context.Background())
	if len(list) != 0 {
		t.Fatalf("expected 0 VMs after delete, got %d", len(list))
	}
}

func TestNormalizeResizeSpec(t *testing.T) {
	arg, mib, rel, err := NormalizeResizeSpec("+5g")
	if err != nil || arg != "+5G" || mib != 5*1024 || !rel {
		t.Fatalf("relative +5g: got (%q, %d, %v, %v)", arg, mib, rel, err)
	}
	arg, mib, rel, err = NormalizeResizeSpec("25GB")
	if err != nil || arg != "25G" || mib != 25*1024 || rel {
		t.Fatalf("absolute 25GB: got (%q, %d, %v, %v)", arg, mib, rel, err)
	}
	if _, _, _, err := NormalizeResizeSpec("-5G"); err == nil {
		t.Fatalf("expected shrink -5G to be rejected")
	}
}

func TestInferDiskFormatAndExistingDiskValidation(t *testing.T) {
	cases := map[string]string{
		"disk.qcow2": "qcow2",
		"ubuntu.img": "raw",
		"linux.raw":  "raw",
		"vm.vmdk":    "vmdk",
		"win.vhdx":   "vhdx",
		"other.bin":  "qcow2",
	}
	for p, want := range cases {
		if got := inferDiskFormat(p); got != want {
			t.Fatalf("inferDiskFormat(%q) = %q, want %q", p, got, want)
		}
	}
	root := t.TempDir()
	drv := NewLinuxDriver(func() config.Config {
		c := *config.Default()
		c.DataRoot = root
		return c
	})
	issues := drv.ValidateCreate(context.Background(), driver.CreateRequest{
		DriverID: drv.ID(),
		Name:     "linux-disk",
		Options: map[string]any{
			"disk_path": filepath.Join(root, "missing.qcow2"),
			"disk_mode": "invalid",
		},
	})
	var hasDisk, hasMode bool
	for _, iss := range issues {
		if iss.Field == "disk_path" {
			hasDisk = true
		}
		if iss.Field == "disk_mode" {
			hasMode = true
		}
	}
	if !hasDisk || !hasMode {
		t.Fatalf("expected disk_path and disk_mode validation issues, got %+v", issues)
	}
}

func TestBuildLaunchSpecISOAndCloudInitUseDistinctIDEBuses(t *testing.T) {
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus", "ovmf-x64"}, true)

	vmDir := filepath.Join(cfg.QemuVMsDir(), "fedora-ci")
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644); err != nil {
		t.Fatal(err)
	}
	isoPath := filepath.Join(root, "fedora.iso")
	if err := os.WriteFile(isoPath, []byte("iso"), 0o644); err != nil {
		t.Fatal(err)
	}
	ciPath := filepath.Join(vmDir, cloudInitFile)
	if err := os.WriteFile(ciPath, []byte("cidata"), 0o644); err != nil {
		t.Fatal(err)
	}

	vmCfg := VMConfig{
		Name:         "fedora-ci",
		OSKind:       "linux",
		DriverID:     driver.BuiltinQemuLinuxDriverID,
		CPUs:         4,
		Memory:       "8G",
		DiskFile:     defaultDisk,
		DiskSize:     "40G",
		Firmware:     "uefi",
		Graphics:     "venus",
		HostMem:      "4G",
		ISOPath:      isoPath,
		CloudInitISO: cloudInitFile,
		Network:      true,
	}
	spec, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, vmCfg, host.Report{})
	if err != nil {
		t.Fatalf("BuildLaunchSpec: %v", err)
	}
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"-device ide-cd,bus=ide.0,id=cd0-dev,drive=cd0,bootindex=1",
		"-device ide-cd,bus=ide.1,drive=cidata",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q\nfull args: %s", want, joined)
		}
	}
}

func TestWaitForQemuReady(t *testing.T) {
	t.Run("surfaces log tail when QEMU exits after 450ms", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "qemu.log")
		if err := os.WriteFile(logPath, []byte("qemu-system-x86_64.exe: Can't create IDE unit 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var alive atomic.Bool
		alive.Store(true)
		go func() {
			time.Sleep(120 * time.Millisecond)
			alive.Store(false)
		}()
		err := waitForQemuReadyWith(
			context.Background(),
			1234,
			filepath.Join(dir, "qmp.sock"),
			logPath,
			time.Second,
			func(int) bool { return alive.Load() },
			func(ctx context.Context, _ string) error {
				<-ctx.Done()
				return ctx.Err()
			},
		)
		if err == nil || !strings.Contains(err.Error(), "Can't create IDE unit 1") {
			t.Fatalf("err = %v, want QEMU log tail error", err)
		}
	})

	t.Run("returns immediately once QMP responds", func(t *testing.T) {
		dir := t.TempDir()
		sock := filepath.Join(dir, "qmp.sock")
		if err := os.WriteFile(sock, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		err := waitForQemuReadyWith(
			context.Background(),
			1234,
			sock,
			filepath.Join(dir, "qemu.log"),
			2*time.Second,
			func(int) bool { return true },
			func(context.Context, string) error { return nil },
		)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("took %v, expected immediate return on QMP ready", elapsed)
		}
	})
}

func TestBuildLaunchSpecWin10ColdRebootWorkaround(t *testing.T) {
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus", "ovmf-x64"}, true)
	vmDir := filepath.Join(cfg.QemuVMsDir(), "fedora-win10")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644)

	spec, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, VMConfig{
		Name: "fedora-win10", OSKind: "linux", DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, Firmware: "uefi", Graphics: "venus", HostMem: "4G",
	}, host.Report{NeedsColdRebootWorkaround: true})
	if err != nil {
		t.Fatalf("BuildLaunchSpec: %v", err)
	}
	if spec.RebootQMPSocket == "" {
		t.Fatal("expected RebootQMPSocket when NeedsColdRebootWorkaround is true")
	}
	joined := strings.Join(spec.Args, " ")
	if !strings.Contains(joined, "-no-reboot") || !strings.Contains(joined, spec.RebootQMPSocket) {
		t.Fatalf("expected -no-reboot and reboot QMP socket in args: %s", joined)
	}
}

func TestInspectAndImportExternalLinuxVMFolder(t *testing.T) {
	root := t.TempDir()
	cfg, _ := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus"}, false)
	drv := NewLinuxDriver(func() config.Config { return *cfg })

	extDir := filepath.Join(t.TempDir(), "external-fedora")
	_ = os.MkdirAll(extDir, 0o755)
	_ = os.WriteFile(filepath.Join(extDir, defaultDisk), make([]byte, 4096), 0o644)
	if err := WriteVMConfig(extDir, VMConfig{
		SchemaVersion: 1,
		Name:          "fedora-old",
		OSKind:        "linux",
		DriverID:      drv.ID(),
		CPUs:          6,
		Memory:        "8G",
		DiskFile:      defaultDisk,
		DiskSize:      "60G",
		Firmware:      "uefi",
		Graphics:      "venus",
		Network:       true,
		SSHPort:       2224,
	}); err != nil {
		t.Fatal(err)
	}

	info, ok := InspectVMFolder(extDir, "")
	if !ok || !info.Valid || info.DriverID != drv.ID() || info.OSKind != "linux" || info.CPUs != 6 {
		t.Fatalf("InspectVMFolder = (%+v, %v)", info, ok)
	}
	imported, _, err := ImportExternalVMFolder(cfg.QemuVMsDir(), extDir, "fedora-imported")
	if err != nil || imported != "fedora-imported" {
		t.Fatalf("ImportExternalVMFolder = (%q, %v)", imported, err)
	}
	list, err := drv.List(context.Background())
	if err != nil || len(list) != 1 || list[0].Name != "fedora-imported" {
		t.Fatalf("List after import = (%+v, %v)", list, err)
	}
	// Delete with keepFiles=true unregisters without deleting external vm.json or disk.
	if err := drv.Delete(context.Background(), "fedora-imported", true, nil, nil); err != nil {
		t.Fatalf("Delete keepFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(extDir, vmConfigFile)); err != nil {
		t.Fatalf("external vm.json should be preserved on keepFiles=true: %v", err)
	}
	list, _ = drv.List(context.Background())
	if len(list) != 0 {
		t.Fatalf("expected 0 VMs after unregister, got %d", len(list))
	}
}

func TestBuildLaunchSpecDiskCacheDisplayOptionsAndEmptyTray(t *testing.T) {
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus", "win32-native-aio", "linux-native-aio", "ovmf-x64"}, true)
	vmDir := filepath.Join(cfg.QemuVMsDir(), "fedora-tuned")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644)

	spec, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, VMConfig{
		Name: "fedora-tuned", OSKind: "linux", DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs: 4, Memory: "8G", DiskFile: defaultDisk, DiskCache: "none",
		Firmware: "uefi", Graphics: "venus", HostMem: "4G",
		Resolution: "2560x1440", Displays: 2, Borderless: true, Network: true,
	}, host.Report{})
	if err != nil {
		t.Fatalf("BuildLaunchSpec: %v", err)
	}
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"cache=none,aio=native",
		"virtio-vga-gl,blob=on,hostmem=4G,venus=on,xres=2560,yres=1440,max_outputs=2",
		"-full-screen",
		"-device ide-cd,bus=ide.0,id=cd0-dev",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q\nfull args: %s", want, joined)
		}
	}
}

func TestSafe2DAdvertisesSuspendCapabilityAndVenusDoesNot(t *testing.T) {
	root := t.TempDir()
	cfg, _ := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus"}, false)
	drv := NewLinuxDriver(func() config.Config { return *cfg })
	for _, tc := range []struct {
		name        string
		gfx         string
		wantSuspend bool
	}{
		{"venus-vm", "venus", false},
		{"safe2d-vm", "safe2d", true},
	} {
		dir := filepath.Join(cfg.QemuVMsDir(), tc.name)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, defaultDisk), []byte("qcow2"), 0o644)
		_ = WriteVMConfig(dir, VMConfig{
			SchemaVersion: 1, Name: tc.name, OSKind: "linux", DriverID: drv.ID(),
			CPUs: 2, Memory: "4G", DiskFile: defaultDisk, Firmware: "uefi", Graphics: tc.gfx,
		})
		info, err := drv.Show(context.Background(), tc.name)
		if err != nil {
			t.Fatalf("Show %s: %v", tc.name, err)
		}
		got := slices.Contains(info.Capabilities, driver.CapSuspend)
		if got != tc.wantSuspend {
			t.Fatalf("%s CapSuspend = %v, want %v (caps=%v)", tc.name, got, tc.wantSuspend, info.Capabilities)
		}
	}
}

func TestBuildLaunchSpecBridgedNetworkAndManagementNIC(t *testing.T) {
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus", "ovmf-x64"}, true)
	vmDir := filepath.Join(cfg.QemuVMsDir(), "fedora-bridge")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644)
	_ = guesttools.SaveVMConfig(vmDir, guesttools.VMConfig{
		VMName:            "fedora-bridge",
		Token:             "0123456789abcdef0123456789abcdef",
		Port:              19847,
		ManagementOutSock: filepath.Join(vmDir, "gt-out.sock"),
		ManagementInSock:  filepath.Join(vmDir, "gt-in.sock"),
	})

	spec, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, VMConfig{
		Name: "fedora-bridge", OSKind: "linux", DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, Firmware: "uefi", Graphics: "venus", HostMem: "4G",
		Network: true, NetworkMode: "bridge", UplinkGUID: "{1111-2222}", MACAddress: "52:54:00:12:34:56",
	}, host.Report{})
	if err != nil {
		t.Fatalf("BuildLaunchSpec: %v", err)
	}
	joined := strings.Join(spec.Args, " ")
	for _, want := range []string{
		"-netdev stream,id=reimsbridge0,server=off,addr.type=unix,addr.path=",
		"-device virtio-net-pci,netdev=reimsbridge0,id=net0,mac=52:54:00:12:34:56",
		"-netdev user,id=reimstools-net,ipv6=off",
		"-object filter-redirector,id=reimstools-filter,netdev=reimstools-net",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q\nfull args: %s", want, joined)
		}
	}
}

func TestBuildLaunchSpecBorderlessAndHiDPIDefaultResolution(t *testing.T) {
	t.Setenv("SDL_WINDOWS_DPI_AWARENESS", "")
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-venus", "ovmf-x64"}, true)
	vmDir := filepath.Join(cfg.QemuVMsDir(), "ubuntu-fs")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644)

	hiDPIRep := host.Report{
		PrimaryDisplay: &host.DisplayInfo{
			Name: `\\.\DISPLAY1`, Width: 2560, Height: 1440,
			WorkWidth: 2560, WorkHeight: 1368, ScalePct: 150, Primary: true,
		},
	}

	// Borderless fullscreen with Default resolution: match host monitor native pixels + PMv2 DPI.
	specFS, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, VMConfig{
		Name: "ubuntu-fs", OSKind: "linux", DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, Firmware: "uefi", Graphics: "venus", HostMem: "4G",
		Borderless: true,
	}, hiDPIRep)
	if err != nil {
		t.Fatalf("BuildLaunchSpec borderless: %v", err)
	}
	if goruntime.GOOS == "windows" {
		if specFS.Env["SDL_WINDOWS_DPI_AWARENESS"] != "permonitorv2" {
			t.Fatalf("SDL_WINDOWS_DPI_AWARENESS = %q, want permonitorv2", specFS.Env["SDL_WINDOWS_DPI_AWARENESS"])
		}
	} else if got := specFS.Env["SDL_WINDOWS_DPI_AWARENESS"]; got != "" {
		t.Fatalf("non-Windows host should not set SDL_WINDOWS_DPI_AWARENESS, got %q", got)
	}
	joinedFS := strings.Join(specFS.Args, " ")
	if !strings.Contains(joinedFS, "xres=2560,yres=1440") || !strings.Contains(joinedFS, "-full-screen") {
		t.Fatalf("borderless fullscreen missing native xres/yres or -full-screen:\n%s", joinedFS)
	}

	// Windowed HiDPI with Default resolution: scales 1280x800 by 150% -> 1920x1200 inside work area.
	specWin, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, VMConfig{
		Name: "ubuntu-fs", OSKind: "linux", DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, Firmware: "uefi", Graphics: "venus", HostMem: "4G",
	}, hiDPIRep)
	if err != nil {
		t.Fatalf("BuildLaunchSpec windowed HiDPI: %v", err)
	}
	if joinedWin := strings.Join(specWin.Args, " "); !strings.Contains(joinedWin, "xres=1920,yres=1200") {
		t.Fatalf("windowed HiDPI expected xres=1920,yres=1200:\n%s", joinedWin)
	}

	// Explicit user resolution overrides auto resolution even in borderless mode.
	specExplicit, err := BuildLaunchSpec(cfg, LinuxProfile(), inst, vmDir, VMConfig{
		Name: "ubuntu-fs", OSKind: "linux", DriverID: driver.BuiltinQemuLinuxDriverID,
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, Firmware: "uefi", Graphics: "venus", HostMem: "4G",
		Borderless: true, Resolution: "1920x1080",
	}, hiDPIRep)
	if err != nil {
		t.Fatalf("BuildLaunchSpec explicit: %v", err)
	}
	if joinedExp := strings.Join(specExplicit.Args, " "); !strings.Contains(joinedExp, "xres=1920,yres=1080") {
		t.Fatalf("explicit resolution should stay 1920x1080:\n%s", joinedExp)
	}
}

func TestAndroidProfileLaunchSpecPortraitAndADB(t *testing.T) {
	root := t.TempDir()
	cfg, inst := setupFakeVirtioRuntime(t, root, []string{
		"virtio-gpu-virgl", "virtio-gpu-venus", "ovmf-x64", "win32-clipboard",
	}, true)

	vmDir := filepath.Join(cfg.QemuVMsDir(), "bliss-phone")
	_ = os.MkdirAll(vmDir, 0o755)
	_ = os.WriteFile(filepath.Join(vmDir, defaultDisk), []byte("qcow2"), 0o644)

	spec, err := BuildLaunchSpec(cfg, AndroidProfile(), inst, vmDir, VMConfig{
		Name:       "bliss-phone",
		OSKind:     "android",
		DriverID:   driver.BuiltinQemuAndroidDriverID,
		CPUs:       4,
		Memory:     "4G",
		DiskFile:   defaultDisk,
		DiskSize:   "32G",
		Firmware:   "uefi",
		Graphics:   "virgl",
		Resolution: "720x1280",
		Network:    true,
		ADBPort:    5555,
		Audio:      true,
		Clipboard:  true,
	}, host.Report{})
	if err != nil {
		t.Fatalf("BuildLaunchSpec Android: %v", err)
	}
	if spec.EffectiveGraphics != "virgl" {
		t.Fatalf("EffectiveGraphics = %q, want virgl", spec.EffectiveGraphics)
	}
	joined := strings.Join(spec.Args, " ")
	wantAudio := ",id=snd0,out.frequency=48000"
	if goruntime.GOOS == "windows" {
		wantAudio = "-audiodev dsound,id=snd0,out.frequency=48000"
	}
	for _, want := range []string{
		"-device virtio-vga-gl,xres=720,yres=1280",
		"-display sdl,gl=on",
		"-device virtio-tablet-pci",
		"hostfwd=tcp:127.0.0.1:5555-:5555",
		wantAudio,
		"-device virtio-sound-pci,audiodev=snd0",
		"-object iothread,id=io0",
		"drive=hd0,bootindex=1,iothread=io0",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Android args missing %q\nfull args: %s", want, joined)
		}
	}
	if strings.Contains(joined, "usb-tablet") {
		t.Fatalf("Android profile should use virtio-tablet-pci, not usb-tablet:\n%s", joined)
	}
	if strings.Contains(joined, "hostfwd=tcp:127.0.0.1:2222-:22") {
		t.Fatalf("Android profile should not add SSH hostfwd when SSHPort is 0:\n%s", joined)
	}
}

func TestAndroidDriverIsolationADBPortAllocationAndImport(t *testing.T) {
	root := t.TempDir()
	cfg, _ := setupFakeVirtioRuntime(t, root, []string{"virtio-gpu-virgl", "virtio-gpu-venus"}, false)
	linuxDrv := NewLinuxDriver(func() config.Config { return *cfg })
	androidDrv := NewAndroidDriver(func() config.Config { return *cfg })

	// Portrait phone resolutions are accepted.
	if w, h, norm, err := ParseResolution("1080x1920"); err != nil || w != 1080 || h != 1920 || norm != "1080x1920" {
		t.Fatalf("ParseResolution(1080x1920) = (%d,%d,%q,%v)", w, h, norm, err)
	}
	if _, _, _, err := ParseResolution("320x480"); err == nil {
		t.Fatal("expected width < 360 to be rejected")
	}

	// ValidateCreate catches bad adb_port while allowing ssh_port=0 default.
	issues := androidDrv.ValidateCreate(context.Background(), driver.CreateRequest{
		Name:    "android-bad",
		Options: map[string]any{"adb_port": 80},
	})
	if len(issues) != 1 || issues[0].Field != "adb_port" {
		t.Fatalf("expected single adb_port validation issue, got %+v", issues)
	}

	// Seed one Linux VM and one Android VM under the shared qemu/vms directory.
	linuxDir := filepath.Join(cfg.QemuVMsDir(), "fedora-1")
	_ = os.MkdirAll(linuxDir, 0o755)
	_ = os.WriteFile(filepath.Join(linuxDir, defaultDisk), make([]byte, 1024), 0o644)
	_ = driver.WriteOwnerDriver(linuxDir, linuxDrv.ID())
	_ = WriteVMConfig(linuxDir, VMConfig{
		SchemaVersion: 1, Name: "fedora-1", OSKind: "linux", DriverID: linuxDrv.ID(),
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, DiskSize: "40G",
		Firmware: "uefi", Graphics: "venus", Network: true, SSHPort: 2222,
	})

	androidDir := filepath.Join(cfg.QemuVMsDir(), "android-1")
	_ = os.MkdirAll(androidDir, 0o755)
	_ = os.WriteFile(filepath.Join(androidDir, defaultDisk), make([]byte, 1024), 0o644)
	_ = driver.WriteOwnerDriver(androidDir, androidDrv.ID())
	_ = WriteVMConfig(androidDir, VMConfig{
		SchemaVersion: 1, Name: "android-1", OSKind: "android", DriverID: androidDrv.ID(),
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, DiskSize: "32G",
		Firmware: "uefi", Graphics: "virgl", Network: true, ADBPort: 5555,
	})

	// Drivers list only their own VMs.
	lList, err := linuxDrv.List(context.Background())
	if err != nil || len(lList) != 1 || lList[0].Name != "fedora-1" {
		t.Fatalf("linuxDrv.List = %+v, err=%v", lList, err)
	}
	aList, err := androidDrv.List(context.Background())
	if err != nil || len(aList) != 1 || aList[0].Name != "android-1" {
		t.Fatalf("androidDrv.List = %+v, err=%v", aList, err)
	}
	if !slices.Contains(aList[0].Capabilities, driver.CapADB) {
		t.Fatalf("expected CapADB in Android capabilities: %v", aList[0].Capabilities)
	}
	if slices.Contains(aList[0].Capabilities, driver.CapSSH) || slices.Contains(aList[0].Capabilities, driver.CapGuestTools) {
		t.Fatalf("Android should not advertise ssh or guest_tools: %v", aList[0].Capabilities)
	}

	// Next ADB port skips 5555 already held by android-1.
	nextPort := androidDrv.nextAvailableADBPort("")
	if nextPort <= 5555 || nextPort%2 == 0 {
		t.Fatalf("nextAvailableADBPort = %d, want odd port > 5555", nextPort)
	}

	// Set updates adb_port and resolution.
	if err := androidDrv.Set(context.Background(), driver.SetRequest{
		Name:    "android-1",
		Changes: map[string]any{"adb_port": 5559, "resolution": "720x1280"},
	}, nil, nil); err != nil {
		t.Fatalf("Set Android: %v", err)
	}
	det, err := androidDrv.Show(context.Background(), "android-1")
	if err != nil || det.DriverData["adb_port"] != 5559 || det.DriverData["resolution"] != "720x1280" {
		t.Fatalf("Show after Set = %+v, err=%v", det, err)
	}

	// InspectVMFolder infers android even if DriverID/marker omitted.
	extDir := filepath.Join(t.TempDir(), "bliss-ext")
	_ = os.MkdirAll(extDir, 0o755)
	_ = os.WriteFile(filepath.Join(extDir, defaultDisk), make([]byte, 1024), 0o644)
	_ = WriteVMConfig(extDir, VMConfig{
		SchemaVersion: 1, Name: "bliss-ext", OSKind: "android",
		CPUs: 4, Memory: "4G", DiskFile: defaultDisk, DiskSize: "32G",
		Firmware: "uefi", Graphics: "virgl", Network: true, ADBPort: 5561,
	})
	info, ok := InspectVMFolder(extDir, "")
	if !ok || !info.Valid || info.DriverID != driver.BuiltinQemuAndroidDriverID || info.OSKind != "android" {
		t.Fatalf("InspectVMFolder Android = (%+v, %v)", info, ok)
	}
}
