package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lemon-casino/UNR/internal/driver/reims"
	"github.com/lemon-casino/UNR/internal/host"
	"github.com/lemon-casino/UNR/internal/vmstart"
)

func TestBuildVMDisplayStatus(t *testing.T) {
	displays := []host.DisplayInfo{
		{Name: `\\.\DISPLAY1`, Width: 1920, Height: 1080, ScalePct: 100, Primary: true},
		{Name: `\\.\DISPLAY2`, Width: 3840, Height: 2160, ScalePct: 150},
	}
	vm := reims.VMDetail{Name: "mac", State: "running"}

	st := buildVMDisplayStatus(vm, vmstart.VMDisplayConfig{TargetDisplay: `\\.\DISPLAY2`}, displays)
	if !st.Connected || st.FallbackToPrimary || st.EffectiveDisplay != `\\.\DISPLAY2` || !st.Running {
		t.Fatalf("connected status = %+v", st)
	}
	if !st.FullscreenHiDPI {
		t.Fatalf("expected 4K target display to report fullscreen HiDPI: %+v", st)
	}

	stFallback := buildVMDisplayStatus(vm, vmstart.VMDisplayConfig{TargetDisplay: `\\.\DISPLAY9`}, displays)
	if stFallback.Connected || !stFallback.FallbackToPrimary || stFallback.EffectiveDisplay != `\\.\DISPLAY1` {
		t.Fatalf("fallback status = %+v", stFallback)
	}
}

func TestPositionVMDisplayOnStartRetriesAndFallsBack(t *testing.T) {
	dir := t.TempDir()
	if _, err := vmstart.SaveVMDisplay(dir, vmstart.VMDisplayConfig{TargetDisplay: "DISPLAY2"}); err != nil {
		t.Fatal(err)
	}
	displays := []host.DisplayInfo{
		{Name: "DISPLAY1", Primary: true},
		{Name: "DISPLAY2"},
	}
	moves := 0
	a := &App{
		displayHost: vmDisplayHost{
			displays: func() []host.DisplayInfo { return displays },
			move: func(pid uint32, displayName string, borderless bool) (bool, error) {
				moves++
				if moves == 1 {
					return false, host.ErrDisplayWindowNotFound
				}
				return true, nil
			},
		},
	}
	vm := reims.VMDetail{Name: "mac", Directory: dir, Borderless: true}
	ticks := make(chan time.Time, 4)
	ticks <- time.Time{}
	ticks <- time.Time{}
	ticks <- time.Time{}
	probes := 0
	a.positionVMDisplayOnStart(context.Background(), vm, ticks, func(context.Context) (int, error) {
		probes++
		switch probes {
		case 1:
			return 0, nil
		case 2, 3:
			return 123, nil
		default:
			t.Fatal("continued probing after moving the window")
			return 0, nil
		}
	})
	if probes != 3 || moves != 2 || !strings.Contains(strings.Join(a.recentLogs, "\n"), "Moved VM window") {
		t.Fatalf("start: %d probes, %d moves, logs %v", probes, moves, a.recentLogs)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.positionVMDisplayOnStart(ctx, vm, ticks, func(context.Context) (int, error) {
		t.Fatal("probed after cancellation")
		return 0, nil
	})

	displays = displays[:1]
	ticks <- time.Time{}
	a.positionVMDisplayOnStart(context.Background(), vm, ticks, func(context.Context) (int, error) {
		return 123, nil
	})
	if moves != 3 || vmstart.ReadVMDisplay(vm.Directory).TargetDisplay != "DISPLAY2" {
		t.Fatalf("expected primary-display move with saved target retained, got %d moves", moves)
	}
	if logs := strings.Join(a.recentLogs, "\n"); !strings.Contains(logs, "Using the primary display") {
		t.Fatalf("fallback log missing: %s", logs)
	}
}

func TestSaveVMTargetDisplayPreservesAutoResolution(t *testing.T) {
	vm := reims.VMDetail{Name: "test-vm", Directory: t.TempDir(), State: "stopped"}
	displays := []host.DisplayInfo{{Name: "DISPLAY1", Primary: true}, {Name: "DISPLAY2"}}
	if _, err := vmstart.SaveVMAutoResolution(vm.Directory, true); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"DISPLAY2", ""} {
		if _, err := saveVMTargetDisplay(vm, target, displays); err != nil {
			t.Fatal(err)
		}
		if got := vmstart.ReadVMDisplay(vm.Directory); got != (vmstart.VMDisplayConfig{TargetDisplay: target, AutoResolution: true}) {
			t.Fatalf("selection %q saved %+v", target, got)
		}
	}
}

func TestMergePendingChangesCancelsRevertedFields(t *testing.T) {
	first := []PendingChange{
		{Field: "resolution", From: "2560x1440", To: "3200x1800"},
		{Field: "auto_resolution", From: "false", To: "true"},
		{Field: "cpus", From: "4", To: "8"},
	}
	second := []PendingChange{
		{Field: "resolution", From: "3200x1800", To: "2560X1440"},
		{Field: "auto_resolution", From: "true", To: "false"},
		{Field: "cpus", From: "8", To: "6"},
	}
	got := mergePendingChanges(first, second)
	if len(got) != 1 || got[0] != (PendingChange{Field: "cpus", From: "4", To: "6"}) {
		t.Fatalf("merged = %+v, want only cpus 4->6", got)
	}
}
