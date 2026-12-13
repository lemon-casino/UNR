//go:build !windows && !linux

package host

// ListProcessThreads is a non-Windows stub.
func ListProcessThreads(_ uint32) ([]uint32, error) {
	return nil, nil
}

// ApplyThreadPinPlan falls back to process-level SetProcessAffinityMask on non-Windows targets.
func ApplyThreadPinPlan(pid uint32, plan ThreadPinPlan) (int, int, error) {
	if err := SetProcessAffinityMask(pid, plan.ProcessMask); err != nil {
		return 0, 0, err
	}
	return len(plan.VCPUMaskByTID), len(plan.HelperTIDs), nil
}

// ResetProcessThreadAffinities resets process affinity on non-Windows targets.
func ResetProcessThreadAffinities(pid uint32, mask uint64) error {
	return SetProcessAffinityMask(pid, mask)
}
