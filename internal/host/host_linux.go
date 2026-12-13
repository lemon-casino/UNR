//go:build linux

package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Inspect probes Linux host hardware, /dev/kvm readiness, hybrid/SMT CPU
// topology, RAM/commit headroom, Vulkan ICDs, displays, and audio devices.
func Inspect(dataRoot string) Report {
	logical := runtime.NumCPU()
	topo, physCores, hasHybrid, pCores, eCores, lpeCores, pLogical, eLogical, nonLPELogical := probeLinuxCPUTopology(logical)
	pMask, _ := CPUsToMask(pLogical, 64)
	nonLPEMask, _ := CPUsToMask(nonLPELogical, 64)
	var pMaskHex, nonLPEMaskHex string
	if pMask != 0 {
		pMaskHex = fmt.Sprintf("0x%X", pMask)
	}
	if nonLPEMask != 0 {
		nonLPEMaskHex = fmt.Sprintf("0x%X", nonLPEMask)
	}

	kvmState, kvmCaps, fwVirt := probeLinuxKVM()
	mem := SampleHostMemory()
	freeDisk, _ := FreeGB(dataRoot)
	gpus := ProbeVulkanGPUs()
	recGPU := PickRecommendedGPU(gpus)
	displays := probeDisplays()
	primary := PrimaryDisplayOf(displays)
	presets, rec := RecommendDisplayPresets(primary)

	return Report{
		OS:                    runtime.GOOS,
		Arch:                  runtime.GOARCH,
		Timezone:              DetectHostTimezone(),
		LogicalCPUs:           logical,
		PhysicalCores:         physCores,
		HasHybridCores:        hasHybrid,
		PCoreCount:            pCores,
		ECoreCount:            eCores,
		LPECoreCount:          lpeCores,
		PCoreMask:             pMask,
		PCoreMaskHex:          pMaskHex,
		PCoreLogicalCPUs:      pLogical,
		ECoreLogicalCPUs:      eLogical,
		NonLPEMask:            nonLPEMask,
		NonLPEMaskHex:         nonLPEMaskHex,
		NonLPELogicalCPUs:     nonLPELogical,
		CPUTopology:           topo,
		TotalRAMGB:            mem.TotalRAMGB,
		AvailRAMGB:            mem.AvailRAMGB,
		MemoryLoadPct:         mem.MemoryLoadPct,
		CommitAvailGB:         mem.CommitAvailGB,
		CommitLimitGB:         mem.CommitLimitGB,
		DataRoot:              dataRoot,
		DeepBackingChains:     InspectVMDiskChains(dataRoot),
		FreeDiskGB:            freeDisk,
		WHPX:                  kvmState,
		WHPXCaps:              kvmCaps,
		FirmwareVirtEnabled:   fwVirt,
		GPUs:                  gpus,
		RecommendedGPU:        recGPU,
		Displays:              displays,
		PrimaryDisplay:        primary,
		RecommendedResolution: rec,
		DisplayPresets:        presets,
		HiDPIAdvice:           HiDPIAdvice(primary, presets),
		FullscreenHiDPI:       FullscreenStartsHiDPI(primary),
		ProcessorScheduling:   probeProcessorScheduling(),
		Audio:                 ProbeAudio(),
	}
}

func probeLinuxKVM() (WHPXState, WHPXCapabilities, bool) {
	fwVirt := false
	if raw, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.HasPrefix(line, "flags") {
				continue
			}
			for _, f := range strings.Fields(line) {
				if f == "vmx" || f == "svm" {
					fwVirt = true
					break
				}
			}
			if fwVirt {
				break
			}
		}
	}

	nested := false
	for _, p := range []string{
		"/sys/module/kvm_intel/parameters/nested",
		"/sys/module/kvm_amd/parameters/nested",
	} {
		if b, err := os.ReadFile(p); err == nil {
			v := strings.ToUpper(strings.TrimSpace(string(b)))
			if v == "Y" || v == "1" {
				nested = true
				break
			}
		}
	}

	caps := WHPXCapabilities{
		ModernOS:               true,
		APICEmulation:          true,
		KernelIrqchipAvailable: true,
		NestedVirtProperty:     true,
		NestedVMX:              nested,
	}

	if _, err := os.Stat("/dev/kvm"); err != nil {
		if fwVirt {
			return WHPXMissing, caps, true
		}
		return WHPXNoHypervisor, caps, false
	}
	if err := unix.Access("/dev/kvm", unix.R_OK|unix.W_OK); err != nil {
		// /dev/kvm exists, but the current user lacks read/write access (needs kvm group).
		return WHPXHypervisorOff, caps, true
	}
	return WHPXReady, caps, true
}

