// Package vmstart holds what has to happen around `reims-ctl start` for both
// the GUI and the CLI (docs/architecture.md principle 3): the commit-memory
// check, VM preparation before QEMU launches, the macOS language preset and
// P-core pinning afterwards.
//
// Two start steps stay in the GUI because they need a process that outlives
// the start command: the Guest Tools bridge (guesttools_flow.go) and the Win10
// cold-reboot watcher (app.go).
package vmstart

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lemon-casino/UNR/internal/config"
	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/i18n"
	"github.com/lemon-casino/UNR/internal/installer"
	"github.com/lemon-casino/UNR/internal/opencore"
	"github.com/lemon-casino/UNR/internal/plugin"
	rt "github.com/lemon-casino/UNR/internal/runtime"
)

// Prep runs start preparation against the active runtime. Log receives one
// human-readable line per step; the GUI routes it to the VM's log panel, the
// CLI to stderr.
type Prep struct {
	Client  *reims.Client
	Runtime rt.Installed
	// SkipWHPXFallback mirrors the core plugin's WHPX setting being off.
	SkipWHPXFallback bool
	cfg              config.Config
	log              func(string)
}

// New resolves the active runtime for cfg. It fails when none is installed.
func New(cfg config.Config, log func(string)) (*Prep, error) {
	active, err := rt.ResolveActive(&cfg)
	if err != nil || active == nil {
		return nil, fmt.Errorf("%s", i18n.T(cfg.Locale, "err.runtime_not_installed"))
	}
	if log == nil {
		log = func(string) {}
	}
	return &Prep{Client: reims.NewClient(&cfg, *active), Runtime: *active, cfg: cfg, log: log}, nil
}

// CheckWHPX refuses to start a VM when Windows Hypervisor Platform is not
// ready. Without it QEMU aborts with "WHPX: No accelerator found, hr=00000000"
// followed by "failed to initialize whpx: No space left on device" (-ENOSPC),
// which misleads users into checking disk space.
func (p *Prep) CheckWHPX(rep host.Report) error {
	isLinux := strings.EqualFold(strings.TrimSpace(rep.OS), "linux")
	switch rep.WHPX {
	case host.WHPXReady:
		return nil
	case host.WHPXMissing:
		if isLinux {
			return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.kvm_missing"))
		}
		return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.whpx_missing"))
	case host.WHPXHypervisorOff:
		if isLinux {
			return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.kvm_permission_denied"))
		}
		return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.whpx_hypervisor_off"))
	case host.WHPXNoHypervisor:
		if isLinux {
			return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.kvm_no_hypervisor"))
		}
		return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.whpx_no_hypervisor"))
	default:
		return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.whpx_unsupported"))
	}
}

// CheckMemory refuses to start a VM whose guest RAM can't be committed right
// now. Without it QEMU exits with "Cannot set up guest memory 'ram'" (measured
// 2026-11-28, portable-runtime-spec.md §5.1), which says nothing about what to do.
func (p *Prep) CheckMemory(memory string, rep host.Report) error {
	avail, ok := host.CommitAvailGB()
	if !ok {
		return nil
	}
	memGB, ok := reims.ParseSizeGB(memory)
	if !ok || memGB+host.StartMarginGB <= avail {
		return nil
	}
	return fmt.Errorf("%s", i18n.T(p.cfg.Locale, "err.commit_memory", memGB+host.StartMarginGB, memGB, avail, host.RecommendedMemoryGB(rep)))
}

// WaitForCommitMemory waits up to timeout for Windows to have enough free
// commit memory (guest RAM + host.StartMarginGB) to start a VM with memory.
// Used right after a VM exits (Win10 WHPX cold-reboot or restart), when Windows
// / WHPX partition / GPU driver commit-charge reclamation can lag behind process
// exit by a few seconds.
//
// Returns immediately with true when commit memory is already sufficient, when
// memory cannot be parsed, or when commit memory cannot be probed. onWait, if
// non-nil, is called once when waiting begins with (availGB, neededGB).
func WaitForCommitMemory(ctx context.Context, memory string, timeout time.Duration, onWait func(availGB, neededGB float64)) bool {
	return waitForCommitMemory(ctx, memory, timeout, 250*time.Millisecond, host.CommitAvailGB, onWait)
}

