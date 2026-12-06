package vmstart

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/opencore"
)

const vmDisplayConfigFile = ".lemon-unr-display.json"

type VMDisplayConfig struct {
	TargetDisplay  string `json:"target_display,omitempty"`
	AutoResolution bool   `json:"auto_resolution,omitempty"`
}

type primaryDisplayOnlyKey struct{}

func WithPrimaryDisplayOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, primaryDisplayOnlyKey{}, true)
}

func PrimaryDisplayOnly(ctx context.Context) bool {
	only, _ := ctx.Value(primaryDisplayOnlyKey{}).(bool)
	return only
}

func SupportsAutoResolution(graphics string) bool {
	return !strings.EqualFold(strings.TrimSpace(graphics), "vmware-svga")
}

func NormalizeTargetDisplay(raw string) string {
	target := strings.TrimSpace(raw)
	if strings.EqualFold(target, "auto") || strings.EqualFold(target, "primary") {
		return ""
	}
	return target
}

func ReadVMDisplay(vmDir string) VMDisplayConfig {
	if strings.TrimSpace(vmDir) == "" {
		return VMDisplayConfig{}
	}
	data, err := os.ReadFile(filepath.Join(vmDir, vmDisplayConfigFile))
	var cfg VMDisplayConfig
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		return VMDisplayConfig{}
	}
	cfg.TargetDisplay = NormalizeTargetDisplay(cfg.TargetDisplay)
	return cfg
}

func SaveVMDisplay(vmDir string, cfg VMDisplayConfig) (VMDisplayConfig, error) {
	if strings.TrimSpace(vmDir) == "" {
		return VMDisplayConfig{}, errors.New("VM directory is empty")
	}
	cfg.TargetDisplay = NormalizeTargetDisplay(cfg.TargetDisplay)
	dst := filepath.Join(vmDir, vmDisplayConfigFile)
	if cfg.TargetDisplay == "" && !cfg.AutoResolution {
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return VMDisplayConfig{}, err
		}
		return cfg, nil
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return VMDisplayConfig{}, err
	}
	tmp, err := os.CreateTemp(vmDir, vmDisplayConfigFile+".*")
	if err != nil {
		return VMDisplayConfig{}, err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return VMDisplayConfig{}, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return VMDisplayConfig{}, err
	}
	return cfg, nil
}

func SaveVMAutoResolution(vmDir string, enabled bool) (VMDisplayConfig, error) {
	cfg := ReadVMDisplay(vmDir)
	cfg.AutoResolution = enabled
	return SaveVMDisplay(vmDir, cfg)
}

func ResolveAutoResolution(vmDir string, displays []host.DisplayInfo, borderless, fixedModeSupported bool) (resolution string, hidpi, enabled bool) {
	cfg := ReadVMDisplay(vmDir)
	if !cfg.AutoResolution {
		return "", false, false
	}
	target, _ := ResolveTargetDisplay(cfg, displays)
	resolution, hidpi = host.RecommendAutoResolution(target, borderless, fixedModeSupported)
	return resolution, hidpi, true
}

func ResolveTargetDisplay(cfg VMDisplayConfig, displays []host.DisplayInfo) (target *host.DisplayInfo, fallback bool) {
	if display, ok := host.FindDisplayByName(displays, NormalizeTargetDisplay(cfg.TargetDisplay)); ok {
		return display, false
	}
	return host.PrimaryDisplayOf(displays), true
}

func DirectStartDisplays(displays []host.DisplayInfo, screens string) []host.DisplayInfo {
	if target := directStartTargetDisplay(displays, screens); target != nil {
		return []host.DisplayInfo{*target}
	}
	return nil
}

func directStartTargetDisplay(displays []host.DisplayInfo, screens string) *host.DisplayInfo {
	var first uint64
	for i, entry := range strings.Split(screens, ",") {
		index, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(entry), "+"), 10, strconv.IntSize)
		if err != nil {
			return host.PrimaryDisplayOf(displays)
		}
		if i == 0 {
			first = index
		}
	}
	if first < uint64(len(displays)) {
		ordered := slices.Clone(displays)
		slices.SortStableFunc(ordered, func(a, b host.DisplayInfo) int {
			if a.Primary != b.Primary {
				if a.Primary {
					return -1
				}
				return 1
			}
			return cmp.Or(cmp.Compare(a.Top, b.Top), cmp.Compare(a.Left, b.Left))
		})
		return &ordered[first]
	}
	return host.PrimaryDisplayOf(displays)
}

// UsesFixedGuestMode keeps start and resume on the same display geometry.
func UsesFixedGuestMode(vmDir string, displays []host.DisplayInfo, borderless bool, resolution string) bool {
	target, _ := ResolveTargetDisplay(ReadVMDisplay(vmDir), displays)
	return host.ShouldUseFixedGuestMode(borderless, resolution, target)
}