func probeLinuxCPUTopology(fallbackLogical int) (
	topo []LogicalCPUInfo,
	physCores int,
	hasHybrid bool,
	pCoreCount, eCoreCount, lpeCoreCount int,
	pLogical, eLogical, nonLPELogical []int,
) {
	pSet := make(map[int]bool)
	eSet := make(map[int]bool)
	if b, err := os.ReadFile("/sys/devices/cpu_core/cpus"); err == nil {
		for _, idx := range parseLinuxCPUList(string(b)) {
			pSet[idx] = true
		}
	}
	if b, err := os.ReadFile("/sys/devices/cpu_atom/cpus"); err == nil {
		for _, idx := range parseLinuxCPUList(string(b)) {
			eSet[idx] = true
		}
	}
	hasHybrid = len(pSet) > 0 && len(eSet) > 0

	onlineRaw, err := os.ReadFile("/sys/devices/system/cpu/online")
	var cpus []int
	if err == nil {
		cpus = parseLinuxCPUList(string(onlineRaw))
	}
	if len(cpus) == 0 {
		for i := 0; i < fallbackLogical; i++ {
			cpus = append(cpus, i)
		}
	}

	// Detect LP-E cores when cpu_atom CPUs have two distinct max frequency tiers
	// (e.g. Intel Meteor Lake / Arrow Lake SoC LP-E cores run at lower max kHz).
	lpeSet := make(map[int]bool)
	if hasHybrid {
		atomFreq := make(map[int]uint64, len(eSet))
		var minFreq, maxFreq uint64
		for idx := range eSet {
			p := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/cpufreq/cpuinfo_max_freq", idx)
			if b, ferr := os.ReadFile(p); ferr == nil {
				if f, perr := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); perr == nil && f > 0 {
					atomFreq[idx] = f
					if minFreq == 0 || f < minFreq {
						minFreq = f
					}
					if f > maxFreq {
						maxFreq = f
					}
				}
			}
		}
		if minFreq > 0 && maxFreq > minFreq && (maxFreq-minFreq)*100/maxFreq >= 15 {
			for idx, f := range atomFreq {
				if f == minFreq {
					lpeSet[idx] = true
				}
			}
		}
	}

	type coreKey struct {
		pkg  int
		core int
	}
	coreIDMap := make(map[coreKey]int)
	coreTier := make(map[int]string)
	nextCoreIdx := 0

	for _, cpuIdx := range cpus {
		if cpuIdx >= 64 {
			continue
		}
		base := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/topology", cpuIdx)
		pkgID := readSysfsInt(filepath.Join(base, "physical_package_id"), 0)
		rawCoreID := readSysfsInt(filepath.Join(base, "core_id"), cpuIdx)
		siblings := []int{cpuIdx}
		if b, serr := os.ReadFile(filepath.Join(base, "thread_siblings_list")); serr == nil {
			if parsed := parseLinuxCPUList(string(b)); len(parsed) > 0 {
				siblings = parsed
			}
		}
		ck := coreKey{pkg: pkgID, core: rawCoreID}
		cIdx, seen := coreIDMap[ck]
		if !seen {
			cIdx = nextCoreIdx
			nextCoreIdx++
			coreIDMap[ck] = cIdx
		}
		tier := "standard"
		if hasHybrid {
			switch {
			case lpeSet[cpuIdx]:
				tier = "lpe"
			case eSet[cpuIdx]:
				tier = "e"
			case pSet[cpuIdx]:
				tier = "p"
			default:
				tier = "p"
			}
		}
		if _, ok := coreTier[cIdx]; !ok {
			coreTier[cIdx] = tier
		}
		isSMT := len(siblings) > 1 && siblings[0] != cpuIdx
		topo = append(topo, LogicalCPUInfo{
			Index:     cpuIdx,
			CoreIndex: cIdx,
			Tier:      tier,
			SMT:       isSMT,
		})
		switch tier {
		case "p":
			pLogical = append(pLogical, cpuIdx)
			nonLPELogical = append(nonLPELogical, cpuIdx)
		case "e":
			eLogical = append(eLogical, cpuIdx)
			nonLPELogical = append(nonLPELogical, cpuIdx)
		case "standard":
			nonLPELogical = append(nonLPELogical, cpuIdx)
		}
	}

	sort.Slice(topo, func(i, j int) bool { return topo[i].Index < topo[j].Index })
	physCores = len(coreIDMap)
	if physCores <= 0 {
		physCores = fallbackLogical
	}
	if hasHybrid {
		for _, t := range coreTier {
			switch t {
			case "p":
				pCoreCount++
			case "lpe":
				lpeCoreCount++
			case "e":
				eCoreCount++
			}
		}
	} else {
		pCoreCount = physCores
	}
	if len(topo) == 0 {
		topo = DefaultCPUTopology(fallbackLogical)
	}
	return topo, physCores, hasHybrid, pCoreCount, eCoreCount, lpeCoreCount, pLogical, eLogical, nonLPELogical
}

