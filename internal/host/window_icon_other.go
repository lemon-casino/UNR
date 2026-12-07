//go:build !windows

package host

// SetProcessWindowIcon is a no-op on non-Windows hosts.
func SetProcessWindowIcon(_ uint32, _ string) bool {
	return false
}
