//go:build windows

package host

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSetThreadAffinityMask = kernel32.NewProc("SetThreadAffinityMask")

// ListProcessThreads enumerates all live Win32 thread IDs owned by pid.
func ListProcessThreads(pid uint32) ([]uint32, error) {
	if pid == 0 {
		return nil, fmt.Errorf("invalid PID 0")
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return nil, fmt.Errorf("CreateToolhelp32Snapshot(TH32CS_SNAPTHREAD): %w", err)
	}
	defer windows.CloseHandle(snap)

	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	if err := windows.Thread32First(snap, &te); err != nil {
		return nil, fmt.Errorf("Thread32First: %w", err)
	}
	var tids []uint32
	for {
		if te.OwnerProcessID == pid && te.ThreadID != 0 {
			tids = append(tids, te.ThreadID)
		}
		te.Size = uint32(unsafe.Sizeof(te))
		if err := windows.Thread32Next(snap, &te); err != nil {
			break
		}
	}
	return tids, nil
}

func setSingleThreadAffinity(tid uint32, mask uint64) error {
	if tid == 0 || mask == 0 {
		return fmt.Errorf("invalid thread affinity target (tid=%d, mask=0x%X)", tid, mask)
	}
	h, err := windows.OpenThread(windows.THREAD_SET_INFORMATION|windows.THREAD_QUERY_LIMITED_INFORMATION, false, tid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	prev, _, callErr := procSetThreadAffinityMask.Call(uintptr(h), uintptr(mask))
	if prev == 0 {
		return fmt.Errorf("SetThreadAffinityMask(tid=%d, 0x%X): %w", tid, mask, callErr)
	}
	return nil
}

// ApplyThreadPinPlan sets the process affinity mask (covering both vCPU and
// helper masks) and pins each guest vCPU thread and helper thread individually.
func ApplyThreadPinPlan(pid uint32, plan ThreadPinPlan) (pinnedVCPUs int, pinnedHelpers int, err error) {
	if pid == 0 || plan.ProcessMask == 0 {
		return 0, 0, fmt.Errorf("invalid thread pin plan for PID %d (mask 0x%X)", pid, plan.ProcessMask)
	}
	if err := SetProcessAffinityMask(pid, plan.ProcessMask); err != nil {
		return 0, 0, err
	}
	var firstVCPUErr error
	for tid, mask := range plan.VCPUMaskByTID {
		if terr := setSingleThreadAffinity(tid, mask); terr != nil {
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
			if setSingleThreadAffinity(tid, plan.HelperMask) == nil {
				pinnedHelpers++
			}
		}
	}
	return pinnedVCPUs, pinnedHelpers, nil
}

// ResetProcessThreadAffinities widens pid's process affinity mask and resets all
// existing threads in pid to mask so previously 1:1-pinned vCPU threads are
// released back to the full target CPU set.
func ResetProcessThreadAffinities(pid uint32, mask uint64) error {
	if err := SetProcessAffinityMask(pid, mask); err != nil {
		return err
	}
	tids, err := ListProcessThreads(pid)
	if err != nil {
		return nil
	}
	for _, tid := range tids {
		_ = setSingleThreadAffinity(tid, mask)
	}
	return nil
}
