package config

import (
	"fmt"
	"strings"
)

// ShortcutBinding maps one Windows trigger shortcut to one macOS output
// shortcut sent directly to QEMU's virtual USB keyboard over QMP when a VM
// window is focused.
type ShortcutBinding struct {
	ID      string   `json:"id"`
	Label   string   `json:"label,omitempty"`
	Enabled bool     `json:"enabled"`
	Builtin bool     `json:"builtin,omitempty"`
	WinMods []string `json:"win_mods"`
	WinKey  string   `json:"win_key"`
	MacMods []string `json:"mac_mods"`
	MacKey  string   `json:"mac_key"`
}

// ShortcutRemapConfig stores the global Windows-to-macOS shortcut translation
// settings in lemon-unr.json.
type ShortcutRemapConfig struct {
	Enabled  bool              `json:"enabled"`
	Bindings []ShortcutBinding `json:"bindings,omitempty"`
}

var (
	winModOrder = []string{"ctrl", "alt", "shift", "win"}
	macModOrder = []string{"ctrl", "opt", "shift", "cmd"}
)

var validWinKeys = map[string]bool{
	"a": true, "b": true, "c": true, "d": true, "e": true, "f": true, "g": true,
	"h": true, "i": true, "j": true, "k": true, "l": true, "m": true, "n": true,
	"o": true, "p": true, "q": true, "r": true, "s": true, "t": true, "u": true,
	"v": true, "w": true, "x": true, "y": true, "z": true,
	"0": true, "1": true, "2": true, "3": true, "4": true,
	"5": true, "6": true, "7": true, "8": true, "9": true,
	"minus": true, "equal": true, "bracket_left": true, "bracket_right": true,
	"backslash": true, "semicolon": true, "apostrophe": true, "grave_accent": true,
	"comma": true, "dot": true, "slash": true,
	"backspace": true, "delete": true, "ret": true, "kp_enter": true,
	"tab": true, "spc": true, "esc": true, "caps_lock": true,
	"left": true, "right": true, "up": true, "down": true,
	"home": true, "end": true, "pgup": true, "pgdn": true,
	"printscreen": true, "insert": true, "apps": true, "pause": true,
	"f1": true, "f2": true, "f3": true, "f4": true, "f5": true, "f6": true,
	"f7": true, "f8": true, "f9": true, "f10": true, "f11": true, "f12": true,
}

var standaloneSafeWinKeys = map[string]bool{
	"printscreen": true, "insert": true, "delete": true, "apps": true,
	"pause": true, "caps_lock": true,
	"home": true, "end": true, "pgup": true, "pgdn": true,
	"f1": true, "f2": true, "f3": true, "f4": true, "f5": true, "f6": true,
	"f7": true, "f8": true, "f9": true, "f10": true, "f11": true, "f12": true,
}

var validMacKeys = map[string]bool{
	"a": true, "b": true, "c": true, "d": true, "e": true, "f": true, "g": true,
	"h": true, "i": true, "j": true, "k": true, "l": true, "m": true, "n": true,
	"o": true, "p": true, "q": true, "r": true, "s": true, "t": true, "u": true,
	"v": true, "w": true, "x": true, "y": true, "z": true,
	"0": true, "1": true, "2": true, "3": true, "4": true,
	"5": true, "6": true, "7": true, "8": true, "9": true,
	"minus": true, "equal": true, "bracket_left": true, "bracket_right": true,
	"backslash": true, "semicolon": true, "apostrophe": true, "grave_accent": true,
	"comma": true, "dot": true, "slash": true,
	"backspace": true, "delete": true, "ret": true, "kp_enter": true,
	"tab": true, "spc": true, "esc": true, "caps_lock": true,
	"left": true, "right": true, "up": true, "down": true,
	"home": true, "end": true, "pgup": true, "pgdn": true,
	"f1": true, "f2": true, "f3": true, "f4": true, "f5": true, "f6": true,
	"f7": true, "f8": true, "f9": true, "f10": true, "f11": true, "f12": true,
	"f13": true, "f14": true, "f15": true, "f16": true, "f17": true, "f18": true, "f19": true,
}

