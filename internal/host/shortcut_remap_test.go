package host

import (
	"testing"
)

func TestCompileAndMatchShortcutMatcher(t *testing.T) {
	m := CompileShortcutMatcher([]ShortcutRule{
		{ID: "copy", WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
		{ID: "sigint", WinMods: []string{"ctrl", "shift"}, WinKey: "c", MacMods: []string{"ctrl"}, MacKey: "c"},
		{ID: "shot", WinMods: nil, WinKey: "printscreen", MacMods: []string{"shift", "cmd"}, MacKey: "4"},
		{ID: "delword", WinMods: []string{"ctrl"}, WinKey: "backspace", MacMods: []string{"opt"}, MacKey: "backspace"},
		{ID: "numenter", WinMods: []string{"ctrl"}, WinKey: "kp_enter", MacMods: []string{"cmd"}, MacKey: "kp_enter"},
	})

	if m.Len() != 5 {
		t.Fatalf("Len() = %d, want 5", m.Len())
	}

	// Exact Ctrl+C -> Cmd+C (not repeatable).
	r, ok := m.Match(ShortcutModCtrl, 0x43, false)
	if !ok || r.ID != "copy" || r.TargetQKey != "c" || len(r.TargetQMods) != 1 || r.TargetQMods[0] != "meta_l" || r.Repeatable {
		t.Fatalf("Ctrl+C match = (%+v, %v)", r, ok)
	}

	// Exact Ctrl+Shift+C -> Control+C (must not collide with Ctrl+C).
	r, ok = m.Match(ShortcutModCtrl|ShortcutModShift, 0x43, false)
	if !ok || r.ID != "sigint" || len(r.TargetQMods) != 1 || r.TargetQMods[0] != "ctrl" {
		t.Fatalf("Ctrl+Shift+C match = (%+v, %v)", r, ok)
	}

	// Ctrl+Alt+C should NOT match Ctrl+C.
	if _, ok := m.Match(ShortcutModCtrl|ShortcutModAlt, 0x43, false); ok {
		t.Fatalf("Ctrl+Alt+C unexpectedly matched")
	}

	// Standalone PrintScreen -> Shift+Cmd+4.
	r, ok = m.Match(0, 0x2C, false)
	if !ok || r.ID != "shot" || r.TargetQKey != "4" || len(r.TargetQMods) != 2 || r.TargetQMods[0] != "shift" || r.TargetQMods[1] != "meta_l" {
		t.Fatalf("PrintScreen match = (%+v, %v)", r, ok)
	}

	// Repeatable navigation/editing key: Ctrl+Backspace -> Option+Backspace.
	r, ok = m.Match(ShortcutModCtrl, 0x08, false)
	if !ok || r.ID != "delword" || !r.Repeatable || r.TargetQMods[0] != "alt" {
		t.Fatalf("Ctrl+Backspace match = (%+v, %v)", r, ok)
	}

	// Extended Numpad Enter distinguishes from regular Enter.
	if _, ok := m.Match(ShortcutModCtrl, 0x0D, false); ok {
		t.Fatalf("regular Ctrl+Enter should not match kp_enter rule")
	}
	r, ok = m.Match(ShortcutModCtrl, 0x0D, true)
	if !ok || r.ID != "numenter" || r.TargetQKey != "kp_enter" {
		t.Fatalf("Ctrl+NumpadEnter match = (%+v, %v)", r, ok)
	}
}

func TestShortcutBridgeOnDemandLifecycle(t *testing.T) {
	b := NewShortcutBridge(nil)
	defer b.Close()

	if b.IsHookInstalled() {
		t.Fatalf("hook should not be installed initially")
	}

	// Enabled with rules, but no running VMs -> still no hook.
	b.Configure(true, []ShortcutRule{
		{ID: "copy", WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
	})
	if b.IsHookInstalled() {
		t.Fatalf("hook should not be installed without running VMs")
	}

	// Add running VM -> hook installs.
	b.SetTargets([]IMETarget{{VMName: "mac", VMDir: "/tmp/mac", PID: 4242}})
	if !b.IsHookInstalled() {
		t.Fatalf("hook should be installed when enabled + rules + running VM")
	}

	// Disable -> hook uninstalls cleanly.
	b.Configure(false, []ShortcutRule{
		{ID: "copy", WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
	})
	if b.IsHookInstalled() {
		t.Fatalf("hook should uninstall when disabled")
	}

	// Re-enable then remove running VMs -> hook uninstalls cleanly.
	b.Configure(true, []ShortcutRule{
		{ID: "copy", WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
	})
	if !b.IsHookInstalled() {
		t.Fatalf("hook should reinstall when re-enabled")
	}
	b.SetTargets(nil)
	if b.IsHookInstalled() {
		t.Fatalf("hook should uninstall when no VMs are running")
	}
}
