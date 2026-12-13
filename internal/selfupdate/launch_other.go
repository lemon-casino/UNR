//go:build !windows && !linux

package selfupdate

import "errors"

// Launch is Windows-only; see Supported.
func Launch(string, []string) error {
	_, err := launch("", nil)
	return err
}

func launch(string, []string) (bool, error) {
	return false, errors.New("in-app update is only supported on Windows")
}
