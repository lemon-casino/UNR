//go:build !windows

package qmp

import "path/filepath"

func canonicalizePathForQMP(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		if abs, aerr := filepath.Abs(resolved); aerr == nil {
			return abs
		}
		return resolved
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}
