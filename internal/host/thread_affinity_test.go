package host

import (
	"os"
	"reflect"
	"runtime"
	"testing"
)

func TestPlanThreadPinningHybridPCoresIsolatesHelpersOnECores(t *testing.T) {
	// Simulate a 4 P-core (8 SMT threads: 0..7) + 4 E-core (8..11) + 2 LP-E (12..13) hybrid CPU.
	var topo []LogicalCPUInfo
	for core := 0; core < 4; core++ {
		topo = append(topo,
			LogicalCPUInfo{Index: core * 2, CoreIndex: core, Tier: "p", SMT: false},
			LogicalCPUInfo{Index: core*2 + 1, CoreIndex: core, Tier: "p", SMT: true},
		)
	}
	for i := 0; i < 4; i++ {
		topo = append(topo, LogicalCPUInfo{Index: 8 + i, CoreIndex: 4 + i, Tier: "e", SMT: false})
	}
	for i := 0; i < 2; i++ {
		topo = append(topo, LogicalCPUInfo{Index: 12 + i, CoreIndex: 8 + i, Tier: "lpe", SMT: false})
	}
	rep := Report{
		LogicalCPUs:      14,
		PhysicalCores:    10,
		HasHybridCores:   true,
		PCoreCount:       4,
		ECoreCount:       4,
		LPECoreCount:     2,
		PCoreMask:        0xFF,
		PCoreLogicalCPUs: []int{0, 1, 2, 3, 4, 5, 6, 7},
		ECoreLogicalCPUs: []int{8, 9, 10, 11},
		CPUTopology:      topo,
	}

	vcpus := []VCPUThread{
		{CPUIndex: 0, ThreadID: 1001},
		{CPUIndex: 1, ThreadID: 1002},
		{CPUIndex: 2, ThreadID: 1003},
		{CPUIndex: 3, ThreadID: 1004},
	}
	allTIDs := []uint32{1000, 1001, 1002, 1003, 1004, 1005, 1006}

	plan := PlanThreadPinning(rep, "pcores", rep.PCoreMask, vcpus, allTIDs)

	// Each of the 4 vCPUs must land 1:1 on the 4 distinct P-core primary threads (0, 2, 4, 6), never SMT siblings!
	wantPin := map[int]int{0: 0, 1: 2, 2: 4, 3: 6}
	if !reflect.DeepEqual(plan.VCPUPinMap, wantPin) {
		t.Fatalf("VCPUPinMap = %v, want %v", plan.VCPUPinMap, wantPin)
	}

	// All 4 P-cores are occupied by vCPUs, so helper threads must be isolated onto
	// E-cores 8..11 (never LP-E 12..13!), and ProcessMask must widen to 0xFFF.
	wantHelpers := []int{8, 9, 10, 11}
	if !reflect.DeepEqual(plan.HelperCPUs, wantHelpers) {
		t.Fatalf("HelperCPUs = %v, want %v", plan.HelperCPUs, wantHelpers)
	}
	if plan.ProcessMask != 0xFFF {
		t.Fatalf("ProcessMask = 0x%X, want 0xFFF (P-cores | E-cores, excluding LP-E)", plan.ProcessMask)
	}
	if !reflect.DeepEqual(plan.HelperTIDs, []uint32{1000, 1005, 1006}) {
		t.Fatalf("HelperTIDs = %v, want [1000 1005 1006]", plan.HelperTIDs)
	}
}

func TestPlanThreadPinningRejectsForeignThreadIDs(t *testing.T) {
	rep := Report{LogicalCPUs: 8, PhysicalCores: 8}
	plan := PlanThreadPinning(
		rep,
		"custom",
		0xFF,
		[]VCPUThread{{CPUIndex: 0, ThreadID: 777}, {CPUIndex: 1, ThreadID: 999}},
		[]uint32{500, 777}, // 999 does not belong to target process
	)
	if len(plan.VCPUPinMap) != 1 || plan.VCPUPinMap[0] != 0 {
		t.Fatalf("expected only verified thread 777 pinned, got %v", plan.VCPUPinMap)
	}
}

func TestListProcessThreadsCurrentProcessOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only thread snapshot test")
	}
	tids, err := ListProcessThreads(uint32(os.Getpid()))
	if err != nil {
		t.Fatalf("ListProcessThreads(self): %v", err)
	}
	if len(tids) == 0 {
		t.Fatal("ListProcessThreads(self) returned 0 threads")
	}
}
