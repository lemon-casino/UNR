//go:build linux

package host

import "os"

// CommitAvailGB returns the allocatable memory headroom (GiB) on Linux.
func CommitAvailGB() (float64, bool) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	modeBytes, _ := os.ReadFile("/proc/sys/vm/overcommit_memory")
	live, ok := parseLinuxProcMeminfo(string(raw), string(modeBytes))
	if !ok {
		return 0, false
	}
	return live.CommitAvailGB, true
}