// DefaultShortcutBindings returns the built-in Windows-to-macOS shortcut
// translation presets covering common editing, browser/window, navigation,
// screenshot, and Terminal companion bindings.
func DefaultShortcutBindings() []ShortcutBinding {
	return []ShortcutBinding{
		{ID: "copy", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "c", MacMods: []string{"cmd"}, MacKey: "c"},
		{ID: "paste", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "v", MacMods: []string{"cmd"}, MacKey: "v"},
		{ID: "cut", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "x", MacMods: []string{"cmd"}, MacKey: "x"},
		{ID: "select_all", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "a", MacMods: []string{"cmd"}, MacKey: "a"},
		{ID: "undo", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "z", MacMods: []string{"cmd"}, MacKey: "z"},
		{ID: "redo", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "y", MacMods: []string{"shift", "cmd"}, MacKey: "z"},
		{ID: "redo_shift", Enabled: true, Builtin: true, WinMods: []string{"ctrl", "shift"}, WinKey: "z", MacMods: []string{"shift", "cmd"}, MacKey: "z"},
		{ID: "save", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "s", MacMods: []string{"cmd"}, MacKey: "s"},
		{ID: "find", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "f", MacMods: []string{"cmd"}, MacKey: "f"},
		{ID: "close_tab", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "w", MacMods: []string{"cmd"}, MacKey: "w"},
		{ID: "new_tab", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "t", MacMods: []string{"cmd"}, MacKey: "t"},
		{ID: "reopen_tab", Enabled: true, Builtin: true, WinMods: []string{"ctrl", "shift"}, WinKey: "t", MacMods: []string{"shift", "cmd"}, MacKey: "t"},
		{ID: "new_window", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "n", MacMods: []string{"cmd"}, MacKey: "n"},
		{ID: "reload", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "r", MacMods: []string{"cmd"}, MacKey: "r"},
		{ID: "address_bar", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "l", MacMods: []string{"cmd"}, MacKey: "l"},
		{ID: "print", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "p", MacMods: []string{"cmd"}, MacKey: "p"},
		{ID: "quit_app", Enabled: true, Builtin: true, WinMods: []string{"alt"}, WinKey: "f4", MacMods: []string{"cmd"}, MacKey: "q"},
		{ID: "spotlight", Enabled: true, Builtin: true, WinMods: []string{"alt"}, WinKey: "spc", MacMods: []string{"cmd"}, MacKey: "spc"},
		{ID: "delete_word", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "backspace", MacMods: []string{"opt"}, MacKey: "backspace"},
		{ID: "word_left", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "left", MacMods: []string{"opt"}, MacKey: "left"},
		{ID: "word_right", Enabled: true, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "right", MacMods: []string{"opt"}, MacKey: "right"},
		{ID: "screenshot_area", Enabled: true, Builtin: true, WinMods: []string{}, WinKey: "printscreen", MacMods: []string{"shift", "cmd"}, MacKey: "4"},
		{ID: "terminal_sigint", Enabled: true, Builtin: true, WinMods: []string{"ctrl", "shift"}, WinKey: "c", MacMods: []string{"ctrl"}, MacKey: "c"},
		{ID: "force_quit", Enabled: false, Builtin: true, WinMods: []string{"ctrl", "alt"}, WinKey: "esc", MacMods: []string{"opt", "cmd"}, MacKey: "esc"},
		{ID: "lock_screen", Enabled: false, Builtin: true, WinMods: []string{"ctrl", "alt"}, WinKey: "l", MacMods: []string{"ctrl", "cmd"}, MacKey: "q"},
		{ID: "switch_input", Enabled: false, Builtin: true, WinMods: []string{"ctrl"}, WinKey: "spc", MacMods: []string{"ctrl"}, MacKey: "spc"},
	}
}

// DefaultShortcutRemapConfig returns the default shortcut translation config
// (opt-in disabled until turned on by the user, pre-populated with built-in presets).
func DefaultShortcutRemapConfig() ShortcutRemapConfig {
	return ShortcutRemapConfig{
		Enabled:  false,
		Bindings: DefaultShortcutBindings(),
	}
}

// CloneShortcutRemapConfig deep-copies a ShortcutRemapConfig.
func CloneShortcutRemapConfig(src ShortcutRemapConfig) ShortcutRemapConfig {
	out := ShortcutRemapConfig{
		Enabled:  src.Enabled,
		Bindings: make([]ShortcutBinding, len(src.Bindings)),
	}
	for i, b := range src.Bindings {
		b.WinMods = append([]string{}, b.WinMods...)
		b.MacMods = append([]string{}, b.MacMods...)
		out.Bindings[i] = b
	}
	return out
}

// EffectiveShortcutRemap returns the active shortcut remap config with built-in
// presets filled in when never configured.
func (c *Config) EffectiveShortcutRemap() ShortcutRemapConfig {
	if c == nil || c.ShortcutRemap == nil {
		return DefaultShortcutRemapConfig()
	}
	if c.ShortcutRemap.Bindings == nil {
		return ShortcutRemapConfig{
			Enabled:  c.ShortcutRemap.Enabled,
			Bindings: DefaultShortcutBindings(),
		}
	}
	return CloneShortcutRemapConfig(*c.ShortcutRemap)
}