func ConfiguredResolution(cur reims.VMDetail) string {
	if raw, ok := reims.ReadConfiguredResolution(cur.Directory); ok {
		return raw
	}
	return cur.Resolution
}

func NeedsAutoResolutionSync(cur reims.VMDetail, configured, resolution string) bool {
	return !SupportsAutoResolution(cur.Graphics) || !strings.EqualFold(strings.TrimSpace(configured), resolution)
}

func AutoResolutionAfterSet(cur reims.VMDetail, opts reims.SetOpts) bool {
	if !SupportsAutoResolution(cmp.Or(opts.Graphics, cur.Graphics)) {
		return false
	}
	if opts.AutoResolution != nil {
		return *opts.AutoResolution
	}
	return cur.AutoResolution && SupportsAutoResolution(cur.Graphics) && strings.TrimSpace(opts.Resolution) == ""
}

// PrepareColdStartDisplay applies the monitor's recommendation before deciding
// whether the guest needs a fixed display mode.
func PrepareColdStartDisplay(ctx context.Context, c *reims.Client, cur *reims.VMDetail, displays []host.DisplayInfo, log io.Writer) error {
	if PrimaryDisplayOnly(ctx) {
		const key = "REIMS_VGPU_WINDOW_SCREENS"
		screens, found := reims.ReadConfiguredEnv(cur.Directory, key)
		if !found {
			screens = os.Getenv(key)
		}
		displays = DirectStartDisplays(displays, screens)
	}
	if cur.State == "stopped" && SupportsAutoResolution(cur.Graphics) {
		resolution, _, enabled := ResolveAutoResolution(cur.Directory, displays, cur.Borderless, c.DisplayFixedMode)
		if enabled && resolution != "" {
			if NeedsAutoResolutionSync(*cur, ConfiguredResolution(*cur), resolution) {
				if err := c.Set(ctx, reims.SetOpts{Name: cur.Name, Resolution: resolution}, log, log); err != nil {
					return fmt.Errorf("apply automatic display resolution: %w", err)
				}
				if log != nil {
					_, _ = fmt.Fprintf(log, "Auto-adjusted display resolution to %s.\n", resolution)
				}
			}
			cur.Resolution = resolution
		}
	}
	if c.DisplayFixedMode && UsesFixedGuestMode(cur.Directory, displays, cur.Borderless, cur.Resolution) {
		c.Env = append(c.Env, "REIMS_VGPU_WINDOW_FIXED_MODE=1")
	}
	return nil
}

type SettingsState struct {
	CPUs, Displays, SSHPort                                                    int
	Memory, Resolution, GPU, DiskController, DiskCache, AudioBackend, GuestLang string
	AutoResolution, Borderless, NestedVirt, Audio, Network                     bool
}

type SettingsOutcome struct {
	Valid, Running bool
	Before, After  SettingsState
}

