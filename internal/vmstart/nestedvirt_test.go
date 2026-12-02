package vmstart

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/plugin"
)

func TestVMNestedVirtConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfg, err := ReadVMNestedVirt(dir)
	if err != nil || cfg.Enabled {
		t.Fatalf("default nested virt = %+v, %v", cfg, err)
	}
	if err := SaveVMNestedVirt(dir, VMNestedVirtConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	cfg, err = ReadVMNestedVirt(dir)
	if err != nil || !cfg.Enabled {
		t.Fatalf("enabled nested virt = %+v, %v", cfg, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != vmNestedVirtConfigFile {
		t.Fatalf("the VM directory after saving: %v, %v", entries, err)
	}
	if err := SaveVMNestedVirt(dir, VMNestedVirtConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, vmNestedVirtConfigFile)); !os.IsNotExist(err) {
		t.Fatalf("switching off left the file behind: %v", err)
	}
	if err := SaveVMNestedVirt(dir, VMNestedVirtConfig{}); err != nil {
		t.Fatalf("switching an off VM off again: %v", err)
	}
	if err := SaveVMNestedVirt("", VMNestedVirtConfig{Enabled: true}); err == nil {
		t.Fatal("an empty VM directory was accepted")
	}
}

func TestReadVMNestedVirtReportsADamagedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, vmNestedVirtConfigFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ReadVMNestedVirt(dir)
	if err == nil || !strings.Contains(err.Error(), vmNestedVirtConfigFile) {
		t.Fatalf("a damaged file must be reported with its path: %v", err)
	}
}

func TestNestedVirtFollowsTheVMSwitch(t *testing.T) {
	const owner = "builtin.core"
	const owned = "-global driver=x86_64-cpu,property=vmx,value=on"
	dir := t.TempDir()
	rep := host.Report{WHPXCaps: host.WHPXCapabilities{NestedVMX: true}}
	prepare := func(userArgs string, rep host.Report) plugin.StartIntent {
		in := plugin.StartIntent{PluginID: owner}
		AppendNestedVirtIntent(&in, "en-US", dir, userArgs, rep)
		return in
	}
	if in := prepare("", rep); !slices.Contains(in.ClearKeys, KeyNestedVirt) || len(in.Args) != 0 {
		t.Fatalf("switched off = %+v", in)
	}
	if err := os.WriteFile(filepath.Join(dir, vmNestedVirtConfigFile), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if in := prepare("", rep); len(in.Warnings) != 1 || len(in.Args) != 0 {
		t.Fatalf("damaged switch = %+v", in)
	}

	if err := SaveVMNestedVirt(dir, VMNestedVirtConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if in := prepare("", host.Report{}); len(in.Args) != 0 || len(in.Warnings) != 1 {
		t.Fatalf("unsupported host = %+v", in)
	}
	if in := prepare("-accel whpx,kernel-irqchip=off", rep); len(in.Args) != 0 || len(in.Warnings) != 1 {
		t.Fatalf("userspace interrupt controller = %+v", in)
	}
	if in := prepare(owned, rep); len(in.Args) != 0 {
		t.Fatalf("user owns VMX argument = %+v", in)
	}
	in := prepare("", rep)
	if len(in.Args) != 1 || in.Args[0].Key != KeyNestedVirt || !in.Args[0].Builtin ||
		in.Args[0].PluginID != owner || strings.Join(in.Args[0].Tokens, " ") != owned {
		t.Fatalf("switched on = %+v", in.Args)
	}

	const user = "-cpu host -machine kernel-irqchip=on"
	active := map[string]bool{owner: true}
	ledger := &plugin.ArgLedger{}
	on := plugin.ReconcileStartIntents(user, ledger, active, []plugin.StartIntent{in})
	if on.ExtraArgs != user+" "+owned {
		t.Fatalf("launch args with the switch on = %q", on.ExtraArgs)
	}
	// reims-ctl 3731afd-p3 quotes the property when returning extra args.
	readback := user + " -global 'driver=x86_64-cpu,property=vmx,value=on'"
	if got := plugin.UserExtraArgs(readback, ledger); got != user {
		t.Fatalf("what is left to the VM's own arguments = %q", got)
	}

	if err := SaveVMNestedVirt(dir, VMNestedVirtConfig{}); err != nil {
		t.Fatal(err)
	}
	off := plugin.ReconcileStartIntents(readback, ledger, active, []plugin.StartIntent{prepare("", rep)})
	if off.ExtraArgs != user {
		t.Fatalf("launch args after switching off = %q", off.ExtraArgs)
	}
}