func waitForCommitMemory(
	ctx context.Context,
	memory string,
	timeout, pollInterval time.Duration,
	probe func() (float64, bool),
	onWait func(availGB, neededGB float64),
) bool {
	memGB, ok := reims.ParseSizeGB(memory)
	if !ok {
		return true
	}
	needed := memGB + host.StartMarginGB
	avail, ok := probe()
	if !ok || needed <= avail {
		return true
	}
	if onWait != nil {
		onWait(avail, needed)
	}
	if timeout <= 0 {
		return false
	}
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			avail, ok := probe()
			return !ok || needed <= avail
		case <-ticker.C:
			avail, ok := probe()
			if !ok || needed <= avail {
				return true
			}
		}
	}
}

// Prepare brings a stopped VM's configuration up to date before it starts:
// the offline-install helper disk, the recovery boot picker, the macOS
// language preset and the WHPX nested-virtualization fallback. cur is updated
// to match what was written through `reims-ctl set`.
func (p *Prep) Prepare(ctx context.Context, name string, rep host.Report, cur *reims.VMDetail) {
	if stripped := reims.StripIncomingDeferArgs(cur.ExtraArgs); stripped != cur.ExtraArgs {
		if err := p.setExtraArgs(ctx, name, stripped); err == nil {
			cur.ExtraArgs = stripped
		}
	}
	p.syncOfflineHelper(ctx, name, cur)
	p.syncRecoveryBootPicker(ctx, name, cur)
	p.ReplayGuestLang(ctx, cur.Directory)
	if !p.SkipWHPXFallback {
		p.applyProbedWHPXCompat(ctx, name, rep, cur)
	}
	p.syncNestedVirt(ctx, name, rep, cur)
	p.syncHostMemorySMBIOS(ctx, name, rep, cur)
}

func (p *Prep) syncNestedVirt(ctx context.Context, name string, rep host.Report, cur *reims.VMDetail) {
	ledger := &plugin.ArgLedger{Version: 1, Owners: map[string][]plugin.ArgFragment{}}
	if cur.Directory != "" {
		if loaded, err := plugin.LoadArgLedger(cur.Directory); err == nil && loaded != nil {
			ledger = loaded
		}
	}
	in := plugin.StartIntent{PluginID: corePluginID}
	AppendNestedVirtIntent(&in, p.cfg.Locale, cur.Directory, plugin.UserExtraArgs(cur.ExtraArgs, ledger), rep)
	for _, warn := range in.Warnings {
		p.log(warn)
	}
	var nextFrag *plugin.ArgFragment
	if len(in.Args) > 0 {
		nextFrag = &in.Args[0]
	}
	merged, ledgerChanged := reconcileCoreArgFragment(cur.ExtraArgs, ledger, KeyNestedVirt, nextFrag)
	if merged != strings.TrimSpace(cur.ExtraArgs) {
		if err := p.setExtraArgs(ctx, name, merged); err != nil {
			return
		}
		cur.ExtraArgs = merged
	}
	if ledgerChanged && cur.Directory != "" {
		_ = plugin.SaveArgLedger(cur.Directory, ledger)
	}
}

const (
	corePluginID        = "builtin.core"
	keyHostMemorySMBIOS = "host-memory-smbios"
)

func (p *Prep) syncHostMemorySMBIOS(ctx context.Context, name string, rep host.Report, cur *reims.VMDetail) {
	ledger := &plugin.ArgLedger{Version: 1, Owners: map[string][]plugin.ArgFragment{}}
	if cur.Directory != "" {
		if loaded, err := plugin.LoadArgLedger(cur.Directory); err == nil && loaded != nil {
			ledger = loaded
		}
	}

	var nextFrag *plugin.ArgFragment
	if p.cfg.SyncHostMemorySMBIOS && rep.MemorySpec != nil && rep.MemorySpec.SpeedMHz > 0 {
		userArgs := plugin.UserExtraArgs(cur.ExtraArgs, ledger)
		if !reims.HasSMBIOSType17Arg(userArgs) {
			supportsType := reims.ProbeQEMUSupportsSMBIOSMemoryType(p.Runtime.QemuPath(), p.Client.Env)
			if val := reims.BuildSMBIOSType17Value(rep.MemorySpec.SpeedMHz, rep.MemorySpec.MemoryType, supportsType); val != "" {
				nextFrag = &plugin.ArgFragment{
					PluginID: corePluginID,
					Key:      keyHostMemorySMBIOS,
					Tokens:   []string{"-smbios", val},
					Builtin:  true,
					Priority: 75,
				}
			}
		}
	}

	merged, ledgerChanged := reconcileCoreArgFragment(cur.ExtraArgs, ledger, keyHostMemorySMBIOS, nextFrag)
	if merged != strings.TrimSpace(cur.ExtraArgs) {
		if err := p.setExtraArgs(ctx, name, merged); err != nil {
			return
		}
		cur.ExtraArgs = merged
	}
	if ledgerChanged && cur.Directory != "" {
		_ = plugin.SaveArgLedger(cur.Directory, ledger)
	}
}

