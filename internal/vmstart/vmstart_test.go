package vmstart

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/plugin"
)

func TestCheckWHPX(t *testing.T) {
	pZh := &Prep{cfg: config.Config{Locale: i18n.ZhCN}}
	pEn := &Prep{cfg: config.Config{Locale: i18n.EnUS}}

	if err := pZh.CheckWHPX(host.Report{WHPX: host.WHPXReady}); err != nil {
		t.Fatalf("WHPXReady should pass, got %v", err)
	}
	if err := pZh.CheckWHPX(host.Report{WHPX: host.WHPXNoHypervisor}); err == nil || !strings.Contains(err.Error(), "hypervisorlaunchtype") {
		t.Fatalf("WHPXNoHypervisor (zh-CN) = %v", err)
	}
	if err := pEn.CheckWHPX(host.Report{WHPX: host.WHPXNoHypervisor}); err == nil || !strings.Contains(err.Error(), "unrelated to disk space") {
		t.Fatalf("WHPXNoHypervisor (en-US) = %v", err)
	}
	if err := pZh.CheckWHPX(host.Report{WHPX: host.WHPXMissing}); err == nil || !strings.Contains(err.Error(), "WHPX") {
		t.Fatalf("WHPXMissing (zh-CN) = %v", err)
	}
	if err := pEn.CheckWHPX(host.Report{WHPX: host.WHPXUnsupported}); err == nil || !strings.Contains(err.Error(), "1803") {
		t.Fatalf("WHPXUnsupported (en-US) = %v", err)
	}
	if err := pEn.CheckWHPX(host.Report{OS: "linux", WHPX: host.WHPXMissing}); err == nil || !strings.Contains(err.Error(), "modprobe kvm") {
		t.Fatalf("Linux KVM missing (en-US) = %v", err)
	}
	if err := pZh.CheckWHPX(host.Report{OS: "linux", WHPX: host.WHPXHypervisorOff}); err == nil || !strings.Contains(err.Error(), "kvm") {
		t.Fatalf("Linux KVM permission denied (zh-CN) = %v", err)
	}
}

func TestWaitForCommitMemoryImmediateWhenSufficient(t *testing.T) {
	waited := false
	ok := waitForCommitMemory(
		context.Background(),
		"8G",
		time.Second,
		5*time.Millisecond,
		func() (float64, bool) { return 11.7, true },
		func(float64, float64) { waited = true },
	)
	if !ok {
		t.Fatal("want true when commit memory is already sufficient")
	}
	if waited {
		t.Fatal("onWait should not be called when memory is already sufficient")
	}
}

func TestWaitForCommitMemoryReclaimsAfterExit(t *testing.T) {
	var calls atomic.Int32
	samples := []float64{6.7, 6.7, 11.7}
	var waitCalls int
	var gotAvail, gotNeed float64

	ok := waitForCommitMemory(
		context.Background(),
		"8G",
		time.Second,
		5*time.Millisecond,
		func() (float64, bool) {
			idx := int(calls.Add(1)) - 1
			if idx >= len(samples) {
				idx = len(samples) - 1
			}
			return samples[idx], true
		},
		func(avail, needed float64) {
			waitCalls++
			gotAvail, gotNeed = avail, needed
		},
	)
	if !ok {
		t.Fatal("want true once Windows reclaims commit memory")
	}
	if waitCalls != 1 {
		t.Fatalf("onWait calls = %d, want 1", waitCalls)
	}
	if gotAvail != 6.7 || gotNeed != 8+host.StartMarginGB {
		t.Fatalf("onWait = (%.1f, %.1f), want (6.7, %.1f)", gotAvail, gotNeed, 8+host.StartMarginGB)
	}
}

func TestWaitForCommitMemoryTimeoutAndCancel(t *testing.T) {
	ok := waitForCommitMemory(
		context.Background(),
		"8G",
		30*time.Millisecond,
		5*time.Millisecond,
		func() (float64, bool) { return 6.7, true },
		nil,
	)
	if ok {
		t.Fatal("want false when commit memory stays below threshold")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ok = waitForCommitMemory(
		ctx,
		"8G",
		time.Second,
		5*time.Millisecond,
		func() (float64, bool) { return 6.7, true },
		nil,
	)
	if ok {
		t.Fatal("want false when context is cancelled")
	}

	if !waitForCommitMemory(context.Background(), "8G", time.Second, 5*time.Millisecond, func() (float64, bool) { return 0, false }, nil) {
		t.Fatal("want true when CommitAvailGB probe is unavailable")
	}
}

func TestReconcileCoreArgFragmentHostMemorySMBIOS(t *testing.T) {
	ledger := &plugin.ArgLedger{
		Version: 1,
		Owners: map[string][]plugin.ArgFragment{
			corePluginID: {
				{PluginID: corePluginID, Key: "kernel-irqchip", Tokens: []string{"-machine", "kernel-irqchip=off"}, Builtin: true},
			},
			"ext.sample": {
				{PluginID: "ext.sample", Key: "custom", Tokens: []string{"-usb"}},
			},
		},
	}

	frag := &plugin.ArgFragment{
		PluginID: corePluginID,
		Key:      keyHostMemorySMBIOS,
		Tokens:   []string{"-smbios", "type=17,speed=6400,memory_type=34"},
		Builtin:  true,
		Priority: 75,
	}

	// Enable: appends fragment and records ownership without disturbing other fragments.
	args, changed := reconcileCoreArgFragment("-machine kernel-irqchip=off -usb", ledger, keyHostMemorySMBIOS, frag)
	if !changed || args != "-machine kernel-irqchip=off -usb -smbios type=17,speed=6400,memory_type=34" {
		t.Fatalf("enable: got (%q, %v)", args, changed)
	}
	if reims.HasSMBIOSType17Arg(plugin.UserExtraArgs(args, ledger)) {
		t.Fatal("ledger-owned -smbios type=17 must not be reported as a user extra-arg")
	}

	// Idempotent re-apply: no-op.
	args2, changed2 := reconcileCoreArgFragment(args, ledger, keyHostMemorySMBIOS, frag)
	if changed2 || args2 != args {
		t.Fatalf("idempotent: got (%q, %v), want (%q, false)", args2, changed2, args)
	}

	// Disable: strips only host-memory-smbios and preserves other core & external fragments.
	args3, changed3 := reconcileCoreArgFragment(args, ledger, keyHostMemorySMBIOS, nil)
	if !changed3 || args3 != "-machine kernel-irqchip=off -usb" {
		t.Fatalf("disable: got (%q, %v)", args3, changed3)
	}
	if len(ledger.Owners[corePluginID]) != 1 || ledger.Owners[corePluginID][0].Key != "kernel-irqchip" {
		t.Fatalf("other core fragment disturbed: %+v", ledger.Owners[corePluginID])
	}
	if len(ledger.Owners["ext.sample"]) != 1 {
		t.Fatalf("external plugin fragment disturbed: %+v", ledger.Owners["ext.sample"])
	}
}
