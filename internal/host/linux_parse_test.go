package host

import (
	"math"
	"slices"
	"testing"
	"time"
)

func TestParseLinuxCPUList(t *testing.T) {
	got := parseLinuxCPUList("0-3, 8, 10-11, 8\n")
	want := []int{0, 1, 2, 3, 8, 10, 11}
	if !slices.Equal(got, want) {
		t.Fatalf("parseLinuxCPUList = %v, want %v", got, want)
	}
	if empty := parseLinuxCPUList("  "); len(empty) != 0 {
		t.Fatalf("expected empty slice, got %v", empty)
	}
}

func TestParseLinuxProcMeminfoHeuristicAndStrictOvercommit(t *testing.T) {
	sample := `MemTotal:       32768000 kB
MemFree:         4096000 kB
MemAvailable:   24576000 kB
Buffers:          512000 kB
Cached:         16384000 kB
SwapTotal:             0 kB
SwapFree:              0 kB
CommitLimit:    16384000 kB
Committed_AS:    8192000 kB
`
	// Default Linux overcommit_memory=0: swapless 32 GiB host has ~23.4 GiB MemAvailable
	// (must NOT be capped to 16 GiB - 8 GiB = 7.8 GiB by CommitLimit).
	mem0, ok := parseLinuxProcMeminfo(sample, "0")
	if !ok {
		t.Fatal("parseLinuxProcMeminfo failed")
	}
	if mem0.TotalRAMGB < 31.0 || mem0.AvailRAMGB < 23.0 || mem0.CommitAvailGB < 23.0 {
		t.Fatalf("overcommit=0 unexpected memory report: %+v", mem0)
	}
	if mem0.MemoryLoadPct != 25 {
		t.Fatalf("MemoryLoadPct = %d, want 25", mem0.MemoryLoadPct)
	}

	// Strict Linux overcommit_memory=2: kernel enforces CommitLimit - Committed_AS (~7.8 GiB).
	mem2, ok := parseLinuxProcMeminfo(sample, "2")
	if !ok {
		t.Fatal("parseLinuxProcMeminfo(mode=2) failed")
	}
	if mem2.CommitAvailGB > 8.0 || mem2.CommitAvailGB < 7.5 {
		t.Fatalf("overcommit=2 CommitAvailGB = %.1f, want ~7.8", mem2.CommitAvailGB)
	}
}

func TestParseLinuxProcStatCPUMatchesComputeHostCPUPercent(t *testing.T) {
	t0 := time.Unix(100, 0)
	t1 := time.Unix(101, 0)
	// Between s0 and s1: user +25, system +15, idle +60 -> 40% busy out of 100 ticks.
	s0, ok := parseLinuxProcStatCPU("cpu  100 0 50 400 0 0 0 0 0 0\n", t0)
	if !ok {
		t.Fatal("parse s0 failed")
	}
	s1, ok := parseLinuxProcStatCPU("cpu  120 5 60 450 10 3 2 0 0 0\n", t1)
	if !ok {
		t.Fatal("parse s1 failed")
	}
	pct := ComputeHostCPUPercent(s0, s1)
	if math.Abs(pct-40.0) > 0.01 {
		t.Fatalf("ComputeHostCPUPercent = %.2f, want 40.00", pct)
	}
}

func TestParseLinuxProcPIDStatHandlesSpacesAndParens(t *testing.T) {
	line := "4242 (qemu-system (x86)) S 1 4242 4242 0 -1 4194304 100 0 10 0 250 150 0 0 20 0 12 0 98765 1073741824 65536 18446744073709551615\n"
	utime, stime, start, comm, ok := parseLinuxProcPIDStat(line)
	if !ok {
		t.Fatal("parseLinuxProcPIDStat failed")
	}
	if comm != "qemu-system (x86)" || utime != 250 || stime != 150 || start != 98765 {
		t.Fatalf("got comm=%q utime=%d stime=%d start=%d", comm, utime, stime, start)
	}
}

func TestParseLinuxVulkanICDAndXrandr(t *testing.T) {
	lib, ver, ok := parseLinuxVulkanICDManifest([]byte(`{
		"file_format_version": "1.0.0",
		"ICD": {
			"library_path": "/usr/lib/x86_64-linux-gnu/libvulkan_radeon.so",
			"api_version": "1.3.289"
		}
	}`))
	if !ok || lib != "/usr/lib/x86_64-linux-gnu/libvulkan_radeon.so" || ver != "1.3.289" {
		t.Fatalf("ICD parse = (%q, %q, %v)", lib, ver, ok)
	}
	packed := parseVulkanVersionString(ver)
	if !vulkanSupports13(packed) || FormatVulkanVersion(packed) != "1.3.289" {
		t.Fatalf("FormatVulkanVersion = %q", FormatVulkanVersion(packed))
	}

	xrandrOut := `Screen 0: minimum 320 x 200, current 3840 x 2160, maximum 16384 x 16384
DP-1 connected primary 3840x2160+0+0 (normal left inverted right x axis y axis) 600mm x 340mm
   3840x2160     60.00 +  143.99*
HDMI-1 disconnected (normal left inverted right x axis y axis)
`
	displays := parseXrandrMonitors(xrandrOut, 150)
	if len(displays) != 1 || displays[0].Name != "DP-1" || displays[0].Width != 3840 || displays[0].Height != 2160 || displays[0].RefreshHz != 144 || !displays[0].Primary || displays[0].ScalePct != 150 {
		t.Fatalf("parseXrandrMonitors = %+v", displays)
	}
}
