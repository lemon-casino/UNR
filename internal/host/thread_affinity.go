package host

import "sort"

// VCPUThread pairs a guest vCPU index with its host OS thread ID (as reported
// by QMP `query-cpus-fast`).
type VCPUThread struct {
	CPUIndex int `json:"cpu_index"`
	ThreadID int `json:"thread_id"`
}

// ThreadPinPlan is the deterministic per-thread CPU affinity layout computed for
// a running QEMU process. ProcessMask is always a superset of every per-thread
// mask so Win32 SetThreadAffinityMask succeeds without ERROR_INVALID_PARAMETER.
type ThreadPinPlan struct {
	ProcessMask   uint64            `json:"process_mask"`
	VCPUMaskByTID map[uint32]uint64 `json:"-"`
	VCPUPinMap    map[int]int       `json:"vcpu_pin_map,omitempty"`
	HelperMask    uint64            `json:"helper_mask"`
	HelperCPUs    []int             `json:"helper_cpus,omitempty"`
	HelperTIDs    []uint32          `json:"-"`
}

func tierOrder(tier string) int {
	switch tier {
	case "p", "standard", "":
		return 0
	case "e":
		return 1
	case "lpe":
		return 2
	default:
		return 1
	}
}

func normalizedTopology(rep Report) ([]LogicalCPUInfo, int) {
	limit := rep.LogicalCPUs
	if limit <= 0 {
		limit = len(rep.CPUTopology)
	}
	if limit <= 0 || limit > 64 {
		limit = 64
	}
	if len(rep.CPUTopology) > 0 {
		out := make([]LogicalCPUInfo, 0, len(rep.CPUTopology))
		for _, item := range rep.CPUTopology {
			if item.Index >= 0 && item.Index < 64 {
				out = append(out, item)
				if item.Index+1 > limit {
					limit = item.Index + 1
				}
			}
		}
		if len(out) > 0 {
			sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
			return out, limit
		}
	}
	out := make([]LogicalCPUInfo, limit)
	for i := 0; i < limit; i++ {
		out[i] = LogicalCPUInfo{
			Index:     i,
			CoreIndex: i,
			Tier:      "standard",
			SMT:       false,
		}
	}
	return out, limit
}