// reconcileCoreArgFragment updates a single builtin.core ledger key in-place
// without disturbing any other plugin or core fragments recorded in ledger.
func reconcileCoreArgFragment(extraArgs string, ledger *plugin.ArgLedger, key string, next *plugin.ArgFragment) (string, bool) {
	if ledger.Owners == nil {
		ledger.Owners = map[string][]plugin.ArgFragment{}
	}
	frags := ledger.Owners[corePluginID]
	existingIdx := -1
	var existing plugin.ArgFragment
	for i, f := range frags {
		if f.Key == key {
			existingIdx = i
			existing = f
			break
		}
	}

	tokens := plugin.SplitShellTokens(extraArgs)
	if existingIdx >= 0 && next != nil && slices.Equal(existing.Tokens, next.Tokens) && hasTokenSubsequence(tokens, existing.Tokens) {
		return strings.TrimSpace(extraArgs), false
	}

	ledgerChanged := false
	if existingIdx >= 0 {
		tokens = removeTokenSubsequence(tokens, existing.Tokens)
		frags = append(frags[:existingIdx], frags[existingIdx+1:]...)
		ledgerChanged = true
	}
	if next != nil {
		tokens = append(tokens, next.Tokens...)
		frags = append(frags, *next)
		ledgerChanged = true
	}
	if len(frags) == 0 {
		delete(ledger.Owners, corePluginID)
	} else {
		ledger.Owners[corePluginID] = frags
	}
	return strings.Join(tokens, " "), ledgerChanged
}

func hasTokenSubsequence(tokens, sub []string) bool {
	if len(sub) == 0 || len(sub) > len(tokens) {
		return false
	}
	for i := 0; i <= len(tokens)-len(sub); i++ {
		if vmTokensEqual(tokens[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

func removeTokenSubsequence(tokens, sub []string) []string {
	if len(sub) == 0 || len(sub) > len(tokens) {
		return tokens
	}
	out := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); {
		if i+len(sub) <= len(tokens) && vmTokensEqual(tokens[i:i+len(sub)], sub) {
			i += len(sub)
			continue
		}
		out = append(out, tokens[i])
		i++
	}
	return out
}

func vmTokensEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && unquoteVMToken(a[i]) != unquoteVMToken(b[i]) {
			return false
		}
	}
	return true
}

func unquoteVMToken(token string) string {
	if len(token) < 2 || token[0] != token[len(token)-1] {
		return token
	}
	quote, value := token[0], token[1:len(token)-1]
	switch quote {
	case '\'':
		if !strings.ContainsRune(value, '\'') {
			return value
		}
	case '"':
		if !strings.ContainsAny(value, "\\\"") {
			return value
		}
	}
	return token
}

func (p *Prep) setExtraArgs(ctx context.Context, name, args string) error {
	return p.Client.Set(ctx, reims.SetOpts{Name: name, ExtraArgs: &args}, io.Discard, io.Discard)
}

// syncOfflineHelper attaches the REIMSHELP HFS+ helper disk while an offline
// installer is attached, and strips it once the installer is ejected. It also
// manages the per-VM REIMSPROV disk lifecycle.
func (p *Prep) syncOfflineHelper(ctx context.Context, name string, cur *reims.VMDetail) {
	extra := cur.ExtraArgs
	inRecovery := IsRecoveryMarkerActive(cur.Directory)
	wipePending := installer.HasProvisionWipePending(cur.Directory)
	staged := installer.HasProvisionStagedMarker(cur.Directory)
	consumeStaged := false
	if !wipePending && installer.HasProvisionImage(cur.Directory) && (cur.HasInstaller || inRecovery || staged) {
		extra = reims.MergeProvisionArgs(extra, installer.ProvisionImagePath(cur.Directory))
		if !cur.HasInstaller && !inRecovery && staged {
			consumeStaged = true
		}
	} else {
		extra = reims.StripProvisionArgs(extra)
		if wipePending || (!cur.HasInstaller && !inRecovery) {
			if err := installer.SecureRemoveProvisionImage(cur.Directory); err != nil {
				p.log("Warning: could not remove offline provisioning disk (REIMSPROV): " + err.Error())
			}
		}
	}
	if cur.HasInstaller && reims.IsOfflineInstallerPath(cur.InstallerPath) {
		p.log("Preparing offline install helper disk (REIMSHELP)...")
		helperPath, err := installer.EnsureOfflineHelperImage(p.cfg.XDGCacheDir(), cur.InstallerPath)
		if err != nil {
			p.log("Warning: offline install helper disk skipped: " + err.Error())
		} else {
			extra = reims.MergeOfflineHelperArgs(extra, helperPath)
		}
	} else {
		extra = reims.StripOfflineHelperArgs(extra)
	}
	if extra != cur.ExtraArgs {
		if err := p.setExtraArgs(ctx, name, extra); err != nil {
			p.log("Warning: could not update offline helper disks: " + err.Error())
			return
		}
		cur.ExtraArgs = extra
	}
	// Only consume the one-shot staged marker after REIMSPROV args are committed
	// so a failed setExtraArgs never causes the next cold start to wipe an unused image.
	if consumeStaged {
		installer.ClearProvisionStagedMarker(cur.Directory)
	}
}

// syncRecoveryBootPicker applies a recovery-mode switch made while the VM was
// running: update-opencore needs a stopped VM (upstream 3731afd
// opencore.rs:400-402), so the switch is recorded in a marker file and done here.
func (p *Prep) syncRecoveryBootPicker(ctx context.Context, name string, cur *reims.VMDetail) {
	var show bool
	var done string
	switch ReadRecoveryMarker(cur.Directory) {
	case "want":
		p.log("Enabling OpenCore boot picker for recovery mode...")
		show, done = true, "on"
	case "restore":
		p.log("Restoring OpenCore direct boot after exiting recovery mode...")
		show, done = false, ""
	default:
		return
	}
	if installer.ShouldPrefetchBootAssets(p.Runtime.Manifest.UtilCommit, p.Runtime.Manifest.UtilVersion) {
		if err := installer.EnsureCachedAssets(ctx, p.cfg.XDGCacheDir(), installer.PinnedOpenCoreAssets, nil, nil); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return
			}
			p.log("Boot asset pre-fetch skipped (reims-ctl will retry): " + err.Error())
		}
	}
	w := LineWriter(p.log)
	if err := p.Client.UpdateOpenCore(ctx, name, show, w, w); err != nil {
		p.log("Warning: could not update OpenCore boot picker: " + err.Error())
		return
	}
	WriteRecoveryMarker(cur.Directory, done)
	p.ReplayGuestLang(ctx, cur.Directory)
}

