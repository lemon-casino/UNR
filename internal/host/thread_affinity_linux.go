//go:build linux

package host

import (
	"fmt"
	"os"
	"sort"
	"strconv"

	"golang.org/x/sys/unix"
)

// ListProcessThreads enumerates all live Linux kernel thread IDs (TIDs) under /proc/<pid>/task.
func ListProcessThreads(pid uint32) ([]uint32, error) {
	if pid == 0 {
		return nil, fmt.Errorf("invalid PID 0")
	}
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	if err != nil {
		return nil, err
	}
	tids := make([]uint32, 0, len(entries))
	for _, e := range entries {
		v, perr := strconv.ParseUint(e.Name(), 10, 32)
		if perr == nil && v > 0 {
			tids = append(tids, uint32(v))
		}
	}
	sort.Slice(tids, func(i, j int) bool { return tids[i] < tids[j] })
	return tids, nil
}

func setSingleThreadAffinityLinux(tid uint32, mask uint64) error {
	if tid == 0 || mask == 0 {
		return fmt.Errorf("invalid thread affinity target (tid=%d, mask=0x%X)", tid, mask)
	}
	set, err := maskToCPUSet(mask)
	if err != nil {
		return err
	}
	return unix.SchedSetaffinity(int(tid), &set)
}

// ApplyThreadPinPlan pins each guest vCPU thread 1:1 onto its assigned physical
// core and isolates non-vCPU QEMU helper threads onto plan.HelperMask.
func ApplyThreadPinPlan(pid uint32, plan ThreadPinPlan) (pinnedVCPUs int, pinnedHelpers int, err error) {
	if pid == 0 || plan.ProcessMask == 0 {
		return 0, 0, fmt.Errorf("invalid thread pin plan for PID %d (mask 0x%X)", pid, plan.ProcessMask)
	}
	if err := SetProcessAffinityMask(pid, plan.ProcessMask); err != nil {
		return 0, 0, err
	}
	var firstVCPUErr error
	for tid, mask := range plan.VCPUMaskByTID {
		if terr := setSingleThreadAffinityLinux(tid, mask); terr != nil {
			if firstVCPUErr == nil {
				firstVCPUErr = terr
			}
			continue
		}
		pinnedVCPUs++
	}
	if pinnedVCPUs == 0 && len(plan.VCPUMaskByTID) > 0 && firstVCPUErr != nil {
		return 0, 0, firstVCPUErr
	}
	if plan.HelperMask != 0 {
		for _, tid := range plan.HelperTIDs {
			if setSingleThreadAffinityLinux(tid, plan.HelperMask) == nil {
				pinnedHelpers++
			}
		}
	}
	return pinnedVCPUs, pinnedHelpers, nil
}

// ResetProcessThreadAffinities resets every live thread in pid to mask.
func ResetProcessThreadAffinities(pid uint32, mask uint64) error {
	return SetProcessAffinityMask(pid, mask)
}
