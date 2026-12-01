package app

import (
	"context"
	"testing"
	"time"

	"github.com/Nwflower/reims-go/internal/config"
	"github.com/Nwflower/reims-go/internal/host"
)

func TestAppShortcutRemapSetAndReset(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataRoot = dir
	a := &App{
		cfg:            cfg,
		shortcutBridge: host.NewShortcutBridge(nil),
	}
	defer a.shortcutBridge.Close()

	// Default is disabled with built-in presets.
	got := a.GetShortcutRemap()
	if got.Enabled || len(got.Bindings) < 20 {
		t.Fatalf("unexpected default shortcut config: enabled=%v len=%d", got.Enabled, len(got.Bindings))
	}

	// Enable with custom binding + running VM target -> hook installs.
	a.syncShortcutTargets([]host.IMETarget{{VMName: "mac", VMDir: dir, PID: 9876}})
	saved, err := a.SetShortcutRemap(config.ShortcutRemapConfig{
		Enabled: true,
		Bindings: []config.ShortcutBinding{
			{ID: "my-copy", Label: "Copy", Enabled: true, WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
		},
	})
	if err != nil {
		t.Fatalf("SetShortcutRemap: %v", err)
	}
	if !saved.Enabled || len(saved.Bindings) != 1 {
		t.Fatalf("saved = %+v", saved)
	}
	if !a.shortcutBridge.IsHookInstalled() {
		t.Fatalf("expected shortcut hook installed after enabling with active VM target")
	}

	// Reset restores built-in presets while preserving Enabled=true.
	reset, err := a.ResetShortcutRemap()
	if err != nil {
		t.Fatalf("ResetShortcutRemap: %v", err)
	}
	if !reset.Enabled || len(reset.Bindings) < 20 {
		t.Fatalf("reset = enabled:%v len:%d", reset.Enabled, len(reset.Bindings))
	}
}

func TestEnqueueShortcutTriggerFIFO(t *testing.T) {
	done := make(chan string, 4)
	shortcutQueues.mu.Lock()
	shortcutQueues.sendHookFor = func(_ context.Context, tr host.ShortcutTrigger) error {
		done <- tr.RuleID
		return nil
	}
	shortcutQueues.mu.Unlock()
	defer func() {
		releaseVMShortcuts("test-vm")
		shortcutQueues.mu.Lock()
		shortcutQueues.sendHookFor = nil
		shortcutQueues.mu.Unlock()
	}()

	a := &App{}
	target := host.IMETarget{VMName: "test-vm", VMDir: t.TempDir(), PID: 1234}
	a.enqueueShortcutTrigger(host.ShortcutTrigger{RuleID: "copy", Target: target, TargetQMods: []string{"meta_l"}, TargetQKey: "c"})
	a.enqueueShortcutTrigger(host.ShortcutTrigger{RuleID: "paste", Target: target, TargetQMods: []string{"meta_l"}, TargetQKey: "v"})

	var got []string
	for i := 0; i < 2; i++ {
		select {
		case id := <-done:
			got = append(got, id)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for trigger %d", i)
		}
	}
	if got[0] != "copy" || got[1] != "paste" {
		t.Fatalf("got order %v, want [copy paste]", got)
	}
}