// applyProbedWHPXCompat pre-applies `-machine kernel-irqchip=off` on Windows 11
// builds where WHvPartitionPropertyCodeNestedVirtualization is probed as
// unsupported (e.g. hr=0x80370302) and the active runtime lacks
// qemu-whpx-nested-virt-nonfatal.patch, avoiding a first-start crash and retry.
func (p *Prep) applyProbedWHPXCompat(ctx context.Context, name string, rep host.Report, cur *reims.VMDetail) {
	if strings.EqualFold(strings.TrimSpace(rep.OS), "linux") || rep.NeedsColdRebootWorkaround || !rep.WHPXCaps.KernelIrqchipAvailable || rep.WHPXCaps.NestedVirtProperty {
		return
	}
	if p.RuntimeHasPatch("nested-virt-nonfatal") || reims.HasKernelIrqchipArg(cur.ExtraArgs) {
		return
	}
	merged := reims.MergeKernelIrqchipOffArgs(cur.ExtraArgs)
	if err := p.setExtraArgs(ctx, name, merged); err != nil {
		return
	}
	cur.ExtraArgs = merged
	code := rep.WHPXCaps.NestedVirtProbeError
	if code == "" {
		code = "unsupported"
	}
	p.log(i18n.M(p.cfg.Locale, "vmstart.compat.nested_virt", i18n.Vars{"code": code}))
}

// RuntimeHasPatch reports whether the active runtime was built with a patch
// whose name contains substr (case-insensitive).
func (p *Prep) RuntimeHasPatch(substr string) bool {
	needle := strings.ToLower(substr)
	for _, patch := range p.Runtime.Manifest.Patches {
		if strings.Contains(strings.ToLower(patch.Name), needle) {
			return true
		}
	}
	return false
}