func readSysfsInt(path string, def int) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return def
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return def
	}
	return v
}

func ConfigureVulkanDrivers() {}

func maskToCPUSet(mask uint64) (unix.CPUSet, error) {
	if mask == 0 {
		return unix.CPUSet{}, errors.New("CPU affinity mask cannot be zero")
	}
	var set unix.CPUSet
	for i := 0; i < 64; i++ {
		if mask&(uint64(1)<<uint(i)) != 0 {
			set.Set(i)
		}
	}
	return set, nil
}

func cpuSetToMask(set *unix.CPUSet) uint64 {
	var mask uint64
	for i := 0; i < 64; i++ {
		if set.IsSet(i) {
			mask |= uint64(1) << uint(i)
		}
	}
	return mask
}

func PinProcessToPCores(pid uint32, mask uint64) error {
	return SetProcessAffinityMask(pid, mask)
}

// SetProcessAffinityMask applies mask across all live threads of pid in /proc/<pid>/task
// (on Linux, sched_setaffinity operates per kernel task rather than process-wide).
func SetProcessAffinityMask(pid uint32, mask uint64) error {
	if pid == 0 {
		return errors.New("invalid PID 0")
	}
	set, err := maskToCPUSet(mask)
	if err != nil {
		return err
	}
	tids, _ := ListProcessThreads(pid)
	if len(tids) == 0 {
		return unix.SchedSetaffinity(int(pid), &set)
	}
	applied := 0
	var firstErr error
	for _, tid := range tids {
		if serr := unix.SchedSetaffinity(int(tid), &set); serr != nil {
			if firstErr == nil {
				firstErr = serr
			}
			continue
		}
		applied++
	}
	if applied == 0 && firstErr != nil {
		return firstErr
	}
	return nil
}

func GetProcessAffinityMask(pid uint32) (uint64, uint64, error) {
	if pid == 0 {
		return 0, 0, errors.New("invalid PID 0")
	}
	var set unix.CPUSet
	if err := unix.SchedGetaffinity(int(pid), &set); err != nil {
		return 0, 0, err
	}
	sysMask := AllCPUsMask(runtime.NumCPU())
	return cpuSetToMask(&set), sysMask, nil
}

func DisableProcessPowerThrottling(_ uint32) error {
	return errors.New("Windows EcoQoS power throttling does not apply on Linux")
}

func EnableWHPXElevated() error {
	return errors.New("WHPX elevation is only supported on Windows; configure /dev/kvm permissions on Linux")
}