// PlanThreadPinning computes a 1:1 physical-core-first vCPU thread pinning plan
// and isolates non-vCPU QEMU helper threads (I/O, mainloop, Vulkan workers) onto
// remaining allowed cores (plus non-LP-E E-cores when effectiveMode == "pcores").
func PlanThreadPinning(rep Report, effectiveMode string, allowedMask uint64, vcpuThreads []VCPUThread, processTIDs []uint32) ThreadPinPlan {
	topo, limit := normalizedTopology(rep)
	if allowedMask == 0 {
		allowedMask = AllCPUsMask(limit)
	}

	byIndex := make(map[int]LogicalCPUInfo, len(topo))
	coreMembers := make(map[int][]int, len(topo))
	var eCoreMask uint64
	for _, info := range topo {
		byIndex[info.Index] = info
		coreMembers[info.CoreIndex] = append(coreMembers[info.CoreIndex], info.Index)
		if info.Tier == "e" {
			eCoreMask |= uint64(1) << uint(info.Index)
		}
	}
	if eCoreMask == 0 && len(rep.ECoreLogicalCPUs) > 0 {
		eCoreMask, _ = CPUsToMask(rep.ECoreLogicalCPUs, 64)
	}

	// Order allowed logical CPUs: primary thread of each distinct physical core
	// first (P/standard -> E -> LP-E), then SMT siblings only when vCPUs exceed
	// distinct physical cores in allowedMask.
	seenCore := make(map[int]bool, len(topo))
	var primaries []LogicalCPUInfo
	var siblings []LogicalCPUInfo
	for _, info := range topo {
		bit := uint64(1) << uint(info.Index)
		if allowedMask&bit == 0 {
			continue
		}
		if !seenCore[info.CoreIndex] && !info.SMT {
			seenCore[info.CoreIndex] = true
			primaries = append(primaries, info)
		} else if !seenCore[info.CoreIndex] {
			seenCore[info.CoreIndex] = true
			primaries = append(primaries, info)
		} else {
			siblings = append(siblings, info)
		}
	}
	sortByTier := func(list []LogicalCPUInfo) {
		sort.SliceStable(list, func(i, j int) bool {
			ti, tj := tierOrder(list[i].Tier), tierOrder(list[j].Tier)
			if ti != tj {
				return ti < tj
			}
			return list[i].Index < list[j].Index
		})
	}
	sortByTier(primaries)
	sortByTier(siblings)

	orderedVCPUCPUs := make([]int, 0, len(primaries)+len(siblings))
	for _, p := range primaries {
		orderedVCPUCPUs = append(orderedVCPUCPUs, p.Index)
	}
	for _, s := range siblings {
		orderedVCPUCPUs = append(orderedVCPUCPUs, s.Index)
	}
	if len(orderedVCPUCPUs) == 0 {
		return ThreadPinPlan{ProcessMask: allowedMask}
	}

	liveTIDSet := make(map[uint32]bool, len(processTIDs))
	for _, tid := range processTIDs {
		if tid > 0 {
			liveTIDSet[tid] = true
		}
	}

	sortedVCPUs := make([]VCPUThread, 0, len(vcpuThreads))
	for _, vt := range vcpuThreads {
		if vt.ThreadID <= 0 {
			continue
		}
		if len(liveTIDSet) > 0 && !liveTIDSet[uint32(vt.ThreadID)] {
			continue
		}
		sortedVCPUs = append(sortedVCPUs, vt)
	}
	sort.Slice(sortedVCPUs, func(i, j int) bool {
		if sortedVCPUs[i].CPUIndex != sortedVCPUs[j].CPUIndex {
			return sortedVCPUs[i].CPUIndex < sortedVCPUs[j].CPUIndex
		}
		return sortedVCPUs[i].ThreadID < sortedVCPUs[j].ThreadID
	})

	plan := ThreadPinPlan{
		ProcessMask:   allowedMask,
		VCPUMaskByTID: make(map[uint32]uint64, len(sortedVCPUs)),
		VCPUPinMap:    make(map[int]int, len(sortedVCPUs)),
	}
	if len(sortedVCPUs) == 0 {
		return plan
	}

	var usedLogicalMask uint64
	var usedPhysicalCoreMask uint64
	vcpuTIDSet := make(map[uint32]bool, len(sortedVCPUs))
	slot := 0
	for _, vt := range sortedVCPUs {
		tid := uint32(vt.ThreadID)
		if vcpuTIDSet[tid] {
			continue
		}
		cpu := orderedVCPUCPUs[slot%len(orderedVCPUCPUs)]
		slot++
		mask := uint64(1) << uint(cpu)
		plan.VCPUMaskByTID[tid] = mask
		plan.VCPUPinMap[vt.CPUIndex] = cpu
		vcpuTIDSet[tid] = true
		usedLogicalMask |= mask
		if info, ok := byIndex[cpu]; ok {
			for _, member := range coreMembers[info.CoreIndex] {
				usedPhysicalCoreMask |= uint64(1) << uint(member)
			}
		} else {
			usedPhysicalCoreMask |= mask
		}
	}

	// Isolate QEMU helper threads (I/O, mainloop, Vulkan workers) away from
	// physical cores actively running guest vCPUs whenever spare cores exist.
	helperMask := allowedMask &^ usedPhysicalCoreMask
	if effectiveMode == "pcores" && eCoreMask != 0 {
		helperMask |= eCoreMask
	}
	if helperMask == 0 {
		helperMask = allowedMask &^ usedLogicalMask
	}
	if helperMask == 0 {
		helperMask = allowedMask
	}
	plan.HelperMask = helperMask
	plan.HelperCPUs = MaskToCPUs(helperMask, 64)
	plan.ProcessMask = allowedMask | helperMask

	for _, tid := range processTIDs {
		if tid > 0 && !vcpuTIDSet[tid] {
			plan.HelperTIDs = append(plan.HelperTIDs, tid)
		}
	}
	return plan
}
