package datamigrate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/guesttools"
	"github.com/lemon-casino/UNR/internal/plugin"
)

func TestRelocateRejectsOverlappingAndNonEmptyTargets(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	nested := filepath.Join(src, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if switched, err := Relocate(src, nested, func() error { return nil }, nil); switched || !errors.Is(err, ErrOverlappingRoots) {
		t.Fatalf("Relocate(src, nested) = (%v, %v), want (false, ErrOverlappingRoots)", switched, err)
	}
	if switched, err := Relocate(src, src, func() error { return nil }, nil); switched || !errors.Is(err, ErrOverlappingRoots) {
		t.Fatalf("Relocate(src, src) = (%v, %v), want (false, ErrOverlappingRoots)", switched, err)
	}

	nonEmpty := filepath.Join(base, "non-empty")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "unexpected.txt"), []byte("busy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if switched, err := Relocate(src, nonEmpty, func() error { return nil }, nil); switched || !errors.Is(err, ErrTargetNotEmpty) {
		t.Fatalf("Relocate(src, nonEmpty) = (%v, %v), want (false, ErrTargetNotEmpty)", switched, err)
	}
}

func TestRelocateMovesDataRootAndRewritesMetadata(t *testing.T) {
	t.Setenv("REIMS_CTL_CONFIG_DIR", "")
	t.Setenv("REIMS_CTL_DATA_DIR", "")

	base := t.TempDir()
	source := filepath.Join(base, "old-data")
	target := filepath.Join(base, "new-data")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Unmanaged top-level file must stay in source and must not be copied to target.
	writeFile(filepath.Join(source, "keep-local.txt"), "unmanaged")
	writeFile(filepath.Join(source, config.ConfigFileName), `{"data_root":`+strconv.Quote(source)+`}`+"\n")
	writeFile(filepath.Join(source, StampFile), `{"data_version":1,"written_by":"0.4.3"}`+"\n")

	// Managed macOS reims-ctl VM + registry + deferred migrations + guest tools metadata.
	srcMacVMDir := filepath.Join(source, "data", "reims-ctl", "vms", "tahoe")
	srcSharedDir := filepath.Join(source, "shared", "tahoe")
	if err := os.MkdirAll(srcSharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(filepath.Join(srcMacVMDir, "vm.toml"), "name = \"tahoe\"\ndisk = \"disk.qcow2\"\n")
	writeFile(filepath.Join(srcMacVMDir, "disk.qcow2"), "not-a-qcow2-header")
	writeFile(filepath.Join(srcMacVMDir, guesttools.ConfigFileName), `{
  "shared_dir": `+strconv.Quote(srcSharedDir)+`,
  "management_out_sock": `+strconv.Quote(filepath.Join(srcMacVMDir, "mgmt-out.sock"))+`
}`+"\n")
	writeFile(filepath.Join(srcMacVMDir, plugin.ArgLedgerFileName), `{
  "owners": {
    "demo": {
      "usb": {
        "tokens": [`+strconv.Quote("file="+filepath.ToSlash(filepath.Join(srcSharedDir, "usb.img")))+`]
      }
    }
  }
}`+"\n")
	writeFile(filepath.Join(srcSharedDir, "usb.img"), "usb-image")

	srcRegistryDir := filepath.Join(source, "config", "reims-ctl")
	writeFile(filepath.Join(srcRegistryDir, "vms.toml"), "[[vm]]\nname = \"tahoe\"\ndir = "+strconv.Quote(srcMacVMDir)+"\n")
	writeFile(filepath.Join(srcRegistryDir, "migrations.toml"), "done = 1\ndeferred = [\n  "+strconv.Quote(srcMacVMDir)+"\n]\n")

	// Managed non-macOS QEMU VM under data/qemu/vms/ubuntu/vm.json.
	srcQemuVMDir := filepath.Join(source, "data", "qemu", "vms", "ubuntu")
	srcISO := filepath.Join(source, "images", "ubuntu.iso")
	srcQemuDisk := filepath.Join(srcQemuVMDir, "disk.qcow2")
	writeFile(srcISO, "iso-bytes")
	writeFile(srcQemuDisk, "raw-placeholder")
	writeFile(filepath.Join(srcQemuVMDir, "vm.json"), `{
  "name": "ubuntu",
  "disk_file": `+strconv.Quote(srcQemuDisk)+`,
  "iso_path": `+strconv.Quote(srcISO)+`,
  "extra_args": `+strconv.Quote("-cdrom "+filepath.ToSlash(srcISO))+`
}`+"\n")

	// Managed plugin state.
	srcDevPlugin := filepath.Join(source, "plugins", "dev-theme")
	writeFile(filepath.Join(srcDevPlugin, "plugin.json"), "{}")
	writeFile(plugin.NewPluginsLayout(source).StatePath(), `{
  "plugins": {
    "dev.theme": {
      "dev_path": `+strconv.Quote(srcDevPlugin)+`
    }
  }
}`+"\n")

	targetCfg := &config.Config{
		DataRoot:  target,
		ImageRoot: filepath.Join(source, "images"),
	}

	var lastDone, lastTotal int64
	release, err := LockFolders(source, target, errors.New("busy"))
	if err != nil {
		t.Fatalf("LockFolders: %v", err)
	}
	defer release()

	switched, err := Relocate(source, target, func() error {
		return PrepareRelocation(t.Context(), source, targetCfg)
	}, func(done, total int64) {
		lastDone, lastTotal = done, total
	})
	if !switched || err != nil {
		t.Fatalf("Relocate() = (%v, %v), want (true, nil)", switched, err)
	}
	if lastTotal <= 0 || lastDone != lastTotal {
		t.Fatalf("progress = (%d, %d), want done == total > 0", lastDone, lastTotal)
	}

	// Unmanaged file stayed in source and was not copied into target.
	if _, err := os.Stat(filepath.Join(source, "keep-local.txt")); err != nil {
		t.Fatalf("unmanaged file removed from source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "keep-local.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unmanaged file copied to target: err=%v", err)
	}
	if _, err := os.Stat(srcMacVMDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed source VM dir was not cleaned: err=%v", err)
	}

	// Config.ImageRoot moved.
	wantImages := filepath.Join(target, "images")
	if targetCfg.ImageRoot != wantImages {
		t.Fatalf("targetCfg.ImageRoot = %q, want %q", targetCfg.ImageRoot, wantImages)
	}

	// reims-ctl registry & deferred migrations rewritten to target.
	dstMacVMDir := filepath.Join(target, "data", "reims-ctl", "vms", "tahoe")
	vms, err := reims.ListRegisteredVMs(target)
	if err != nil || len(vms) != 1 || vms[0].Name != "tahoe" || filepath.Clean(vms[0].Dir) != filepath.Clean(dstMacVMDir) {
		t.Fatalf("ListRegisteredVMs(target) = %+v, err=%v, want dir=%q", vms, err, dstMacVMDir)
	}
	migRaw, err := os.ReadFile(filepath.Join(target, "config", "reims-ctl", "migrations.toml"))
	if err != nil || !strings.Contains(string(migRaw), strconv.Quote(dstMacVMDir)) {
		t.Fatalf("migrations.toml = %q, err=%v, want %q", migRaw, err, strconv.Quote(dstMacVMDir))
	}

	// Guest tools JSON (including non-existent .sock leaf) rewritten.
	var gtDoc map[string]string
	gtRaw, err := os.ReadFile(filepath.Join(dstMacVMDir, guesttools.ConfigFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(gtRaw, &gtDoc); err != nil {
		t.Fatal(err)
	}
	if gtDoc["shared_dir"] != filepath.Join(target, "shared", "tahoe") {
		t.Fatalf("guest-tools shared_dir = %q", gtDoc["shared_dir"])
	}
	if gtDoc["management_out_sock"] != filepath.Join(dstMacVMDir, "mgmt-out.sock") {
		t.Fatalf("guest-tools management_out_sock = %q", gtDoc["management_out_sock"])
	}

	// Non-macOS QEMU VM JSON rewritten.
	var qemuDoc map[string]string
	qemuRaw, err := os.ReadFile(filepath.Join(target, "data", "qemu", "vms", "ubuntu", "vm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(qemuRaw, &qemuDoc); err != nil {
		t.Fatal(err)
	}
	wantISO := filepath.Join(target, "images", "ubuntu.iso")
	if qemuDoc["iso_path"] != wantISO {
		t.Fatalf("qemu vm.json iso_path = %q, want %q", qemuDoc["iso_path"], wantISO)
	}
	if qemuDoc["extra_args"] != "-cdrom "+filepath.ToSlash(wantISO) {
		t.Fatalf("qemu vm.json extra_args = %q", qemuDoc["extra_args"])
	}

	// Plugin dev_path rewritten.
	stateRaw, err := os.ReadFile(plugin.NewPluginsLayout(target).StatePath())
	if err != nil || !strings.Contains(string(stateRaw), strconv.Quote(filepath.Join(target, "plugins", "dev-theme"))) {
		t.Fatalf("plugins state.json = %q, err=%v", stateRaw, err)
	}
}