// ApplyGuestLang saves the VM's macOS prev-lang:kbd preference and, when the
// VM is stopped, writes it into the OpenCore image right away. A running VM
// gets it on its next start (ReplayGuestLang). An empty lang is a no-op.
func (p *Prep) ApplyGuestLang(ctx context.Context, vmDir, lang string, running bool) error {
	norm, err := opencore.NormalizeGuestLang(lang)
	if err != nil || norm == "" {
		return err
	}
	if err := opencore.WriteSavedGuestLang(vmDir, norm); err != nil {
		return err
	}
	if running {
		p.log(fmt.Sprintf("Scheduled macOS boot/recovery language (%s) for next start", norm))
		return nil
	}
	return p.patchGuestLang(ctx, vmDir, norm)
}

// ReplayGuestLang re-applies the saved language after anything that rebuilds
// the OpenCore image (update-opencore, a graphics switch, a clone) and before
// every start. Failures are logged, not returned: the VM still boots.
func (p *Prep) ReplayGuestLang(ctx context.Context, vmDir string) {
	saved := opencore.ReadSavedGuestLang(vmDir)
	if saved == "" {
		return
	}
	if err := p.patchGuestLang(ctx, vmDir, saved); err != nil {
		p.log(fmt.Sprintf("Warning: could not apply macOS language (%s) to OpenCore: %v", saved, err))
	}
}

func (p *Prep) patchGuestLang(ctx context.Context, vmDir, lang string) error {
	ocPath := opencore.ResolveOpenCorePath(vmDir)
	if ocPath == "" {
		return nil
	}
	changed, err := opencore.PatchImagePrevLang(ctx, ocPath, lang, p.Runtime.QemuImgPath(), p.Client.Env)
	if err != nil {
		return err
	}
	if changed {
		p.log(fmt.Sprintf("Applied macOS boot/recovery language (%s) to OpenCore NVRAM", lang))
	}
	return nil
}

// PinQEMU sets a running VM's QEMU process affinity per host.SelectSafeAffinity
// and returns the line to log about it.
func PinQEMU(loc i18n.Locale, rep host.Report, pid, vcpus int) string {
	plan := host.SelectSafeAffinity(rep, vcpus)
	if plan.Mode == "all" {
		return i18n.M(loc, "vmstart.pin.skipped", i18n.Vars{"vcpus": vcpus, "pthreads": plan.PThreads})
	}
	err := host.PinProcessToPCores(uint32(pid), plan.Mask)
	if plan.Mode == "non_lpe" {
		if err != nil {
			return fmt.Sprintf("[CPU] Warning: P+E core pinning failed for PID %d: %v", pid, err)
		}
		return i18n.M(loc, "vmstart.pin.non_lpe", i18n.Vars{
			"vcpus":    vcpus,
			"pthreads": plan.PThreads,
			"pid":      pid,
			"cores":    plan.CoreCount,
			"threads":  plan.ThreadCount,
			"mask":     plan.MaskHex,
			"lpe":      rep.LPECoreCount,
		})
	}
	if err != nil {
		return fmt.Sprintf("[CPU] Warning: P-core pinning failed for PID %d: %v", pid, err)
	}
	return i18n.M(loc, "vmstart.pin.pcores", i18n.Vars{
		"pid":      pid,
		"cores":    plan.CoreCount,
		"threads":  plan.ThreadCount,
		"mask":     plan.MaskHex,
		"excluded": rep.ECoreCount + rep.LPECoreCount,
	})
}

const recoveryMarkerFile = ".lemon-unr-recovery-picker"

// ReadRecoveryMarker returns the VM's pending recovery boot-picker state:
// "want" (enable on next start), "on" (enabled), "restore" (disable on next
// start) or "" (none).
func ReadRecoveryMarker(vmDir string) string {
	if vmDir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(vmDir, recoveryMarkerFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// IsRecoveryMarkerActive reports whether vmDir is currently in or scheduled to
// enter recovery mode ("on" or "want"), excluding "restore" (exiting recovery).
func IsRecoveryMarkerActive(vmDir string) bool {
	m := ReadRecoveryMarker(vmDir)
	return m == "on" || m == "want"
}

// WriteRecoveryMarker records state; "" removes the marker.
func WriteRecoveryMarker(vmDir, state string) {
	if vmDir == "" {
		return
	}
	p := filepath.Join(vmDir, recoveryMarkerFile)
	if state == "" {
		_ = os.Remove(p)
		return
	}
	_ = os.WriteFile(p, []byte(state), 0o644)
}

// LineWriter turns command output into one log call per non-empty line.
type LineWriter func(string)

func (w LineWriter) Write(b []byte) (int, error) {
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			w(line)
		}
	}
	return len(b), nil
}