func normalizeMods(raw []string, order []string) ([]string, error) {
	seen := make(map[string]bool, len(raw))
	allowed := make(map[string]bool, len(order))
	for _, k := range order {
		allowed[k] = true
	}
	for _, m := range raw {
		norm := strings.ToLower(strings.TrimSpace(m))
		if norm == "" {
			continue
		}
		if !allowed[norm] {
			return nil, fmt.Errorf("unsupported modifier %q", m)
		}
		seen[norm] = true
	}
	out := make([]string, 0, len(seen))
	for _, k := range order {
		if seen[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

// IsValidWinKey reports whether key is a supported Windows trigger key ID.
func IsValidWinKey(key string) bool {
	return validWinKeys[strings.ToLower(strings.TrimSpace(key))]
}

// IsValidMacKey reports whether key is a supported macOS QKeyCode key ID.
func IsValidMacKey(key string) bool {
	return validMacKeys[strings.ToLower(strings.TrimSpace(key))]
}

// IsStandaloneSafeWinKey reports whether key may be bound on Windows without a
// Ctrl/Alt/Win modifier.
func IsStandaloneSafeWinKey(key string) bool {
	return standaloneSafeWinKeys[strings.ToLower(strings.TrimSpace(key))]
}

// NormalizeAndValidateShortcutRemap canonicalizes modifiers/keys, enforces
// trigger safety guardrails, and rejects conflicting enabled Windows triggers.
func NormalizeAndValidateShortcutRemap(cfg ShortcutRemapConfig) (ShortcutRemapConfig, error) {
	out := ShortcutRemapConfig{
		Enabled:  cfg.Enabled,
		Bindings: make([]ShortcutBinding, 0, len(cfg.Bindings)),
	}
	seenIDs := make(map[string]bool, len(cfg.Bindings))
	enabledTriggers := make(map[string]string, len(cfg.Bindings))

	for i, raw := range cfg.Bindings {
		winMods, err := normalizeMods(raw.WinMods, winModOrder)
		if err != nil {
			return ShortcutRemapConfig{}, fmt.Errorf("binding %d: Windows %w", i+1, err)
		}
		macMods, err := normalizeMods(raw.MacMods, macModOrder)
		if err != nil {
			return ShortcutRemapConfig{}, fmt.Errorf("binding %d: macOS %w", i+1, err)
		}
		winKey := strings.ToLower(strings.TrimSpace(raw.WinKey))
		if !validWinKeys[winKey] {
			return ShortcutRemapConfig{}, fmt.Errorf("binding %d: unsupported Windows key %q", i+1, raw.WinKey)
		}
		if !standaloneSafeWinKeys[winKey] {
			hasPrimaryMod := false
			for _, m := range winMods {
				if m == "ctrl" || m == "alt" || m == "win" {
					hasPrimaryMod = true
					break
				}
			}
			if !hasPrimaryMod {
				return ShortcutRemapConfig{}, fmt.Errorf("binding %d (%s): Windows trigger requires Ctrl, Alt, or Win", i+1, winKey)
			}
		}
		macKey := strings.ToLower(strings.TrimSpace(raw.MacKey))
		if macKey != "" && !validMacKeys[macKey] {
			return ShortcutRemapConfig{}, fmt.Errorf("binding %d: unsupported macOS key %q", i+1, raw.MacKey)
		}
		if macKey == "" && len(macMods) == 0 {
			return ShortcutRemapConfig{}, fmt.Errorf("binding %d: macOS output shortcut cannot be empty", i+1)
		}

		id := strings.TrimSpace(raw.ID)
		if id == "" || seenIDs[id] {
			n := i + 1
			for {
				cand := fmt.Sprintf("custom-%d", n)
				if !seenIDs[cand] {
					id = cand
					break
				}
				n++
			}
		}
		seenIDs[id] = true

		b := ShortcutBinding{
			ID:      id,
			Label:   strings.TrimSpace(raw.Label),
			Enabled: raw.Enabled,
			Builtin: raw.Builtin,
			WinMods: winMods,
			WinKey:  winKey,
			MacMods: macMods,
			MacKey:  macKey,
		}
		if b.Enabled {
			trig := strings.Join(b.WinMods, "+") + "+" + b.WinKey
			if prev, dup := enabledTriggers[trig]; dup {
				return ShortcutRemapConfig{}, fmt.Errorf("duplicate enabled Windows trigger %q (conflicts with %s)", trig, prev)
			}
			enabledTriggers[trig] = b.ID
		}
		out.Bindings = append(out.Bindings, b)
	}
	return out, nil
}
