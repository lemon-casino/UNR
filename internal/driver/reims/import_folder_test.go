package reims

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/i18n"
)

func writeSampleVMFolder(t *testing.T, dir, name string) {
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
		`cpus = 8`,
		`memory_mib = 32768`,
		`disk = "disk.qcow2"`,
		`disk_format = "qcow2"`,
		`graphics = "reims-vgpu"`,
		``,
		`[display]`,
		`resolution = "1920x1080"`,
		``,
		`[network]`,
		`enabled = true`,
		`ssh_port = 2222`,
		``,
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

func TestInspectVMFolderValidAndLegacySidecars(t *testing.T) {
	vmDir := filepath.Join(t.TempDir(), "my-vm")
	writeSampleVMFolder(t, vmDir, "macos-tahoe")
	_ = os.WriteFile(filepath.Join(vmDir, ".reims-go-macos"), []byte("26.7.3\n"), 0o644)
	_ = os.WriteFile(filepath.Join(vmDir, ".reims-go-ssh-user"), []byte("lemon\n"), 0o644)

	info := InspectVMFolder(vmDir, i18n.EnUS)
	if !info.Valid {
		t.Fatalf("expected valid VM folder, got err=%q (%s)", info.Error, info.ErrorCode)
	}
	if info.ConfigName != "macos-tahoe" || info.SuggestedName != "macos-tahoe" {
		t.Fatalf("unexpected names: config=%q suggested=%q", info.ConfigName, info.SuggestedName)
	}
	if info.CPUs != 8 || info.Memory != "32G" || info.DiskController != "nvme" || info.SSHPort != 2222 || !info.Network {
		t.Fatalf("unexpected hardware summary: %+v", info)
	}
	if !info.HasOpenCore || !info.HasFirmware || info.MacOSRelease != "26.7.3" || !info.HasLegacySidecars {
		t.Fatalf("unexpected metadata: %+v", info)
	}

	adopted := AdoptLegacySidecars(vmDir)
	if len(adopted) != 2 {
		t.Fatalf("adopted = %v, want 2 files", adopted)
	}
	gotUser, err := os.ReadFile(filepath.Join(vmDir, ".lemon-unr-ssh-user"))
	if err != nil || strings.TrimSpace(string(gotUser)) != "lemon" {
		t.Fatalf("adopted ssh user = %q err=%v", string(gotUser), err)
	}
	// Second inspection sees no remaining un-adopted legacy sidecars.
	info2 := InspectVMFolder(vmDir, i18n.EnUS)
	if info2.HasLegacySidecars {
		t.Fatal("expected HasLegacySidecars=false after adoption")
	}
}

func TestInspectVMFolderMissingConfigWithLooseDisk(t *testing.T) {
	dir := t.TempDir()
	diskPath := filepath.Join(dir, "disk.qcow2")
	_ = os.WriteFile(diskPath, []byte("stub"), 0o644)

	info := InspectVMFolder(dir, i18n.EnUS)
	if info.Valid || info.ErrorCode != "missing_vm_toml_has_disk" || info.DetectedDiskFile != diskPath {
		t.Fatalf("unexpected loose-disk result: %+v", info)
	}
}

func TestRegisterVMFolderAndRollback(t *testing.T) {
	cfgDir := t.TempDir()
	vm1 := filepath.Join(t.TempDir(), "vm1")
	vm2 := filepath.Join(t.TempDir(), "vm#2's folder")
	writeSampleVMFolder(t, vm1, "mac-one")
	writeSampleVMFolder(t, vm2, "mac-two")

	rb1, err := RegisterVMFolder(cfgDir, "mac-one", vm1)
	if err != nil {
		t.Fatalf("RegisterVMFolder vm1: %v", err)
	}
	entries, err := ReadVMsRegistry(cfgDir)
	if err != nil || len(entries) != 1 || entries[0].Name != "mac-one" || !SameDirPath(entries[0].Dir, vm1) {
		t.Fatalf("entries after vm1 = %+v err=%v", entries, err)
	}

	// Duplicate name or duplicate directory must be rejected.
	if _, err := RegisterVMFolder(cfgDir, "MAC-ONE", vm2); err == nil {
		t.Fatal("expected duplicate name rejection")
	}
	if _, err := RegisterVMFolder(cfgDir, "mac-alias", vm1); err == nil {
		t.Fatal("expected duplicate directory rejection")
	}

	// Paths containing `#` and `'` round-trip cleanly.
	rb2, err := RegisterVMFolder(cfgDir, "mac-two", vm2)
	if err != nil {
		t.Fatalf("RegisterVMFolder vm2: %v", err)
	}
	entries, err = ReadVMsRegistry(cfgDir)
	if err != nil || len(entries) != 2 || entries[1].Name != "mac-two" || !SameDirPath(entries[1].Dir, vm2) {
		t.Fatalf("entries after vm2 = %+v err=%v", entries, err)
	}

	// Rollback restores prior registry state exactly.
	rb2()
	entries, err = ReadVMsRegistry(cfgDir)
	if err != nil || len(entries) != 1 || entries[0].Name != "mac-one" {
		t.Fatalf("entries after rb2 = %+v err=%v", entries, err)
	}
	rb1()
	entries, err = ReadVMsRegistry(cfgDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("entries after rb1 = %+v err=%v", entries, err)
	}
}

func TestUpdateVMConfigNameAndRollback(t *testing.T) {
	vmDir := filepath.Join(t.TempDir(), "vm")
	writeSampleVMFolder(t, vmDir, "old-mac")
	origBytes, _ := os.ReadFile(filepath.Join(vmDir, "vm.toml"))

	rb, changed, err := UpdateVMConfigName(vmDir, "new-mac")
	if err != nil || !changed {
		t.Fatalf("UpdateVMConfigName changed=%v err=%v", changed, err)
	}
	info := InspectVMFolder(vmDir, i18n.EnUS)
	if info.ConfigName != "new-mac" || info.CPUs != 8 || info.SSHPort != 2222 {
		t.Fatalf("after rename: %+v", info)
	}
	rb()
	afterRb, _ := os.ReadFile(filepath.Join(vmDir, "vm.toml"))
	if string(afterRb) != string(origBytes) {
		t.Fatal("rollback did not restore exact vm.toml contents")
	}
}

func TestAnnotateImportConflicts(t *testing.T) {
	existing := []VMRegistryEntry{
		{Name: "macos-tahoe", Dir: `E:\Ios`},
		{Name: "macos-tahoe-2", Dir: `E:\Other`},
	}
	info := VMFolderInfo{Dir: `D:\NewCopy`, SuggestedName: "macos-tahoe"}
	AnnotateImportConflicts(&info, existing)
	if info.AlreadyImported || !info.NameTaken || info.AvailableName != "macos-tahoe-3" {
		t.Fatalf("unexpected name conflict result: %+v", info)
	}

	dup := VMFolderInfo{Dir: `E:\Ios`, SuggestedName: "macos-tahoe"}
	AnnotateImportConflicts(&dup, existing)
	if !dup.AlreadyImported || dup.ExistingName != "macos-tahoe" {
		t.Fatalf("unexpected already-imported result: %+v", dup)
	}
}
