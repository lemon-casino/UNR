//go:build windows

package host

import (
	"slices"
	"testing"
)

func TestShortcutHookPromotesOnFocusAndRecapture(t *testing.T) {
	var h shortcutKeyboardHook
	if h.needsPromotion(0, "") {
		t.Fatal("promoted without a VM window")
	}
	if !h.needsPromotion(1, "mac") {
		t.Fatal("focusing a VM window did not promote the hook")
	}
	settled := 0
	for range shortcutHookSettleTicks * 2 {
		if h.needsPromotion(1, "mac") {
			settled++
		}
	}
	if settled != 1 {
		t.Fatalf("settled promotions = %d, want 1", settled)
	}
	if !h.needsPromotion(1, "mac (captured)") {
		t.Fatal("recapturing the keyboard did not promote the hook")
	}
	if h.needsPromotion(0, "") {
		t.Fatal("promoted after the VM window lost focus")
	}
	if !h.needsPromotion(1, "mac (captured)") {
		t.Fatal("refocusing the VM window did not promote the hook")
	}
}

func TestShortcutPhysicalModifiersSurviveSDLSwallowInVM(t *testing.T) {
	var mods shortcutPhysicalModifiers
	mods.handle(vkLControl, true, false)
	mods.handle(vkRMenu, true, false)
	// Injected modifier events must not overwrite tracked physical state.
	mods.handle(vkLControl, false, true)
	mods.reconcile(true)
	mask, release := mods.read(false)
	if mask != (ShortcutModCtrl | ShortcutModAlt) {
		t.Fatalf("mask while focused = %v, want Ctrl|Alt", mask)
	}
	if !slices.Equal(release, []string{"ctrl", "alt_r"}) {
		t.Fatalf("release = %v, want [ctrl alt_r]", release)
	}
	// Once unfocused, reconcile clears keys no longer physically held.
	mods.reconcile(false)
	mask, release = mods.read(false)
	if mask != 0 || len(release) != 0 {
		t.Fatalf("after unfocus reconcile: mask=%v release=%v, want empty", mask, release)
	}
}

func TestShortcutHookResetClearsModifiersAndSuppressedKeys(t *testing.T) {
	b := NewShortcutBridge(nil)
	h := shortcutKeyboardHook{bridge: b}
	h.physical.handle(vkLWin, true, false)
	b.suppressedVKs['C'].Store(true)
	h.resetKeys()
	mask, _ := h.physical.read(false)
	if mask != 0 {
		t.Fatalf("mask after reset = %v, want 0", mask)
	}
	if b.suppressedVKs['C'].Load() {
		t.Fatal("suppressed VK survived reset")
	}
}
