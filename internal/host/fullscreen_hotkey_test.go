package host

import (
	"runtime"
	"testing"
)

func TestParseFullscreenHotkey(t *testing.T) {
	for _, tc := range []struct {
		raw, canonical string
		want           FullscreenHotkey
	}{
		{"", DefaultFullscreenHotkey, FullscreenHotkey{Ctrl: true, Shift: true, VK: 'F', Key: "F"}},
		{" \t ", DefaultFullscreenHotkey, FullscreenHotkey{Ctrl: true, Shift: true, VK: 'F', Key: "F"}},
		{" meta + return + option + SHIFT + control ", "Ctrl+Shift+Alt+Win+Enter", FullscreenHotkey{Ctrl: true, Shift: true, Alt: true, Win: true, VK: 0x0D, Key: "Enter"}},
		{"super+esc", "Win+Escape", FullscreenHotkey{Win: true, VK: 0x1B, Key: "Escape"}},
		{"Ctrl+0", "Ctrl+0", FullscreenHotkey{Ctrl: true, VK: '0', Key: "0"}},
		{"f1", "F1", FullscreenHotkey{VK: 0x70, Key: "F1"}},
		{"f9", "F9", FullscreenHotkey{VK: 0x78, Key: "F9"}},
		{"F10", "F10", FullscreenHotkey{VK: 0x79, Key: "F10"}},
		{"F12", "F12", FullscreenHotkey{VK: 0x7B, Key: "F12"}},
		{"alt+pagedown", "Alt+PageDown", FullscreenHotkey{Alt: true, VK: 0x22, Key: "PageDown"}},
		{"shift+space", "Shift+Space", FullscreenHotkey{Shift: true, VK: 0x20, Key: "Space"}},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			got, canonical, err := ParseFullscreenHotkey(tc.raw)
			if err != nil {
				t.Fatalf("ParseFullscreenHotkey(%q) error = %v", tc.raw, err)
			}
			if got != tc.want || canonical != tc.canonical {
				t.Fatalf("ParseFullscreenHotkey(%q) = (%+v, %q), want (%+v, %q)", tc.raw, got, canonical, tc.want, tc.canonical)
			}
		})
	}
	for _, invalid := range []string{
		"Ctrl", "Ctrl+Shift", "Ctrl+Ctrl+F", "Ctrl+F+G", "F", "Enter", "F13", "Ctrl+;",
		"Ctrl+Alt+Delete", "Alt+F4", "Alt+Tab", "Win+L",
	} {
		t.Run("invalid/"+invalid, func(t *testing.T) {
			if _, _, err := ParseFullscreenHotkey(invalid); err == nil {
				t.Fatalf("ParseFullscreenHotkey(%q) succeeded, want error", invalid)
			}
		})
	}
}

func TestFullscreenHotkeyMatcher(t *testing.T) {
	hk, _, err := ParseFullscreenHotkey("Ctrl+Shift+F")
	if err != nil {
		t.Fatal(err)
	}
	m := FullscreenHotkeyMatcher{Hotkey: hk}
	matchMods := FullscreenHotkeyMods{Ctrl: true, Shift: true}
	if consume, trigger := m.Handle('F', true, false, matchMods); consume || trigger {
		t.Fatalf("non-VM focus = (%t, %t)", consume, trigger)
	}
	if consume, trigger := m.Handle('F', false, false, matchMods); consume || trigger {
		t.Fatalf("non-VM release = (%t, %t)", consume, trigger)
	}
	if consume, trigger := m.Handle('F', true, true, FullscreenHotkeyMods{Ctrl: true}); consume || trigger {
		t.Fatalf("wrong modifiers = (%t, %t)", consume, trigger)
	}
	if consume, trigger := m.Handle('F', false, true, FullscreenHotkeyMods{Ctrl: true}); consume || trigger {
		t.Fatalf("wrong modifiers release = (%t, %t)", consume, trigger)
	}
	if consume, trigger := m.Handle('F', true, true, matchMods); !consume || !trigger {
		t.Fatalf("matching chord = (%t, %t), want (true, true)", consume, trigger)
	}
	// Auto-repeat while held must be swallowed without re-triggering.
	if consume, trigger := m.Handle('F', true, true, matchMods); !consume || trigger {
		t.Fatalf("repeat = (%t, %t), want (true, false)", consume, trigger)
	}
	if consume, trigger := m.Handle('F', false, true, matchMods); !consume || trigger {
		t.Fatalf("matching release = (%t, %t), want (true, false)", consume, trigger)
	}
	// Clean next press triggers again.
	if consume, trigger := m.Handle('F', true, true, matchMods); !consume || !trigger {
		t.Fatalf("second chord = (%t, %t), want (true, true)", consume, trigger)
	}
}

func TestFullscreenHotkeyServiceLifecycle(t *testing.T) {
	var svc FullscreenHotkeyService
	t.Cleanup(svc.Close)
	hk, _, _ := ParseFullscreenHotkey("F8")
	target := IMETarget{VMName: "mac", PID: 99999}
	svc.Sync(false, hk, []IMETarget{target}, func(IMETarget, uintptr) {})
	if svc.HookActive() {
		t.Fatal("hook active while disabled")
	}
	svc.Sync(true, hk, []IMETarget{target}, func(IMETarget, uintptr) {})
	if svc.HookActive() != (runtime.GOOS == "windows") {
		t.Fatalf("HookActive() = %t, want %t", svc.HookActive(), runtime.GOOS == "windows")
	}
	svc.Sync(true, hk, nil, func(IMETarget, uintptr) {})
	if svc.HookActive() {
		t.Fatal("hook active with no targets")
	}
}
