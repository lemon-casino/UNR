//go:build !windows && !linux

package host

// ForegroundPID is not implemented off Windows and always reports no owner.
func ForegroundPID() uint32 { return 0 }

// FocusProcessWindow is not implemented off Windows.
func FocusProcessWindow(uint32) bool { return false }
