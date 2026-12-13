package vmstart

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
)

func TestReadAndSaveVMDisplay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, vmDisplayConfigFile)
	if got := ReadVMDisplay(dir); got != (VMDisplayConfig{}) {
		t.Fatalf("new VM config = %+v", got)
	}
	if err := os.WriteFile(path, []byte(`{"target_display":"  AuTo  "}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadVMDisplay(dir).TargetDisplay; got != "" {
		t.Fatalf("read auto = %q", got)
	}
	for _, input := range []string{"", " Auto ", " PRIMARY "} {
		cfg, err := SaveVMDisplay(dir, VMDisplayConfig{TargetDisplay: " DISPLAY2 "})
		if err != nil || cfg.TargetDisplay != "DISPLAY2" || ReadVMDisplay(dir) != cfg {
			t.Fatalf("save config = %+v, %v", cfg, err)
		}
		cfg, err = SaveVMDisplay(dir, VMDisplayConfig{TargetDisplay: input})
		if err != nil || cfg.TargetDisplay != "" || ReadVMDisplay(dir) != cfg {
			t.Fatalf("clear with %q = %+v, %v", input, cfg, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected removed config, stat error = %v", err)
		}
	}
}

func TestSaveVMDisplayReplacesConfig(t *testing.T) {
	dir := t.TempDir()
	first := VMDisplayConfig{TargetDisplay: "DISPLAY2"}
	second := VMDisplayConfig{TargetDisplay: "DISPLAY3"}
	if _, err := SaveVMDisplay(dir, first); err != nil {
		t.Fatal(err)
	}
	oldLink := filepath.Join(dir, "original.json")
	if err := os.Link(filepath.Join(dir, vmDisplayConfigFile), oldLink); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveVMDisplay(dir, second); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(oldLink); err != nil || !strings.Contains(string(data), first.TargetDisplay) {
		t.Fatalf("replacing config changed the original file: %s, %v", data, err)
	}
	if got := ReadVMDisplay(dir); got != second {
		t.Fatalf("replacement = %+v, want %+v", got, second)
	}
	if files, err := filepath.Glob(filepath.Join(dir, vmDisplayConfigFile+".*")); err != nil || len(files) != 0 {
		t.Fatalf("temporary files = %v, %v", files, err)
	}
}

func TestSaveVMAutoResolution(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, vmDisplayConfigFile)
	if cfg, err := SaveVMAutoResolution(dir, true); err != nil || !cfg.AutoResolution || ReadVMDisplay(dir) != cfg {
		t.Fatalf("enable with default target = %+v, %v", cfg, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveVMAutoResolution(dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sidecar with both defaults should be removed: %v", err)
	}
	if _, err := SaveVMDisplay(dir, VMDisplayConfig{TargetDisplay: "DISPLAY2"}); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		want := VMDisplayConfig{TargetDisplay: "DISPLAY2", AutoResolution: enabled}
		if got, err := SaveVMAutoResolution(dir, enabled); err != nil || got != want || ReadVMDisplay(dir) != want {
			t.Fatalf("save auto %t = %+v, %v, want %+v", enabled, got, err, want)
		}
	}
}

func TestResolveAutoResolution(t *testing.T) {
	dir := t.TempDir()
	displays := []host.DisplayInfo{
		{Name: "DISPLAY1", Primary: true, Width: 3840, Height: 2160, ScalePct: 150},
		{Name: "DISPLAY2", Width: 3200, Height: 2000, ScalePct: 200},
	}
	if res, hidpi, enabled := ResolveAutoResolution(dir, displays, false, true); res != "" || hidpi || enabled {
		t.Fatalf("disabled = %q, %t, %t", res, hidpi, enabled)
	}
	if _, err := SaveVMDisplay(dir, VMDisplayConfig{TargetDisplay: "display2", AutoResolution: true}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		displays []host.DisplayInfo
		res      string
		hidpi    bool
	}{
		{displays, "2880x1800", true},
		{displays[:1], "3200x1800", true},
		{nil, "1920x1080", false},
	} {
		if res, hidpi, enabled := ResolveAutoResolution(dir, tc.displays, false, true); res != tc.res || hidpi != tc.hidpi || !enabled {
			t.Errorf("auto = %q, %t, %t, want %q, %t, true", res, hidpi, enabled, tc.res, tc.hidpi)
		}
	}
}

func TestResolveAutoResolutionWithDirectScreenOverride(t *testing.T) {
	displays := []host.DisplayInfo{
		{Name: "lower", Top: 1},
		{Name: "primary", Primary: true, Width: 3840, Height: 2160, ScalePct: 150},
		{Name: "right", Top: -1},
		{Name: "secondary", Top: -1, Left: -1, Width: 3200, Height: 2000, ScalePct: 200},
		{Name: "tied", Top: -1, Left: -1},
	}
	dir := t.TempDir()
	if _, err := SaveVMDisplay(dir, VMDisplayConfig{TargetDisplay: "secondary", AutoResolution: true}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		screens, resolution string
		fixed               bool
	}{
		{"1", "3200x2000", false},
		{"0", "5120x2880", true},
		{" +1 , 0 ", "3200x2000", false},
		{"1,9", "3200x2000", false},
		{"1,bad", "5120x2880", true},
		{"1,-1", "5120x2880", true},
		{"1,", "5120x2880", true},
		{"9,1", "5120x2880", true},
		{"", "5120x2880", true},
	} {
		t.Run(tc.screens, func(t *testing.T) {
			targetDisplays := DirectStartDisplays(displays, tc.screens)
			res, _, enabled := ResolveAutoResolution(dir, targetDisplays, true, true)
			if fixed := UsesFixedGuestMode(dir, targetDisplays, true, res); !enabled || res != tc.resolution || fixed != tc.fixed {
				t.Fatalf("resolution = %q, enabled = %t, fixed = %t, want %q, true, %t", res, enabled, fixed, tc.resolution, tc.fixed)
			}
		})
	}
}

func TestResolveTargetDisplay(t *testing.T) {
	displays := []host.DisplayInfo{{Name: "DISPLAY2"}, {Name: "DISPLAY1", Primary: true}}
	for _, tc := range []struct {
		input, want string
		fallback    bool
	}{
		{"", "DISPLAY1", false},
		{" primary ", "DISPLAY1", false},
		{"display2", "DISPLAY2", false},
		{"disconnected", "DISPLAY1", true},
	} {
		target, fallback := ResolveTargetDisplay(VMDisplayConfig{TargetDisplay: tc.input}, displays)
		if target == nil || target.Name != tc.want || fallback != tc.fallback {
			t.Errorf("ResolveTargetDisplay(%q) = %+v, %t", tc.input, target, fallback)
		}
	}
	if target, fallback := ResolveTargetDisplay(VMDisplayConfig{TargetDisplay: "disconnected"}, nil); target != nil || !fallback {
		t.Fatalf("no monitors = %+v, %t", target, fallback)
	}
}

func TestPrepareColdStartDisplayHonorsVMExtraEnvScreens(t *testing.T) {
	dir := t.TempDir()
	if _, err := SaveVMDisplay(dir, VMDisplayConfig{TargetDisplay: "secondary", AutoResolution: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vm.toml"), []byte("[display]\nresolution = '3200x2000'\n[extra_env]\nREIMS_VGPU_WINDOW_SCREENS = '1'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REIMS_VGPU_WINDOW_SCREENS", "0")
	displays := []host.DisplayInfo{
		{Name: "primary", Primary: true, Width: 3840, Height: 2160, ScalePct: 150},
		{Name: "secondary", Top: -1, Left: -1, Width: 3200, Height: 2000, ScalePct: 200},
	}
	cur := reims.VMDetail{
		Name:       "mac",
		State:      "stopped",
		Directory:  dir,
		Graphics:   "reims-vgpu",
		Borderless: true,
		Resolution: "3200x2000",
	}
	c := &reims.Client{DisplayFixedMode: true}
	if _, err := PrepareColdStartDisplay(WithPrimaryDisplayOnly(context.Background()), c, &cur, displays, nil); err != nil {
		t.Fatalf("PrepareColdStartDisplay: %v", err)
	}
	if cur.Resolution != "3200x2000" {
		t.Fatalf("resolution = %q, want 3200x2000", cur.Resolution)
	}
	if slices.Contains(c.Env, "REIMS_VGPU_WINDOW_FIXED_MODE=1") {
		t.Fatalf("native 1:1 display mode should not force REIMS_VGPU_WINDOW_FIXED_MODE=1: %v", c.Env)
	}
}

func TestApplyVMOptionsRollsBackSidecarOnSetFailure(t *testing.T) {
	dir := t.TempDir()
	enable := true
	cur := reims.VMDetail{
		Name:       "mac",
		State:      "stopped",
		Directory:  dir,
		Graphics:   "reims-vgpu",
		Resolution: "1920x1080",
	}
	c := &reims.Client{Binary: filepath.Join(dir, "missing-reims-ctl"), DisplayFixedMode: true}
	displays := func() []host.DisplayInfo {
		return []host.DisplayInfo{{Name: "DISPLAY1", Primary: true, Width: 3840, Height: 2160, ScalePct: 150}}
	}
	_, err := ApplyVMOptions(context.Background(), c, cur, reims.SetOpts{
		Name:           "mac",
		AutoResolution: &enable,
	}, nil, nil, displays, nil)
	if err == nil {
		t.Fatal("expected error from missing reims-ctl binary")
	}
	if got := ReadVMDisplay(dir); got.AutoResolution {
		t.Fatalf("auto resolution sidecar was not rolled back after c.Set failure: %+v", got)
	}
}
