package host

import (
	"strings"
	"sync"
	"sync/atomic"
)

// ShortcutModMask is a canonical bitmask of Windows trigger modifiers.
type ShortcutModMask uint8

const (
	ShortcutModCtrl  ShortcutModMask = 1 << 0
	ShortcutModAlt   ShortcutModMask = 1 << 1
	ShortcutModShift ShortcutModMask = 1 << 2
	ShortcutModWin   ShortcutModMask = 1 << 3
)

// vkNumpadEnter is an internal pseudo-VK distinguishing extended Numpad Enter
// (VK_RETURN with LLKHF_EXTENDED) from regular Enter (0x0D).
const vkNumpadEnter uint32 = 0x10D

// ShortcutRule is the host-layer declarative rule compiled from user config.
type ShortcutRule struct {
	ID      string
	WinMods []string
	WinKey  string
	MacMods []string
	MacKey  string
}

// CompiledShortcutRule is an immutable, lock-free lookup entry used inside the
// low-level Windows keyboard hook.
type CompiledShortcutRule struct {
	ID          string
	TargetQMods []string
	TargetQKey  string
	Repeatable  bool
}

// ShortcutTrigger is emitted asynchronously when a Windows shortcut matches
// while a running VM window is focused.
type ShortcutTrigger struct {
	RuleID        string
	Target        IMETarget
	ReleaseQCodes []string
	TargetQMods   []string
	TargetQKey    string
}

type shortcutLookupKey struct {
	mods ShortcutModMask
	vk   uint32
}

// ShortcutMatcher holds an immutable compiled map for lock-free lookups inside
// WH_KEYBOARD_LL.
type ShortcutMatcher struct {
	rules map[shortcutLookupKey]CompiledShortcutRule
}

var winKeyVKTable = map[string]uint32{
	"a": 0x41, "b": 0x42, "c": 0x43, "d": 0x44, "e": 0x45, "f": 0x46, "g": 0x47,
	"h": 0x48, "i": 0x49, "j": 0x4A, "k": 0x4B, "l": 0x4C, "m": 0x4D, "n": 0x4E,
	"o": 0x4F, "p": 0x50, "q": 0x51, "r": 0x52, "s": 0x53, "t": 0x54, "u": 0x55,
	"v": 0x56, "w": 0x57, "x": 0x58, "y": 0x59, "z": 0x5A,
	"0": 0x30, "1": 0x31, "2": 0x32, "3": 0x33, "4": 0x34,
	"5": 0x35, "6": 0x36, "7": 0x37, "8": 0x38, "9": 0x39,
	"backspace":     0x08,
	"tab":           0x09,
	"ret":           0x0D,
	"kp_enter":      vkNumpadEnter,
	"pause":         0x13,
	"caps_lock":     0x14,
	"esc":           0x1B,
	"spc":           0x20,
	"pgup":          0x21,
	"pgdn":          0x22,
	"end":           0x23,
	"home":          0x24,
	"left":          0x25,
	"up":            0x26,
	"right":         0x27,
	"down":          0x28,
	"printscreen":   0x2C,
	"insert":        0x2D,
	"delete":        0x2E,
	"apps":          0x5D,
	"f1":            0x70,
	"f2":            0x71,
	"f3":            0x72,
	"f4":            0x73,
	"f5":            0x74,
	"f6":            0x75,
	"f7":            0x76,
	"f8":            0x77,
	"f9":            0x78,
	"f10":           0x79,
	"f11":           0x7A,
	"f12":           0x7B,
	"semicolon":     0xBA,
	"equal":         0xBB,
	"comma":         0xBC,
	"minus":         0xBD,
	"dot":           0xBE,
	"slash":         0xBF,
	"grave_accent":  0xC0,
	"bracket_left":  0xDB,
	"backslash":     0xDC,
	"bracket_right": 0xDD,
	"apostrophe":    0xDE,
}

var macModQCodeTable = map[string]string{
	"ctrl":  "ctrl",
	"opt":   "alt",
	"shift": "shift",
	"cmd":   "meta_l",
}

var validMacQCodeTable = map[string]bool{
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

// WinKeyToVK maps a canonical Windows key name to its Win32 virtual-key code.
func WinKeyToVK(key string) (uint32, bool) {
	vk, ok := winKeyVKTable[strings.ToLower(strings.TrimSpace(key))]
	return vk, ok
}

// MacModToQCode maps a canonical macOS modifier name to its QEMU QKeyCode.
func MacModToQCode(mod string) (string, bool) {
	qc, ok := macModQCodeTable[strings.ToLower(strings.TrimSpace(mod))]
	return qc, ok
}

// MacKeyToQCode validates and returns the QEMU QKeyCode for a macOS key.
func MacKeyToQCode(key string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(key))
	if !validMacQCodeTable[k] {
		return "", false
	}
	return k, true
}

// IsRepeatableVK reports whether holding a matched shortcut on vk should
// auto-repeat (e.g. navigation, delete word, undo/redo, zoom).
func IsRepeatableVK(vk uint32) bool {
	switch vk {
	case 0x08, // VK_BACK
		0x2E, // VK_DELETE
		0x25, // VK_LEFT
		0x26, // VK_UP
		0x27, // VK_RIGHT
		0x28, // VK_DOWN
		0x21, // VK_PRIOR (PgUp)
		0x22, // VK_NEXT (PgDn)
		0xBB, // VK_OEM_PLUS (= / +)
		0xBD, // VK_OEM_MINUS (-)
		0x5A, // 'Z'
		0x59, // 'Y'
		0x56: // 'V'
		return true
	default:
		return false
	}
}

