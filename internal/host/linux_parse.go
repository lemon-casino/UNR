package host

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// parseLinuxCPUList parses Linux sysfs cpulist syntax (e.g. "0-7,12-15\n")
// into a sorted deduplicated slice of logical CPU indices.
func parseLinuxCPUList(raw string) []int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	seen := make(map[int]bool)
	var out []int
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if loStr, hiStr, ok := strings.Cut(part, "-"); ok {
			lo, err1 := strconv.Atoi(strings.TrimSpace(loStr))
			hi, err2 := strconv.Atoi(strings.TrimSpace(hiStr))
			if err1 != nil || err2 != nil || lo < 0 || hi < lo || hi > 1024 {
				continue
			}
			for i := lo; i <= hi; i++ {
				if !seen[i] {
					seen[i] = true
					out = append(out, i)
				}
			}
			continue
		}
		v, err := strconv.Atoi(part)
		if err == nil && v >= 0 && v <= 1024 && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

// parseLinuxProcMeminfo parses /proc/meminfo and Linux vm.overcommit_memory mode
// ("0", "1", or "2") into HostMemoryLive.
//
// On standard Linux kernels (overcommit_memory != "2"), /proc/meminfo's CommitLimit
// defaults to 50% of RAM + Swap even though mmap can allocate all of MemAvailable + SwapFree.
// Using MemAvailable + SwapFree prevents false commit-memory rejections on swapless Linux hosts.
func parseLinuxProcMeminfo(raw string, overcommitMode string) (HostMemoryLive, bool) {
	vals := make(map[string]uint64, 16)
	for _, line := range strings.Split(raw, "\n") {
		k, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		vals[strings.TrimSpace(k)] = n
	}
	memTotalKB := vals["MemTotal"]
	if memTotalKB == 0 {
		return HostMemoryLive{}, false
	}
	memAvailKB, hasAvail := vals["MemAvailable"]
	if !hasAvail {
		memAvailKB = vals["MemFree"] + vals["Buffers"] + vals["Cached"]
	}
	if memAvailKB > memTotalKB {
		memAvailKB = memTotalKB
	}
	swapTotalKB := vals["SwapTotal"]
	swapFreeKB := vals["SwapFree"]

	const kbPerGiB = 1024.0 * 1024.0
	totalGB := float64(memTotalKB) / kbPerGiB
	availGB := float64(memAvailKB) / kbPerGiB
	loadPct := int(math.Round((1.0 - float64(memAvailKB)/float64(memTotalKB)) * 100.0))
	if loadPct < 0 {
		loadPct = 0
	}
	if loadPct > 100 {
		loadPct = 100
	}

	var commitLimitGB, commitAvailGB float64
	if strings.TrimSpace(overcommitMode) == "2" && vals["CommitLimit"] > 0 {
		commitLimitKB := vals["CommitLimit"]
		committedKB := vals["Committed_AS"]
		commitLimitGB = float64(commitLimitKB) / kbPerGiB
		if commitLimitKB > committedKB {
			commitAvailGB = float64(commitLimitKB-committedKB) / kbPerGiB
		}
	} else {
		commitLimitGB = float64(memTotalKB+swapTotalKB) / kbPerGiB
		commitAvailGB = float64(memAvailKB+swapFreeKB) / kbPerGiB
	}

	return HostMemoryLive{
		TotalRAMGB:    math.Round(totalGB*10) / 10,
		AvailRAMGB:    math.Round(availGB*10) / 10,
		MemoryLoadPct: loadPct,
		CommitAvailGB: math.Round(commitAvailGB*10) / 10,
		CommitLimitGB: math.Round(commitLimitGB*10) / 10,
	}, true
}

// parseLinuxProcStatCPU parses the aggregate "cpu " line of /proc/stat into
// HostCPUSample. Because ComputeHostCPUPercent follows Windows GetSystemTimes
// convention where Kernel includes Idle, Kernel is set to kernelBusy + idleTicks.
func parseLinuxProcStatCPU(raw string, now time.Time) (HostCPUSample, bool) {
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return HostCPUSample{}, false
		}
		parse := func(idx int) uint64 {
			if idx >= len(fields) {
				return 0
			}
			v, _ := strconv.ParseUint(fields[idx], 10, 64)
			return v
		}
		user := parse(1) + parse(2)   // user + nice
		system := parse(3)            // system
		idle := parse(4) + parse(5)   // idle + iowait
		irq := parse(6) + parse(7)    // irq + softirq
		steal := parse(8)             // steal
		kernelBusy := system + irq + steal
		return HostCPUSample{
			Idle:      idle,
			Kernel:    kernelBusy + idle,
			User:      user,
			SampledAt: now,
		}, true
	}
	return HostCPUSample{}, false
}

