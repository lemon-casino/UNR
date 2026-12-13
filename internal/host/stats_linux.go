//go:build linux

package host

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const linuxProcUserHz = 100

var (
	linuxBootTimeOnce sync.Once
	linuxBootTimeSec  int64
)

func readLinuxBootTimeUnix() int64 {
	linuxBootTimeOnce.Do(func() {
		raw, err := os.ReadFile("/proc/stat")
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "btime ") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if v, perr := strconv.ParseInt(fields[1], 10, 64); perr == nil && v > 0 {
						linuxBootTimeSec = v
					}
				}
				return
			}
		}
	})
	return linuxBootTimeSec
}

// SampleProcessStats reads CPU time and RSS/private memory for pid from /proc/<pid>/{stat,statm}.
func SampleProcessStats(pid int) (ProcessSample, error) {
	if pid <= 0 {
		return ProcessSample{}, fmt.Errorf("invalid PID %d", pid)
	}
	statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ProcessSample{}, err
	}
	now := time.Now()
	utime, stime, startTicks, _, ok := parseLinuxProcPIDStat(string(statBytes))
	if !ok {
		return ProcessSample{}, fmt.Errorf("malformed /proc/%d/stat", pid)
	}

	var rssBytes, privBytes uint64
	if statmBytes, merr := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid)); merr == nil {
		fields := strings.Fields(string(statmBytes))
		pageSize := uint64(os.Getpagesize())
		if len(fields) >= 2 {
			if rssPages, perr := strconv.ParseUint(fields[1], 10, 64); perr == nil {
				rssBytes = rssPages * pageSize
				privBytes = rssBytes
				if len(fields) >= 3 {
					if sharedPages, serr := strconv.ParseUint(fields[2], 10, 64); serr == nil && rssPages >= sharedPages {
						privBytes = (rssPages - sharedPages) * pageSize
					}
				}
			}
		}
	}

	var createdAt time.Time
	if btime := readLinuxBootTimeUnix(); btime > 0 {
		sec := btime + int64(startTicks/linuxProcUserHz)
		nsec := int64((startTicks%linuxProcUserHz)*(1e9/linuxProcUserHz))
		createdAt = time.Unix(sec, nsec)
	}

	cpuDur := time.Duration(utime+stime) * (time.Second / linuxProcUserHz)
	return ProcessSample{
		PID:          pid,
		CPUDuration:  cpuDur,
		SampledAt:    now,
		WorkingSet:   rssBytes,
		PrivateBytes: privBytes,
		CreatedAt:    createdAt,
	}, nil
}

// ProcessCreateTime returns the /proc/<pid>/stat starttime clock-tick token for
// PID reuse detection.
func ProcessCreateTime(pid uint32) (int64, bool) {
	if pid == 0 {
		return 0, false
	}
	statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	_, _, startTicks, _, ok := parseLinuxProcPIDStat(string(statBytes))
	if !ok || startTicks == 0 {
		return 0, false
	}
	return int64(startTicks), true
}

// fileActualSize returns the true allocated disk bytes of a sparse file on Linux
// using POSIX stat.st_blocks (always counted in 512-byte blocks).
func fileActualSize(path string, fallback uint64) uint64 {
	info, err := os.Stat(path)
	if err != nil {
		return fallback
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Blocks < 0 {
		return fallback
	}
	return uint64(st.Blocks) * 512
}
