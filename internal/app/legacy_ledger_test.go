package app

import (
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/plugin"
	"github.com/lemon-casino/UNR/internal/plugin/builtin"
	"github.com/lemon-casino/UNR/internal/qmp"
)

func TestLegacyExtraArgsAdoptedWithoutDuplication(t *testing.T) {
	// Simulate an existing pre-plugin VM whose vm.toml already contains:
	// user arg + REIMSTOOLS + REIMSHELP + Win10 managed QMP args, with NO ledger file yet.
	legacy := "-cpu host"
	legacy = reims.MergeGuestToolsArgs(legacy, `D:\Data\cache\tools.img`)
	legacy = reims.MergeOfflineHelperArgs(legacy, `D:\Data\cache\reimshelp.img`)
	legacy = qmp.MergeWin10RebootUnixArgs(legacy, `D:\Data\vms\mac\lemon-unr-reboot.sock`)

	ledger := &plugin.ArgLedger{Version: 1, Owners: map[string][]plugin.ArgFragment{}}
	active := map[string]bool{
		builtin.IDGuestTools: true,
		builtin.IDCore:       true,
	}
	intents := []plugin.StartIntent{
		{
			PluginID: builtin.IDGuestTools,
			Args: []plugin.ArgFragment{{
				PluginID: builtin.IDGuestTools, Key: "reimstools", Builtin: true, Priority: 80,
				Tokens: plugin.SplitShellTokens(reims.MergeGuestToolsArgs("", `D:\Data\cache\tools.img`)),
			}},
		},
		{
			PluginID: builtin.IDCore,
			Args: []plugin.ArgFragment{{
				PluginID: builtin.IDCore, Key: "reimshelp", Builtin: true, Priority: 85,
				Tokens: plugin.SplitShellTokens(reims.MergeOfflineHelperArgs("", `D:\Data\cache\reimshelp.img`)),
			}, {
				PluginID: builtin.IDCore, Key: "win10-cold-reboot", Builtin: true, Priority: 95,
				Tokens: plugin.SplitShellTokens(qmp.MergeWin10RebootUnixArgs("", `D:\Data\vms\mac\lemon-unr-reboot.sock`)),
			}},
		},
	}

	base := stripLegacyManagedExtraArgs(legacy)
	res := plugin.ReconcileStartIntents(base, ledger, active, intents)

	if !strings.Contains(res.ExtraArgs, "-cpu host") {
		t.Fatalf("user arg lost: %s", res.ExtraArgs)
	}
	for _, needle := range []string{"id=reimstools,", "id=reimstools-dev,", "id=reimshelp,", "id=reimshelp-dev,", "-no-reboot", "-qmp"} {
		if got := strings.Count(res.ExtraArgs, needle); got != 1 {
			t.Errorf("expected exactly 1 occurrence of %q, got %d in: %s", needle, got, res.ExtraArgs)
		}
	}

	// Simulate detaching Guest Tools & ejecting offline installer on next start.
	nextIntents := []plugin.StartIntent{
		{PluginID: builtin.IDGuestTools, ClearKeys: []string{"reimstools"}},
		{PluginID: builtin.IDCore, ClearKeys: []string{"reimshelp", "win10-cold-reboot"}},
	}
	base2 := stripLegacyManagedExtraArgs(res.ExtraArgs)
	res2 := plugin.ReconcileStartIntents(base2, ledger, active, nextIntents)
	if res2.ExtraArgs != "-cpu host" {
		t.Fatalf("expected only user arg after clearing managed keys, got: %q", res2.ExtraArgs)
	}
}

func TestStripLegacyPreservesUserNoReboot(t *testing.T) {
	// A user hand-wrote `-no-reboot` without any lemon-unr managed QMP target.
	got := stripLegacyManagedExtraArgs("-cpu host -no-reboot")
	if got != "-cpu host -no-reboot" {
		t.Fatalf("user -no-reboot was stripped unexpectedly: %q", got)
	}
}

// A VM started before the builtins were merged has kernel-irqchip=off owned
// by the retired whpx-fallback plugin. The core's WHPX step leaves an arg that
// is already there alone, so without handing the fragment over it would be
// stripped as belonging to a gone plugin and the next start could crash.
func TestPreMergeLedgerFragmentsCarriedIntoCore(t *testing.T) {
	irq := plugin.ArgFragment{
		PluginID: "builtin.compat.whpx-fallback", Key: "kernel-irqchip", Builtin: true, Priority: 90,
		Tokens: []string{"-machine", "kernel-irqchip=off"},
	}
	extra := "-cpu host -machine kernel-irqchip=off"
	active := map[string]bool{builtin.IDCore: true}
	intents := []plugin.StartIntent{{PluginID: builtin.IDCore}}
	newLedger := func() *plugin.ArgLedger {
		return &plugin.ArgLedger{Version: 1, Owners: map[string][]plugin.ArgFragment{
			"builtin.compat.whpx-fallback": {irq},
		}}
	}

	unmigrated := plugin.ReconcileStartIntents(extra, newLedger(), active, intents)
	if strings.Contains(unmigrated.ExtraArgs, "kernel-irqchip") {
		t.Fatalf("test premise: an unmigrated ledger should drop the fragment, got %q", unmigrated.ExtraArgs)
	}

	ledger := newLedger()
	if !builtin.MigrateLedger(ledger) {
		t.Fatal("MigrateLedger reported no change for a retired owner")
	}
	res := plugin.ReconcileStartIntents(extra, ledger, active, intents)
	if got := strings.Count(res.ExtraArgs, "kernel-irqchip=off"); got != 1 {
		t.Fatalf("want kernel-irqchip=off carried exactly once, got %d in %q", got, res.ExtraArgs)
	}
	if !strings.Contains(res.ExtraArgs, "-cpu host") {
		t.Fatalf("user arg lost: %q", res.ExtraArgs)
	}
	if builtin.MigrateLedger(ledger) {
		t.Fatal("MigrateLedger should be a no-op once migrated")
	}
}
