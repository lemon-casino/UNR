//go:build !windows && !linux

package host

import "runtime"

// ProbeAudio returns a non-Windows stub audio report for dev/test hosts.
func ProbeAudio() AudioInfo {
	def := "pipewire"
	if runtime.GOOS == "darwin" {
		def = "coreaudio"
	}
	return AudioInfo{
		OutputCount:    1,
		InputCount:     1,
		DefaultBackend: def,
	}
}

// FreeDiskBytesAt returns (0, false) on non-Windows stubs.
func FreeDiskBytesAt(_ string) (uint64, bool) {
	return 0, false
}