// ApplyVMOptions saves a settings batch while the caller holds the VM operation lock.
func ApplyVMOptions(
	ctx context.Context,
	c *reims.Client,
	cur reims.VMDetail,
	opts reims.SetOpts,
	stdout, stderr io.Writer,
	connectedDisplays func() []host.DisplayInfo,
	applyGuestLang func(reims.VMDetail) error,
) (outcome SettingsOutcome, err error) {
	if connectedDisplays == nil {
		connectedDisplays = host.ConnectedDisplays
	}
	live := cur.State == "running" || cur.State == "paused"
	prevDisplay := ReadVMDisplay(cur.Directory)
	cur.AutoResolution = prevDisplay.AutoResolution
	nextDisplay := prevDisplay
	nextDisplay.AutoResolution = AutoResolutionAfterSet(cur, opts)
	cur.Resolution = ConfiguredResolution(cur)
	syncAutoResolution := nextDisplay.AutoResolution && opts.AutoResolution != nil
	if syncAutoResolution {
		opts.Resolution = ""
		if !live {
			borderless := cur.Borderless
			if opts.Borderless != nil {
				borderless = *opts.Borderless
			}
			target, _ := ResolveTargetDisplay(prevDisplay, connectedDisplays())
			resolution, _ := host.RecommendAutoResolution(target, borderless, c.DisplayFixedMode)
			if NeedsAutoResolutionSync(cur, cur.Resolution, resolution) {
				opts.Resolution = resolution
			}
		}
	}
	if strings.TrimSpace(opts.GuestLang) != "" {
		cur.GuestLang = opencore.ReadSavedGuestLang(cur.Directory)
		if cur.GuestLang == "" {
			if path := opencore.ResolveOpenCorePath(cur.Directory); path != "" {
				cur.GuestLang, _ = opencore.ReadImagePrevLang(path)
			}
		}
	}
	ctlCommitted := false
	if nextDisplay != prevDisplay {
		if _, err = SaveVMDisplay(cur.Directory, nextDisplay); err != nil {
			return SettingsOutcome{}, err
		}
		defer func() {
			if err != nil && !ctlCommitted {
				if _, rollbackErr := SaveVMDisplay(cur.Directory, prevDisplay); rollbackErr != nil {
					err = errors.Join(err, rollbackErr)
				}
			}
		}()
	}
	if opts.NestedVirt != nil {
		prevNestedVirt, readErr := ReadVMNestedVirt(cur.Directory)
		if readErr != nil {
			return SettingsOutcome{}, readErr
		}
		cur.NestedVirt = prevNestedVirt.Enabled
		if err = SaveVMNestedVirt(cur.Directory, VMNestedVirtConfig{Enabled: *opts.NestedVirt}); err != nil {
			return SettingsOutcome{}, err
		}
		defer func() {
			if err != nil && !ctlCommitted {
				if rollbackErr := SaveVMNestedVirt(cur.Directory, prevNestedVirt); rollbackErr != nil {
					err = errors.Join(err, rollbackErr)
				}
			}
		}()
	}
	guestLangAfterSet := !live && opts.Graphics != "" && opts.Graphics != cur.Graphics
	if !guestLangAfterSet && applyGuestLang != nil {
		if err = applyGuestLang(cur); err != nil {
			return SettingsOutcome{}, err
		}
	}
	if reims.HasCtlSetChanges(opts) {
		if err = c.Set(ctx, opts, stdout, stderr); err != nil {
			return SettingsOutcome{}, err
		}
		ctlCommitted = true
	}
	if guestLangAfterSet && applyGuestLang != nil {
		if err = applyGuestLang(cur); err != nil {
			return buildSettingsOutcome(cur, opts, nextDisplay.AutoResolution, live), err
		}
	}
	return buildSettingsOutcome(cur, opts, nextDisplay.AutoResolution, live), nil
}

func buildSettingsOutcome(cur reims.VMDetail, applied reims.SetOpts, autoResolution, live bool) SettingsOutcome {
	before := SettingsState{
		CPUs:           cur.CPUs,
		Displays:       cur.Displays,
		SSHPort:        cur.SSHPort,
		Memory:         cur.Memory,
		Resolution:     cur.Resolution,
		GPU:            cur.GPU,
		DiskController: cur.DiskController,
		DiskCache:      cmp.Or(cur.DiskCache, "default"),
		AudioBackend:   cmp.Or(cur.AudioBackend, "auto"),
		GuestLang:      cmp.Or(cur.GuestLang, "en-US:0"),
		AutoResolution: SupportsAutoResolution(cur.Graphics) && cur.AutoResolution,
		Borderless:     cur.Borderless,
		NestedVirt:     cur.NestedVirt,
		Audio:          cur.Audio,
		Network:        cur.Network,
	}
	after := before
	after.AutoResolution = autoResolution
	after.Memory = cmp.Or(applied.Memory, before.Memory)
	after.GPU = cmp.Or(applied.GPU, before.GPU)
	if dc := strings.ToLower(strings.TrimSpace(applied.DiskController)); dc != "" {
		after.DiskController = dc
	}
	if dcache := strings.ToLower(strings.TrimSpace(applied.DiskCache)); dcache != "" {
		after.DiskCache = dcache
	}
	after.AudioBackend = cmp.Or(applied.AudioBackend, before.AudioBackend)
	if applied.Resolution != "" {
		after.Resolution = applied.Resolution
		if raw, found := reims.ReadConfiguredResolution(cur.Directory); found {
			after.Resolution = raw
		}
	}
	if applied.CPUs > 0 {
		after.CPUs = applied.CPUs
	}
	if applied.Displays > 0 {
		after.Displays = applied.Displays
	}
	if applied.Borderless != nil {
		after.Borderless = *applied.Borderless
	}
	if applied.NestedVirt != nil {
		after.NestedVirt = *applied.NestedVirt
	}
	if applied.Audio != nil {
		after.Audio = *applied.Audio
	}
	if applied.Network != nil {
		after.Network = *applied.Network
	}
	if applied.SSHPort != nil {
		after.SSHPort = *applied.SSHPort
	}
	if strings.TrimSpace(applied.GuestLang) != "" {
		after.GuestLang = cmp.Or(opencore.ReadSavedGuestLang(cur.Directory), before.GuestLang)
	}
	return SettingsOutcome{Valid: true, Running: live, Before: before, After: after}
}