// parseLinuxProcPIDStat extracts (utimeTicks, stimeTicks, startTicks, comm)
// from a single /proc/<pid>/stat line, handling process names containing spaces
// or nested parentheses.
func parseLinuxProcPIDStat(raw string) (utime, stime, startTicks uint64, comm string, ok bool) {
	openIdx := strings.IndexByte(raw, '(')
	closeIdx := strings.LastIndexByte(raw, ')')
	if openIdx < 0 || closeIdx <= openIdx || closeIdx+2 >= len(raw) {
		return 0, 0, 0, "", false
	}
	comm = raw[openIdx+1 : closeIdx]
	fields := strings.Fields(raw[closeIdx+2:])
	// fields[0] is field 3 (state); utime is field 14 -> fields[11]; stime is field 15 -> fields[12]; starttime is field 22 -> fields[19].
	if len(fields) < 20 {
		return 0, 0, 0, "", false
	}
	u, err1 := strconv.ParseUint(fields[11], 10, 64)
	s, err2 := strconv.ParseUint(fields[12], 10, 64)
	st, err3 := strconv.ParseUint(fields[19], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, "", false
	}
	return u, s, st, comm, true
}

type linuxVulkanICDJSON struct {
	ICD struct {
		LibraryPath string `json:"library_path"`
		APIVersion  string `json:"api_version"`
	} `json:"ICD"`
}

func parseLinuxVulkanICDManifest(raw []byte) (libPath, apiVersion string, ok bool) {
	var doc linuxVulkanICDJSON
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", "", false
	}
	lib := strings.TrimSpace(doc.ICD.LibraryPath)
	if lib == "" {
		return "", "", false
	}
	return lib, strings.TrimSpace(doc.ICD.APIVersion), true
}

func parseVulkanVersionString(ver string) uint32 {
	parts := strings.Split(strings.TrimSpace(ver), ".")
	if len(parts) < 2 {
		return 0
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || maj < 0 || min < 0 {
		return 0
	}
	patch := 0
	if len(parts) >= 3 {
		// Strip trailing suffixes if any.
		numPart := parts[2]
		for i := 0; i < len(numPart); i++ {
			if numPart[i] < '0' || numPart[i] > '9' {
				numPart = numPart[:i]
				break
			}
		}
		patch, _ = strconv.Atoi(numPart)
	}
	return (uint32(maj&0x7F) << 22) | (uint32(min&0x3FF) << 12) | uint32(patch&0xFFF)
}

var (
	reXrandrConnected = regexp.MustCompile(`^(\S+)\s+connected\s+(primary\s+)?(\d+)x(\d+)\+(-?\d+)\+(-?\d+)`)
	reXrandrActiveHz  = regexp.MustCompile(`(\d+(?:\.\d+)?)\*`)
)

// parseXrandrMonitors parses `xrandr --current` output into DisplayInfo entries.
func parseXrandrMonitors(raw string, scalePct int) []DisplayInfo {
	if scalePct <= 0 {
		scalePct = 100
	}
	var out []DisplayInfo
	curIdx := -1
	for _, line := range strings.Split(raw, "\n") {
		if m := reXrandrConnected.FindStringSubmatch(line); len(m) == 7 {
			w, _ := strconv.Atoi(m[3])
			h, _ := strconv.Atoi(m[4])
			left, _ := strconv.Atoi(m[5])
			top, _ := strconv.Atoi(m[6])
			if w <= 0 || h <= 0 {
				curIdx = -1
				continue
			}
			out = append(out, DisplayInfo{
				Name:         m[1],
				FriendlyName: m[1],
				Width:        w,
				Height:       h,
				ScalePct:     scalePct,
				Primary:      strings.TrimSpace(m[2]) == "primary",
				Left:         left,
				Top:          top,
			})
			curIdx = len(out) - 1
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			curIdx = -1
			continue
		}
		if curIdx >= 0 && out[curIdx].RefreshHz == 0 {
			if hm := reXrandrActiveHz.FindStringSubmatch(line); len(hm) == 2 {
				if hz, err := strconv.ParseFloat(hm[1], 64); err == nil && hz > 0 {
					out[curIdx].RefreshHz = int(math.Round(hz))
				}
			}
		}
	}
	if len(out) > 0 {
		anyPrimary := false
		for _, d := range out {
			if d.Primary {
				anyPrimary = true
				break
			}
		}
		if !anyPrimary {
			out[0].Primary = true
		}
	}
	return out
}
