//go:build windows

package qmp

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// canonicalizePathForQMP mirrors Rust's std::fs::canonicalize on Windows
// (used by reims-ctl's vm::qmp_socket_outside to hash a VM directory into
// %TEMP%\reims-ctl\<fnv1a64>.qmp). GetFinalPathNameByHandle with flags=0
// returns the exact `\\?\<Drive>:\...` verbatim DOS path that Rust hashes.
func canonicalizePathForQMP(dir string) string {
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return dir
	}
	h, err := windows.CreateFile(
		ptr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		if abs, aerr := filepath.Abs(dir); aerr == nil {
			return abs
		}
		return dir
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return dir
		}
		if n < uint32(len(buf)) {
			return windows.UTF16ToString(buf[:n])
		}
		buf = make([]uint16, n+1)
	}
}
