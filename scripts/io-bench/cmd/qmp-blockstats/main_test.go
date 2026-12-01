package main

import (
	"testing"

	"github.com/lemon-casino/UNR/internal/qmp"
)

func TestComputeDiffAndAmplification(t *testing.T) {
	bounds := []uint64{100_000, 1_000_000, 10_000_000}
	before := Snapshot{
		Timestamp: "2026-11-29T00:00:00Z",
		Device:    "disk",
		Entries: []qmp.BlockStats{
			{
				Device:   "disk",
				NodeName: "#qcow2",
				Stats: qmp.BlockDeviceStats{
					RdOperations:     10,
					WrOperations:     20,
					FlushOperations:  5,
					RdBytes:          40960,
					WrBytes:          81920,
					RdTotalTimeNS:    1_000_000,
					WrTotalTimeNS:    2_000_000,
					FlushTotalTimeNS: 5_000_000,
					FlushLatencyHistogram: &qmp.BlockLatencyHistogram{
						Boundaries: bounds,
						Bins:       []uint64{1, 3, 1, 0},
					},
				},
				Parent: &qmp.BlockStats{
					NodeName: "#file",
					Stats: qmp.BlockDeviceStats{
						RdOperations:     15,
						WrOperations:     30,
						FlushOperations:  5,
						WrBytes:          122880,
						FlushTotalTimeNS: 4_800_000,
					},
				},
			},
		},
	}

	after := Snapshot{
		Timestamp: "2026-11-29T00:00:10Z",
		Device:    "disk",
		Entries: []qmp.BlockStats{
			{
				Device:   "disk",
				NodeName: "#qcow2",
				Stats: qmp.BlockDeviceStats{
					RdOperations:     20,
					WrOperations:     120,
					FlushOperations:  105,
					RdBytes:          81920,
					WrBytes:          491520,
					RdTotalTimeNS:    3_000_000,
					WrTotalTimeNS:    12_000_000,
					FlushTotalTimeNS: 95_000_000,
					FlushLatencyHistogram: &qmp.BlockLatencyHistogram{
						Boundaries: bounds,
						Bins:       []uint64{11, 83, 11, 0},
					},
				},
				Parent: &qmp.BlockStats{
					NodeName: "#file",
					Stats: qmp.BlockDeviceStats{
						RdOperations:     45,
						WrOperations:     230,
						FlushOperations:  105,
						WrBytes:          942080,
						FlushTotalTimeNS: 90_800_000,
					},
				},
			},
		},
	}

	diff, err := computeDiff(before, after, "disk")
	if err != nil {
		t.Fatalf("computeDiff: %v", err)
	}
	if diff.Disk.FlushOps != 100 || diff.Disk.FlushAvgUS != 900 {
		t.Fatalf("unexpected flush delta: ops=%d avg=%.3f", diff.Disk.FlushOps, diff.Disk.FlushAvgUS)
	}
	// rd=2ms, wr=10ms, flush=90ms -> total=102ms -> flush share = 90/102 = 88.235%
	if diff.Disk.FlushTimeSharePct < 88.2 || diff.Disk.FlushTimeSharePct > 88.3 {
		t.Fatalf("FlushTimeSharePct = %.3f, want ~88.235", diff.Disk.FlushTimeSharePct)
	}
	if diff.ReadOpsAmp != 3.0 || diff.WriteOpsAmp != 2.0 {
		t.Fatalf("unexpected amp: read=%.3f write=%.3f", diff.ReadOpsAmp, diff.WriteOpsAmp)
	}
	if diff.Disk.FlushHist == nil || diff.Disk.FlushHist.Samples != 100 {
		t.Fatalf("unexpected flush hist: %+v", diff.Disk.FlushHist)
	}
	// Bins delta = [10, 80, 10, 0] -> p50 in bin 1 (<=1000us), p99 in bin 2 (<=10000us)
	if diff.Disk.FlushHist.P50LeUS != 1000 || diff.Disk.FlushHist.P99LeUS != 10000 {
		t.Fatalf("unexpected hist percentiles: p50=%.1f p99=%.1f", diff.Disk.FlushHist.P50LeUS, diff.Disk.FlushHist.P99LeUS)
	}
}
