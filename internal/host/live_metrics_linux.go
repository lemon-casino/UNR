//go:build linux

package host

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func SampleHostCPU() (HostCPUSample, error) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return HostCPUSample{}, err
	}
	sample, ok := parseLinuxProcStatCPU(string(raw), time.Now())
	if !ok {
		return HostCPUSample{}, fmt.Errorf("missing aggregate cpu line in /proc/stat")
	}
	return sample, nil
}

func ReadCPUModelName() string {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		k, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "model name") {
			if s := strings.TrimSpace(val); s != "" {
				return s
			}
		}
	}
	return ""
}

func SampleHostMemory() HostMemoryLive {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return HostMemoryLive{}
	}
	modeBytes, _ := os.ReadFile("/proc/sys/vm/overcommit_memory")
	live, ok := parseLinuxProcMeminfo(string(raw), string(modeBytes))
	if !ok {
		return HostMemoryLive{}
	}
	return live
}

func existingStatfsTarget(path string) string {
	cur := strings.TrimSpace(path)
	if cur == "" {
		return "/"
	}
	if abs, err := filepath.Abs(cur); err == nil {
		cur = abs
	}
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "." || parent == "" {
			return "/"
		}
		cur = parent
	}
}

func SampleDiskSpace(path string) DiskSpaceLive {
	target := existingStatfsTarget(path)
	var st syscall.Statfs_t
	if err := syscall.Statfs(target, &st); err != nil || st.Blocks == 0 || st.Bsize <= 0 {
		return DiskSpaceLive{}
	}
	totalBytes := float64(st.Blocks) * float64(st.Bsize)
	freeBytes := float64(st.Bavail) * float64(st.Bsize)
	const giB = 1024.0 * 1024.0 * 1024.0
	totalGB := totalBytes / giB
	freeGB := freeBytes / giB
	usedPct := 0.0
	if totalBytes > 0 && totalBytes >= freeBytes {
		usedPct = (totalBytes - freeBytes) * 100.0 / totalBytes
	}
	return DiskSpaceLive{
		TotalGB: math.Round(totalGB*10) / 10,
		FreeGB:  math.Round(freeGB*10) / 10,
		UsedPct: math.Round(usedPct*10) / 10,
	}
}
