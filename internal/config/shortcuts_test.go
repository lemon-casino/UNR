package config

import (
	"path/filepath"
	"testing"
)

func TestDefaultShortcutRemapValid(t *testing.T) {
	def := DefaultShortcutRemapConfig()
	if def.Enabled {
		t.Fatalf("default shortcut remap should be opt-in disabled")
	}
	if len(def.Bindings) < 20 {
		t.Fatalf("expected >= 20 built-in presets, got %d", len(def.Bindings))
	}
	norm, err := NormalizeAndValidateShortcutRemap(def)
	if err != nil {
		t.Fatalf("default presets must be valid: %v", err)
	}
	if len(norm.Bindings) != len(def.Bindings) {
		t.Fatalf("binding count changed: got %d want %d", len(norm.Bindings), len(def.Bindings))
	}
}

func TestNormalizeAndValidateShortcutRemap(t *testing.T) {
	t.Run("canonicalizes order and casing", func(t *testing.T) {
		in := ShortcutRemapConfig{
			Enabled: true,
			Bindings: []ShortcutBinding{
				{
					ID:      "redo",
					Enabled: true,
					WinMods: []string{"Shift", "CTRL", "shift"},
					WinKey:  "Z",
					MacMods: []string{"CMD", "SHIFT", "cmd"},
					MacKey:  "Z",
				},
			},
		}
		got, err := NormalizeAndValidateShortcutRemap(in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		b := got.Bindings[0]
		if len(b.WinMods) != 2 || b.WinMods[0] != "ctrl" || b.WinMods[1] != "shift" {
			t.Fatalf("WinMods = %v, want [ctrl shift]", b.WinMods)
		}
		if len(b.MacMods) != 2 || b.MacMods[0] != "shift" || b.MacMods[1] != "cmd" {
			t.Fatalf("MacMods = %v, want [shift cmd]", b.MacMods)
		}
		if b.WinKey != "z" || b.MacKey != "z" {
			t.Fatalf("keys = (%q, %q), want (z, z)", b.WinKey, b.MacKey)
		}
	})

	t.Run("rejects bare typing key on Windows", func(t *testing.T) {
		_, err := NormalizeAndValidateShortcutRemap(ShortcutRemapConfig{
			Enabled: true,
			Bindings: []ShortcutBinding{
				{ID: "bad", Enabled: true, WinMods: []string{"shift"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
			},
		})
		if err == nil {
			t.Fatal("expected error for Shift+C without Ctrl/Alt/Win")
		}
	})

	t.Run("allows standalone PrintScreen and Mac F13", func(t *testing.T) {
		got, err := NormalizeAndValidateShortcutRemap(ShortcutRemapConfig{
			Enabled: true,
			Bindings: []ShortcutBinding{
				{ID: "shot", Enabled: true, WinMods: nil, WinKey: "printscreen", MacMods: nil, MacKey: "f13"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Bindings[0].MacKey != "f13" {
			t.Fatalf("MacKey = %q, want f13", got.Bindings[0].MacKey)
		}
	})

	t.Run("rejects duplicate enabled Windows trigger", func(t *testing.T) {
		_, err := NormalizeAndValidateShortcutRemap(ShortcutRemapConfig{
			Enabled: true,
			Bindings: []ShortcutBinding{
				{ID: "a", Enabled: true, WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
				{ID: "b", Enabled: true, WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"ctrl"}, MacKey: "c"},
			},
		})
		if err == nil {
			t.Fatal("expected duplicate trigger error")
		}
	})

	t.Run("allows duplicate trigger when one is disabled", func(t *testing.T) {
		_, err := NormalizeAndValidateShortcutRemap(ShortcutRemapConfig{
			Enabled: true,
			Bindings: []ShortcutBinding{
				{ID: "a", Enabled: true, WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
				{ID: "b", Enabled: false, WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"ctrl"}, MacKey: "c"},
			},
		})
		if err != nil {
			t.Fatalf("disabled duplicate should be allowed: %v", err)
		}
	})
}

func TestConfigShortcutRemapRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reims-go.json")
	cfg := Default()
	cfg.DataRoot = dir
	sr := DefaultShortcutRemapConfig()
	sr.Enabled = true
	cfg.ShortcutRemap = &sr

	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	eff := loaded.EffectiveShortcutRemap()
	if !eff.Enabled || len(eff.Bindings) != len(sr.Bindings) {
		t.Fatalf("round-trip mismatch: enabled=%v bindings=%d", eff.Enabled, len(eff.Bindings))
	}
}
