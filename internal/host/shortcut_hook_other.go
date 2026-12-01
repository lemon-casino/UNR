//go:build !windows

package host

type shortcutKeyboardHook struct{}

func startShortcutKeyboardHook(_ *ShortcutBridge) (*shortcutKeyboardHook, error) {
	return &shortcutKeyboardHook{}, nil
}

func (h *shortcutKeyboardHook) Close() {}