// CompileShortcutMatcher builds an immutable lookup table from active rules.
func CompileShortcutMatcher(rules []ShortcutRule) *ShortcutMatcher {
	m := make(map[shortcutLookupKey]CompiledShortcutRule, len(rules))
	for _, r := range rules {
		vk, ok := WinKeyToVK(r.WinKey)
		if !ok {
			continue
		}
		var mask ShortcutModMask
		validMod := true
		for _, mod := range r.WinMods {
			switch strings.ToLower(strings.TrimSpace(mod)) {
			case "ctrl":
				mask |= ShortcutModCtrl
			case "alt":
				mask |= ShortcutModAlt
			case "shift":
				mask |= ShortcutModShift
			case "win":
				mask |= ShortcutModWin
			case "":
			default:
				validMod = false
			}
		}
		if !validMod {
			continue
		}
		var qMods []string
		for _, mod := range r.MacMods {
			if qc, ok := MacModToQCode(mod); ok {
				qMods = append(qMods, qc)
			}
		}
		qKey := ""
		if strings.TrimSpace(r.MacKey) != "" {
			var ok bool
			qKey, ok = MacKeyToQCode(r.MacKey)
			if !ok {
				continue
			}
		}
		if qKey == "" && len(qMods) == 0 {
			continue
		}
		key := shortcutLookupKey{mods: mask, vk: vk}
		if _, exists := m[key]; exists {
			continue
		}
		m[key] = CompiledShortcutRule{
			ID:          r.ID,
			TargetQMods: qMods,
			TargetQKey:  qKey,
			Repeatable:  IsRepeatableVK(vk),
		}
	}
	return &ShortcutMatcher{rules: m}
}

// Len returns the number of compiled rules in m.
func (m *ShortcutMatcher) Len() int {
	if m == nil {
		return 0
	}
	return len(m.rules)
}

// Match finds an exact-modifier shortcut rule for (mods, vk, extended).
func (m *ShortcutMatcher) Match(mods ShortcutModMask, vk uint32, extended bool) (CompiledShortcutRule, bool) {
	if m == nil || len(m.rules) == 0 {
		return CompiledShortcutRule{}, false
	}
	if vk == 0x0D && extended {
		if r, ok := m.rules[shortcutLookupKey{mods: mods, vk: vkNumpadEnter}]; ok {
			return r, true
		}
	}
	r, ok := m.rules[shortcutLookupKey{mods: mods, vk: vk}]
	return r, ok
}

// ShortcutBridge installs an on-demand Windows low-level keyboard hook ONLY
// while shortcut remapping is enabled, rules exist, and at least one VM runs.
type ShortcutBridge struct {
	mu            sync.Mutex
	onTrigger     func(ShortcutTrigger)
	enabled       bool
	rules         []ShortcutRule
	targets       []IMETarget
	matcher       atomic.Pointer[ShortcutMatcher]
	targetByPID   atomic.Pointer[map[uint32]IMETarget]
	suppressedVKs [256]atomic.Bool
	hook          *shortcutKeyboardHook
	closed        bool
}

// NewShortcutBridge constructs an inactive ShortcutBridge (zero OS hooks).
func NewShortcutBridge(onTrigger func(ShortcutTrigger)) *ShortcutBridge {
	b := &ShortcutBridge{onTrigger: onTrigger}
	emptyMatcher := CompileShortcutMatcher(nil)
	b.matcher.Store(emptyMatcher)
	emptyTargets := make(map[uint32]IMETarget)
	b.targetByPID.Store(&emptyTargets)
	return b
}

// Configure atomically updates enabled state and active rules, installing or
// uninstalling the OS hook on demand.
func (b *ShortcutBridge) Configure(enabled bool, rules []ShortcutRule) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.enabled = enabled
	b.rules = append([]ShortcutRule(nil), rules...)
	if enabled {
		b.matcher.Store(CompileShortcutMatcher(b.rules))
	} else {
		b.matcher.Store(CompileShortcutMatcher(nil))
	}
	b.reconcileHookLocked()
}

// SetTargets updates the set of running VM PIDs and reconciles the OS hook.
func (b *ShortcutBridge) SetTargets(targets []IMETarget) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	cp := append([]IMETarget(nil), targets...)
	b.targets = cp
	m := make(map[uint32]IMETarget, len(cp))
	for _, t := range cp {
		if t.PID > 0 {
			m[t.PID] = t
		}
	}
	b.targetByPID.Store(&m)
	b.reconcileHookLocked()
}

// IsHookInstalled reports whether the low-level keyboard hook is currently live.
func (b *ShortcutBridge) IsHookInstalled() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hook != nil
}

func (b *ShortcutBridge) clearSuppressed() {
	for i := range b.suppressedVKs {
		b.suppressedVKs[i].Store(false)
	}
}

func (b *ShortcutBridge) reconcileHookLocked() {
	m := b.matcher.Load()
	hasTargets := false
	for _, t := range b.targets {
		if t.PID > 0 {
			hasTargets = true
			break
		}
	}
	need := b.enabled && m != nil && m.Len() > 0 && hasTargets
	if need && b.hook == nil {
		b.clearSuppressed()
		if h, err := startShortcutKeyboardHook(b); err == nil {
			b.hook = h
		}
	} else if !need && b.hook != nil {
		b.hook.Close()
		b.hook = nil
		b.clearSuppressed()
	}
}

// Close tears down the hook cleanly with zero residue.
func (b *ShortcutBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	h := b.hook
	b.hook = nil
	b.mu.Unlock()
	if h != nil {
		h.Close()
	}
	b.clearSuppressed()
}
